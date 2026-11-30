package knowledge

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// The same cases are tested in ui/lib/baseWarnings.test.ts; keep them in step.
func warningBases() []BaseStatus {
	health := func(fresh, aging, stale, update, errs int) *BaseHealth {
		return &BaseHealth{ReviewIntervalDays: 30, Counts: HealthCounts{Fresh: fresh, Aging: aging, Stale: stale, UpdateAvailable: update, Error: errs}}
	}
	return []BaseStatus{
		{Name: "docs", Health: health(10, 1, 2, 1, 0)},
		{Name: "aging", Health: health(12, 2, 0, 0, 0)},
		{Name: "broken", Health: health(0, 0, 0, 0, 1)},
		{Name: "empty", Health: health(0, 0, 0, 0, 0)},
		{Name: "commercial", Subscription: &SubscriptionSummary{State: SubscriptionSyncing, SyncedAt: "2026-11-20 09:00:00"}},
		{Name: "telco", Subscription: &SubscriptionSummary{State: SubscriptionFailed}},
		{Name: "devices", Subscription: &SubscriptionSummary{State: "synced", SyncedAt: "2026-11-20 09:00:00"}},
		{Name: "old", Legacy: true},
		{Name: "nohealth"},
	}
}

func TestBaseWarnings(t *testing.T) {
	bases := warningBases()
	tests := []struct {
		name     string
		selected []string
		want     []BaseWarning
	}{
		{"stale and update available", []string{"docs"},
			[]BaseWarning{{Name: "docs", Total: 14, Stale: 2, UpdateAvailable: 1}}},
		{"aging only", []string{"aging"}, nil},
		{"failed ingest", []string{"broken"}, []BaseWarning{{Name: "broken", Total: 1, Error: 1}}},
		{"syncing subscribed base", []string{"commercial"},
			[]BaseWarning{{Name: "commercial", SyncState: SubscriptionSyncing, SyncedAt: "2026-11-20 09:00:00"}}},
		{"synced, legacy, empty and unknown bases", []string{"devices", "old", "empty", "nohealth", "missing"}, nil},
		{"selection order, index names, no duplicates", []string{"telco", "rag-snap-context-broken", "Docs", "docs"},
			[]BaseWarning{
				{Name: "telco", SyncState: SubscriptionFailed},
				{Name: "broken", Total: 1, Error: 1},
				{Name: "docs", Total: 14, Stale: 2, UpdateAvailable: 1},
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BaseWarnings(tt.selected, bases); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("BaseWarnings(%v) = %+v, want %+v", tt.selected, got, tt.want)
			}
		})
	}
}

func TestWarningLine(t *testing.T) {
	tests := []struct {
		w    BaseWarning
		want string
	}{
		{BaseWarning{Name: "docs", Total: 14, Stale: 2, UpdateAvailable: 1},
			"knowledge base 'docs': 2 of 14 sources stale, 1 with an update available; review them with 'knowledge list docs --sources'"},
		{BaseWarning{Name: "docs", Total: 1, Error: 1},
			"knowledge base 'docs': 1 of 1 source failed to ingest; review them with 'knowledge list docs --sources'"},
		{BaseWarning{Name: "docs", Total: 5, UpdateAvailable: 2, Error: 1},
			"knowledge base 'docs': 2 of 5 sources with an update available, 1 failed to ingest; review them with 'knowledge list docs --sources'"},
		{BaseWarning{Name: "commercial", SyncState: SubscriptionSyncing, SyncedAt: "2026-11-20 09:00:00"},
			"knowledge base 'commercial' is syncing; results come from the version synced on 20 Nov 2026 until the update finishes"},
		{BaseWarning{Name: "telco", SyncState: SubscriptionFailed},
			"the last sync of knowledge base 'telco' failed; results come from no earlier version"},
	}
	for _, tt := range tests {
		if got := WarningLine(tt.w); got != tt.want {
			t.Errorf("WarningLine(%+v)\n got %q\nwant %q", tt.w, got, tt.want)
		}
	}
}

func TestPrintBaseWarnings(t *testing.T) {
	var buf bytes.Buffer
	PrintBaseWarnings(&buf, warningBases(), nil, []string{"aging", "docs"}, false)
	want := "Warning: knowledge base 'docs': 2 of 14 sources stale, 1 with an update available; review them with 'knowledge list docs --sources'\n"
	if buf.String() != want {
		t.Errorf("got %q, want %q", buf.String(), want)
	}

	buf.Reset()
	PrintBaseWarnings(&buf, nil, errors.New("down"), []string{"docs"}, false)
	if buf.Len() != 0 {
		t.Errorf("a listing error printed %q, want nothing", buf.String())
	}
	PrintBaseWarnings(&buf, nil, errors.New("down"), []string{"docs"}, true)
	if buf.String() != "Debug: knowledge base warnings skipped: down\n" {
		t.Errorf("with debug got %q", buf.String())
	}
}

func TestBaseStatusesFromAPI(t *testing.T) {
	got := BaseStatusesFromAPI([]apiclient.KnowledgeBase{
		{Name: "docs", SourceHealth: &apiclient.BaseHealth{ReviewIntervalDays: 30, Counts: apiclient.HealthCounts{Stale: 2, Fresh: 1}}},
		{Name: "commercial", Subscription: &apiclient.SubscriptionSummary{State: "syncing", SyncedAt: "2026-11-20 09:00:00"}},
		{Name: "old", Legacy: true},
	})
	ws := BaseWarnings([]string{"docs", "commercial", "old"}, got)
	if len(ws) != 2 || ws[0].Stale != 2 || ws[0].Total != 3 || ws[1].SyncState != "syncing" {
		t.Errorf("warnings from the API listing = %+v", ws)
	}
}

func TestWarnAboutBases(t *testing.T) {
	calls := 0
	fetch := func(context.Context) ([]BaseStatus, error) {
		calls++
		return warningBases(), nil
	}
	var buf bytes.Buffer
	WarnAboutBases(context.Background(), &buf, fetch, nil, false)
	WarnAboutBases(context.Background(), &buf, nil, []string{"docs"}, false)
	if calls != 0 || buf.Len() != 0 {
		t.Fatalf("no selection or no fetcher: %d listings, printed %q", calls, buf.String())
	}
	WarnAboutBases(context.Background(), &buf, fetch, []string{"broken", "commercial"}, false)
	want := "Warning: knowledge base 'broken': 1 of 1 source failed to ingest; review them with 'knowledge list broken --sources'\n" +
		"Warning: knowledge base 'commercial' is syncing; results come from the version synced on 20 Nov 2026 until the update finishes\n"
	if calls != 1 || buf.String() != want {
		t.Errorf("%d listings, printed\n%q\nwant\n%q", calls, buf.String(), want)
	}
}
