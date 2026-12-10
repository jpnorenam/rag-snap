package knowledge

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/config"
	"github.com/jpnorenam/rag-snap/pkg/storage"
)

// Health states of a source in a custom (non-subscribed) knowledge base,
// from best to worst. A source still being ingested has none.
const (
	HealthFresh = "fresh"
	HealthAging = "aging"
	HealthStale = "stale"
	// HealthUpdateAvailable: the last check found the origin changed or the
	// file gone upstream; it holds until the source is refreshed, whatever
	// its age.
	HealthUpdateAvailable = "update_available"
	HealthError           = "error"
)

// healthOrder ranks the states for the worst-state summary.
var healthOrder = map[string]int{HealthFresh: 0, HealthAging: 1, HealthStale: 2, HealthUpdateAvailable: 3, HealthError: 4}

// agingFraction is the share of the review interval after which a source is
// aging: the last quarter of the interval is the warning period.
const agingFraction = 0.75

// SourceHealth is a source's health state, how old its content is and when it
// becomes due for review.
type SourceHealth struct {
	State   string `json:"state"`
	AgeDays int    `json:"age_days"`
	// DueAt is when the source passes its review interval, UTC in DateFormat.
	DueAt string `json:"due_at"`
}

// HealthCounts is the number of a base's sources in each state.
type HealthCounts struct {
	Fresh           int `json:"fresh"`
	Aging           int `json:"aging"`
	Stale           int `json:"stale"`
	UpdateAvailable int `json:"update_available"`
	Error           int `json:"error"`
}

// Total is the number of sources that have a health state.
func (c HealthCounts) Total() int { return c.Fresh + c.Aging + c.Stale + c.UpdateAvailable + c.Error }

// BaseHealth summarizes a custom base's source health.
type BaseHealth struct {
	ReviewIntervalDays int `json:"review_interval_days"`
	// IntervalOverridden reports whether the interval is the base's own
	// rather than the knowledge.review.days default.
	IntervalOverridden bool         `json:"interval_overridden"`
	Counts             HealthCounts `json:"counts"`
	// Worst is the worst state among the sources, or "" when none has one.
	Worst string `json:"worst,omitempty"`
	// AutoCheckHours is how often ragd checks the base's web pages and
	// repositories automatically (knowledge.check.hours); 0 when it does not.
	// Set by ragd's views only.
	AutoCheckHours int `json:"auto_check_hours"`
}

// healthReference is the time a source's age is measured from: the later of
// its last change and its last verification, else its ingest time. ok is
// false when the record carries none of them.
func healthReference(m SourceMetadata) (time.Time, bool) {
	var ref time.Time
	for _, s := range []string{m.LastChangedAt, deref(m.LastVerifiedAt)} {
		if t, err := time.Parse(DateFormat, s); err == nil && t.After(ref) {
			ref = t
		}
	}
	if ref.IsZero() {
		t, err := time.Parse(DateFormat, m.IngestedAt)
		if err != nil {
			return time.Time{}, false
		}
		ref = t
	}
	return ref, true
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ComputeSourceHealth returns a source's health against a review interval in
// days, or nil for a source still being ingested (or one with no times
// recorded). Ages are whole days, rounded down: with 30 days a source is
// fresh up to 22 days, aging from 23 to 30 and stale from 31.
func ComputeSourceHealth(m SourceMetadata, intervalDays int, now time.Time) *SourceHealth {
	if m.Status == StatusProcessing {
		return nil
	}
	ref, ok := healthReference(m)
	if !ok {
		return nil
	}
	age := int(now.UTC().Sub(ref).Hours() / 24)
	if age < 0 {
		age = 0
	}
	var state string
	switch {
	case m.Status == StatusFailed, m.CheckError != "":
		// A failed ingest, or a last check or refresh that could not read
		// the origin: either needs the user's attention before its age does.
		state = HealthError
	case m.HasUpdate():
		state = HealthUpdateAvailable
	default:
		state = stateForAge(age, intervalDays)
	}
	return &SourceHealth{
		State:   state,
		AgeDays: age,
		DueAt:   ref.AddDate(0, 0, intervalDays).UTC().Format(DateFormat),
	}
}

// stateForAge is the state of a completed source age days old: aging past
// 75% of the interval, stale past all of it.
func stateForAge(age, intervalDays int) string {
	switch {
	case age > intervalDays:
		return HealthStale
	case float64(age) > agingFraction*float64(intervalDays):
		return HealthAging
	default:
		return HealthFresh
	}
}

// Add counts one source's state.
func (c *HealthCounts) Add(state string) {
	switch state {
	case HealthFresh:
		c.Fresh++
	case HealthAging:
		c.Aging++
	case HealthStale:
		c.Stale++
	case HealthUpdateAvailable:
		c.UpdateAvailable++
	case HealthError:
		c.Error++
	}
}

// WorstState is the worst state with a non-zero count, or "" when none.
func (c HealthCounts) WorstState() string {
	worst := ""
	for state, n := range map[string]int{HealthFresh: c.Fresh, HealthAging: c.Aging, HealthStale: c.Stale, HealthUpdateAvailable: c.UpdateAvailable, HealthError: c.Error} {
		if n > 0 && (worst == "" || healthOrder[state] > healthOrder[worst]) {
			worst = state
		}
	}
	return worst
}

// ComputeBaseHealth summarizes the health of a base's sources.
func ComputeBaseHealth(sources []SourceMetadata, intervalDays int, overridden bool, now time.Time) BaseHealth {
	b := BaseHealth{ReviewIntervalDays: intervalDays, IntervalOverridden: overridden}
	for _, s := range sources {
		if h := ComputeSourceHealth(s, intervalDays, now); h != nil {
			b.Counts.Add(h.State)
		}
	}
	b.Worst = b.Counts.WorstState()
	return b
}

// ConfReviewDays is the default review interval in days for custom bases.
const ConfReviewDays = "knowledge.review.days"

// Review interval bounds and default, in days.
const (
	DefaultReviewDays = 30
	MinReviewDays     = 1
	MaxReviewDays     = 3650
)

// ValidateReviewDays checks a review interval is within the allowed range.
func ValidateReviewDays(days int) error {
	if days < MinReviewDays || days > MaxReviewDays {
		return fmt.Errorf("review interval must be a whole number of days from %d to %d, got %d", MinReviewDays, MaxReviewDays, days)
	}
	return nil
}

// ParseReviewDays reads a review interval from config text. Empty text is the
// default; anything else that is not a valid interval is an error.
func ParseReviewDays(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultReviewDays, nil
	}
	days, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a whole number of days from %d to %d, got %q", ConfReviewDays, MinReviewDays, MaxReviewDays, raw)
	}
	if err := ValidateReviewDays(days); err != nil {
		return 0, fmt.Errorf("%s: %w", ConfReviewDays, err)
	}
	return days, nil
}

// reviewDaysWarned remembers which invalid values were already reported, so
// the daemon warns once per bad value rather than on every request.
var reviewDaysWarned sync.Map

// ReviewDays is the configured default review interval. It is read on every
// call so a change applies without restarting the daemon. An invalid value
// falls back to DefaultReviewDays with one warning on stderr: a bad setting
// must not break listing knowledge bases.
func ReviewDays(cfg storage.Config) int {
	raw, _ := config.GetString(cfg, ConfReviewDays)
	days, err := ParseReviewDays(raw)
	if err != nil {
		if _, seen := reviewDaysWarned.LoadOrStore(raw, true); !seen {
			fmt.Fprintf(os.Stderr, "Warning: %v; using %d days\n", err, DefaultReviewDays)
		}
		return DefaultReviewDays
	}
	return days
}
