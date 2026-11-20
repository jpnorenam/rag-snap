package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func testSubscription(kb string) Subscription {
	return Subscription{
		KB:          kb,
		FolderID:    "folder1",
		FolderURL:   "https://drive.google.com/drive/folders/folder1",
		ArchiveName: kb + "-export.tar.gz",
		State:       SubscriptionSyncing,
		CreatedAt:   "2026-11-20 10:00:00",
	}
}

func TestCreateAndGetSubscription(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()

	// Subscribe creates the record, syncing, under the lock its first sync
	// holds.
	if _, err := c.acquireLock(ctx, "commercial", "test", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSubscription(ctx, testSubscription("commercial")); err != nil {
		t.Fatal(err)
	}
	got, err := c.GetSubscription(ctx, "commercial")
	if err != nil {
		t.Fatal(err)
	}
	if got.RecordType != RecordTypeSubscription || got.ArchiveName != "commercial-export.tar.gz" || got.State != SubscriptionSyncing {
		t.Errorf("subscription = %+v", got)
	}
	if got.SyncedFileID != "" || got.SyncedMD5 != "" {
		t.Errorf("a new subscription has synced fields: %+v", got)
	}
	// The record is keyed like the lock: no generation, lower-cased name.
	if _, ok := store.docs[recordID("", RecordTypeSubscription, "commercial")]; !ok {
		t.Error("subscription not stored under recordID(\"\", subscription, lower(kb))")
	}
}

func TestCreateSubscriptionAddsMappingOnce(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()

	for _, kb := range []string{"a", "b"} {
		if err := c.CreateSubscription(ctx, testSubscription(kb)); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.mappingPuts) != 1 {
		t.Fatalf("mapping puts = %d, want 1", len(store.mappingPuts))
	}
	props, _ := store.mappingPuts[0]["properties"].(map[string]any)
	for _, field := range []string{"folder_id", "archive_name", "synced_md5", "synced_exported_at", "state", "last_check_result"} {
		if _, ok := props[field]; !ok {
			t.Errorf("mapping put lacks %s", field)
		}
	}
}

func TestCreateSubscriptionNameTaken(t *testing.T) {
	c, _ := newLockTestClient(t)
	ctx := context.Background()

	if err := c.CreateSubscription(ctx, testSubscription("commercial")); err != nil {
		t.Fatal(err)
	}
	other := testSubscription("Commercial") // names match case-insensitively
	other.ArchiveName = "other-export.tar.gz"
	err := c.CreateSubscription(ctx, other)
	var taken *NameTakenError
	if !errors.Is(err, ErrNameTaken) || !errors.As(err, &taken) || taken.Name != "Commercial" {
		t.Fatalf("err = %v, want a NameTakenError for Commercial", err)
	}
	if !strings.Contains(err.Error(), "'Commercial' is already used by a subscription") {
		t.Errorf("message = %q", err)
	}
	got, _ := c.GetSubscription(ctx, "commercial")
	if got.ArchiveName != "commercial-export.tar.gz" {
		t.Error("the losing subscribe overwrote the existing record")
	}
}

func TestListSubscriptionsOnlyListsSubscriptions(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()

	for _, kb := range []string{"zeta", "alpha"} {
		if err := c.CreateSubscription(ctx, testSubscription(kb)); err != nil {
			t.Fatal(err)
		}
	}
	store.docs["lock"] = json.RawMessage(`{"record_type":"lock","kb":"alpha"}`)
	store.docs["src"] = json.RawMessage(`{"record_type":"source","kb":"alpha","generation":"g1"}`)

	subs, err := c.ListSubscriptions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 2 || subs[0].KB != "alpha" || subs[1].KB != "zeta" {
		t.Errorf("subscriptions = %+v, want alpha and zeta", subs)
	}
}

func TestUpdateSubscriptionKeepsConcurrentWrite(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()
	if err := c.CreateSubscription(ctx, testSubscription("commercial")); err != nil {
		t.Fatal(err)
	}

	// A check records its result between the sync's read and its write.
	store.beforeWrite = func() {
		if _, err := c.UpdateSubscription(ctx, "commercial", func(s *Subscription) {
			s.LastCheckResult = "update_available"
		}); err != nil {
			t.Error(err)
		}
	}
	got, err := c.UpdateSubscription(ctx, "commercial", func(s *Subscription) {
		s.State = SubscriptionSynced
		s.SyncedMD5 = "aaa"
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != SubscriptionSynced || got.SyncedMD5 != "aaa" || got.LastCheckResult != "update_available" {
		t.Errorf("subscription = %+v, want the sync's fields and the check's result", got)
	}
}

func TestUpdateMissingSubscription(t *testing.T) {
	c, _ := newLockTestClient(t)
	_, err := c.UpdateSubscription(context.Background(), "nope", func(*Subscription) {})
	if !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("err = %v, want ErrSubscriptionNotFound", err)
	}
}

func TestDeleteSubscription(t *testing.T) {
	c, _ := newLockTestClient(t)
	ctx := context.Background()
	if err := c.CreateSubscription(ctx, testSubscription("commercial")); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteSubscription(ctx, "commercial"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetSubscription(ctx, "commercial"); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("get after delete: %v", err)
	}
	if err := c.DeleteSubscription(ctx, "commercial"); !errors.Is(err, ErrSubscriptionNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestSourcesIndexMappingHasSubscriptionFields(t *testing.T) {
	props := buildSourcesIndexBody()["mappings"].(map[string]any)["properties"].(map[string]any)
	for field := range subscriptionMappingProperties() {
		if _, ok := props[field]; !ok {
			t.Errorf("new sources index lacks %s", field)
		}
	}
}

func TestSyncingWithoutLiveLockIsReportedInterrupted(t *testing.T) {
	cases := []struct {
		name      string
		lockAt    time.Time // zero: no lock
		wantState string
	}{
		{"no lock", time.Time{}, SubscriptionFailed},
		{"stale lock", time.Now().Add(-lockExpiry - time.Minute), SubscriptionFailed},
		{"live lock", time.Now(), SubscriptionSyncing},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newLockTestClient(t)
			ctx := context.Background()
			if err := c.CreateSubscription(ctx, testSubscription("commercial")); err != nil { // state syncing
				t.Fatal(err)
			}
			if err := c.CreateSubscription(ctx, syncedSubscription(freshNew)); err != nil {
				t.Fatal(err)
			}
			if !tc.lockAt.IsZero() {
				if _, err := c.acquireLock(ctx, "Commercial", "ragd (pid 1 on host)", tc.lockAt); err != nil {
					t.Fatal(err)
				}
			}

			got, err := c.GetSubscription(ctx, "commercial")
			if err != nil {
				t.Fatal(err)
			}
			subs, err := c.ListSubscriptions(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(subs) != 2 || subs[0].KB != "commercial" {
				t.Fatalf("listed %+v", subs)
			}
			for _, sub := range []Subscription{*got, subs[0]} {
				wantErr := ""
				if tc.wantState == SubscriptionFailed {
					wantErr = SyncInterruptedError
				}
				if sub.State != tc.wantState || sub.LastError != wantErr {
					t.Errorf("state %q, error %q; want %q, %q", sub.State, sub.LastError, tc.wantState, wantErr)
				}
			}
			if subs[1].State != SubscriptionSynced {
				t.Errorf("a synced subscription is reported %q", subs[1].State)
			}

			// The record itself is unchanged, so a sync updates the real state.
			raw, _, err := c.readSubscription(ctx, "commercial")
			if err != nil || raw.State != SubscriptionSyncing {
				t.Errorf("stored state = %v (err %v), want syncing", raw, err)
			}
		})
	}
}

func TestDeleteSubscribedBaseIsRefused(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()
	if err := c.CreateSubscription(ctx, syncedSubscription(freshNew)); err != nil {
		t.Fatal(err)
	}
	store.bases[FullIndexName(roBase)] = true
	docs := len(store.docs)

	// Refused before the read-only check: the fake store cannot answer that
	// check, so reaching it would fail with another error.
	_, err := c.DeleteKnowledgeBase(ctx, FullIndexName(roBase))
	var sub *SubscribedError
	if !errors.As(err, &sub) || !errors.Is(err, ErrSubscribed) || errors.Is(err, ErrReadOnly) {
		t.Fatalf("err = %v, want a SubscribedError", err)
	}
	want := "knowledge base 'docs' is subscribed to a Drive archive; remove the subscription with " +
		"`knowledge subscription remove docs`, which also deletes the base"
	if err.Error() != want {
		t.Errorf("message = %q\nwant      %q", err.Error(), want)
	}
	if len(store.docs) != docs {
		t.Error("the refused delete changed the store")
	}
}
