package knowledge

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSyncDrive serves a fixed folder listing and downloads through a
// test-supplied function, counting downloads and cleanups.
type fakeSyncDrive struct {
	mu        sync.Mutex
	archives  []DriveArchive
	listErr   error
	onList    func()
	download  func(ctx context.Context, a DriveArchive) (string, error)
	downloads int
	cleanups  int
}

func (d *fakeSyncDrive) ListArchives(_ context.Context, _ string) ([]DriveArchive, error) {
	if d.onList != nil {
		d.onList()
	}
	return d.archives, d.listErr
}

func (d *fakeSyncDrive) Download(ctx context.Context, a DriveArchive) (path string, cleanup func(), err error) {
	d.mu.Lock()
	d.downloads++
	d.mu.Unlock()
	cleanup = func() {
		d.mu.Lock()
		d.cleanups++
		d.mu.Unlock()
	}
	path, err = d.download(ctx, a)
	return path, cleanup, err
}

// replaceCall is one call of the fake replace step.
type replaceCall struct {
	target   string
	readOnly *bool
	manifest ExportManifest
	// state is the subscription's state, and locked whether its lock was
	// live, while the replacement ran.
	state  string
	locked bool
}

// fakeReplace swaps the archive-replacement step for one that records its
// call and returns err.
func fakeReplace(t *testing.T, err error) *[]replaceCall {
	t.Helper()
	calls := &[]replaceCall{}
	old := replaceArchive
	replaceArchive = func(c *OpenSearchClient, ctx context.Context, lock *baseLock, target, _ string, m ExportManifest, readOnly *bool, _ io.Writer) (RebuildResult, int, error) {
		sub, gerr := c.GetSubscription(ctx, lock.kb)
		if gerr != nil {
			t.Errorf("reading the subscription during the replacement: %v", gerr)
			return RebuildResult{}, 0, gerr
		}
		live, _ := c.liveLock(ctx, lock.kb, time.Now())
		*calls = append(*calls, replaceCall{target: target, readOnly: readOnly, manifest: m, state: sub.State, locked: live})
		if err != nil {
			return RebuildResult{}, 0, err
		}
		return RebuildResult{Generation: "gen-2"}, m.SourceCount, nil
	}
	t.Cleanup(func() { replaceArchive = old })
	return calls
}

// archiveDownload returns a download writing a valid v2 export directory.
func archiveDownload(t *testing.T) func(context.Context, DriveArchive) (string, error) {
	return func(context.Context, DriveArchive) (string, error) { return writeImportArchive(t), nil }
}

func newSyncTest(t *testing.T, sub Subscription) (*OpenSearchClient, *fakeDocStore) {
	t.Helper()
	c, store := newLockTestClient(t)
	if err := c.CreateSubscription(context.Background(), sub); err != nil {
		t.Fatal(err)
	}
	return c, store
}

func assertUnlocked(t *testing.T, c *OpenSearchClient, kb string) {
	t.Helper()
	if live, err := c.liveLock(context.Background(), kb, time.Now()); err != nil || live {
		t.Errorf("lock still held after the sync (live %v, err %v)", live, err)
	}
}

func TestFirstSyncRecordsSynced(t *testing.T) {
	c, _ := newSyncTest(t, testSubscription(roBase))
	calls := fakeReplace(t, nil)
	archive := freshNew
	archive.Name = roBase + "-export.tar.gz"
	drive := &fakeSyncDrive{archives: []DriveArchive{archive}, download: archiveDownload(t)}

	res, err := c.SyncSubscription(context.Background(), roBase, SyncOptions{Drive: drive})
	if err != nil {
		t.Fatal(err)
	}
	if res.UpToDate || res.Chunks != 1 || res.Sources != 1 || res.Rebuild.Generation != "gen-2" {
		t.Errorf("result = %+v", res)
	}
	if len(*calls) != 1 {
		t.Fatalf("replace calls = %d, want 1", len(*calls))
	}
	call := (*calls)[0]
	if call.target != FullIndexName(roBase) || call.readOnly == nil || !*call.readOnly {
		t.Errorf("replace of %q with read-only %v, want %q read-only", call.target, call.readOnly, FullIndexName(roBase))
	}
	if call.state != SubscriptionSyncing || !call.locked {
		t.Errorf("during the replacement: state %q, lock live %v; want syncing under a live lock", call.state, call.locked)
	}

	sub, err := c.GetSubscription(context.Background(), roBase)
	if err != nil {
		t.Fatal(err)
	}
	if sub.State != SubscriptionSynced || sub.SyncStartedAt != "" || sub.LastError != "" {
		t.Errorf("state = %q, started %q, error %q", sub.State, sub.SyncStartedAt, sub.LastError)
	}
	if sub.SyncedFileID != archive.ID || sub.SyncedMD5 != archive.MD5 ||
		sub.SyncedModifiedAt != "2026-11-20 16:29:24" || sub.SyncedExportedAt != validManifest().ExportedAt || sub.SyncedAt == "" {
		t.Errorf("synced fields = %+v", sub)
	}
	if sub.LastCheckResult != CheckUpToDate || sub.LastCheckedAt == "" {
		t.Errorf("check = %q at %q, want up to date", sub.LastCheckResult, sub.LastCheckedAt)
	}
	if drive.downloads != 1 || drive.cleanups != 1 {
		t.Errorf("downloads %d, cleanups %d; want 1 and 1", drive.downloads, drive.cleanups)
	}
	assertUnlocked(t, c, roBase)
}

func syncedSubscription(a DriveArchive) Subscription {
	sub := testSubscription(roBase)
	sub.ArchiveName = a.Name
	sub.State = SubscriptionSynced
	sub.SyncedFileID, sub.SyncedMD5 = a.ID, a.MD5
	sub.SyncedModifiedAt = DriveTimeToDateFormat(a.Modified)
	sub.SyncedExportedAt, sub.SyncedAt = "2026-11-19 09:00:00", "2026-11-20 16:40:00"
	return sub
}

func TestSyncUpToDateDownloadsNothing(t *testing.T) {
	c, _ := newSyncTest(t, syncedSubscription(freshNew))
	calls := fakeReplace(t, nil)
	drive := &fakeSyncDrive{archives: []DriveArchive{freshNew}, download: archiveDownload(t)}

	res, err := c.SyncSubscription(context.Background(), roBase, SyncOptions{Drive: drive})
	if err != nil {
		t.Fatal(err)
	}
	if !res.UpToDate || drive.downloads != 0 || len(*calls) != 0 {
		t.Errorf("up to date %v, downloads %d, replaces %d; want true, 0, 0", res.UpToDate, drive.downloads, len(*calls))
	}
	sub, _ := c.GetSubscription(context.Background(), roBase)
	if sub.LastCheckResult != CheckUpToDate || sub.SyncedAt != "2026-11-20 16:40:00" {
		t.Errorf("check %q, synced at %q", sub.LastCheckResult, sub.SyncedAt)
	}
	assertUnlocked(t, c, roBase)

	// Forcing syncs the same archive again.
	res, err = c.SyncSubscription(context.Background(), roBase, SyncOptions{Drive: drive, Force: true})
	if err != nil || res.UpToDate || drive.downloads != 1 || len(*calls) != 1 {
		t.Errorf("forced: err %v, up to date %v, downloads %d, replaces %d", err, res.UpToDate, drive.downloads, len(*calls))
	}
}

func TestFailedSyncKeepsPreviousSyncedFields(t *testing.T) {
	newer := olderUploadedLater // a different checksum: an update
	incompatible := func(t *testing.T) func(context.Context, DriveArchive) (string, error) {
		return func(context.Context, DriveArchive) (string, error) {
			m := validManifest()
			m.Version = "1"
			return writeArchive(t, m, oneChunk, oneSource), nil
		}
	}
	cases := []struct {
		name       string
		download   func(*testing.T) func(context.Context, DriveArchive) (string, error)
		replaceErr error
		wantErr    string
		replaces   int
	}{
		{"download fails", func(*testing.T) func(context.Context, DriveArchive) (string, error) {
			return func(context.Context, DriveArchive) (string, error) { return "", errors.New("Drive returned HTTP 500") }
		}, nil, "HTTP 500", 0},
		{"incompatible archive", incompatible, nil, "version 1", 0},
		{"rebuild fails", archiveDownload, errors.New("loaded 0 chunks, expected 1"), "loaded 0 chunks", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := syncedSubscription(freshNew)
			c, _ := newSyncTest(t, before)
			calls := fakeReplace(t, tc.replaceErr)
			drive := &fakeSyncDrive{archives: []DriveArchive{freshNew, newer}, download: tc.download(t)}

			_, err := c.SyncSubscription(context.Background(), roBase, SyncOptions{Drive: drive})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "previous content") {
				t.Fatalf("err = %v, want one mentioning %q and the previous content", err, tc.wantErr)
			}
			if len(*calls) != tc.replaces {
				t.Errorf("replaces = %d, want %d", len(*calls), tc.replaces)
			}
			sub, _ := c.GetSubscription(context.Background(), roBase)
			if sub.State != SubscriptionFailed || !strings.Contains(sub.LastError, tc.wantErr) || sub.SyncStartedAt != "" {
				t.Errorf("state %q, error %q, started %q", sub.State, sub.LastError, sub.SyncStartedAt)
			}
			if sub.SyncedFileID != before.SyncedFileID || sub.SyncedMD5 != before.SyncedMD5 ||
				sub.SyncedAt != before.SyncedAt || sub.SyncedExportedAt != before.SyncedExportedAt {
				t.Errorf("synced fields changed: %+v", sub)
			}
			if drive.downloads != 1 || drive.cleanups != 1 {
				t.Errorf("downloads %d, cleanups %d; want the download removed", drive.downloads, drive.cleanups)
			}
			assertUnlocked(t, c, roBase)
		})
	}
}

func TestSecondSyncDuringDownloadIsRefused(t *testing.T) {
	c, _ := newSyncTest(t, testSubscription(roBase))
	fakeReplace(t, nil)
	archive := freshNew
	archive.Name = roBase + "-export.tar.gz"
	drive := &fakeSyncDrive{archives: []DriveArchive{archive}}
	var second error
	drive.download = func(ctx context.Context, _ DriveArchive) (string, error) {
		// The first sync is downloading: a second one must be refused.
		_, second = c.SyncSubscription(ctx, roBase, SyncOptions{Drive: drive, Force: true})
		return writeImportArchive(t), nil
	}

	if _, err := c.SyncSubscription(context.Background(), roBase, SyncOptions{Drive: drive}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(second, ErrRebuildInProgress) || !strings.Contains(second.Error(), "'"+roBase+"' is already syncing") {
		t.Errorf("second sync err = %v, want ErrRebuildInProgress saying it is already syncing", second)
	}
	if drive.downloads != 1 {
		t.Errorf("downloads = %d, want only the first sync's", drive.downloads)
	}
	sub, _ := c.GetSubscription(context.Background(), roBase)
	if sub.State != SubscriptionSynced {
		t.Errorf("state = %q; the refused sync must not touch the record", sub.State)
	}
}

func TestSyncArchiveMissingTakesNoLock(t *testing.T) {
	c, _ := newSyncTest(t, syncedSubscription(freshNew))
	drive := &fakeSyncDrive{archives: []DriveArchive{otherName}, download: archiveDownload(t)}

	_, err := c.SyncSubscription(context.Background(), roBase, SyncOptions{Drive: drive})
	if !errors.Is(err, ErrArchiveMissing) || !strings.Contains(err.Error(), freshNew.Name) {
		t.Fatalf("err = %v, want ErrArchiveMissing naming the archive", err)
	}
	sub, _ := c.GetSubscription(context.Background(), roBase)
	if sub.State != SubscriptionSynced || sub.LastCheckResult != CheckArchiveMissing {
		t.Errorf("state %q, check %q; want synced and archive_missing", sub.State, sub.LastCheckResult)
	}
	if drive.downloads != 0 {
		t.Error("downloaded with no matching archive")
	}
}

func TestSyncOfRemovedSubscriptionStops(t *testing.T) {
	c, _ := newSyncTest(t, testSubscription(roBase))
	calls := fakeReplace(t, nil)
	archive := freshNew
	archive.Name = roBase + "-export.tar.gz"
	drive := &fakeSyncDrive{archives: []DriveArchive{archive}, download: archiveDownload(t)}
	// Unsubscribed between the listing and the lock.
	drive.onList = func() {
		if err := c.DeleteSubscription(context.Background(), roBase); err != nil {
			t.Error(err)
		}
	}

	_, err := c.SyncSubscription(context.Background(), roBase, SyncOptions{Drive: drive})
	if !errors.Is(err, ErrSubscriptionNotFound) {
		t.Fatalf("err = %v, want ErrSubscriptionNotFound", err)
	}
	if drive.downloads != 0 || len(*calls) != 0 {
		t.Errorf("downloads %d, replaces %d after the subscription was removed", drive.downloads, len(*calls))
	}
	if _, err := c.GetSubscription(context.Background(), roBase); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("the sync wrote the removed subscription back: %v", err)
	}
	assertUnlocked(t, c, roBase)
}

func TestRecordCheckClearsAFailureWhenUpToDate(t *testing.T) {
	sub := syncedSubscription(freshNew)
	sub.State, sub.LastError = SubscriptionFailed, "download failed"
	c, _ := newSyncTest(t, sub)

	got, err := c.RecordCheck(context.Background(), roBase, CheckUpToDate)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != SubscriptionSynced || got.LastError != "" {
		t.Errorf("state %q, error %q; want synced with no error", got.State, got.LastError)
	}
	got, _ = c.RecordCheck(context.Background(), roBase, CheckUpdateAvailable)
	if got.State != SubscriptionSynced || got.LastCheckResult != CheckUpdateAvailable {
		t.Errorf("state %q, check %q", got.State, got.LastCheckResult)
	}
}
