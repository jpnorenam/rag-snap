//go:build integration

package knowledge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
)

// TestIntegrationPublish publishes a real base to a fake Drive upload
// endpoint: everything refusable is refused before exporting, and a publish
// uploads the base's export archive under its stable name and releases the
// base lock.
func TestIntegrationPublish(t *testing.T) {
	requireElasticdump(t)
	c := integrationClient(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-publish-%d", time.Now().UnixNano())
	empty := kb + "-empty"
	alias := FullIndexName(kb)
	t.Cleanup(func() {
		_, _ = c.DeleteKnowledgeBase(ctx, alias)
		_, _ = c.DeleteKnowledgeBase(ctx, FullIndexName(empty))
		_, _ = c.SweepGenerations(ctx)
	})
	if _, err := c.Rebuild(ctx, alias, RebuildOptions{Load: loadDocs(t, c, kb, "doc", 2)}); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, FullIndexName(empty)); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	u := &fakeUpload{failChunk: -1}
	uploadFixture(t, u, 1) // points the upload endpoint at the fake server
	token := "tok"
	p := &Publisher{Client: c, ReviewDays: 30, AccessToken: func(context.Context) (string, error) { return token, nil }}
	folder := "https://drive.google.com/drive/folders/folder123"

	for name, tc := range map[string]struct {
		base, url, token string
		want             error
	}{
		"file link":     {kb, "https://drive.google.com/file/d/abc/view", "tok", ErrNotFolderURL},
		"unknown base":  {kb + "-nope", folder, "tok", ErrKnowledgeBaseNotFound},
		"empty base":    {empty, folder, "tok", ErrPublishEmpty},
		"not connected": {kb, folder, "", ErrPublishNotConnected},
	} {
		token = tc.token
		if _, err := p.Begin(ctx, tc.base, tc.url); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
	if u.chunks != 0 {
		t.Fatalf("a refused publish uploaded %d chunks", u.chunks)
	}

	token = "tok"
	pending, err := p.Begin(ctx, kb, folder)
	if err != nil {
		t.Fatal(err)
	}
	// The base is locked for the publish.
	if live, _ := c.liveLock(ctx, kb, time.Now()); !live {
		t.Error("the base is not locked while publishing")
	}
	rep, err := pending.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if rep.File.Name != kb+"-export.tar.gz" || rep.File.Size != int64(u.received.Len()) || rep.Folder != "folder123" {
		t.Errorf("report = %+v (received %d bytes)", rep, u.received.Len())
	}
	if live, _ := c.liveLock(ctx, kb, time.Now()); live {
		t.Error("the publish left the base locked")
	}

	// What arrived is the base's export archive.
	zr, err := gzip.NewReader(bytes.NewReader(u.received.Bytes()))
	if err != nil {
		t.Fatalf("the upload is not gzip: %v", err)
	}
	tr := tar.NewReader(zr)
	var files []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, h.Name)
	}
	if !contains(files, kb+"-export/manifest.json") {
		t.Errorf("archive entries %v lack the manifest", files)
	}
}
