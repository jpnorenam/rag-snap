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
	"strings"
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
	own := &fakeOwnFiles{ids: []string{"new", "previous", "oldest"}}
	own.serve(t)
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

	// An old source: subscribers would inherit it, so the publish warns.
	gen, err := c.ResolveGeneration(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().AddDate(0, 0, -60).Format(DateFormat)
	if err := c.updateSourceFields(ctx, gen, "doc", map[string]any{"last_changed_at": old, "last_checked_at": old, "ingested_at": old}); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	token = "tok"
	// Base names are case-insensitive: the archive is named after the
	// canonical one, the name subscriptions match.
	pending, err := p.Begin(ctx, strings.ToUpper(kb), folder)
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
	// The oldest of this account's uploads went to the trash.
	if rep.Removed != 1 || fmt.Sprint(own.trashed) != "[oldest]" || len(rep.Warnings) != 1 || !strings.Contains(rep.Warnings[0], "1 of 1 source stale") {
		t.Errorf("trim: removed %d, trashed %v, warnings %v", rep.Removed, own.trashed, rep.Warnings)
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

// A failed upload lists and trashes nothing.
func TestIntegrationPublishFailedUploadKeepsUploads(t *testing.T) {
	requireElasticdump(t)
	c := integrationClient(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-publishfail-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	t.Cleanup(func() {
		_, _ = c.DeleteKnowledgeBase(ctx, alias)
		_, _ = c.SweepGenerations(ctx)
	})
	if _, err := c.Rebuild(ctx, alias, RebuildOptions{Load: loadDocs(t, c, kb, "doc", 2)}); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)
	u := &fakeUpload{failChunk: 0, failStatus: 403}
	uploadFixture(t, u, 1)
	own := &fakeOwnFiles{ids: []string{"a", "b", "c"}}
	own.serve(t)
	p := &Publisher{Client: c, ReviewDays: 30, AccessToken: func(context.Context) (string, error) { return "tok", nil }}
	pending, err := p.Begin(ctx, kb, "https://drive.google.com/drive/folders/folder123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pending.Run(ctx); err == nil {
		t.Fatal("a 403 upload succeeded")
	}
	if own.query != "" || len(own.trashed) != 0 {
		t.Errorf("a failed upload listed (%q) or trashed %v", own.query, own.trashed)
	}
	if live, _ := c.liveLock(ctx, kb, time.Now()); live {
		t.Error("a failed publish left the base locked")
	}
}

// A publish whose lock is taken over mid-run (it lapsed, and another process
// took it) stops instead of uploading an archive of a base it no longer
// holds, and leaves the new holder's lock alone.
func TestIntegrationPublishLockTakenOver(t *testing.T) {
	requireElasticdump(t)
	c := integrationClient(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-publishlock-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	t.Cleanup(func() {
		_, _ = c.DeleteKnowledgeBase(ctx, alias)
		_, _ = c.SweepGenerations(ctx)
	})
	if _, err := c.Rebuild(ctx, alias, RebuildOptions{Load: loadDocs(t, c, kb, "doc", 2)}); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)
	old := lockRenewEvery
	lockRenewEvery = 100 * time.Millisecond
	t.Cleanup(func() { lockRenewEvery = old })
	u := &fakeUpload{failChunk: -1, delay: 150 * time.Millisecond}
	uploadFixture(t, u, 1)
	(&fakeOwnFiles{}).serve(t)

	p := &Publisher{Client: c, ReviewDays: 30, AccessToken: func(context.Context) (string, error) { return "tok", nil }}
	pending, err := p.Begin(ctx, kb, "https://drive.google.com/drive/folders/folder123")
	if err != nil {
		t.Fatal(err)
	}
	// Another process takes the lock over: delete it and take it anew.
	taken := make(chan *baseLock, 1)
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = c.releaseLock(ctx, pending.lock)
		other, _ := c.acquireLockFor(ctx, kb, "another process", LockRefresh, time.Now())
		taken <- other
	}()
	_, err = pending.Run(ctx)
	if other := <-taken; other != nil {
		t.Cleanup(func() { _ = c.releaseLock(ctx, other) })
	}
	if !errors.Is(err, errLockLost) {
		t.Fatalf("a publish whose lock was taken over: err = %v, want the lost lock", err)
	}
	if live, _ := c.liveLock(ctx, kb, time.Now()); !live {
		t.Error("the publish released the other process's lock")
	}
}

