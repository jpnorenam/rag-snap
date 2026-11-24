package basic

import (
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

func TestBaseHealthText(t *testing.T) {
	for _, tc := range []struct {
		h    *knowledge.BaseHealth
		want string
	}{
		{nil, "-"},
		{&knowledge.BaseHealth{}, "no sources"},
		{&knowledge.BaseHealth{Counts: knowledge.HealthCounts{Fresh: 14}}, "14/14 fresh"},
		{&knowledge.BaseHealth{Counts: knowledge.HealthCounts{Fresh: 12, Aging: 1, Stale: 1}}, "12/14 fresh, 1 aging, 1 stale"},
		{&knowledge.BaseHealth{Counts: knowledge.HealthCounts{Error: 2}}, "0/2 fresh, 2 error"},
	} {
		if got := baseHealthText(tc.h); got != tc.want {
			t.Errorf("baseHealthText(%+v) = %q, want %q", tc.h, got, tc.want)
		}
	}
}

func TestSourceHealthText(t *testing.T) {
	if got := sourceHealthText(nil); got != "-" {
		t.Errorf("nil: %q", got)
	}
	if got := sourceHealthText(&knowledge.SourceHealth{State: "aging", AgeDays: 25}); got != "aging (25d)" {
		t.Errorf("aging: %q", got)
	}
	if got := sourceHealthText(&knowledge.SourceHealth{State: "error", AgeDays: 3}); got != "error" {
		t.Errorf("error: %q", got)
	}
	if got := sourceHealthDetail(&knowledge.SourceHealth{State: "stale", AgeDays: 45, DueAt: "2026-10-09 08:00:00"}); got != "stale, 45 days old, due for review since 2026-10-09" {
		t.Errorf("stale detail: %q", got)
	}
	if got := sourceHealthDetail(&knowledge.SourceHealth{State: "fresh", AgeDays: 1, DueAt: "2026-12-22 08:00:00"}); got != "fresh, 1 day old, due for review on 2026-12-22" {
		t.Errorf("fresh detail: %q", got)
	}
	if got := reviewText(14, true); got != "every 14 days (this base)" {
		t.Errorf("reviewText: %q", got)
	}
}

// TestHealthIsPrintedTheSameInBothModes feeds the daemon's view through the
// converters and checks the printed list row matches the direct one.
func TestHealthIsPrintedTheSameInBothModes(t *testing.T) {
	direct := &knowledge.BaseHealth{ReviewIntervalDays: 30, Counts: knowledge.HealthCounts{Fresh: 12, Aging: 1, Stale: 1}, Worst: "stale"}
	daemon := fromAPIBaseHealth(&apiclient.BaseHealth{ReviewIntervalDays: 30, Counts: apiclient.HealthCounts{Fresh: 12, Aging: 1, Stale: 1}, Worst: "stale"})
	row := func(h *knowledge.BaseHealth) string {
		return captureStdout(t, func() {
			printBaseList([]baseListRow{{Name: "docs", Health: "green", Status: "open", Docs: "40", Size: "2mb", SourceHealth: h}})
		})
	}
	a, b := row(direct), row(daemon)
	if a != b || !strings.Contains(a, "SOURCES") || !strings.Contains(a, "12/14 fresh, 1 aging, 1 stale") {
		t.Errorf("direct:\n%s\ndaemon:\n%s", a, b)
	}
	if got := fromAPISourceHealth(&apiclient.SourceHealth{State: "aging", AgeDays: 25, DueAt: "x"}); *got != (knowledge.SourceHealth{State: "aging", AgeDays: 25, DueAt: "x"}) {
		t.Errorf("source health conversion: %+v", got)
	}
}

func TestPrintSourceRecordHealth(t *testing.T) {
	out := captureStdout(t, func() {
		printSourceRecord("sales", sourceRecordView{
			SourceID: "sku-book", OriginKind: "upload", OriginLocation: "sku-book.pdf",
			Health:           &knowledge.SourceHealth{State: "stale", AgeDays: 45, DueAt: "2026-10-09 08:00:00"},
			BaseIntervalDays: 14, BaseIntervalOwn: true,
		})
	})
	for _, line := range []string{
		"Review:         every 14 days (this base)\n",
		"Health:         stale, 45 days old, due for review since 2026-10-09\n",
	} {
		if !strings.Contains(out, line) {
			t.Errorf("output lacks %q:\n%s", line, out)
		}
	}
	none := captureStdout(t, func() { printSourceRecord("lxd", sourceRecordView{SourceID: "a"}) })
	if strings.Contains(none, "Health:") {
		t.Errorf("a source without health printed a Health line:\n%s", none)
	}
}

func TestHealthTextUpdateAvailable(t *testing.T) {
	if got := baseHealthText(&knowledge.BaseHealth{Counts: knowledge.HealthCounts{Fresh: 3, UpdateAvailable: 2}}); got != "3/5 fresh, 2 update available" {
		t.Errorf("base: %q", got)
	}
	h := &knowledge.SourceHealth{State: knowledge.HealthUpdateAvailable, AgeDays: 2}
	if got := sourceHealthText(h); got != "update available (2d)" {
		t.Errorf("source: %q", got)
	}
	if got := sourceHealthDetail(h); !strings.Contains(got, "refresh to update") {
		t.Errorf("detail: %q", got)
	}
}
