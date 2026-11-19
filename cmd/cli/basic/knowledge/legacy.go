package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// legacyMetadataIndex held the source records of v0 bases. v1 bases keep
// theirs in sourcesIndexName; this index is only read to clean it up.
const legacyMetadataIndex = "rag-snap-metadata"

// LegacyError is the refusal for any use of a legacy (v0) base other than
// deleting it.
func LegacyError(indexName string) error {
	name, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		name = indexName
	}
	return fmt.Errorf("%w: delete '%s' with 'knowledge delete %s' and re-create it", ErrLegacyKnowledgeBase, name, name)
}

// IsLegacy reports whether indexName is a legacy (v0) base: a concrete index
// with the base's name, where v1 has an alias.
func (c *OpenSearchClient) IsLegacy(ctx context.Context, indexName string) (bool, error) {
	gen, err := c.ResolveGeneration(ctx, indexName)
	if err != nil || gen != "" {
		return false, err
	}
	return c.IndexExists(ctx, indexName)
}

// RefuseLegacy returns ErrLegacyKnowledgeBase, naming the base, when any of
// indexNames is a legacy base. Missing bases are not reported; the operation
// itself does that.
func (c *OpenSearchClient) RefuseLegacy(ctx context.Context, indexNames ...string) error {
	if len(indexNames) == 0 {
		return nil
	}
	aliases, err := c.resolveAliases(ctx, aliasPattern)
	if err != nil {
		return err
	}
	for _, name := range indexNames {
		if len(aliases[name]) > 0 {
			continue
		}
		exists, err := c.IndexExists(ctx, name)
		if err != nil {
			return err
		}
		if exists {
			return LegacyError(name)
		}
	}
	return nil
}

// WithoutLegacy drops legacy bases from a listing, for pickers that offer
// bases to search: a legacy base cannot be searched.
func WithoutLegacy(indexes []IndexInfo) []IndexInfo {
	out := make([]IndexInfo, 0, len(indexes))
	for _, idx := range indexes {
		if !idx.Legacy {
			out = append(out, idx)
		}
	}
	return out
}

// deleteLegacyBase deletes a v0 base: its v0 source records, then its index,
// then the v0 records index once no legacy base remains. It returns the number
// of source records removed.
func (c *OpenSearchClient) deleteLegacyBase(ctx context.Context, indexName string) (int, error) {
	removed, err := c.deleteLegacyRecords(ctx, indexName)
	if err != nil {
		return 0, fmt.Errorf("deleting v0 source records: %w", err)
	}
	if err := c.deleteConcreteIndex(ctx, indexName); err != nil {
		return removed, err
	}
	if _, err := c.dropLegacyMetadataIndex(ctx); err != nil {
		return removed, err
	}
	return removed, nil
}

// deleteLegacyRecords deletes the v0 records of indexName from
// legacyMetadataIndex. A missing records index holds none.
func (c *OpenSearchClient) deleteLegacyRecords(ctx context.Context, indexName string) (int, error) {
	body, err := json.Marshal(map[string]any{"query": map[string]any{"term": map[string]any{"index_name": indexName}}})
	if err != nil {
		return 0, err
	}
	path := "/" + legacyMetadataIndex + "/_delete_by_query?refresh=true&conflicts=proceed"
	req, err := c.newAuthenticatedRequest(http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("delete failed with status %d: %s", resp.StatusCode, string(b))
	}
	var out struct {
		Deleted int `json:"deleted"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	return out.Deleted, nil
}

// dropLegacyMetadataIndex deletes legacyMetadataIndex when no legacy base is
// left to own its records, and reports whether it did.
func (c *OpenSearchClient) dropLegacyMetadataIndex(ctx context.Context) (bool, error) {
	exists, err := c.IndexExists(ctx, legacyMetadataIndex)
	if err != nil || !exists {
		return false, err
	}
	bases, err := c.catIndexes(ctx)
	if err != nil {
		return false, err
	}
	for _, b := range bases {
		if b.Legacy {
			return false, nil
		}
	}
	if err := c.deleteConcreteIndex(ctx, legacyMetadataIndex); err != nil {
		return false, err
	}
	return true, nil
}
