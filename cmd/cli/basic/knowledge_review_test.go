package basic

import (
	"context"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

type fakeReview struct {
	missing  map[string]bool
	days     int
	own      bool
	tracked  bool
	verified []string
	set      []*int
}

func (f *fakeReview) verify(_ context.Context, _, id string) (*knowledge.SourceHealth, error) {
	if f.missing[id] {
		return nil, knowledge.ErrSourceNotFound
	}
	f.verified = append(f.verified, id)
	return &knowledge.SourceHealth{State: "fresh", DueAt: "2026-12-23 10:00:00"}, nil
}

func (f *fakeReview) interval(context.Context, string) (days int, own, tracked bool, err error) {
	return f.days, f.own, f.tracked, nil
}

func (f *fakeReview) setInterval(_ context.Context, _ string, days *int) error {
	f.set = append(f.set, days)
	if days == nil {
		f.days, f.own = 30, false
	} else {
		f.days, f.own = *days, true
	}
	return nil
}

func TestRunVerifyReportsEachSource(t *testing.T) {
	f := &fakeReview{tracked: true}
	out := captureStdout(t, func() {
		if err := runVerify(context.Background(), f, "docs", []string{"a.pdf", "b.pdf"}); err != nil {
			t.Errorf("err = %v", err)
		}
	})
	if len(f.verified) != 2 || !strings.Contains(out, "Verified 'a.pdf' in 'docs': fresh, next review due 2026-12-23.") {
		t.Errorf("verified %v, output:\n%s", f.verified, out)
	}
}

func TestRunVerifyPartialFailure(t *testing.T) {
	f := &fakeReview{missing: map[string]bool{"gone.pdf": true}}
	var err error
	out := captureStdout(t, func() { err = runVerify(context.Background(), f, "docs", []string{"a.pdf", "gone.pdf", "b.pdf"}) })
	if err == nil || !strings.Contains(err.Error(), "1 of 3") {
		t.Errorf("err = %v, want a 1 of 3 failure", err)
	}
	if len(f.verified) != 2 || !strings.Contains(out, "Could not verify 'gone.pdf'") {
		t.Errorf("verified %v, output:\n%s", f.verified, out)
	}
}

func TestParseIntervalArgs(t *testing.T) {
	if d, err := parseIntervalArgs([]string{"docs"}, false); d != nil || err != nil {
		t.Errorf("show: %v, %v", d, err)
	}
	if d, err := parseIntervalArgs([]string{"docs", "14"}, false); err != nil || *d != 14 {
		t.Errorf("14: %v, %v", d, err)
	}
	for _, bad := range []string{"0", "3651", "two"} {
		if _, err := parseIntervalArgs([]string{"docs", bad}, false); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := parseIntervalArgs([]string{"docs", "14"}, true); err == nil {
		t.Error("<days> with --clear accepted")
	}
}

func TestRunReviewInterval(t *testing.T) {
	f := &fakeReview{days: 30, tracked: true}
	fourteen := 14
	out := captureStdout(t, func() { _ = runReviewInterval(context.Background(), f, "pricing", &fourteen, true) })
	if !strings.Contains(out, "Review interval for 'pricing': every 14 days (this base)") {
		t.Errorf("set: %s", out)
	}
	out = captureStdout(t, func() { _ = runReviewInterval(context.Background(), f, "pricing", nil, true) })
	if len(f.set) != 2 || f.set[1] != nil || !strings.Contains(out, "every 30 days (default)") {
		t.Errorf("clear: set %v, output %s", f.set, out)
	}
	out = captureStdout(t, func() { _ = runReviewInterval(context.Background(), f, "pricing", nil, false) })
	if len(f.set) != 2 || !strings.Contains(out, "every 30 days (default)") {
		t.Errorf("show mode changed the interval: %v", f.set)
	}
	sub := &fakeReview{}
	out = captureStdout(t, func() { _ = runReviewInterval(context.Background(), sub, "lxd", nil, false) })
	if !strings.Contains(out, "subscribed from Google Drive") {
		t.Errorf("subscribed: %s", out)
	}
}
