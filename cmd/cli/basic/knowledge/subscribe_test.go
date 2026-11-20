package knowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func subscribeOpts(drive DriveSource) SubscribeOptions {
	return SubscribeOptions{
		FolderID: "folder1", FolderURL: "https://drive.google.com/drive/folders/folder1",
		ArchiveName: roBase + "-export.tar.gz", Drive: drive,
	}
}

func roArchive() DriveArchive {
	a := freshNew
	a.Name = roBase + "-export.tar.gz"
	return a
}

func TestSubscribeRecordsAndRunsTheFirstSync(t *testing.T) {
	c, _ := newLockTestClient(t)
	calls := fakeReplace(t, nil)
	drive := &fakeSyncDrive{archives: []DriveArchive{roArchive()}, download: archiveDownload(t)}

	res, err := c.Subscribe(context.Background(), subscribeOpts(drive)) // name from the archive
	if err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 || (*calls)[0].target != FullIndexName(roBase) || !(*calls)[0].locked {
		t.Fatalf("first sync replace calls = %+v", *calls)
	}
	if res.Subscription == nil || res.Subscription.KB != roBase || res.Subscription.State != SubscriptionSynced {
		t.Errorf("subscription = %+v", res.Subscription)
	}
	sub, err := c.GetSubscription(context.Background(), roBase)
	if err != nil || sub.FolderID != "folder1" || sub.SyncedFileID != freshNew.ID || sub.CreatedAt == "" {
		t.Errorf("recorded %+v (%v)", sub, err)
	}
	assertUnlocked(t, c, roBase)
}

func TestSubscribeUnderAnotherName(t *testing.T) {
	c, _ := newLockTestClient(t)
	calls := fakeReplace(t, nil)
	opts := subscribeOpts(&fakeSyncDrive{archives: []DriveArchive{roArchive()}, download: archiveDownload(t)})
	opts.Name = " team-docs "

	if _, err := c.Subscribe(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
	if (*calls)[0].target != FullIndexName("team-docs") {
		t.Errorf("synced into %q", (*calls)[0].target)
	}
	if _, err := c.GetSubscription(context.Background(), "team-docs"); err != nil {
		t.Error(err)
	}
}

func TestSubscribeRefusalsRecordNothing(t *testing.T) {
	failed := testSubscription(roBase)
	failed.ArchiveName = roBase + "-export.tar.gz"
	failed.State, failed.LastError = SubscriptionFailed, "download failed"

	cases := []struct {
		name    string
		setup   func(*testing.T, *OpenSearchClient, *fakeDocStore)
		drive   *fakeSyncDrive
		want    error
		wantMsg string
	}{
		{"a local base has the name", func(_ *testing.T, _ *OpenSearchClient, s *fakeDocStore) {
			s.bases[FullIndexName(roBase)] = true
		}, nil, ErrNameTaken, "already used by a knowledge base"},
		{"a subscription whose first sync failed has the name", func(t *testing.T, c *OpenSearchClient, _ *fakeDocStore) {
			if err := c.CreateSubscription(context.Background(), failed); err != nil {
				t.Fatal(err)
			}
		}, nil, ErrNameTaken, "already used by a subscription"},
		{"another subscribe holds the name", func(t *testing.T, c *OpenSearchClient, _ *fakeDocStore) {
			if _, err := c.acquireLock(context.Background(), roBase, "other", time.Now()); err != nil {
				t.Fatal(err)
			}
		}, nil, ErrNameTaken, "being created or rebuilt"},
		{"no archive has the name", nil, &fakeSyncDrive{archives: []DriveArchive{otherName}}, ErrArchiveMissing, "no archive named '" + roBase + "-export.tar.gz' in https://drive.google.com/drive/folders/folder1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, store := newLockTestClient(t)
			calls := fakeReplace(t, nil)
			if tc.setup != nil {
				tc.setup(t, c, store)
			}
			before := len(store.docs)
			drive := tc.drive
			if drive == nil {
				drive = &fakeSyncDrive{archives: []DriveArchive{roArchive()}, download: archiveDownload(t)}
			}

			_, err := c.Subscribe(context.Background(), subscribeOpts(drive))
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want %v saying %q", err, tc.want, tc.wantMsg)
			}
			if len(store.docs) != before || drive.downloads != 0 || len(*calls) != 0 {
				t.Errorf("docs %d (was %d), downloads %d, replaces %d: the refusal changed something",
					len(store.docs), before, drive.downloads, len(*calls))
			}
		})
	}
}

func TestSubscribeWhoseFirstSyncFailsKeepsTheName(t *testing.T) {
	c, _ := newLockTestClient(t)
	fakeReplace(t, errors.New("loaded 0 chunks, expected 1"))
	drive := &fakeSyncDrive{archives: []DriveArchive{roArchive()}, download: archiveDownload(t)}

	_, err := c.Subscribe(context.Background(), subscribeOpts(drive))
	if err == nil || !strings.Contains(err.Error(), "subscribed as '"+roBase+"', but the first sync failed") {
		t.Fatalf("err = %v", err)
	}
	sub, err := c.GetSubscription(context.Background(), roBase)
	if err != nil || sub.State != SubscriptionFailed || !strings.Contains(sub.LastError, "loaded 0 chunks") {
		t.Fatalf("recorded %+v (%v), want failed with the error", sub, err)
	}
	assertUnlocked(t, c, roBase)

	// The name stays taken, for subscribe and for import alike.
	if _, err := c.Subscribe(context.Background(), subscribeOpts(drive)); !errors.Is(err, ErrNameTaken) {
		t.Errorf("subscribing again: %v, want ErrNameTaken", err)
	}
	err = ImportKnowledgeBase(context.Background(), c, roBase, ImportOptions{InputDir: writeImportArchive(t)})
	var taken *NameTakenError
	if !errors.As(err, &taken) || taken.By != "a subscription" || taken.Name != roBase {
		t.Errorf("import into the subscribed name: %v, want a NameTakenError by a subscription", err)
	}
	// An import that takes the name from the manifest is refused the same way.
	if err := ImportKnowledgeBase(context.Background(), c, "", ImportOptions{InputDir: writeImportArchive(t)}); !errors.Is(err, ErrNameTaken) {
		t.Errorf("import with the manifest's name: %v, want ErrNameTaken", err)
	}
}
