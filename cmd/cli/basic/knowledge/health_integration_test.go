//go:build integration

package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"
)

// TestIntegrationSourceHealth covers the per-base review interval and
// verifying a source against a real OpenSearch.
func TestIntegrationSourceHealth(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-health-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, alias); err != nil {
		t.Fatal(err)
	}
	gen, err := c.ResolveGeneration(ctx, alias)
	if err != nil || gen == "" {
		t.Fatalf("resolving generation: %q, %v", gen, err)
	}
	t.Cleanup(func() {
		_ = c.SetReadOnly(ctx, alias, false)
		_, _ = c.deleteGenerationRecords(ctx, []string{gen})
		rawRequest(t, c, http.MethodDelete, "/"+gen, "")
	})

	// A source that last changed 45 days ago: stale against 30 days.
	old := time.Now().UTC().AddDate(0, 0, -45).Format(DateFormat)
	if err := c.IndexSourceMetadata(ctx, SourceMetadata{
		KB: kb, Generation: gen, IndexName: alias, SourceID: "pricing.pdf", Status: StatusCompleted,
		Origin: Origin{Kind: OriginUpload, Location: "pricing.pdf"}, IngestedAt: old, UpdatedAt: old,
		LastCheckedAt: old, LastChangedAt: old,
	}); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	// Interval: default, then an override that survives a label update, then cleared.
	if days, own, err := c.ReviewInterval(ctx, alias, 30); err != nil || days != 30 || own {
		t.Fatalf("default interval = %d, %v, %v", days, own, err)
	}
	fourteen := 14
	if err := c.SetReviewInterval(ctx, alias, &fourteen); err != nil {
		t.Fatalf("setting the interval: %v", err)
	}
	if err := c.SetDefaultLabel(ctx, alias, LabelUpstream); err != nil {
		t.Fatal(err)
	}
	if days, own, err := c.ReviewInterval(ctx, alias, 30); err != nil || days != 14 || !own {
		t.Fatalf("interval after a label update = %d, %v, %v", days, own, err)
	}
	zero := 0
	if err := c.SetReviewInterval(ctx, alias, &zero); err == nil {
		t.Fatal("an interval of 0 was accepted")
	}
	if err := c.SetReviewInterval(ctx, alias, nil); err != nil {
		t.Fatalf("clearing the interval: %v", err)
	}
	if days, own, _ := c.ReviewInterval(ctx, alias, 30); days != 30 || own {
		t.Fatalf("interval after clearing = %d, %v", days, own)
	}
	if label, stored, _ := c.GetDefaultLabel(ctx, alias); label != LabelUpstream || !stored {
		t.Fatalf("clearing the interval lost the default label: %q, %v", label, stored)
	}

	// Verify: stale becomes fresh, verified_by stays empty, the record keeps the time.
	meta, err := c.GetSourceMetadata(ctx, alias, "pricing.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if h := ComputeSourceHealth(*meta, 30, time.Now()); h.State != HealthStale {
		t.Fatalf("before verifying: %+v", h)
	}
	verified, err := c.VerifySource(ctx, alias, "pricing.pdf", time.Now())
	if err != nil {
		t.Fatalf("verifying: %v", err)
	}
	// Visible to a listing at once, without a manual refresh.
	listed, err := c.ListSourceMetadata(ctx, alias)
	if err != nil || len(listed) != 1 || listed[0].LastVerifiedAt == nil {
		t.Fatalf("listing right after verifying: %+v, %v", listed, err)
	}
	stored, err := c.GetSourceMetadata(ctx, alias, "pricing.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastVerifiedAt == nil || *stored.LastVerifiedAt != *verified.LastVerifiedAt || stored.VerifiedBy != "" {
		t.Fatalf("stored verification = %v, %q", stored.LastVerifiedAt, stored.VerifiedBy)
	}
	if h := ComputeSourceHealth(*stored, 30, time.Now()); h.State != HealthFresh || h.AgeDays != 0 {
		t.Fatalf("after verifying: %+v", h)
	}
	if stored.LastChangedAt != old {
		t.Fatalf("verifying changed last_changed_at to %q", stored.LastChangedAt)
	}

	// Unknown sources and read-only bases are refused.
	if _, err := c.VerifySource(ctx, alias, "missing.pdf", time.Now()); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("verifying a missing source: %v", err)
	}
	// Sources from a web page or a repository are confirmed by a check of
	// their origin, never by hand.
	for id, origin := range map[string]Origin{
		"page":           {Kind: OriginURL, Location: "https://example.com/"},
		"repo:README.md": {Kind: OriginGitHub, Location: "o/r:README.md"},
	} {
		if err := c.IndexSourceMetadata(ctx, SourceMetadata{
			KB: kb, Generation: gen, IndexName: alias, SourceID: id, Status: StatusCompleted,
			Origin: origin, IngestedAt: old, UpdatedAt: old, LastCheckedAt: old, LastChangedAt: old,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.VerifySource(ctx, alias, id, time.Now()); !errors.Is(err, ErrVerifyRefreshable) {
			t.Fatalf("verifying %s (%s): %v", id, origin.Kind, err)
		}
	}
	if err := c.SetReadOnly(ctx, alias, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerifySource(ctx, alias, "pricing.pdf", time.Now()); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("verifying in a read-only base: %v", err)
	}
	if err := c.SetReviewInterval(ctx, alias, &fourteen); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("setting the interval of a read-only base: %v", err)
	}
}

// TestIntegrationSourceHealthByBase checks the per-base summary of a mixed
// base, and times the summary over every base on the cluster (read-only).
func TestIntegrationSourceHealthByBase(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-healthlist-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, alias); err != nil {
		t.Fatal(err)
	}
	gen, err := c.ResolveGeneration(ctx, alias)
	if err != nil || gen == "" {
		t.Fatalf("resolving generation: %q, %v", gen, err)
	}
	t.Cleanup(func() {
		_, _ = c.deleteGenerationRecords(ctx, []string{gen})
		rawRequest(t, c, http.MethodDelete, "/"+gen, "")
	})

	at := func(days int) string { return time.Now().UTC().AddDate(0, 0, -days).Format(DateFormat) }
	add := func(id, status string, age int) {
		t.Helper()
		if err := c.IndexSourceMetadata(ctx, SourceMetadata{
			KB: kb, Generation: gen, IndexName: alias, SourceID: id, Status: status,
			Origin: Origin{Kind: OriginUpload, Location: id}, IngestedAt: at(age), UpdatedAt: at(age),
			LastCheckedAt: at(age), LastChangedAt: at(age),
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("fresh-1", StatusCompleted, 1)
	add("fresh-2", StatusCompleted, 2)
	add("aging", StatusCompleted, 25)
	add("stale", StatusCompleted, 45)
	add("broken", StatusFailed, 1)
	add("busy", StatusProcessing, 1)
	add("changed", StatusCompleted, 1)
	add("unreadable", StatusCompleted, 1)
	if err := c.EnsureCheckMapping(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.updateSourceFields(ctx, gen, "changed", map[string]any{"check_result": CheckUpdateAvailable}); err != nil {
		t.Fatal(err)
	}
	// A failed check keeps its earlier result but is an error.
	if err := c.updateSourceFields(ctx, gen, "unreadable", map[string]any{
		"check_result": CheckUpdateAvailable, "check_error": "listing repository files: HTTP 404 Not Found",
	}); err != nil {
		t.Fatal(err)
	}
	ten := 10
	if err := c.SetReviewInterval(ctx, alias, &ten); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	start := time.Now()
	bases, err := c.ListIndexes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	listed := time.Since(start)
	start = time.Now()
	health, err := c.SourceHealthByBase(ctx, bases, 30, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d bases: list %v, source health %v added", len(bases), listed, time.Since(start))

	// With a 10-day interval: fresh-1 and fresh-2 fresh, aging (25 days) and
	// stale (45 days) both stale, broken and unreadable error, changed update
	// available, busy not counted.
	got, ok := health[alias]
	want := BaseHealth{ReviewIntervalDays: 10, IntervalOverridden: true,
		Counts: HealthCounts{Fresh: 2, Stale: 2, UpdateAvailable: 1, Error: 2}, Worst: HealthError}
	if !ok || got != want {
		t.Fatalf("health = %+v (found %v), want %+v", got, ok, want)
	}
	// The aggregation must agree with the Go rule on every base.
	for _, b := range bases {
		sum, has := health[b.Name]
		if !has {
			continue
		}
		records, err := c.ListSourceMetadata(ctx, b.Name)
		if err != nil {
			t.Fatal(err)
		}
		if direct := ComputeBaseHealth(records, sum.ReviewIntervalDays, sum.IntervalOverridden, time.Now()); direct != sum {
			t.Errorf("%s: aggregation %+v, rule over records %+v", b.Name, sum, direct)
		}
	}
	for _, b := range bases {
		if _, has := health[b.Name]; has && (b.Subscription != nil || b.Legacy) {
			t.Errorf("%s is subscribed or legacy but has a health summary", b.Name)
		}
	}

	// The warning listing carries the same summary under the base name, so
	// the base warns with its stale, update-available and failed counts.
	statuses, err := c.BaseStatuses(ctx, 30, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	warns := BaseWarnings([]string{alias}, statuses)
	wantWarn := []BaseWarning{{Name: kb, Total: 7, Stale: 2, UpdateAvailable: 1, Error: 2}}
	if !reflect.DeepEqual(warns, wantWarn) {
		t.Errorf("warnings = %+v, want %+v", warns, wantWarn)
	}
}
