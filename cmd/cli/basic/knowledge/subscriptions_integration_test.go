//go:build integration

package knowledge

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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

// localDrive is a DriveSource serving export archives from local paths, keyed
// by Drive file ID. onDownload, when set, runs at the start of each download.
type localDrive struct {
	archives   []DriveArchive
	paths      map[string]string
	onDownload func(ctx context.Context)
	downloads  int
}

func (d *localDrive) ListArchives(context.Context, string) ([]DriveArchive, error) {
	return d.archives, nil
}

func (d *localDrive) Download(ctx context.Context, a DriveArchive) (string, func(), error) {
	d.downloads++
	if d.onDownload != nil {
		d.onDownload(ctx)
	}
	return d.paths[a.ID], func() {}, nil
}

// searchSources runs a match_all search on alias and returns the hits'
// source IDs.
func searchSources(ctx context.Context, c *OpenSearchClient, alias string) ([]string, error) {
	req, err := c.newAuthenticatedRequest(http.MethodPost, "/"+alias+"/_search",
		strings.NewReader(`{"size":50,"_source":["source_id"],"query":{"match_all":{}}}`))
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Hits struct {
			Hits []struct {
				Source struct {
					SourceID string `json:"source_id"`
				} `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Hits.Hits))
	for _, h := range out.Hits.Hits {
		ids = append(ids, h.Source.SourceID)
	}
	return ids, nil
}

// TestIntegrationSubscriptionSync syncs a subscription from local archives
// standing in for Drive: the first sync creates a read-only base, a second
// sync while one holds the lock is refused, searches during a sync see
// either the old or the new content and never fail, and an up-to-date sync
// downloads nothing.
func TestIntegrationSubscriptionSync(t *testing.T) {
	c := integrationClient(t)
	requireElasticdump(t)
	ctx := context.Background()
	swapGrace = 200 * time.Millisecond
	t.Cleanup(func() { swapGrace = 5 * time.Second })
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.EnsureSubscriptionMapping(ctx); err != nil {
		t.Fatal(err)
	}

	stamp := time.Now().UnixNano()
	srcKB, kb := fmt.Sprintf("itest-subsrc-%d", stamp), fmt.Sprintf("itest-sub-%d", stamp)
	src, alias := FullIndexName(srcKB), FullIndexName(kb)
	t.Cleanup(func() {
		_ = c.DeleteSubscription(ctx, kb)
		_ = c.SetReadOnly(ctx, alias, false)
		_, _ = c.DeleteKnowledgeBase(ctx, alias)
		_, _ = c.DeleteKnowledgeBase(ctx, src)
		_, _ = c.SweepGenerations(ctx)
	})

	// Two versions of the team's base, exported as Drive would hold them:
	// v1 with 2 chunks, then v2 with 3.
	export := func(source string, chunks int) string {
		t.Helper()
		if _, err := c.Rebuild(ctx, src, RebuildOptions{Load: loadDocs(t, c, srcKB, source, chunks)}); err != nil {
			t.Fatalf("building %s: %v", source, err)
		}
		dir := filepath.Join(t.TempDir(), srcKB+"-export")
		if err := ExportKnowledgeBase(ctx, c, srcKB, ExportOptions{OutputDir: dir, Compress: true}); err != nil {
			t.Fatalf("exporting %s: %v", source, err)
		}
		return dir + ".tar.gz"
	}
	name := kb + "-export.tar.gz"
	v1 := DriveArchive{ID: "file-v1", Name: name, Created: "2026-11-20T10:00:00.000Z", Modified: "2026-11-20T10:00:00.000Z", MD5: "md5-v1"}
	v2 := DriveArchive{ID: "file-v2", Name: name, Created: "2026-11-20T11:00:00.000Z", Modified: "2026-11-20T09:00:00.000Z", MD5: "md5-v2"}
	drive := &localDrive{
		archives: []DriveArchive{v1},
		paths:    map[string]string{v1.ID: export("v1", 2), v2.ID: export("v2", 3)},
	}

	sub := Subscription{KB: kb, FolderID: "folder", FolderURL: "https://drive.google.com/drive/folders/folder",
		ArchiveName: name, State: SubscriptionSyncing, CreatedAt: now()}
	if err := c.CreateSubscription(ctx, sub); err != nil {
		t.Fatal(err)
	}

	// The first sync creates the base, read-only.
	res, err := c.SyncSubscription(ctx, kb, SyncOptions{Drive: drive})
	if err != nil {
		t.Fatalf("first sync: %v", err)
	}
	g1, chunks, sources := baseState(t, c, alias)
	if res.Rebuild.Previous != "" || g1 != res.Rebuild.Generation || chunks != 2 || strings.Join(sources, ",") != "v1" {
		t.Fatalf("after the first sync: gen %s (result %+v), %d chunks, sources %v", g1, res, chunks, sources)
	}
	if ro, err := c.IsReadOnly(ctx, alias); err != nil || !ro {
		t.Errorf("the synced base is not read-only (%v)", err)
	}
	got, err := c.GetSubscription(ctx, kb)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != SubscriptionSynced || got.SyncedFileID != v1.ID || got.SyncedMD5 != v1.MD5 || got.SyncedExportedAt == "" {
		t.Errorf("after the first sync: %+v", got)
	}

	// v2 is uploaded. While its sync downloads (holding the lock), a second
	// sync is refused, and a search loop runs until the sync is done.
	drive.archives = []DriveArchive{v1, v2}
	var second error
	stop := make(chan struct{})
	type searchResult struct {
		ids []string
		err error
	}
	results := make(chan searchResult, 10000)
	searching := make(chan struct{})
	drive.onDownload = func(ctx context.Context) {
		_, second = c.SyncSubscription(ctx, kb, SyncOptions{Drive: drive, Force: true})
		go func() {
			defer close(searching)
			for {
				select {
				case <-stop:
					return
				default:
				}
				ids, err := searchSources(ctx, c, alias)
				results <- searchResult{ids, err}
			}
		}()
	}
	res, err = c.SyncSubscription(ctx, kb, SyncOptions{Drive: drive})
	close(stop)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	<-searching
	close(results)
	if !errors.Is(second, ErrRebuildInProgress) {
		t.Errorf("a sync during the download: err = %v, want ErrRebuildInProgress", second)
	}

	seen := map[string]int{}
	for r := range results {
		if r.err != nil {
			t.Errorf("search during the sync failed: %v", r.err)
			continue
		}
		joined := strings.Join(r.ids, ",")
		if joined != "v1,v1" && joined != "v2,v2,v2" {
			t.Errorf("search during the sync saw %q, want only v1 (2 chunks) or only v2 (3)", joined)
		}
		seen[joined]++
	}
	// The loop spans the switch: it saw the old content, then the new.
	if seen["v1,v1"] == 0 || seen["v2,v2,v2"] == 0 {
		t.Errorf("searches during the sync saw %v, want both the old and the new content", seen)
	}
	t.Logf("searches during the sync: %d saw v1, %d saw v2", seen["v1,v1"], seen["v2,v2,v2"])

	g2, chunks, sources := baseState(t, c, alias)
	if res.Rebuild.Previous != g1 || g2 != res.Rebuild.Generation || chunks != 3 || strings.Join(sources, ",") != "v2" {
		t.Fatalf("after the second sync: gen %s (result %+v), %d chunks, sources %v", g2, res, chunks, sources)
	}
	if ro, _ := c.IsReadOnly(ctx, alias); !ro {
		t.Error("the base is no longer read-only after a sync")
	}
	got, _ = c.GetSubscription(ctx, kb)
	if got.State != SubscriptionSynced || got.SyncedFileID != v2.ID || got.SyncedMD5 != v2.MD5 {
		t.Errorf("after the second sync: %+v", got)
	}
	if live, _ := c.liveLock(ctx, kb, time.Now()); live {
		t.Error("the sync left its lock held")
	}

	// Nothing new: nothing is downloaded.
	downloads := drive.downloads
	drive.onDownload = nil
	res, err = c.SyncSubscription(ctx, kb, SyncOptions{Drive: drive})
	if err != nil || !res.UpToDate || drive.downloads != downloads {
		t.Errorf("up-to-date sync: err %v, up to date %v, downloads %d (was %d)", err, res.UpToDate, drive.downloads, downloads)
	}
	if gen, _, _ := baseState(t, c, alias); gen != g2 {
		t.Errorf("an up-to-date sync replaced the base (%s, was %s)", gen, g2)
	}
}

// TestIntegrationCreateRefusesSubscribedName checks that `knowledge create`
// refuses a name held by a subscription whose first sync failed (so no base
// exists), and creates nothing.
func TestIntegrationCreateRefusesSubscribedName(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	kb := fmt.Sprintf("itest-subname-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	t.Cleanup(func() {
		_ = c.DeleteSubscription(ctx, kb)
		_, _ = c.DeleteKnowledgeBase(ctx, alias)
	})
	if err := c.CreateSubscription(ctx, Subscription{KB: kb, FolderID: "f", FolderURL: "https://drive.google.com/drive/folders/f",
		ArchiveName: kb + "-export.tar.gz", State: SubscriptionFailed, LastError: "download failed", CreatedAt: now()}); err != nil {
		t.Fatal(err)
	}

	err := c.CreateIndex(ctx, alias)
	var taken *NameTakenError
	if !errors.As(err, &taken) || taken.By != "a subscription" {
		t.Fatalf("create: err = %v, want a NameTakenError by a subscription", err)
	}
	if exists, _ := c.IndexExists(ctx, alias); exists {
		t.Error("the refused create made a base")
	}

	// Once the subscription is gone the name is free again.
	if err := c.DeleteSubscription(ctx, kb); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateIndex(ctx, alias); err != nil {
		t.Fatalf("create after unsubscribing: %v", err)
	}
}

// TestIntegrationSubscribeUnsubscribe subscribes for real (first sync from a
// local archive), checks the base cannot be deleted directly or unsubscribed
// during a sync, then unsubscribes: the base, its generations and records,
// and the subscription are gone, and the name is free.
func TestIntegrationSubscribeUnsubscribe(t *testing.T) {
	c := integrationClient(t)
	requireElasticdump(t)
	ctx := context.Background()
	swapGrace = 200 * time.Millisecond
	t.Cleanup(func() { swapGrace = 5 * time.Second })
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}

	stamp := time.Now().UnixNano()
	srcKB, kb := fmt.Sprintf("itest-unsrc-%d", stamp), fmt.Sprintf("itest-unsub-%d", stamp)
	src, alias := FullIndexName(srcKB), FullIndexName(kb)
	t.Cleanup(func() {
		_ = c.DeleteSubscription(ctx, kb)
		_ = c.SetReadOnly(ctx, alias, false)
		_, _ = c.DeleteKnowledgeBase(ctx, alias)
		_, _ = c.DeleteKnowledgeBase(ctx, src)
		_, _ = c.SweepGenerations(ctx)
	})
	if _, err := c.Rebuild(ctx, src, RebuildOptions{Load: loadDocs(t, c, srcKB, "doc", 2)}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), srcKB+"-export")
	if err := ExportKnowledgeBase(ctx, c, srcKB, ExportOptions{OutputDir: dir, Compress: true}); err != nil {
		t.Fatal(err)
	}
	archive := DriveArchive{ID: "file-1", Name: kb + "-export.tar.gz", Created: "2026-11-20T10:00:00.000Z", MD5: "md5-1"}
	drive := &localDrive{archives: []DriveArchive{archive}, paths: map[string]string{archive.ID: dir + ".tar.gz"}}

	// Subscribe: the name comes from the archive, and the first sync builds
	// the base read-only.
	res, err := c.Subscribe(ctx, SubscribeOptions{FolderID: "folder", FolderURL: "https://drive.google.com/drive/folders/folder",
		ArchiveName: archive.Name, Drive: drive})
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	gen, chunks, sources := baseState(t, c, alias)
	if res.Subscription.KB != kb || gen != res.Rebuild.Generation || chunks != 2 || strings.Join(sources, ",") != "doc" {
		t.Fatalf("after subscribing: %+v, gen %s, %d chunks, sources %v", res.Subscription, gen, chunks, sources)
	}
	if ro, _ := c.IsReadOnly(ctx, alias); !ro {
		t.Error("the subscribed base is not read-only")
	}
	// Subscribing again under the same name is refused.
	if _, err := c.Subscribe(ctx, SubscribeOptions{FolderID: "folder", ArchiveName: archive.Name, Drive: drive}); !errors.Is(err, ErrNameTaken) {
		t.Errorf("second subscribe: %v, want ErrNameTaken", err)
	}

	// The base cannot be deleted directly.
	if _, err := c.DeleteKnowledgeBase(ctx, alias); !errors.Is(err, ErrSubscribed) {
		t.Errorf("delete: %v, want ErrSubscribed", err)
	}

	// Nor unsubscribed while a sync holds the lock.
	held, err := c.acquireLock(ctx, kb, "a sync", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Unsubscribe(ctx, kb, ""); !errors.Is(err, ErrRebuildInProgress) {
		t.Errorf("unsubscribe during a sync: %v, want ErrRebuildInProgress", err)
	}
	if exists, _ := c.IndexExists(ctx, alias); !exists {
		t.Error("the refused unsubscribe deleted the base")
	}
	if err := c.releaseLock(ctx, held); err != nil {
		t.Fatal(err)
	}

	// Unsubscribe removes the base, its records and the subscription.
	removed, err := c.Unsubscribe(ctx, kb, "")
	if err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed %d source records, want 1", removed)
	}
	if exists, _ := c.IndexExists(ctx, alias); exists {
		t.Error("the base still exists")
	}
	if exists, _ := c.IndexExists(ctx, gen); exists {
		t.Errorf("generation %s still exists", gen)
	}
	refreshSources(t, c)
	if n, _ := c.countRecords(ctx, []map[string]any{termFilter("kb", kb)}); n != 0 {
		t.Errorf("%d records of the base remain (including its subscription and lock)", n)
	}
	if _, err := c.GetSubscription(ctx, kb); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("subscription still there: %v", err)
	}
	// The name is free again.
	if err := c.CreateIndex(ctx, alias); err != nil {
		t.Errorf("create after unsubscribing: %v", err)
	}
}

// TestIntegrationListShowsSubscriptions lists a subscribed and a local base
// through a counting proxy: the subscribed one carries its summary, the local
// one none, and the listing issues one subscription search in all.
func TestIntegrationListShowsSubscriptions(t *testing.T) {
	direct := integrationClient(t)
	ctx := context.Background()
	if err := direct.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixNano()
	subKB, localKB := fmt.Sprintf("itest-lsub-%d", stamp), fmt.Sprintf("itest-llocal-%d", stamp)
	t.Cleanup(func() {
		_ = direct.DeleteSubscription(ctx, subKB)
		_, _ = direct.DeleteKnowledgeBase(ctx, FullIndexName(subKB))
		_, _ = direct.DeleteKnowledgeBase(ctx, FullIndexName(localKB))
	})
	// The subscribed base is created before its subscription, since a
	// subscribed name refuses create; a sync would build it read-only.
	for _, kb := range []string{subKB, localKB} {
		if err := direct.CreateIndex(ctx, FullIndexName(kb)); err != nil {
			t.Fatal(err)
		}
	}
	if err := direct.CreateSubscription(ctx, Subscription{KB: subKB, FolderID: "f", FolderURL: "https://drive.google.com/drive/folders/f",
		ArchiveName: subKB + "-export.tar.gz", State: SubscriptionSynced, SyncedAt: "2026-11-20 18:00:00",
		SyncedModifiedAt: "2026-11-20 16:29:24", CreatedAt: now()}); err != nil {
		t.Fatal(err)
	}

	target, err := url.Parse(os.Getenv("OPENSEARCH_URL"))
	if err != nil {
		t.Fatal(err)
	}
	var subscriptionSearches atomic.Int32
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec // test cluster
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+sourcesIndexName+"/_search" {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			if bytes.Contains(body, []byte(RecordTypeSubscription)) {
				subscriptionSearches.Add(1)
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	bases, err := c.ListIndexes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := subscriptionSearches.Load(); n != 1 {
		t.Errorf("listing issued %d subscription searches, want 1", n)
	}
	found := map[string]IndexInfo{}
	for _, b := range bases {
		found[b.Name] = b
	}
	sub, local := found[FullIndexName(subKB)], found[FullIndexName(localKB)]
	if sub.Subscription == nil || sub.Subscription.State != SubscriptionSynced ||
		sub.Subscription.SyncedAt != "2026-11-20 18:00:00" || sub.Subscription.SyncedModifiedAt != "2026-11-20 16:29:24" {
		t.Errorf("subscribed base: %+v (subscription %+v)", sub, sub.Subscription)
	}
	if local.Name == "" || local.Subscription != nil {
		t.Errorf("local base: %+v, want listed with no subscription", local)
	}
}
