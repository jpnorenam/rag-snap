package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// ErrReadOnly is matched (errors.Is) by every refusal to change a read-only
// knowledge base. The concrete error is a *ReadOnlyError naming the base.
var ErrReadOnly = errors.New("knowledge base is read-only")

// ReadOnlyError reports that a change was refused because the base is
// read-only. Read-only bases are maintained by the feature that owns them
// (for example a Drive subscription), which replaces them as a whole.
type ReadOnlyError struct {
	KB string
}

func (e *ReadOnlyError) Error() string {
	return fmt.Sprintf("knowledge base '%s' is read-only: it can be searched, used in chat and exported, "+
		"but its sources, labels and the base itself cannot be changed or deleted", e.KB)
}

// Is makes errors.Is(err, ErrReadOnly) match.
func (e *ReadOnlyError) Is(target error) bool { return target == ErrReadOnly }

// Keys stored in a generation's mapping _meta.
const (
	metaDefaultLabel = "default_label"
	metaReadOnly     = "read_only"
)

// mappingMeta returns the _meta object of the index or alias indexName, and
// whether the index exists. An alias resolves to its single generation.
func (c *OpenSearchClient) mappingMeta(ctx context.Context, indexName string) (map[string]any, bool, error) {
	req, err := c.newAuthenticatedRequest(http.MethodGet, "/"+indexName+"/_mapping", nil)
	if err != nil {
		return nil, false, fmt.Errorf("creating mapping request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, false, fmt.Errorf("getting index mapping: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, false, fmt.Errorf("get mapping failed with status %d: %s", resp.StatusCode, string(body))
	}

	var mappingResp map[string]struct {
		Mappings struct {
			Meta map[string]any `json:"_meta"`
		} `json:"mappings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&mappingResp); err != nil {
		return nil, false, fmt.Errorf("decoding mapping response: %w", err)
	}
	for _, m := range mappingResp {
		if m.Mappings.Meta == nil {
			return map[string]any{}, true, nil
		}
		return m.Mappings.Meta, true, nil
	}
	return map[string]any{}, true, nil
}

// updateMeta merges changes into the index's mapping _meta. OpenSearch
// replaces _meta as a whole on every mapping update, so the current object is
// read first; a nil value removes the key.
func (c *OpenSearchClient) updateMeta(ctx context.Context, indexName string, changes map[string]any) error {
	meta, exists, err := c.mappingMeta(ctx, indexName)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: %s", ErrKnowledgeBaseNotFound, indexName)
	}
	for k, v := range changes {
		if v == nil {
			delete(meta, k)
			continue
		}
		meta[k] = v
	}
	return c.putMapping(ctx, indexName, map[string]any{"_meta": meta})
}

// isReadOnlyMeta reads the read-only flag from a _meta object.
func isReadOnlyMeta(meta map[string]any) bool {
	ro, _ := meta[metaReadOnly].(bool)
	return ro
}

// IsReadOnly reports whether the base indexName is read-only. A base that does
// not exist is not read-only.
func (c *OpenSearchClient) IsReadOnly(ctx context.Context, indexName string) (bool, error) {
	meta, _, err := c.mappingMeta(ctx, indexName)
	if err != nil {
		return false, err
	}
	return isReadOnlyMeta(meta), nil
}

// CheckWritable returns a *ReadOnlyError when the base indexName is read-only,
// and nil otherwise, including when the base does not exist (the operation
// itself reports that). Every user-initiated change to a base calls it first.
func (c *OpenSearchClient) CheckWritable(ctx context.Context, indexName string) error {
	ro, err := c.IsReadOnly(ctx, indexName)
	if err != nil {
		return fmt.Errorf("checking whether the knowledge base is read-only: %w", err)
	}
	if !ro {
		return nil
	}
	name, nameErr := KnowledgeBaseNameFromIndex(indexName)
	if nameErr != nil {
		name = indexName
	}
	return &ReadOnlyError{KB: name}
}

// SetReadOnly marks the generation(s) behind indexName read-only or writable:
// the flag in the mapping _meta, which the package checks, and the
// index.blocks.write setting, which makes OpenSearch itself reject document
// writes, updates and deletes. The write block still allows searches, mapping
// updates, alias changes and deleting the index, so swaps and deletes need no
// unblocking (design.md Decision 7). Users cannot call this; the feature that
// owns a read-only base does.
func (c *OpenSearchClient) SetReadOnly(ctx context.Context, indexName string, readOnly bool) error {
	var flag any
	if readOnly {
		flag = true
	}
	if err := c.updateMeta(ctx, indexName, map[string]any{metaReadOnly: flag}); err != nil {
		return fmt.Errorf("setting read-only flag: %w", err)
	}
	return c.setWriteBlock(ctx, indexName, readOnly)
}

// setWriteBlock sets index.blocks.write on indexName (or the generation an
// alias points at).
func (c *OpenSearchClient) setWriteBlock(ctx context.Context, indexName string, block bool) error {
	var value any // null resets the setting to its default (no block)
	if block {
		value = true
	}
	body, err := json.Marshal(map[string]any{"index": map[string]any{"blocks": map[string]any{"write": value}}})
	if err != nil {
		return err
	}
	req, err := c.newAuthenticatedRequest(http.MethodPut, "/"+indexName+"/_settings", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("creating settings request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("setting write block: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("setting write block failed with status %d: %s", resp.StatusCode, string(b))
	}
	return nil
}

// ForgetSource removes a source from the base indexName: its chunks and its
// record. Other bases holding the same source ID are untouched. It returns the
// number of chunks removed.
func (c *OpenSearchClient) ForgetSource(ctx context.Context, indexName, sourceID string) (int, error) {
	if err := c.CheckWritable(ctx, indexName); err != nil {
		return 0, err
	}
	// Confirms the base and the source exist before anything is deleted.
	if _, err := c.GetSourceMetadata(ctx, indexName, sourceID); err != nil {
		return 0, err
	}
	deleted, err := c.DeleteChunksBySourceID(ctx, indexName, sourceID)
	if err != nil {
		return 0, fmt.Errorf("deleting chunks: %w", err)
	}
	if err := c.DeleteSourceMetadata(ctx, indexName, sourceID); err != nil {
		return deleted, fmt.Errorf("deleting source metadata: %w", err)
	}
	return deleted, nil
}

// readOnlyGenerations returns the read-only generations, read from every
// generation's _meta in one request.
func (c *OpenSearchClient) readOnlyGenerations(ctx context.Context) (map[string]bool, error) {
	metas, err := c.generationMetas(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]bool)
	for gen, meta := range metas {
		if isReadOnlyMeta(meta) {
			out[gen] = true
		}
	}
	return out, nil
}

// generationMetas returns the mapping _meta of every generation index in one
// request, keyed by generation.
func (c *OpenSearchClient) generationMetas(ctx context.Context) (map[string]map[string]any, error) {
	req, err := c.newAuthenticatedRequest(http.MethodGet, "/"+generationPattern+"/_mapping?filter_path=*.mappings._meta", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("reading generation settings: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return map[string]map[string]any{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("reading generation settings failed with status %d: %s", resp.StatusCode, string(b))
	}
	return parseGenerationMetas(resp.Body)
}

// parseGenerationMetas reads a filtered GET _mapping response. A generation
// without _meta maps to an empty object.
func parseGenerationMetas(r io.Reader) (map[string]map[string]any, error) {
	var body map[string]struct {
		Mappings struct {
			Meta map[string]any `json:"_meta"`
		} `json:"mappings"`
	}
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		return nil, fmt.Errorf("decoding generation settings: %w", err)
	}
	out := make(map[string]map[string]any, len(body))
	for gen, m := range body {
		meta := m.Mappings.Meta
		if meta == nil {
			meta = map[string]any{}
		}
		out[gen] = meta
	}
	return out, nil
}
