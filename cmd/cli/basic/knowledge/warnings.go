package knowledge

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// Which selected bases warrant a warning where they are used (chat, search,
// answer), and the line the CLI prints for each. The UI mirrors this rule in
// ui/lib/baseWarnings.ts; both test the same cases.

// BaseStatus is what the warning rule needs to know about one base, from the
// base listing in either mode.
type BaseStatus struct {
	// Name is the base name, without the index prefix.
	Name         string
	Legacy       bool
	Health       *BaseHealth
	Subscription *SubscriptionSummary
}

// BaseWarning is one selected base that needs a warning: a sync warning
// (SyncState set) for a subscribed base, or a health warning otherwise.
type BaseWarning struct {
	Name string
	// SyncState is "syncing" or "failed" for a sync warning, else "".
	SyncState string
	// SyncedAt is the last successful sync (DateFormat, UTC), or "".
	SyncedAt string
	// Total is the number of the base's sources with a health state.
	Total           int
	Stale           int
	UpdateAvailable int
	Error           int
}

// IsSync reports whether w is a sync warning.
func (w BaseWarning) IsSync() bool { return w.SyncState != "" }

// baseNameOf reads a selected name, which may be a base name or (in the
// direct chat session) its full index name.
func baseNameOf(selected string) string {
	if name, err := KnowledgeBaseNameFromIndex(selected); err == nil {
		return strings.ToLower(name)
	}
	return strings.ToLower(selected)
}

// BaseWarnings lists the selected bases that warrant a warning, in selection
// order. A subscribed base warns while syncing or after a failed sync; a
// custom base warns when any source is stale, has an update available or is
// in error. Fresh and aging sources, legacy bases and unknown names never warn.
func BaseWarnings(selected []string, bases []BaseStatus) []BaseWarning {
	byName := make(map[string]BaseStatus, len(bases))
	for _, b := range bases {
		byName[strings.ToLower(b.Name)] = b
	}
	var out []BaseWarning
	seen := map[string]bool{}
	for _, sel := range selected {
		key := baseNameOf(sel)
		b, ok := byName[key]
		if !ok || seen[key] || b.Legacy {
			continue
		}
		seen[key] = true
		if s := b.Subscription; s != nil {
			if s.State == SubscriptionSyncing || s.State == SubscriptionFailed {
				out = append(out, BaseWarning{Name: b.Name, SyncState: s.State, SyncedAt: s.SyncedAt})
			}
			continue
		}
		if b.Health == nil {
			continue
		}
		c := b.Health.Counts
		if c.Stale+c.UpdateAvailable+c.Error == 0 {
			continue
		}
		out = append(out, BaseWarning{
			Name: b.Name, Total: c.Total(),
			Stale: c.Stale, UpdateAvailable: c.UpdateAvailable, Error: c.Error,
		})
	}
	return out
}

// syncedOnText names the version a syncing or failed base still serves.
func syncedOnText(syncedAt string) string {
	t, err := time.Parse(DateFormat, syncedAt)
	if err != nil {
		return "no earlier version"
	}
	return "the version synced on " + t.Format("2 Jan 2006")
}

// WarningLine is the CLI's text for a warning, without the "Warning: " prefix.
func WarningLine(w BaseWarning) string {
	switch w.SyncState {
	case SubscriptionSyncing:
		return fmt.Sprintf("knowledge base '%s' is syncing; results come from %s until the update finishes", w.Name, syncedOnText(w.SyncedAt))
	case SubscriptionFailed:
		return fmt.Sprintf("the last sync of knowledge base '%s' failed; results come from %s", w.Name, syncedOnText(w.SyncedAt))
	}
	var parts []string
	if w.Stale > 0 {
		parts = append(parts, fmt.Sprintf("%d stale", w.Stale))
	}
	if w.UpdateAvailable > 0 {
		parts = append(parts, fmt.Sprintf("%d with an update available", w.UpdateAvailable))
	}
	if w.Error > 0 {
		parts = append(parts, fmt.Sprintf("%d failed to ingest", w.Error))
	}
	noun := "sources"
	if w.Total == 1 {
		noun = "source"
	}
	// "2 of 14 sources stale, 1 with an update available": the total goes with the
	// first count only.
	parts[0] = strings.Replace(parts[0], " ", fmt.Sprintf(" of %d %s ", w.Total, noun), 1)
	return fmt.Sprintf("knowledge base '%s': %s; review them with 'knowledge list %s --sources'", w.Name, strings.Join(parts, ", "), w.Name)
}

// BaseStatuses lists every base with what the warning rule needs, in direct
// mode: the listing (with subscriptions) and the source health summary.
func (c *OpenSearchClient) BaseStatuses(ctx context.Context, reviewDays int, now time.Time) ([]BaseStatus, error) {
	indexes, err := c.ListIndexes(ctx)
	if err != nil {
		return nil, err
	}
	health, err := c.SourceHealthByBase(ctx, indexes, reviewDays, now)
	if err != nil {
		return nil, err
	}
	out := make([]BaseStatus, 0, len(indexes))
	for _, idx := range indexes {
		name, err := KnowledgeBaseNameFromIndex(idx.Name)
		if err != nil {
			continue
		}
		s := BaseStatus{Name: name, Legacy: idx.Legacy, Subscription: idx.Subscription}
		if h, ok := health[idx.Name]; ok {
			s.Health = &h
		}
		out = append(out, s)
	}
	return out, nil
}

// BaseStatusesFromAPI maps the daemon's knowledge listing.
func BaseStatusesFromAPI(bases []apiclient.KnowledgeBase) []BaseStatus {
	out := make([]BaseStatus, 0, len(bases))
	for _, b := range bases {
		s := BaseStatus{Name: b.Name, Legacy: b.Legacy}
		if b.Subscription != nil {
			s.Subscription = &SubscriptionSummary{State: b.Subscription.State, SyncedAt: b.Subscription.SyncedAt, SyncedModifiedAt: b.Subscription.SyncedModifiedAt}
		}
		if h := b.SourceHealth; h != nil {
			s.Health = &BaseHealth{ReviewIntervalDays: h.ReviewIntervalDays, IntervalOverridden: h.IntervalOverridden, Counts: HealthCounts(h.Counts), Worst: h.Worst}
		}
		out = append(out, s)
	}
	return out
}

// PrintBaseWarnings prints a "Warning:" line per selected base that warrants
// one. Warnings never block: when the listing could not be read (err), it
// prints nothing, or one note with debug.
func PrintBaseWarnings(w io.Writer, statuses []BaseStatus, err error, selected []string, debug bool) {
	if err != nil {
		if debug {
			_, _ = fmt.Fprintf(w, "Debug: knowledge base warnings skipped: %v\n", err)
		}
		return
	}
	for _, bw := range BaseWarnings(selected, statuses) {
		_, _ = fmt.Fprintf(w, "Warning: %s\n", WarningLine(bw))
	}
}

// StatusFetcher reads the base listing the warnings need, from the daemon or
// from OpenSearch directly.
type StatusFetcher func(ctx context.Context) ([]BaseStatus, error)

// DaemonStatuses reads the listing through ragd.
func DaemonStatuses(dc *apiclient.Client) StatusFetcher {
	return func(ctx context.Context) ([]BaseStatus, error) {
		bases, err := dc.ListKnowledge(ctx)
		if err != nil {
			return nil, err
		}
		return BaseStatusesFromAPI(bases), nil
	}
}

// DirectStatuses reads the listing from OpenSearch, judging staleness by the
// default review interval reviewDays (per-base overrides still apply).
func DirectStatuses(c *OpenSearchClient, reviewDays int) StatusFetcher {
	return func(ctx context.Context) ([]BaseStatus, error) {
		return c.BaseStatuses(ctx, reviewDays, time.Now())
	}
}

// WarnAboutBases fetches the listing and prints a warning line per selected
// base that warrants one. A nil fetcher or an empty selection prints nothing
// and reads nothing.
func WarnAboutBases(ctx context.Context, w io.Writer, fetch StatusFetcher, selected []string, debug bool) {
	if fetch == nil || len(selected) == 0 {
		return
	}
	statuses, err := fetch(ctx)
	PrintBaseWarnings(w, statuses, err, selected, debug)
}
