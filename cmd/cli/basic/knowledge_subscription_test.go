package basic

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// TestPrintSubscriptions checks the table both modes print, and the note for
// a failed sync, which differs for a first sync that never succeeded.
func TestPrintSubscriptions(t *testing.T) {
	out := captureStdout(t, func() {
		printSubscriptions([]subscriptionRow{
			{Name: "lxd", Archive: "lxd-export.tar.gz", State: "synced", SyncedAt: "2026-11-20 10:00:00",
				LastCheckResult: knowledge.CheckUpdateAvailable, LastCheckedAt: "2026-11-20 11:00:00"},
			{Name: "maas", Archive: "maas-export.tar.gz", State: "failed", SyncedAt: "2026-11-19 10:00:00", LastError: "disk full"},
			{Name: "new", Archive: "new-export.tar.gz", State: "failed", LastError: "HTTP 403"},
		})
	})
	for _, want := range []string{
		"update available (2026-11-20 11:00:00)",
		"sync failed",
		"'maas': the last sync failed (disk full); it still serves the archive synced at 2026-11-19 10:00:00",
		"'new': the first sync failed (HTTP 403). Retry with 'knowledge subscription sync new'",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "'lxd':") {
		t.Errorf("a synced subscription has a failure note:\n%s", out)
	}

	out = captureStdout(t, func() { printSubscriptions(nil) })
	if !strings.Contains(out, "knowledge subscription add") {
		t.Errorf("the empty list does not say how to subscribe:\n%s", out)
	}
}

// TestPrintSubscriptionChecks checks that updates are listed for syncing and
// that a subscription that could not be checked fails the command after the
// others are printed.
func TestPrintSubscriptionChecks(t *testing.T) {
	var err error
	out := captureStdout(t, func() {
		err = printSubscriptionChecks([]subscriptionCheckRow{
			{Name: "lxd", Result: knowledge.CheckUpdateAvailable, NewestModified: "2026-11-20 10:00:00"},
			{Name: "maas", Result: knowledge.CheckUpToDate, NewestModified: "2026-11-19 10:00:00"},
			{Name: "gone", Error: "subscription not found: gone"},
		})
	})
	if err == nil || !strings.Contains(err.Error(), "1 of 3") {
		t.Errorf("err = %v, want 1 of 3 not checked", err)
	}
	for _, want := range []string{"update available", "up to date", "subscription not found: gone", "knowledge subscription sync <name>': lxd\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	out = captureStdout(t, func() {
		err = printSubscriptionChecks([]subscriptionCheckRow{{Name: "maas", Result: knowledge.CheckUpToDate}})
	})
	if err != nil || strings.Contains(out, "Sync with") {
		t.Errorf("all up to date: err = %v, output:\n%s", err, out)
	}
}

func TestSubscribedMarker(t *testing.T) {
	for state, want := range map[string]string{
		knowledge.SubscriptionSynced:  " (subscribed)",
		knowledge.SubscriptionSyncing: " (subscribed, syncing)",
		knowledge.SubscriptionFailed:  " (subscribed, sync failed)",
	} {
		if got := subscribedMarker(state); got != want {
			t.Errorf("subscribedMarker(%q) = %q, want %q", state, got, want)
		}
	}
	out := captureStdout(t, func() {
		printBaseList([]baseListRow{{Name: "lxd", ReadOnly: true, Subscription: knowledge.SubscriptionSynced}})
	})
	if !strings.Contains(out, "lxd (subscribed)") || strings.Contains(out, "read-only") {
		t.Errorf("a subscribed base is not marked subscribed only:\n%s", out)
	}
}

// TestSubscriptionErrorHints checks the hints for direct-mode errors and for
// the same errors arriving as daemon text.
func TestSubscriptionErrorHints(t *testing.T) {
	cases := []struct {
		name string
		err  error
		hint string
	}{
		{"direct lock", fmt.Errorf("'x' cannot be removed while it syncs: %w", knowledge.ErrRebuildInProgress), "Wait for it to finish"},
		{"direct not found", fmt.Errorf("%w: x", knowledge.ErrSubscriptionNotFound), "knowledge subscription list"},
		{"direct name taken", &knowledge.NameTakenError{Name: "lxd", By: "a knowledge base"}, "--name"},
		{"daemon name taken", errors.New("ragd: the name 'lxd' is already used by a knowledge base; choose another name"), "--name"},
		{"daemon missing archive", errors.New("ragd: archive not found in the Drive folder: no archive named 'x'"), "matched exactly"},
		{"direct drive 403", errors.New("listing the Drive folder of 'x': Drive API returned HTTP 403: forbidden"), "signed in with"},
	}
	for _, c := range cases {
		got := subscriptionError(c.err)
		if !strings.Contains(got.Error(), c.hint) {
			t.Errorf("%s: %q lacks hint %q", c.name, got, c.hint)
		}
		if !errors.Is(got, c.err) {
			t.Errorf("%s: the hint does not wrap the error", c.name)
		}
	}
	plain := errors.New("something else")
	if got := subscriptionError(plain); got != plain {
		t.Errorf("an unrelated error was changed: %q", got)
	}
}
