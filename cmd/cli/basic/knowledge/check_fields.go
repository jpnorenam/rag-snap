package knowledge

import (
	"context"
	"fmt"
)

// CheckRemovedUpstream is recorded on a repository file's source when its
// file is gone from the ingest's selection upstream. A source's other check
// results share the subscription values CheckUpToDate and
// CheckUpdateAvailable (subscription_check.go).
const CheckRemovedUpstream = "removed_upstream"

// checkMappingProperties are the sources-index fields of origin checks, on
// source records and repository groups.
func checkMappingProperties() map[string]any {
	return map[string]any{
		"check_result":   map[string]any{"type": "keyword"},
		"check_error":    map[string]any{"type": "text"},
		"check_at":       map[string]any{"type": "date", "format": dateMapping},
		"added_upstream": map[string]any{"type": "integer"},
	}
}

// EnsureCheckMapping adds the origin check fields to the sources index,
// creating the index if needed. Without it the first write would map them
// dynamically (check_result as text, which the health aggregation cannot
// filter on). Additive and idempotent; runs at most once per client.
func (c *OpenSearchClient) EnsureCheckMapping(ctx context.Context) error {
	if c.checkMappingReady.Load() {
		return nil
	}
	if err := c.getOrCreateSourcesIndex(ctx); err != nil {
		return fmt.Errorf("ensuring sources index: %w", err)
	}
	if err := c.putMapping(ctx, sourcesIndexName, map[string]any{"properties": checkMappingProperties()}); err != nil {
		return fmt.Errorf("adding check fields to the sources index: %w", err)
	}
	c.checkMappingReady.Store(true)
	return nil
}

// HasUpdate reports whether a source's last check found its origin changed
// or gone: it is "update available" until refreshed.
func (m SourceMetadata) HasUpdate() bool {
	return m.CheckResult == CheckUpdateAvailable || m.CheckResult == CheckRemovedUpstream
}
