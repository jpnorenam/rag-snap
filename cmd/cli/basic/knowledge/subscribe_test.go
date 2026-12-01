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

// namedDrive is a fakeSyncDrive that can name folders.
type namedDrive struct {
	*fakeSyncDrive
	name string
}

func (d namedDrive) FolderName(context.Context, string) (string, error) { return d.name, nil }

func TestSubscribeRecordsAndRunsTheFirstSync(t *testing.T) {
	c, _ := newLockTestClient(t)
	calls := fakeReplace(t, nil)
	drive := namedDrive{&fakeSyncDrive{archives: []DriveArchive{roArchive()}, download: archiveDownload(t)}, "General archives"}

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
	if err != nil || sub.FolderID != "folder1" || sub.FolderName != "General archives" || sub.SyncedFileID != freshNew.ID || sub.CreatedAt == "" {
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

func TestUnsubscribe(t *testing.T) {
	failedFirst := testSubscription(roBase)
	failedFirst.State = SubscriptionFailed

	t.Run("a subscription with no base removes only its record", func(t *testing.T) {
		c, _ := newLockTestClient(t)
		if err := c.CreateSubscription(context.Background(), failedFirst); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Unsubscribe(context.Background(), roBase, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetSubscription(context.Background(), roBase); !errors.Is(err, ErrSubscriptionNotFound) {
			t.Errorf("subscription still there: %v", err)
		}
		assertUnlocked(t, c, roBase)
	})

	t.Run("refused while a sync holds the lock", func(t *testing.T) {
		c, _ := newLockTestClient(t)
		if err := c.CreateSubscription(context.Background(), syncedSubscription(freshNew)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.acquireLock(context.Background(), roBase, "ragd (pid 1 on host)", time.Now()); err != nil {
			t.Fatal(err)
		}
		_, err := c.Unsubscribe(context.Background(), roBase, "")
		if !errors.Is(err, ErrRebuildInProgress) || !strings.Contains(err.Error(), "cannot be removed while it syncs") {
			t.Fatalf("err = %v, want ErrRebuildInProgress", err)
		}
		if _, err := c.GetSubscription(context.Background(), roBase); err != nil {
			t.Errorf("the refused unsubscribe removed the subscription: %v", err)
		}
	})

	t.Run("a failed base delete keeps the subscription", func(t *testing.T) {
		c, store := newLockTestClient(t)
		if err := c.CreateSubscription(context.Background(), syncedSubscription(freshNew)); err != nil {
			t.Fatal(err)
		}
		// The base exists, but the fake store cannot delete it.
		store.bases[FullIndexName(roBase)] = true
		_, err := c.Unsubscribe(context.Background(), roBase, "")
		if err == nil || !strings.Contains(err.Error(), "its subscription is kept") {
			t.Fatalf("err = %v", err)
		}
		if _, err := c.GetSubscription(context.Background(), roBase); err != nil {
			t.Errorf("subscription removed although the base was not: %v", err)
		}
		assertUnlocked(t, c, roBase)
	})

	t.Run("no subscription", func(t *testing.T) {
		c, _ := newLockTestClient(t)
		if _, err := c.Unsubscribe(context.Background(), roBase, ""); !errors.Is(err, ErrSubscriptionNotFound) {
			t.Errorf("err = %v, want ErrSubscriptionNotFound", err)
		}
	})
}

// A name OpenSearch cannot use is refused before anything is recorded, so it
// never stays taken by a subscription whose syncs cannot create the base.
func TestSubscribeRefusesAnInvalidName(t *testing.T) {
	c, store := newLockTestClient(t)
	calls := fakeReplace(t, nil)
	before := len(store.docs)
	drive := &fakeSyncDrive{archives: []DriveArchive{roArchive()}, download: archiveDownload(t)}
	opts := subscribeOpts(drive)
	opts.Name = "Team Docs"
	_, err := c.Subscribe(context.Background(), opts)
	if !errors.Is(err, ErrInvalidBaseName) || !strings.Contains(err.Error(), "choose another name") {
		t.Fatalf("err = %v, want an invalid-name refusal", err)
	}
	if len(store.docs) != before || drive.downloads != 0 || len(*calls) != 0 {
		t.Errorf("the refusal recorded or downloaded something")
	}
}
