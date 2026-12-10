package knowledge

import (
	"testing"
	"time"
)

func TestParseCheckHours(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{{"", DefaultCheckHours}, {" 6 ", 6}, {"0", 0}, {"8760", 8760}} {
		if got, err := ParseCheckHours(tc.raw); err != nil || got != tc.want {
			t.Errorf("ParseCheckHours(%q) = %d, %v; want %d", tc.raw, got, err, tc.want)
		}
	}
	for _, raw := range []string{"-1", "8761", "1.5", "daily"} {
		if _, err := ParseCheckHours(raw); err == nil {
			t.Errorf("ParseCheckHours(%q) accepted", raw)
		}
	}
}

func TestOldestOriginRead(t *testing.T) {
	at := func(h int) string { return time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC).Format(DateFormat) }
	page := SourceMetadata{SourceID: "page", Origin: Origin{Kind: OriginURL}, LastCheckedAt: at(1), CheckAt: at(9)}
	file := SourceMetadata{SourceID: "f", Origin: Origin{Kind: OriginGitHub}, LastCheckedAt: at(5)}
	upload := SourceMetadata{SourceID: "u", Origin: Origin{Kind: OriginUpload}, LastCheckedAt: at(0)}

	// Uploads only: nothing to check.
	if _, ok := OldestOriginRead([]SourceMetadata{upload}, nil); ok {
		t.Error("a base of uploads has an origin to read")
	}
	// The check time wins over the ingest time; uploads are ignored.
	got, ok := OldestOriginRead([]SourceMetadata{page, file, upload}, nil)
	if !ok || got.Hour() != 5 {
		t.Errorf("oldest = %v, %v; want 05:00", got, ok)
	}
	// A repository ingest counts, and one never read is the oldest.
	got, ok = OldestOriginRead([]SourceMetadata{page}, []RepoGroup{{GroupID: "g"}})
	if !ok || !got.IsZero() {
		t.Errorf("never-read ingest: %v, %v", got, ok)
	}
}

func TestSubscriptionCheckDue(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	if !SubscriptionCheckDue(Subscription{}, 24*time.Hour, now) {
		t.Error("a never-checked subscription is not due")
	}
	recent := Subscription{LastCheckedAt: now.Add(-2 * time.Hour).Format(DateFormat)}
	if SubscriptionCheckDue(recent, 24*time.Hour, now) {
		t.Error("a subscription checked 2 hours ago is due")
	}
	old := Subscription{LastCheckedAt: now.Add(-25 * time.Hour).Format(DateFormat)}
	if !SubscriptionCheckDue(old, 24*time.Hour, now) {
		t.Error("a subscription checked 25 hours ago is not due")
	}
}
