//go:build integration

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// pageServer serves one HTML page whose main text can be changed.
type pageServer struct {
	mu   sync.Mutex
	text string
}

func (p *pageServer) set(text string) { p.mu.Lock(); p.text = text; p.mu.Unlock() }

func (p *pageServer) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	w.Header().Set("Content-Type", "text/html")
	_, _ = fmt.Fprintf(w, `<html><head><title>Pricing</title></head><body><nav>Home | Docs</nav>
<article><h1>Pricing</h1><p>%s</p><p>%s</p></article><footer>Footer</footer></body></html>`,
		p.text, strings.Repeat("Plans are billed monthly and can be cancelled at any time. ", 4))
}

// TestIntegrationRefreshEndpoints covers check, refresh and the repository
// ingest listing over the API, with a URL source served locally.
func TestIntegrationRefreshEndpoints(t *testing.T) {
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
	kb, roKB := fmt.Sprintf("itest-apirefresh-%d", stamp), fmt.Sprintf("itest-apirefreshro-%d", stamp)
	index, roIndex := knowledge.FullIndexName(kb), knowledge.FullIndexName(roKB)
	for _, idx := range []string{index, roIndex} {
		if err := c.CreateIndex(ctx, idx); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = c.SetReadOnly(ctx, roIndex, false)
		_, _ = c.DeleteKnowledgeBase(ctx, index)
		_, _ = c.DeleteKnowledgeBase(ctx, roIndex)
	})

	page := &pageServer{text: "The basic plan costs ten units per month for every team."}
	srv := httptest.NewServer(page)
	t.Cleanup(srv.Close)
	pageURL := srv.URL + "/pricing"

	// A URL source, an uploaded file, and a recorded repository ingest with one file.
	crawled, webMeta, cleanup, err := processing.CrawlURL(ctx, pageURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.IngestSource(ctx, tika, knowledge.IngestOptions{FilePath: crawled, SourceID: "pricing", TargetIndex: index,
		Origin: knowledge.Origin{Kind: knowledge.OriginURL, Location: pageURL}, WebMeta: webMeta}); err != nil {
		t.Fatal(err)
	}
	cleanup()
	upload := t.TempDir() + "/notes.md"
	_ = os.WriteFile(upload, []byte("# Notes\n\nWritten by hand.\n"), 0o600)
	if _, err := c.IngestSource(ctx, tika, knowledge.IngestOptions{FilePath: upload, SourceID: "notes", TargetIndex: index}); err != nil {
		t.Fatal(err)
	}
	group, err := c.RecordRepoGroup(ctx, index, knowledge.NewRepoGroup(knowledge.OriginGitHub, "acme/docs", "main", "docs/", []string{".md"}))
	if err != nil {
		t.Fatal(err)
	}
	gen, _ := c.ResolveGeneration(ctx, index)
	if err := c.IndexSourceMetadata(ctx, knowledge.SourceMetadata{KB: kb, Generation: gen, IndexName: index,
		SourceID: "acme/docs/docs/a.md", Status: knowledge.StatusCompleted,
		Origin:     knowledge.Origin{Kind: knowledge.OriginGitHub, Location: "acme/docs:docs/a.md", Version: "1", GroupID: group.GroupID},
		IngestedAt: "2026-11-01 00:00:00", UpdatedAt: "2026-11-01 00:00:00", LastChangedAt: "2026-11-01 00:00:00", LastCheckedAt: "2026-11-01 00:00:00"}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetReadOnly(ctx, roIndex, true); err != nil {
		t.Fatal(err)
	}
	refreshSourcesIndex(t, osURL)

	sock, _ := startTestServer(t, map[string]string{backendOpenSearch: osURL, backendTika: tika})
	client := dialSocket(sock)
	base := "/1.0/knowledge/" + kb

	run := func(path, body string) map[string]any {
		t.Helper()
		status, env := apiCall(t, client, http.MethodPost, path, body)
		if status != http.StatusAccepted {
			t.Fatalf("POST %s %s: %d %s", path, body, status, env["error"])
		}
		var meta map[string]any
		waitOpMeta(t, client, envString(env, "operation"), &meta)
		return meta
	}
	num := func(m map[string]any, k string) int { f, _ := m[k].(float64); return int(f) }

	// Check the page alone: up to date.
	meta := run(base+"/check", `{"source":"pricing"}`)
	if num(meta, "up_to_date") != 1 || num(meta, "failed") != 0 {
		t.Errorf("first check: %v", meta)
	}

	// The page changes: the check finds it, and the source says so.
	page.set("The basic plan now costs twelve units per month for every team.")
	meta = run(base+"/check", `{"source":"pricing"}`)
	if num(meta, "update_available") != 1 {
		t.Errorf("second check: %v", meta)
	}
	refreshSourcesIndex(t, osURL)
	_, env := apiCall(t, client, http.MethodGet, base+"/sources/pricing", "")
	var src map[string]any
	_ = json.Unmarshal(env["metadata"], &src)
	check, _ := src["check"].(map[string]any)
	health, _ := src["health"].(map[string]any)
	if check["result"] != knowledge.CheckUpdateAvailable || health["state"] != knowledge.HealthUpdateAvailable {
		t.Errorf("source after the check: check %v, health %v", check, health)
	}
	if _, raw := src["check_result"]; raw {
		t.Error("the stored check_result is repeated at the top level")
	}
	_, env = apiCall(t, client, http.MethodGet, base, "")
	var detail struct {
		SourceHealth knowledge.BaseHealth `json:"source_health"`
	}
	_ = json.Unmarshal(env["metadata"], &detail)
	if detail.SourceHealth.Counts.UpdateAvailable != 1 {
		t.Errorf("base health after the check: %+v", detail.SourceHealth)
	}

	// Refresh it: updated, and the check result is cleared.
	meta = run(base+"/refresh", `{"source":"pricing"}`)
	if num(meta, "updated") != 1 || meta["action"] != "refresh" {
		t.Errorf("refresh: %v", meta)
	}
	refreshSourcesIndex(t, osURL)
	_, env = apiCall(t, client, http.MethodGet, base+"/sources/pricing", "")
	src = nil
	_ = json.Unmarshal(env["metadata"], &src)
	if _, ok := src["check"]; ok {
		t.Errorf("check still set after a refresh: %v", src["check"])
	}

	// The repository ingests listing.
	_, env = apiCall(t, client, http.MethodGet, base+"/groups", "")
	var groups []groupView
	_ = json.Unmarshal(env["metadata"], &groups)
	if len(groups) != 1 || groups[0].GroupID != group.GroupID || groups[0].Files != 1 || groups[0].Branch != "main" {
		t.Errorf("groups: %+v", groups)
	}

	// Refusals, before any operation starts.
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{base + "/check", `{"source":"pricing","group":"x"}`, http.StatusBadRequest},
		{base + "/refresh", `{"source":"notes"}`, http.StatusBadRequest},
		{base + "/check", `{"source":"missing"}`, http.StatusNotFound},
		{base + "/check", `{"group":"missing"}`, http.StatusNotFound},
		{"/1.0/knowledge/no-such-base/check", `{}`, http.StatusNotFound},
		{"/1.0/knowledge/" + roKB + "/refresh", `{}`, http.StatusConflict},
	} {
		if status, caseEnv := apiCall(t, client, http.MethodPost, tc.path, tc.body); status != tc.want {
			t.Errorf("POST %s %s: %d (%s), want %d", tc.path, tc.body, status, caseEnv["error"], tc.want)
		}
	}
	if status, groupsEnv := apiCall(t, client, http.MethodGet, "/1.0/knowledge/no-such-base/groups", ""); status != http.StatusNotFound {
		t.Errorf("groups of an unknown base: %d %s", status, groupsEnv["error"])
	}

	// A run already going: 409 naming it.
	held := &knowledge.Refresher{Client: c, TikaURL: tika, Owner: "another run"}
	pending, err := held.Begin(ctx, kb, knowledge.RefreshScope{SourceID: "pricing"}, knowledge.LockRefresh)
	if err != nil {
		t.Fatal(err)
	}
	status, env := apiCall(t, client, http.MethodPost, base+"/check", `{}`)
	if status != http.StatusConflict || !strings.Contains(envString(env, "error"), "being refreshed by another run") {
		t.Errorf("check during a refresh: %d %s", status, env["error"])
	}
	pending.Release()
}
