//go:build integration

package api

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// TestIntegrationPublishRefusals checks each refusal of POST
// /1.0/knowledge/{name}/publish happens before an operation starts.
func TestIntegrationPublishRefusals(t *testing.T) {
	osURL := os.Getenv("OPENSEARCH_URL")
	if osURL == "" {
		t.Skip("OPENSEARCH_URL not set")
	}
	t.Setenv("SNAP_USER_DATA", t.TempDir()) // no publish token
	ctx := context.Background()
	c, err := knowledge.NewClient(osURL)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixNano()
	kb, empty, sub := fmt.Sprintf("itest-apipub-%d", stamp), fmt.Sprintf("itest-apipubempty-%d", stamp), fmt.Sprintf("itest-apipubsub-%d", stamp)
	for _, name := range []string{empty} {
		if err := c.CreateIndex(ctx, knowledge.FullIndexName(name)); err != nil {
			t.Fatal(err)
		}
	}
	withSource := func(name string) {
		t.Helper()
		_, err := c.Rebuild(ctx, knowledge.FullIndexName(name), knowledge.RebuildOptions{Load: func(ctx context.Context, gen string) error {
			return c.IndexSourceMetadata(ctx, knowledge.SourceMetadata{
				KB: name, Generation: gen, IndexName: knowledge.FullIndexName(name), SourceID: "doc",
				Status: knowledge.StatusCompleted, Origin: knowledge.Origin{Kind: knowledge.OriginUpload, Location: "doc"},
				IngestedAt: time.Now().UTC().Format(knowledge.DateFormat), UpdatedAt: time.Now().UTC().Format(knowledge.DateFormat),
			})
		}})
		if err != nil {
			t.Fatal(err)
		}
	}
	withSource(kb)
	withSource(sub)
	if err := c.CreateSubscription(ctx, knowledge.Subscription{KB: sub, FolderID: "f", FolderURL: "https://drive.google.com/drive/folders/f",
		ArchiveName: sub + "-export.tar.gz", State: knowledge.SubscriptionSynced,
		CreatedAt: time.Now().UTC().Format(knowledge.DateFormat)}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = c.DeleteSubscription(ctx, sub)
		for _, name := range []string{kb, empty, sub} {
			_, _ = c.DeleteKnowledgeBase(ctx, knowledge.FullIndexName(name))
		}
		_, _ = c.SweepGenerations(ctx)
	})
	refreshSourcesIndex(t, osURL)

	sock, _ := startTestServerWithConfig(t, map[string]string{backendOpenSearch: osURL},
		[]string{"gdrive.client.id=test-id", "gdrive.client.secret=test-secret"})
	client := dialSocket(sock)
	folder := `{"folder_url":"https://drive.google.com/drive/folders/folder123"}`
	for _, tc := range []struct {
		name, base, body string
		want             int
		mentions         string
	}{
		{"unknown base", kb + "-nope", folder, http.StatusNotFound, "not found"},
		{"file link", kb, `{"folder_url":"https://drive.google.com/file/d/abc/view"}`, http.StatusBadRequest, "folder link"},
		{"no URL", kb, `{}`, http.StatusBadRequest, "folder link"},
		{"empty base", empty, folder, http.StatusBadRequest, "no sources"},
		{"subscribed base", sub, folder, http.StatusConflict, "subscribed"},
		{"not connected", kb, folder, http.StatusBadRequest, "publish connect"},
	} {
		status, env := apiCall(t, client, http.MethodPost, "/1.0/knowledge/"+tc.base+"/publish", tc.body)
		if status != tc.want || !strings.Contains(envString(env, "error"), tc.mentions) {
			t.Errorf("%s: %d %q, want %d mentioning %q", tc.name, status, envString(env, "error"), tc.want, tc.mentions)
		}
	}
	// Without a Google OAuth client nothing can be connected: 412, naming the
	// settings rather than 'publish connect'.
	bare, _ := startTestServer(t, map[string]string{backendOpenSearch: osURL})
	status, env := apiCall(t, dialSocket(bare), http.MethodPost, "/1.0/knowledge/"+kb+"/publish", folder)
	if status != http.StatusPreconditionFailed || !strings.Contains(envString(env, "error"), "gdrive.client.id") {
		t.Errorf("not configured: %d %q, want 412 naming gdrive.client.id", status, envString(env, "error"))
	}

	// No refusal left the base locked.
	if _, err := c.Rebuild(ctx, knowledge.FullIndexName(kb), knowledge.RebuildOptions{Load: func(context.Context, string) error { return nil }}); err != nil {
		t.Errorf("the base is still locked after the refusals: %v", err)
	}
}
