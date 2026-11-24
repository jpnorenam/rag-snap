package knowledge

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"
)

// revisionSeq makes revisions from one process unique even within the same
// nanosecond.
var revisionSeq atomic.Uint64

// newRevision returns a revision id for one ingest of a source.
func newRevision() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.FormatUint(revisionSeq.Add(1), 36)
}

// EnsureRevisionMapping adds the chunk revision keyword to an index created
// before revisions existed. Additive and idempotent.
func (c *OpenSearchClient) EnsureRevisionMapping(ctx context.Context, indexName string) error {
	return c.putMapping(ctx, indexName, map[string]any{
		"properties": map[string]any{"revision": map[string]any{"type": "keyword"}},
	})
}

// replaceChunks makes docs the chunks of sourceID in indexName without a
// window where the source has no content: the new chunks are written under a
// fresh revision, and only once all of them are in are the source's other
// chunks deleted (including chunks written before revisions existed, which
// have none). If writing fails, the new chunks written so far are deleted and
// the old ones were never touched.
func (c *OpenSearchClient) replaceChunks(ctx context.Context, indexName, sourceID string, docs []Document) error {
	if err := c.EnsureRevisionMapping(ctx, indexName); err != nil {
		return fmt.Errorf("ensuring revision mapping: %w", err)
	}
	rev := newRevision()
	for i := range docs {
		docs[i].Revision = rev
	}

	result, err := c.BulkIndex(ctx, indexName, docs)
	if err == nil && result.Errors > 0 {
		err = fmt.Errorf("partial indexing failure: %d/%d documents failed: %s", result.Errors, result.Total, result.FirstError)
	}
	if err != nil {
		// delete_by_query only sees refreshed documents.
		if rerr := c.refresh(ctx, indexName); rerr == nil {
			_, _ = c.deleteChunks(ctx, indexName, chunksOfRevision(sourceID, rev))
		}
		return fmt.Errorf("indexing failed: %w", err)
	}

	// Refresh first: the previous chunks may have been written moments ago
	// and not be visible to delete_by_query yet.
	if err := c.refresh(ctx, indexName); err != nil {
		return fmt.Errorf("refreshing before removing the previous chunks: %w", err)
	}
	if _, err := c.deleteChunks(ctx, indexName, chunksNotOfRevision(sourceID, rev)); err != nil {
		return fmt.Errorf("removing the previous chunks: %w", err)
	}
	return nil
}

// chunksOfRevision matches sourceID's chunks written under rev.
func chunksOfRevision(sourceID, rev string) map[string]any {
	return map[string]any{"bool": map[string]any{"filter": []map[string]any{
		termFilter("source_id", sourceID),
		termFilter("revision", rev),
	}}}
}

// chunksNotOfRevision matches sourceID's chunks written under any other
// revision, or none.
func chunksNotOfRevision(sourceID, rev string) map[string]any {
	return map[string]any{"bool": map[string]any{
		"filter":   []map[string]any{termFilter("source_id", sourceID)},
		"must_not": []map[string]any{termFilter("revision", rev)},
	}}
}
