//go:build integration

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// gatedDrive serves local export archives as a Drive folder. While gate is
// set, a download signals started and waits for the gate to close.
type gatedDrive struct {
	mu       sync.Mutex
	archives []knowledge.DriveArchive
	paths    map[string]string
	listErr  error
	gate     chan struct{}
	started  chan struct{}
}

func (d *gatedDrive) ListArchives(context.Context, string) ([]knowledge.DriveArchive, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.archives, d.listErr
}

func (d *gatedDrive) Download(ctx context.Context, a knowledge.DriveArchive) (path string, cleanup func(), err error) {
	d.mu.Lock()
	gate, started, path := d.gate, d.started, d.paths[a.ID]
	d.mu.Unlock()
	if gate != nil {
		close(started)
		select {
		case <-gate:
		case <-ctx.Done():
			return "", func() {}, ctx.Err()
		}
	}
	return path, func() {}, nil
}

// apiCall sends a JSON request over the socket and returns the status and the
// decoded envelope.
func apiCall(t *testing.T, client *http.Client, method, path, body string) (status int, env map[string]json.RawMessage) {
	t.Helper()
	req, err := http.NewRequest(method, "http://unix"+path, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	env = map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("%s %s: decoding %s: %v", method, path, raw, err)
	}
	return resp.StatusCode, env
}

func envString(env map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(env[key], &s)
	return s
}

// exportTestArchive builds a base with n chunks of one source and exports
// it, returning the archive path.
func exportTestArchive(t *testing.T, c *knowledge.OpenSearchClient, osURL, kb string, n int) string {
	t.Helper()
	ctx := context.Background()
	stamp := time.Now().UTC().Format(knowledge.DateFormat)
	_, err := c.Rebuild(ctx, knowledge.FullIndexName(kb), knowledge.RebuildOptions{Load: func(ctx context.Context, gen string) error {
		for i := 0; i < n; i++ {
			req, _ := http.NewRequest(http.MethodPut, fmt.Sprintf("%s/%s/_doc/d-%d", osURL, gen, i),
				strings.NewReader(fmt.Sprintf(`{"content":"chunk %d","source_id":"doc","created_at":%q}`, i, stamp)))
			req.SetBasicAuth(os.Getenv("OPENSEARCH_USERNAME"), os.Getenv("OPENSEARCH_PASSWORD"))
			req.Header.Set("Content-Type", "application/json")
			resp, err := insecureHTTP().Do(req)
			if err != nil {
				return err
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusCreated {
				return fmt.Errorf("writing chunk: HTTP %d", resp.StatusCode)
			}
		}
		return c.IndexSourceMetadata(ctx, knowledge.SourceMetadata{
			KB: kb, Generation: gen, IndexName: knowledge.FullIndexName(kb), SourceID: "doc", ChunkCount: n,
			Status: knowledge.StatusCompleted, Origin: knowledge.Origin{Kind: knowledge.OriginUpload, Location: "doc"},
			IngestedAt: stamp, UpdatedAt: stamp, LastCheckedAt: stamp, LastChangedAt: stamp,
		})
	}})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), kb+"-export")
	if err := knowledge.ExportKnowledgeBase(ctx, c, kb, knowledge.ExportOptions{OutputDir: dir, Compress: true}); err != nil {
		t.Fatal(err)
	}
	return dir + ".tar.gz"
}

// TestIntegrationSubscriptionEndpoints drives every subscription endpoint
// against a real OpenSearch, with local archives standing in for Drive.
func TestIntegrationSubscriptionEndpoints(t *testing.T) {
	osURL := os.Getenv("OPENSEARCH_URL")
	if osURL == "" {
		t.Skip("OPENSEARCH_URL not set")
	}
	if _, err := os.Stat("/snap/rag-cli/current/usr/bin/elasticdump"); err == nil {
		t.Setenv("SNAP", "/snap/rag-cli/current")
	}
	ctx := context.Background()
	c, err := knowledge.NewClient(osURL)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixNano()
	srcKB, kb := fmt.Sprintf("itest-apisrc-%d", stamp), fmt.Sprintf("itest-apisub-%d", stamp)
	t.Cleanup(func() {
		_ = c.DeleteSubscription(ctx, kb)
		_ = c.SetReadOnly(ctx, knowledge.FullIndexName(kb), false)
		_, _ = c.DeleteKnowledgeBase(ctx, knowledge.FullIndexName(kb))
		_, _ = c.DeleteKnowledgeBase(ctx, knowledge.FullIndexName(srcKB))
		_, _ = c.SweepGenerations(ctx)
	})
	archive := knowledge.DriveArchive{ID: "file-1", Name: kb + "-export.tar.gz", Created: "2026-11-20T10:00:00.000Z", MD5: "md5-1"}
	drive := &gatedDrive{archives: []knowledge.DriveArchive{archive},
		paths: map[string]string{archive.ID: exportTestArchive(t, c, osURL, srcKB, 2)}}

	sock, srv := startTestServer(t, map[string]string{backendOpenSearch: osURL})
	srv.setDriveSource(func(context.Context) (knowledge.DriveSource, error) { return drive, nil })
	client := dialSocket(sock)
	folder := "https://drive.google.com/drive/folders/itestfolder"
	subPath := "/1.0/knowledge-subscriptions/" + kb

	// Add: the first sync runs as an operation and creates the base.
	status, env := apiCall(t, client, http.MethodPost, "/1.0/knowledge-subscriptions", fmt.Sprintf(`{"url":%q,"archive":%q}`, folder, archive.Name))
	if status != http.StatusAccepted {
		t.Fatalf("add: %d %s", status, env["error"])
	}
	var meta struct {
		Name     string `json:"name"`
		UpToDate bool   `json:"up_to_date"`
		Chunks   int    `json:"chunks"`
	}
	waitOpMeta(t, client, envString(env, "operation"), &meta)
	if meta.Name != kb || meta.Chunks != 2 {
		t.Errorf("first sync metadata = %+v", meta)
	}

	status, env = apiCall(t, client, http.MethodGet, subPath, "")
	var view subscriptionView
	_ = json.Unmarshal(env["metadata"], &view)
	if status != http.StatusOK || view.State != knowledge.SubscriptionSynced || view.SyncedFileID != archive.ID || view.FolderURL != folder {
		t.Errorf("get: %d %+v", status, view)
	}
	status, env = apiCall(t, client, http.MethodGet, "/1.0/knowledge-subscriptions", "")
	var list []subscriptionView
	_ = json.Unmarshal(env["metadata"], &list)
	found := false
	for _, v := range list {
		found = found || v.Name == kb
	}
	if status != http.StatusOK || !found {
		t.Errorf("list: %d, %d subscriptions, %s missing", status, len(list), kb)
	}

	// The knowledge list and detail carry the subscription.
	_, env = apiCall(t, client, http.MethodGet, "/1.0/knowledge", "")
	var bases []knowledgeBaseSummary
	_ = json.Unmarshal(env["metadata"], &bases)
	listed := false
	for _, b := range bases {
		listed = listed || b.Name == kb
		if b.Name == kb && (b.Subscription == nil || b.Subscription.State != knowledge.SubscriptionSynced || !b.ReadOnly) {
			t.Errorf("knowledge list entry: %+v (subscription %+v)", b, b.Subscription)
		}
		if b.Name == srcKB && b.Subscription != nil {
			t.Errorf("a local base has a subscription: %+v", b.Subscription)
		}
	}
	if !listed {
		t.Errorf("%s missing from the knowledge list", kb)
	}
	_, env = apiCall(t, client, http.MethodGet, "/1.0/knowledge/"+kb, "")
	var detail struct {
		ReadOnly     bool                           `json:"read_only"`
		Subscription *knowledge.SubscriptionSummary `json:"subscription"`
	}
	_ = json.Unmarshal(env["metadata"], &detail)
	if !detail.ReadOnly || detail.Subscription == nil || detail.Subscription.SyncedAt == "" {
		t.Errorf("knowledge detail: %+v", detail)
	}
	_, env = apiCall(t, client, http.MethodGet, "/1.0/knowledge/"+srcKB, "")
	if bytes.Contains(env["metadata"], []byte(`"subscription"`)) {
		t.Error("a local base's detail carries a subscription")
	}

	// Refusals, with nothing recorded.
	refusals := []struct {
		name, method, path, body string
		want                     int
		wantMsg                  string
	}{
		{"name taken", http.MethodPost, "/1.0/knowledge-subscriptions", fmt.Sprintf(`{"url":%q,"archive":%q}`, folder, archive.Name), http.StatusConflict, "already used by a knowledge base"},
		{"archive missing", http.MethodPost, "/1.0/knowledge-subscriptions", fmt.Sprintf(`{"url":%q,"archive":"nope-export.tar.gz","name":%q}`, folder, kb+"-other"), http.StatusNotFound, "no archive named 'nope-export.tar.gz' in " + folder},
		{"delete the base", http.MethodDelete, "/1.0/knowledge/" + kb, "", http.StatusConflict, "knowledge subscription remove " + kb},
		{"import into the subscribed name", http.MethodPost, "/1.0/knowledge/import", fmt.Sprintf(`{"name":%q,"input_dir":"/nonexistent","force":true}`, kb), http.StatusConflict, "already used by a subscription"},
		{"unknown subscription", http.MethodGet, "/1.0/knowledge-subscriptions/nope", "", http.StatusNotFound, "subscription not found"},
		{"sync an unknown subscription", http.MethodPost, "/1.0/knowledge-subscriptions/nope/sync", "", http.StatusNotFound, "subscription not found"},
	}
	for _, tc := range refusals {
		caseStatus, caseEnv := apiCall(t, client, tc.method, tc.path, tc.body)
		if caseStatus != tc.want || !strings.Contains(envString(caseEnv, "error"), tc.wantMsg) {
			t.Errorf("%s: %d %q, want %d mentioning %q", tc.name, caseStatus, envString(caseEnv, "error"), tc.want, tc.wantMsg)
		}
	}
	if _, err := c.GetSubscription(ctx, kb+"-other"); !errors.Is(err, knowledge.ErrSubscriptionNotFound) {
		t.Errorf("the refused add recorded a subscription: %v", err)
	}

	// Nothing new: the sync succeeds without downloading.
	status, env = apiCall(t, client, http.MethodPost, subPath+"/sync", "")
	if status != http.StatusAccepted {
		t.Fatalf("sync: %d %s", status, env["error"])
	}
	meta.UpToDate = false
	waitOpMeta(t, client, envString(env, "operation"), &meta)
	if !meta.UpToDate {
		t.Error("an up-to-date sync did not report up_to_date")
	}

	// While a forced sync downloads, another sync and a remove get 409.
	drive.mu.Lock()
	drive.gate, drive.started = make(chan struct{}), make(chan struct{})
	gate, started := drive.gate, drive.started
	drive.mu.Unlock()
	status, env = apiCall(t, client, http.MethodPost, subPath+"/sync", `{"force":true}`)
	if status != http.StatusAccepted {
		t.Fatalf("forced sync: %d %s", status, env["error"])
	}
	running := envString(env, "operation")
	<-started
	status, env = apiCall(t, client, http.MethodPost, subPath+"/sync", `{"force":true}`)
	if status != http.StatusConflict || !strings.Contains(envString(env, "error"), "is already syncing") {
		t.Errorf("second sync: %d %q, want 409 already syncing", status, envString(env, "error"))
	}
	status, env = apiCall(t, client, http.MethodDelete, subPath, "")
	if status != http.StatusConflict || !strings.Contains(envString(env, "error"), "cannot be removed while it syncs") {
		t.Errorf("remove during a sync: %d %q, want 409", status, envString(env, "error"))
	}
	_, env = apiCall(t, client, http.MethodGet, subPath, "")
	_ = json.Unmarshal(env["metadata"], &view)
	if view.State != knowledge.SubscriptionSyncing {
		t.Errorf("state during the sync = %q, want syncing", view.State)
	}
	drive.mu.Lock()
	drive.gate = nil
	drive.mu.Unlock()
	close(gate)
	waitOpMeta(t, client, running, &meta)

	// Check: one result per name; an unknown name and a folder that cannot
	// be listed carry their errors.
	status, env = apiCall(t, client, http.MethodPost, "/1.0/knowledge-subscriptions/check", fmt.Sprintf(`{"names":[%q,"nope"]}`, kb))
	var checks []subscriptionCheckView
	_ = json.Unmarshal(env["metadata"], &checks)
	if status != http.StatusOK || len(checks) != 2 {
		t.Fatalf("check: %d %+v", status, checks)
	}
	for _, ch := range checks {
		switch ch.Name {
		case kb:
			if ch.Result != knowledge.CheckUpToDate || ch.Archive == nil || ch.Archive.ID != archive.ID {
				t.Errorf("check %s: %+v", kb, ch)
			}
		case "nope":
			if ch.Error == "" || ch.Result != "" {
				t.Errorf("check of an unknown name: %+v", ch)
			}
		}
	}
	drive.mu.Lock()
	drive.listErr = errors.New("Drive API returned HTTP 404: File not found")
	drive.mu.Unlock()
	_, env = apiCall(t, client, http.MethodPost, "/1.0/knowledge-subscriptions/check", fmt.Sprintf(`{"names":[%q]}`, kb))
	_ = json.Unmarshal(env["metadata"], &checks)
	if len(checks) != 1 || !strings.Contains(checks[0].Error, "not found in Google Drive") {
		t.Errorf("check of an unlisted folder: %+v", checks)
	}

	// Remove: the base and the subscription go.
	status, env = apiCall(t, client, http.MethodDelete, subPath, "")
	if status != http.StatusOK {
		t.Fatalf("remove: %d %s", status, env["error"])
	}
	if status, _ := apiCall(t, client, http.MethodGet, subPath, ""); status != http.StatusNotFound {
		t.Errorf("subscription after remove: %d, want 404", status)
	}
	if status, _ := apiCall(t, client, http.MethodGet, "/1.0/knowledge/"+kb, ""); status != http.StatusNotFound {
		t.Errorf("base after remove: %d, want 404", status)
	}
}
