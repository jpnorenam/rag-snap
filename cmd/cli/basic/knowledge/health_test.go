package knowledge

import (
	"strings"
	"testing"
	"time"
)

var healthNow = time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

func daysAgo(n int) string { return healthNow.AddDate(0, 0, -n).Format(DateFormat) }

func strp(s string) *string { return &s }

func TestSourceHealthThresholds(t *testing.T) {
	for _, tc := range []struct {
		age  int
		want string
	}{{0, HealthFresh}, {22, HealthFresh}, {23, HealthAging}, {30, HealthAging}, {31, HealthStale}} {
		m := SourceMetadata{Status: StatusCompleted, IngestedAt: daysAgo(tc.age), LastChangedAt: daysAgo(tc.age)}
		h := ComputeSourceHealth(m, 30, healthNow)
		if h == nil || h.State != tc.want || h.AgeDays != tc.age {
			t.Errorf("age %d: got %+v, want state %s", tc.age, h, tc.want)
		}
	}
}

func TestSourceHealthReference(t *testing.T) {
	verifiedLater := SourceMetadata{Status: StatusCompleted, IngestedAt: daysAgo(60), LastChangedAt: daysAgo(40), LastVerifiedAt: strp(daysAgo(5))}
	if h := ComputeSourceHealth(verifiedLater, 30, healthNow); h.AgeDays != 5 || h.State != HealthFresh {
		t.Errorf("verified after change: got %+v", h)
	}
	changedLater := SourceMetadata{Status: StatusCompleted, IngestedAt: daysAgo(60), LastChangedAt: daysAgo(3), LastVerifiedAt: strp(daysAgo(40))}
	if h := ComputeSourceHealth(changedLater, 30, healthNow); h.AgeDays != 3 {
		t.Errorf("changed after verification: got %+v", h)
	}
	ingestedOnly := SourceMetadata{Status: StatusCompleted, IngestedAt: daysAgo(12)}
	if h := ComputeSourceHealth(ingestedOnly, 30, healthNow); h.AgeDays != 12 {
		t.Errorf("ingested only: got %+v", h)
	}
	if h := ComputeSourceHealth(SourceMetadata{Status: StatusCompleted}, 30, healthNow); h != nil {
		t.Errorf("no times: got %+v, want nil", h)
	}
}

func TestSourceHealthDueDate(t *testing.T) {
	m := SourceMetadata{Status: StatusCompleted, LastChangedAt: "2026-11-01 08:30:00"}
	if h := ComputeSourceHealth(m, 30, healthNow); h.DueAt != "2026-12-01 08:30:00" {
		t.Errorf("due at = %q", h.DueAt)
	}
}

func TestSourceHealthStatuses(t *testing.T) {
	failed := SourceMetadata{Status: StatusFailed, LastChangedAt: daysAgo(1)}
	if h := ComputeSourceHealth(failed, 30, healthNow); h == nil || h.State != HealthError {
		t.Errorf("failed: got %+v", h)
	}
	processing := SourceMetadata{Status: StatusProcessing, LastChangedAt: daysAgo(1)}
	if h := ComputeSourceHealth(processing, 30, healthNow); h != nil {
		t.Errorf("processing: got %+v, want nil", h)
	}
}

func TestBaseHealth(t *testing.T) {
	var sources []SourceMetadata
	for i := 0; i < 12; i++ {
		sources = append(sources, SourceMetadata{Status: StatusCompleted, LastChangedAt: daysAgo(1)})
	}
	sources = append(sources,
		SourceMetadata{Status: StatusCompleted, LastChangedAt: daysAgo(25)},
		SourceMetadata{Status: StatusCompleted, LastChangedAt: daysAgo(45)},
		SourceMetadata{Status: StatusProcessing, LastChangedAt: daysAgo(45)},
	)
	b := ComputeBaseHealth(sources, 30, true, healthNow)
	want := HealthCounts{Fresh: 12, Aging: 1, Stale: 1}
	if b.Counts != want || b.Worst != HealthStale || b.Counts.Total() != 14 || !b.IntervalOverridden || b.ReviewIntervalDays != 30 {
		t.Errorf("got %+v", b)
	}
	if e := ComputeBaseHealth(nil, 30, false, healthNow); e.Worst != "" || e.Counts.Total() != 0 {
		t.Errorf("empty base: got %+v", e)
	}
	withError := ComputeBaseHealth(append(sources, SourceMetadata{Status: StatusFailed, LastChangedAt: daysAgo(1)}), 30, false, healthNow)
	if withError.Worst != HealthError {
		t.Errorf("worst with error = %q", withError.Worst)
	}
}

func TestParseReviewDays(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{{"", 30}, {"30", 30}, {" 14 ", 14}, {"1", 1}, {"3650", 3650}} {
		if got, err := ParseReviewDays(tc.raw); err != nil || got != tc.want {
			t.Errorf("ParseReviewDays(%q) = %d, %v; want %d", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"0", "-3", "3651", "two weeks", "1.5"} {
		if _, err := ParseReviewDays(raw); err == nil {
			t.Errorf("ParseReviewDays(%q) succeeded, want an error", raw)
		}
	}
}

func TestResolveReviewDays(t *testing.T) {
	for _, tc := range []struct {
		meta       map[string]any
		days       int
		overridden bool
	}{
		{nil, 30, false},
		{map[string]any{"review_interval_days": float64(14)}, 14, true},
		{map[string]any{"review_interval_days": float64(0)}, 30, false},
		{map[string]any{"review_interval_days": float64(1.5)}, 30, false},
		{map[string]any{"review_interval_days": "14"}, 30, false},
	} {
		days, overridden := ResolveReviewDays(tc.meta, 30)
		if days != tc.days || overridden != tc.overridden {
			t.Errorf("ResolveReviewDays(%v) = %d, %v; want %d, %v", tc.meta, days, overridden, tc.days, tc.overridden)
		}
	}
}

func TestParseSourceAges(t *testing.T) {
	body := `{"aggregations":{"gen":{"buckets":[
		{"key":"rag-snap-gen-a-1","doc_count":8,"failed":{"doc_count":1},"update":{"doc_count":2},
		 "done":{"doc_count":5,"age":{"buckets":[{"key":-1.0,"doc_count":1},{"key":2.0,"doc_count":3},{"key":40.0,"doc_count":1}]}}}]}}}`
	got, err := parseSourceAges(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	a := got["rag-snap-gen-a-1"]
	if a.failed != 1 || a.update != 2 || len(a.done) != 2 || a.done[2] != 3 || a.done[40] != 1 {
		t.Errorf("parsed %+v", a)
	}
}

func TestSourceHealthUpdateAvailable(t *testing.T) {
	// A recent source whose origin changed is update available, whatever its age.
	changed := SourceMetadata{Status: StatusCompleted, LastChangedAt: daysAgo(2), CheckResult: CheckUpdateAvailable}
	if h := ComputeSourceHealth(changed, 30, healthNow); h.State != HealthUpdateAvailable || h.AgeDays != 2 {
		t.Errorf("changed: %+v", h)
	}
	removed := SourceMetadata{Status: StatusCompleted, LastChangedAt: daysAgo(2), CheckResult: CheckRemovedUpstream}
	if h := ComputeSourceHealth(removed, 30, healthNow); h.State != HealthUpdateAvailable {
		t.Errorf("removed upstream: %+v", h)
	}
	// Verifying does not clear it: the origin still differs.
	verified := changed
	verified.LastVerifiedAt = strp(daysAgo(0))
	if h := ComputeSourceHealth(verified, 30, healthNow); h.State != HealthUpdateAvailable {
		t.Errorf("verified: %+v", h)
	}
	// A failed ingest is still an error, and an up-to-date check follows age.
	failed := changed
	failed.Status = StatusFailed
	if h := ComputeSourceHealth(failed, 30, healthNow); h.State != HealthError {
		t.Errorf("failed: %+v", h)
	}
	// A last check that could not read the origin is an error too, even on
	// a fresh source, and outranks the result it kept from before.
	checkFailed := changed
	checkFailed.CheckError = "listing repository files: HTTP 404 Not Found"
	if h := ComputeSourceHealth(checkFailed, 30, healthNow); h.State != HealthError {
		t.Errorf("check failed: %+v", h)
	}
	upToDate := SourceMetadata{Status: StatusCompleted, LastChangedAt: daysAgo(40), CheckResult: CheckUpToDate}
	if h := ComputeSourceHealth(upToDate, 30, healthNow); h.State != HealthStale {
		t.Errorf("up to date but old: %+v", h)
	}

	// Update available outranks stale; error outranks it.
	b := ComputeBaseHealth([]SourceMetadata{
		{Status: StatusCompleted, LastChangedAt: daysAgo(45)},
		changed,
	}, 30, false, healthNow)
	if b.Worst != HealthUpdateAvailable || b.Counts != (HealthCounts{Stale: 1, UpdateAvailable: 1}) || b.Counts.Total() != 2 {
		t.Errorf("base: %+v", b)
	}
	if (HealthCounts{UpdateAvailable: 1, Error: 1}).WorstState() != HealthError {
		t.Error("error should outrank update available")
	}
}
