//go:build integration

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// refreshSourcesIndex makes just-written records visible to searches.
func refreshSourcesIndex(t *testing.T, osURL string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, osURL+"/rag-snap-sources/_refresh", http.NoBody)
	req.SetBasicAuth(os.Getenv("OPENSEARCH_USERNAME"), os.Getenv("OPENSEARCH_PASSWORD"))
	resp, err := insecureHTTP().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
}

// TestIntegrationSourceHealthEndpoints covers health on the knowledge and
// source responses, the verify endpoint and the review interval PATCH.
func TestIntegrationSourceHealthEndpoints(t *testing.T) {
	osURL := os.Getenv("OPENSEARCH_URL")
	if osURL == "" {
		t.Skip("OPENSEARCH_URL not set")
	}
	ctx := context.Background()
	c, err := knowledge.NewClient(osURL)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixNano()
	kb, subKB := fmt.Sprintf("itest-apihealth-%d", stamp), fmt.Sprintf("itest-apihealthsub-%d", stamp)
	index, subIndex := knowledge.FullIndexName(kb), knowledge.FullIndexName(subKB)
	for _, idx := range []string{index, subIndex} {
		if err := c.CreateIndex(ctx, idx); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_ = c.DeleteSubscription(ctx, subKB)
		_ = c.SetReadOnly(ctx, subIndex, false)
		_, _ = c.DeleteKnowledgeBase(ctx, index)
		_, _ = c.DeleteKnowledgeBase(ctx, subIndex)
	})

	at := func(days int) string { return time.Now().UTC().AddDate(0, 0, -days).Format(knowledge.DateFormat) }
	write := func(idx, base, id, status string, age int) {
		t.Helper()
		gen, err := c.ResolveGeneration(ctx, idx)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.IndexSourceMetadata(ctx, knowledge.SourceMetadata{
			KB: base, Generation: gen, IndexName: idx, SourceID: id, Status: status,
			Origin: knowledge.Origin{Kind: knowledge.OriginUpload, Location: id}, IngestedAt: at(age),
			UpdatedAt: at(age), LastCheckedAt: at(age), LastChangedAt: at(age),
		}); err != nil {
			t.Fatal(err)
		}
	}
	write(index, kb, "fresh.pdf", knowledge.StatusCompleted, 2)
	write(index, kb, "stale.pdf", knowledge.StatusCompleted, 45)
	write(index, kb, "busy.pdf", knowledge.StatusProcessing, 1)
	write(subIndex, subKB, "synced.pdf", knowledge.StatusCompleted, 45)
	if err := c.CreateSubscription(ctx, knowledge.Subscription{KB: subKB, FolderID: "f", ArchiveName: subKB + "-export.tar.gz",
		State: knowledge.SubscriptionSynced, CreatedAt: at(0)}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetReadOnly(ctx, subIndex, true); err != nil {
		t.Fatal(err)
	}
	refreshSourcesIndex(t, osURL)

	sock, _ := startTestServer(t, map[string]string{backendOpenSearch: osURL})
	client := dialSocket(sock)
	base, subBase := "/1.0/knowledge/"+kb, "/1.0/knowledge/"+subKB

	// The list: source_health on the custom base, none on the subscribed one.
	status, env := apiCall(t, client, http.MethodGet, "/1.0/knowledge", "")
	var list []knowledgeBaseSummary
	_ = json.Unmarshal(env["metadata"], &list)
	found := 0
	for _, b := range list {
		switch b.Name {
		case kb:
			found++
			want := knowledge.BaseHealth{ReviewIntervalDays: 30, Counts: knowledge.HealthCounts{Fresh: 1, Stale: 1}, Worst: knowledge.HealthStale, AutoCheckHours: knowledge.DefaultCheckHours}
			if b.SourceHealth == nil || *b.SourceHealth != want || b.Health == "" {
				t.Errorf("list: %s source_health = %+v (index health %q), want %+v", kb, b.SourceHealth, b.Health, want)
			}
		case subKB:
			found++
			if b.SourceHealth != nil || b.Subscription == nil {
				t.Errorf("list: subscribed base has source_health %+v, subscription %+v", b.SourceHealth, b.Subscription)
			}
		}
	}
	if status != http.StatusOK || found != 2 {
		t.Fatalf("list: %d, found %d of 2 bases", status, found)
	}

	// Detail and sources.
	var detail map[string]json.RawMessage
	_, env = apiCall(t, client, http.MethodGet, base, "")
	_ = json.Unmarshal(env["metadata"], &detail)
	if _, ok := detail["source_health"]; !ok {
		t.Error("detail: no source_health on a custom base")
	}
	_, env = apiCall(t, client, http.MethodGet, subBase, "")
	detail = nil
	_ = json.Unmarshal(env["metadata"], &detail)
	if _, ok := detail["source_health"]; ok {
		t.Error("detail: source_health on a subscribed base")
	}

	sourceHealth := func(path string) map[string]*knowledge.SourceHealth {
		t.Helper()
		_, srcEnv := apiCall(t, client, http.MethodGet, path, "")
		var rows []sourceView
		_ = json.Unmarshal(srcEnv["metadata"], &rows)
		out := map[string]*knowledge.SourceHealth{}
		for _, r := range rows {
			out[r.SourceID] = r.Health
		}
		return out
	}
	got := sourceHealth(base + "/sources")
	if got["fresh.pdf"] == nil || got["fresh.pdf"].State != knowledge.HealthFresh ||
		got["stale.pdf"] == nil || got["stale.pdf"].State != knowledge.HealthStale || got["stale.pdf"].AgeDays != 45 {
		t.Errorf("sources health = fresh %+v, stale %+v", got["fresh.pdf"], got["stale.pdf"])
	}
	if h, ok := got["busy.pdf"]; !ok || h != nil {
		t.Errorf("a processing source has health %+v (listed %v)", h, ok)
	}
	if h := sourceHealth(subBase + "/sources")["synced.pdf"]; h != nil {
		t.Errorf("a subscribed base's source has health %+v", h)
	}

	// Verify: 200 with fresh health; 404 unknown; 409 processing, read-only and web page.
	status, env = apiCall(t, client, http.MethodPost, base+"/sources/stale.pdf/verify", "")
	var verified sourceView
	_ = json.Unmarshal(env["metadata"], &verified)
	if status != http.StatusOK || verified.Health == nil || verified.Health.State != knowledge.HealthFresh ||
		verified.LastVerifiedAt == nil || verified.VerifiedBy != "" {
		t.Errorf("verify: %d %+v", status, verified)
	}
	// A web page is confirmed by checking its origin, not by hand: 409.
	gen, err := c.ResolveGeneration(ctx, index)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.IndexSourceMetadata(ctx, knowledge.SourceMetadata{
		KB: kb, Generation: gen, IndexName: index, SourceID: "page", Status: knowledge.StatusCompleted,
		Origin: knowledge.Origin{Kind: knowledge.OriginURL, Location: "https://example.com/"}, IngestedAt: at(45),
		UpdatedAt: at(45), LastCheckedAt: at(45), LastChangedAt: at(45),
	}); err != nil {
		t.Fatal(err)
	}
	refreshSourcesIndex(t, osURL)
	for path, want := range map[string]int{
		base + "/sources/page/verify":                  http.StatusConflict,
		base + "/sources/missing.pdf/verify":           http.StatusNotFound,
		base + "/sources/busy.pdf/verify":              http.StatusConflict,
		subBase + "/sources/synced.pdf/verify":         http.StatusConflict,
		"/1.0/knowledge/no-such-base/sources/x/verify": http.StatusNotFound,
	} {
		if status, env := apiCall(t, client, http.MethodPost, path, ""); status != want {
			t.Errorf("POST %s: %d (%s), want %d", path, status, env["error"], want)
		}
	}

	// Interval: set, a label-only patch keeps it, clear; read-only refused.
	interval := func() knowledge.BaseHealth {
		t.Helper()
		_, env := apiCall(t, client, http.MethodGet, base, "")
		var d struct {
			SourceHealth knowledge.BaseHealth `json:"source_health"`
		}
		_ = json.Unmarshal(env["metadata"], &d)
		return d.SourceHealth
	}
	if status, env := apiCall(t, client, http.MethodPatch, base, `{"review_interval_days":14}`); status != http.StatusOK {
		t.Fatalf("set interval: %d %s", status, env["error"])
	}
	if h := interval(); h.ReviewIntervalDays != 14 || !h.IntervalOverridden {
		t.Errorf("after setting 14: %+v", h)
	}
	if status, env := apiCall(t, client, http.MethodPatch, base, `{"default_label":"pricing"}`); status != http.StatusOK {
		t.Fatalf("label-only patch: %d %s", status, env["error"])
	}
	if h := interval(); h.ReviewIntervalDays != 14 {
		t.Errorf("a label-only patch changed the interval: %+v", h)
	}
	if status, env := apiCall(t, client, http.MethodPatch, base, `{"review_interval_days":null}`); status != http.StatusOK {
		t.Fatalf("clear interval: %d %s", status, env["error"])
	}
	if h := interval(); h.ReviewIntervalDays != 30 || h.IntervalOverridden {
		t.Errorf("after clearing: %+v", h)
	}
	if status, _ := apiCall(t, client, http.MethodPatch, subBase, `{"review_interval_days":14}`); status != http.StatusConflict {
		t.Errorf("interval on a read-only base: %d, want 409", status)
	}
}
