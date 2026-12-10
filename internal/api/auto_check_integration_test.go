//go:build integration

package api

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// TestIntegrationAutoCheck: a base is checked automatically only when one of
// its web pages was last read longer ago than the interval, as an operation
// marked automatic; a base whose lock is held, or with only uploads, is not.
func TestIntegrationAutoCheck(t *testing.T) {
	osURL := os.Getenv("OPENSEARCH_URL")
	if osURL == "" {
		t.Skip("OPENSEARCH_URL not set")
	}
	tika := os.Getenv("TIKA_URL")
	if tika == "" {
		tika = "http://127.0.0.1:9998"
	}
	ctx := context.Background()
	c, err := knowledge.NewClient(osURL)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixNano()
	kb, upKB := fmt.Sprintf("itest-autocheck-%d", stamp), fmt.Sprintf("itest-autocheckup-%d", stamp)
	index, upIndex := knowledge.FullIndexName(kb), knowledge.FullIndexName(upKB)
	for _, idx := range []string{index, upIndex} {
		if err := c.CreateIndex(ctx, idx); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, _ = c.DeleteKnowledgeBase(ctx, index)
		_, _ = c.DeleteKnowledgeBase(ctx, upIndex)
	})

	page := &pageServer{text: "The basic plan costs ten units per month for every team."}
	srv := httptest.NewServer(page)
	t.Cleanup(srv.Close)
	crawled, webMeta, cleanup, err := processing.CrawlURL(ctx, srv.URL+"/pricing")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.IngestSource(ctx, tika, knowledge.IngestOptions{FilePath: crawled, SourceID: "pricing", TargetIndex: index,
		Origin: knowledge.Origin{Kind: knowledge.OriginURL, Location: srv.URL + "/pricing"}, WebMeta: webMeta}); err != nil {
		t.Fatal(err)
	}
	cleanup()
	upload := t.TempDir() + "/notes.md"
	_ = os.WriteFile(upload, []byte("# Notes\n\nWritten by hand.\n"), 0o600)
	if _, err := c.IngestSource(ctx, tika, knowledge.IngestOptions{FilePath: upload, SourceID: "notes", TargetIndex: upIndex}); err != nil {
		t.Fatal(err)
	}
	refreshSourcesIndex(t, osURL)

	_, server := startTestServer(t, map[string]string{backendOpenSearch: osURL, backendTika: tika})
	day := 24 * time.Hour
	now := time.Now()

	// Just ingested: not due.
	if op := server.autoCheckBase(ctx, c, kb, day, now); op != nil {
		t.Fatalf("a base read moments ago was checked: %s", op.description)
	}
	// Only uploads: never due.
	if op := server.autoCheckBase(ctx, c, upKB, day, now.Add(48*time.Hour)); op != nil {
		t.Fatalf("a base of uploads was checked: %s", op.description)
	}
	// Its lock held: skipped.
	held := &knowledge.Refresher{Client: c, TikaURL: tika, Owner: "another run"}
	pending, err := held.Begin(ctx, kb, knowledge.RefreshScope{}, knowledge.LockRefresh)
	if err != nil {
		t.Fatal(err)
	}
	if op := server.autoCheckBase(ctx, c, kb, day, now.Add(25*time.Hour)); op != nil {
		t.Errorf("a locked base was checked: %s", op.description)
	}
	pending.Release()

	// A day later: due, checked as an automatic operation, and only checked.
	op := server.autoCheckBase(ctx, c, kb, day, now.Add(25*time.Hour))
	if op == nil {
		t.Fatal("a due base was not checked")
	}
	select {
	case <-op.done:
	case <-time.After(60 * time.Second):
		t.Fatal("the automatic check did not finish")
	}
	v := op.view()
	if !strings.HasPrefix(v.Description, "Checking ") || !strings.HasSuffix(v.Description, "(automatic)") {
		t.Errorf("description %q", v.Description)
	}
	if v.Metadata["action"] != "check" || fmt.Sprint(v.Metadata["up_to_date"]) != "1" || v.Err != "" {
		t.Errorf("automatic check report: %v (%s)", v.Metadata, v.Err)
	}
	// Read again just now: no longer due.
	refreshSourcesIndex(t, osURL)
	if due, err := c.CheckDue(ctx, index, day, time.Now()); err != nil || due {
		t.Errorf("due right after its check: %v, %v", due, err)
	}
}
