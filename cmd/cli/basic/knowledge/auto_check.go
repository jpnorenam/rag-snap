package knowledge

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/config"
	"github.com/jpnorenam/rag-snap/pkg/storage"
)

// ConfCheckHours is how often ragd checks sources automatically, in hours; 0
// turns automatic checks off.
const ConfCheckHours = "knowledge.check.hours"

// Automatic check interval default and upper bound, in hours.
const (
	DefaultCheckHours = 24
	MaxCheckHours     = 8760
)

// ParseCheckHours reads the automatic check interval from config text. Empty
// text is the default; anything else that is not a whole number of hours from
// 0 to MaxCheckHours is an error.
func ParseCheckHours(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultCheckHours, nil
	}
	hours, err := strconv.Atoi(raw)
	if err != nil || hours < 0 || hours > MaxCheckHours {
		return 0, fmt.Errorf("%s must be a whole number of hours from 0 (off) to %d, got %q", ConfCheckHours, MaxCheckHours, raw)
	}
	return hours, nil
}

// checkHoursWarned remembers which invalid values were already reported.
var checkHoursWarned sync.Map

// CheckHours is the configured automatic check interval, read on every call
// so a change applies without restarting the daemon. An invalid value falls
// back to DefaultCheckHours with one warning on stderr.
func CheckHours(cfg storage.Config) int {
	raw, _ := config.GetString(cfg, ConfCheckHours)
	hours, err := ParseCheckHours(raw)
	if err != nil {
		if _, seen := checkHoursWarned.LoadOrStore(raw, true); !seen {
			fmt.Fprintf(os.Stderr, "Warning: %v; using %d hours\n", err, DefaultCheckHours)
		}
		return DefaultCheckHours
	}
	return hours
}

// lastRead is when a record was last read from its origin: its last check
// (successful or not), else when it was last listed or fetched (ingest). The
// zero time when neither parses, so the record counts as never read.
func lastRead(checkAt, lastCheckedAt string) time.Time {
	for _, s := range []string{checkAt, lastCheckedAt} {
		if s == "" {
			continue
		}
		if t, err := time.ParseInLocation(DateFormat, s, time.UTC); err == nil {
			return t
		}
	}
	return time.Time{}
}

// OldestOriginRead is the oldest last read among a base's web pages,
// repository files and repository ingests; ok is false when the base has
// none of them (only uploaded files), so there is nothing to check.
func OldestOriginRead(sources []SourceMetadata, groups []RepoGroup) (oldest time.Time, ok bool) {
	note := func(t time.Time) {
		if !ok || t.Before(oldest) {
			oldest, ok = t, true
		}
	}
	for _, s := range sources {
		switch s.Origin.Kind {
		case OriginURL, OriginGitHub, OriginGitea:
			note(lastRead(s.CheckAt, s.LastCheckedAt))
		}
	}
	for _, g := range groups {
		note(lastRead(g.CheckAt, g.LastCheckedAt))
	}
	return oldest, ok
}

// CheckDue reports whether a base needs an automatic check: it has web pages
// or repositories, and one of them was last read longer than interval ago.
func (c *OpenSearchClient) CheckDue(ctx context.Context, index string, interval time.Duration, now time.Time) (bool, error) {
	if err := c.refresh(ctx, sourcesIndexName); err != nil {
		return false, fmt.Errorf("refreshing the sources index: %w", err)
	}
	sources, err := c.ListSourceMetadata(ctx, index)
	if err != nil {
		return false, fmt.Errorf("listing sources: %w", err)
	}
	groups, err := c.ListRepoGroups(ctx, index)
	if err != nil {
		return false, fmt.Errorf("listing repository ingests: %w", err)
	}
	oldest, ok := OldestOriginRead(sources, groups)
	return ok && now.Sub(oldest) >= interval, nil
}

// SubscriptionCheckDue reports whether a Drive subscription needs an
// automatic check: it was never checked, or last checked interval ago or more.
func SubscriptionCheckDue(sub Subscription, interval time.Duration, now time.Time) bool {
	t := lastRead("", sub.LastCheckedAt)
	return t.IsZero() || now.Sub(t) >= interval
}
