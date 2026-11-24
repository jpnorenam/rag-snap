package basic

import (
	"fmt"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// The health text below is shared by direct and daemon mode, so the two
// cannot print a base's or a source's health differently.

// baseHealthText is a base's source health for `knowledge list`:
// "12/14 fresh, 1 aging, 1 stale". It is "-" for a base with no summary
// (subscribed or legacy) and "no sources" when no source has a state.
func baseHealthText(h *knowledge.BaseHealth) string {
	if h == nil {
		return "-"
	}
	total := h.Counts.Total()
	if total == 0 {
		return "no sources"
	}
	parts := []string{fmt.Sprintf("%d/%d fresh", h.Counts.Fresh, total)}
	for _, c := range []struct {
		n    int
		name string
	}{
		{h.Counts.Aging, knowledge.HealthAging},
		{h.Counts.Stale, knowledge.HealthStale},
		{h.Counts.UpdateAvailable, knowledge.HealthUpdateAvailable},
		{h.Counts.Error, knowledge.HealthError},
	} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, healthWords(c.name)))
		}
	}
	return strings.Join(parts, ", ")
}

// sourceHealthText is a source's health for `knowledge list --sources`:
// "aging (25d)", "error", or "-" when it has none.
func sourceHealthText(h *knowledge.SourceHealth) string {
	if h == nil {
		return "-"
	}
	if h.State == knowledge.HealthError {
		return h.State
	}
	return fmt.Sprintf("%s (%dd)", healthWords(h.State), h.AgeDays)
}

// healthWords spells a health state for people: "update_available" reads
// "update available".
func healthWords(state string) string {
	return strings.ReplaceAll(state, "_", " ")
}

// sourceHealthDetail is the Health line of `knowledge metadata`:
// "stale, 45 days old, due for review since 2026-10-09".
func sourceHealthDetail(h *knowledge.SourceHealth) string {
	if h.State == knowledge.HealthError {
		return "error (the last ingest failed)"
	}
	due := h.DueAt
	if len(due) >= len("2006-01-02") {
		due = due[:len("2006-01-02")]
	}
	when := "due for review on " + due
	if h.State == knowledge.HealthStale {
		when = "due for review since " + due
	}
	if h.State == knowledge.HealthUpdateAvailable {
		return fmt.Sprintf("update available (the origin changed; refresh to update), %s old", plural(h.AgeDays, "day"))
	}
	return fmt.Sprintf("%s, %s old, %s", h.State, plural(h.AgeDays, "day"), when)
}

// reviewText is the Review line of `knowledge metadata` for a base's
// interval: "every 30 days (default)" or "every 14 days (this base)".
func reviewText(days int, overridden bool) string {
	whose := "default"
	if overridden {
		whose = "this base"
	}
	return fmt.Sprintf("every %s (%s)", plural(days, "day"), whose)
}

func plural(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// fromAPIBaseHealth converts the daemon's view of a base's health.
func fromAPIBaseHealth(h *apiclient.BaseHealth) *knowledge.BaseHealth {
	if h == nil {
		return nil
	}
	return &knowledge.BaseHealth{
		ReviewIntervalDays: h.ReviewIntervalDays,
		IntervalOverridden: h.IntervalOverridden,
		Counts:             knowledge.HealthCounts(h.Counts),
		Worst:              h.Worst,
	}
}

// fromAPISourceHealth converts the daemon's view of a source's health.
func fromAPISourceHealth(h *apiclient.SourceHealth) *knowledge.SourceHealth {
	if h == nil {
		return nil
	}
	v := knowledge.SourceHealth(*h)
	return &v
}
