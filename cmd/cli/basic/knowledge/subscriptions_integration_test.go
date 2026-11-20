//go:build integration

package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestIntegrationSubscriptionRecords checks that an existing sources index
// gains the subscription fields, and that export and generation cleanup leave
// subscription records alone.
func TestIntegrationSubscriptionRecords(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	requireElasticdump(t)
	ctx := context.Background()
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}

	// The additive mapping update, on whatever sources index the cluster has.
	if err := c.EnsureSubscriptionMapping(ctx); err != nil {
		t.Fatal(err)
	}
	req, err := c.newAuthenticatedRequest(http.MethodGet, "/"+sourcesIndexName+"/_mapping", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	var mapping map[string]struct {
		Mappings struct {
			Properties map[string]struct {
				Type string `json:"type"`
			} `json:"properties"`
		} `json:"mappings"`
	}
	err = json.NewDecoder(resp.Body).Decode(&mapping)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	props := mapping[sourcesIndexName].Mappings.Properties
	for field, want := range map[string]string{"folder_id": "keyword", "synced_md5": "keyword", "synced_at": "date", "state": "keyword", "last_error": "text"} {
		if got := props[field].Type; got != want {
			t.Errorf("mapping of %s = %q, want %q", field, got, want)
		}
	}

	stamp := time.Now().UnixNano()
	kb, subName := fmt.Sprintf("itest-subrec-%d", stamp), fmt.Sprintf("itest-sub-%d", stamp)
	idx := FullIndexName(kb)
	t.Cleanup(func() {
		_, _ = c.DeleteKnowledgeBase(ctx, idx)
		_ = c.DeleteSubscription(ctx, subName)
	})
	if err := c.getOrCreateIndex(ctx, idx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "doc.md")
	if err := os.WriteFile(path, []byte("# Doc\n\nSubscription records stay put."), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.IngestSource(ctx, tika, IngestOptions{FilePath: path, SourceID: "doc", TargetIndex: idx}); err != nil {
		t.Fatal(err)
	}
	sub := Subscription{KB: subName, FolderID: "f", FolderURL: "https://drive.google.com/drive/folders/f",
		ArchiveName: kb + "-export.tar.gz", State: SubscriptionSynced, SyncedAt: time.Now().UTC().Format(DateFormat),
		CreatedAt: time.Now().UTC().Format(DateFormat)}
	if err := c.CreateSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	// Export carries only the base's source and group records.
	exportDir := filepath.Join(t.TempDir(), kb+"-export")
	if err := ExportKnowledgeBase(ctx, c, kb, ExportOptions{OutputDir: exportDir}); err != nil {
		t.Fatalf("export: %v", err)
	}
	records, err := os.ReadFile(filepath.Join(exportDir, "sources.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(records), RecordTypeSubscription) || strings.Contains(string(records), subName) {
		t.Error("the export carries the subscription record")
	}

	// Deleting the base sweeps its generation's records, not the subscription.
	if _, err := c.DeleteKnowledgeBase(ctx, idx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetSubscription(ctx, subName); err != nil {
		t.Errorf("subscription after generation cleanup: %v", err)
	}
	if err := c.DeleteSubscription(ctx, subName); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetSubscription(ctx, subName); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("get after delete: %v", err)
	}
}
