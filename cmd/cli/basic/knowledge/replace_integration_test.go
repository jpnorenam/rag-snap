//go:build integration

package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// chunksOf returns the ids and contents of a source's chunks, sorted by id.
func chunksOf(t *testing.T, c *OpenSearchClient, index, sourceID string) (ids, contents []string) {
	t.Helper()
	if err := c.refresh(context.Background(), index); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"size":1000,"_source":["content"],"query":{"term":{"source_id":%q}}}`, sourceID)
	req, err := c.newAuthenticatedRequest(http.MethodPost, "/"+index+"/_search", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.client.Client.Perform(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Hits struct {
			Hits []struct {
				ID     string `json:"_id"`
				Source struct {
					Content string `json:"content"`
				} `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	for _, h := range out.Hits.Hits {
		ids = append(ids, h.ID)
		contents = append(contents, h.Source.Content)
	}
	sort.Strings(ids)
	return ids, contents
}

// TestIntegrationReplaceChunks covers re-ingesting a source: unchanged
// content is not re-embedded, changed content replaces the chunks, chunks
// written before revisions existed are replaced, and a failed write leaves
// the old chunks and record in place.
func TestIntegrationReplaceChunks(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-replace-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.DeleteKnowledgeBase(ctx, alias) })

	dir := t.TempDir()
	write := func(text string) string {
		p := dir + "/guide.md"
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ingest := func(text string) *SourceMetadata {
		t.Helper()
		meta, err := c.IngestSource(ctx, tika, IngestOptions{FilePath: write(text), SourceID: "guide", TargetIndex: alias})
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		return meta
	}

	first := ingest("# Guide\n\nThe first version of the guide.")
	ids1, _ := chunksOf(t, c, alias, "guide")
	if len(ids1) == 0 {
		t.Fatal("no chunks after the first ingest")
	}

	// Unchanged: the same chunks (same ids), last-changed kept.
	time.Sleep(1100 * time.Millisecond)
	same := ingest("# Guide\n\nThe first version of the guide.")
	ids2, _ := chunksOf(t, c, alias, "guide")
	if strings.Join(ids1, ",") != strings.Join(ids2, ",") {
		t.Errorf("unchanged re-ingest rewrote the chunks: %v -> %v", ids1, ids2)
	}
	if same.LastChangedAt != first.LastChangedAt || same.LastCheckedAt == first.LastCheckedAt {
		t.Errorf("unchanged re-ingest times: changed %q->%q, checked %q->%q", first.LastChangedAt, same.LastChangedAt, first.LastCheckedAt, same.LastCheckedAt)
	}

	// Changed: new chunks only.
	ingest("# Guide\n\nThe second version, rewritten.")
	ids3, contents := chunksOf(t, c, alias, "guide")
	if len(ids3) == 0 || strings.Join(ids3, ",") == strings.Join(ids1, ",") {
		t.Fatalf("changed re-ingest kept the old chunks: %v", ids3)
	}
	for _, content := range contents {
		if strings.Contains(content, "first version") {
			t.Errorf("an old chunk survived: %q", content)
		}
	}

	// A chunk written before revisions existed (no revision field) is
	// replaced like any other.
	legacy := `{"content":"legacy chunk without a revision","source_id":"guide","created_at":"2026-11-01 00:00:00"}`
	if code := rawRequest(t, c, http.MethodPost, "/"+alias+"/_doc?refresh=true", legacy); code != http.StatusCreated {
		t.Fatalf("writing a pre-revision chunk: HTTP %d", code)
	}
	ingest("# Guide\n\nThe third version.")
	_, contents = chunksOf(t, c, alias, "guide")
	for _, content := range contents {
		if strings.Contains(content, "legacy chunk") || strings.Contains(content, "second version") {
			t.Errorf("a previous chunk survived: %q", content)
		}
	}

	// A failed write: one document with an invalid date fails, the valid one
	// written alongside it is removed, and the third version stays.
	before, _ := chunksOf(t, c, alias, "guide")
	bad := []Document{
		{Content: "a fourth version that must not stick", SourceID: "guide", CreatedAt: "2026-11-23 10:00:00"},
		{Content: "broken", SourceID: "guide", CreatedAt: "not a date"},
	}
	if err := c.replaceChunks(ctx, alias, "guide", bad); err == nil {
		t.Fatal("replaceChunks succeeded with an invalid document")
	}
	after, contents := chunksOf(t, c, alias, "guide")
	if strings.Join(before, ",") != strings.Join(after, ",") {
		t.Errorf("a failed replacement changed the chunks: %v -> %v", before, after)
	}
	for _, content := range contents {
		if strings.Contains(content, "fourth version") {
			t.Errorf("a chunk of the failed replacement survived: %q", content)
		}
	}
	rec, err := c.GetSourceMetadata(ctx, alias, "guide")
	if err != nil || rec.Status != StatusCompleted {
		t.Errorf("record after a failed replacement: %+v, %v", rec, err)
	}
}
