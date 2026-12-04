package knowledge

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// ForgetGroupResult says what forgetting a repository ingest removed.
type ForgetGroupResult struct {
	GroupID        string `json:"group_id"`
	Repository     string `json:"repository"`
	SourcesRemoved int    `json:"sources_removed"`
	ChunksRemoved  int    `json:"chunks_removed"`
}

// ForgetGroup removes the repository ingest groupID from the base indexName:
// every source ingested from it (chunks and records) and its group record,
// so later checks and refreshes no longer read the repository. It holds the
// base's lock, so a check or refresh cannot add files back meanwhile. Legacy
// and read-only bases are refused.
func (c *OpenSearchClient) ForgetGroup(ctx context.Context, indexName, groupID string) (*ForgetGroupResult, error) {
	if err := c.RefuseLegacy(ctx, indexName); err != nil {
		return nil, err
	}
	if err := c.CheckWritable(ctx, indexName); err != nil {
		return nil, err
	}
	base, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return nil, err
	}
	lock, err := c.acquireLockFor(ctx, base, processOwner(), LockForget, time.Now())
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.releaseLock(context.WithoutCancel(ctx), lock) }()

	gen, err := c.currentGeneration(ctx, indexName)
	if err != nil {
		return nil, err
	}
	var g RepoGroup
	found, err := c.getRecord(ctx, recordID(gen, RecordTypeGroup, groupID), &g)
	if err != nil {
		return nil, err
	}
	if !found || g.RecordType != RecordTypeGroup {
		return nil, fmt.Errorf("%w: '%s'", ErrGroupNotFound, groupID)
	}
	sources, err := c.ListSourceMetadata(ctx, indexName)
	if err != nil {
		return nil, err
	}
	res := &ForgetGroupResult{GroupID: groupID, Repository: g.Origin.Location}
	for _, src := range sources {
		if src.Origin.GroupID != groupID {
			continue
		}
		n, err := c.DeleteChunksBySourceID(ctx, indexName, src.SourceID)
		res.ChunksRemoved += n
		if err != nil {
			return res, fmt.Errorf("deleting chunks of %s: %w", src.SourceID, err)
		}
		if err := c.DeleteSourceMetadata(ctx, indexName, src.SourceID); err != nil {
			return res, fmt.Errorf("deleting the record of %s: %w", src.SourceID, err)
		}
		res.SourcesRemoved++
	}
	// The group record goes last: if a file could not be removed, the
	// repository stays listed and forgetting it again finishes the job.
	path := fmt.Sprintf("/%s/_doc/%s?refresh=true", sourcesIndexName, url.PathEscape(recordID(gen, RecordTypeGroup, groupID)))
	resp, err := c.perform(ctx, http.MethodDelete, path, nil)
	if err != nil {
		return res, fmt.Errorf("deleting the repository ingest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return res, fmt.Errorf("deleting the repository ingest failed with status %d", resp.StatusCode)
	}
	return res, nil
}
