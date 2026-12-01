package knowledge

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// metaReviewDays is the generation _meta key holding a base's own review
// interval, beside its default label. Absent means the configured default.
const metaReviewDays = "review_interval_days"

// reviewDaysFromMeta reads a base's own interval from its _meta, or 0 when it
// has none (or a value that is not a valid interval).
func reviewDaysFromMeta(meta map[string]any) int {
	// JSON numbers decode as float64.
	v, ok := meta[metaReviewDays].(float64)
	if !ok {
		return 0
	}
	days := int(v)
	if float64(days) != v || ValidateReviewDays(days) != nil {
		return 0
	}
	return days
}

// ResolveReviewDays is the interval a base's sources are judged against: its
// own when set, else the default. overridden reports which.
func ResolveReviewDays(meta map[string]any, defaultDays int) (days int, overridden bool) {
	if own := reviewDaysFromMeta(meta); own > 0 {
		return own, true
	}
	return defaultDays, false
}

// SetReviewInterval stores days as the base's own review interval, or clears
// it when days is nil so the base falls back to knowledge.review.days. Legacy
// and read-only bases are refused.
func (c *OpenSearchClient) SetReviewInterval(ctx context.Context, indexName string, days *int) error {
	var value any
	if days != nil {
		if err := ValidateReviewDays(*days); err != nil {
			return err
		}
		value = *days
	}
	if err := c.RefuseLegacy(ctx, indexName); err != nil {
		return err
	}
	if err := c.CheckWritable(ctx, indexName); err != nil {
		return err
	}
	return c.updateMeta(ctx, indexName, map[string]any{metaReviewDays: value})
}

// ReviewInterval returns the base's effective review interval and whether it
// is the base's own (true) or defaultDays (false). Callers pass
// ReviewDays(cfg) as defaultDays.
func (c *OpenSearchClient) ReviewInterval(ctx context.Context, indexName string, defaultDays int) (days int, overridden bool, err error) {
	meta, exists, err := c.mappingMeta(ctx, indexName)
	if err != nil {
		return 0, false, err
	}
	if !exists {
		return 0, false, fmt.Errorf("%w: %s", ErrKnowledgeBaseNotFound, indexName)
	}
	days, overridden = ResolveReviewDays(meta, defaultDays)
	return days, overridden, nil
}

// ErrSourceProcessing is returned when an action needs a source whose ingest
// has finished.
var ErrSourceProcessing = errors.New("source is still being ingested")

// ErrVerifyRefreshable is returned when verifying a source that comes from a
// web page or a repository: whether it is still right is answered by
// checking its origin ('knowledge check'), and a check that finds it
// unchanged restarts its clock.
var ErrVerifyRefreshable = errors.New("source is kept up to date from its origin and cannot be marked as checked by hand; " +
	"run 'knowledge check' on it instead (an unchanged source restarts its review clock)")

// VerifySource records that a user checked the source and it is still right:
// its last-verified time becomes at, which restarts its review clock. Only
// the time is recorded; verified_by stays empty, so no personal data travels
// in exported archives. Legacy and read-only bases, sources still being
// ingested, and sources from a web page or repository (see
// ErrVerifyRefreshable) are refused. It returns the updated record.
func (c *OpenSearchClient) VerifySource(ctx context.Context, indexName, sourceID string, at time.Time) (*SourceMetadata, error) {
	if err := c.RefuseLegacy(ctx, indexName); err != nil {
		return nil, err
	}
	if err := c.CheckWritable(ctx, indexName); err != nil {
		return nil, err
	}
	meta, err := c.GetSourceMetadata(ctx, indexName, sourceID)
	if err != nil {
		return nil, err
	}
	if meta.Status == StatusProcessing {
		return nil, fmt.Errorf("%w: '%s'", ErrSourceProcessing, sourceID)
	}
	if meta.Origin.Refreshable() {
		return nil, fmt.Errorf("'%s': %w", sourceID, ErrVerifyRefreshable)
	}
	verified := at.UTC().Format(DateFormat)
	// Wait until searchable: users list the base right after verifying, and
	// listings are searches (an end-to-end check caught the lag).
	if err := c.updateRecord(ctx, recordID(meta.Generation, RecordTypeSource, sourceID), map[string]any{
		"last_verified_at": verified,
		"verified_by":      "",
	}, true); err != nil {
		return nil, fmt.Errorf("verifying source: %w", err)
	}
	meta.LastVerifiedAt = &verified
	meta.VerifiedBy = ""
	return meta, nil
}

// HealthInterval says whether the base indexName reports source health and,
// if so, the interval its sources are judged against. Subscribed bases report
// their sync state instead and legacy bases have no v1 records, so neither
// reports health (ok is false). defaultDays is the configured
// knowledge.review.days.
func (c *OpenSearchClient) HealthInterval(ctx context.Context, indexName string, defaultDays int) (days int, overridden, ok bool, err error) {
	legacy, err := c.IsLegacy(ctx, indexName)
	if err != nil || legacy {
		return 0, false, false, err
	}
	kb, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return 0, false, false, err
	}
	switch _, err := c.GetSubscription(ctx, kb); {
	case err == nil:
		return 0, false, false, nil
	case !errors.Is(err, ErrSubscriptionNotFound):
		return 0, false, false, err
	}
	days, overridden, err = c.ReviewInterval(ctx, indexName, defaultDays)
	if err != nil {
		return 0, false, false, err
	}
	return days, overridden, true, nil
}
