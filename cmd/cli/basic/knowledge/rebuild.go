package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// swapGrace is how long the previous generation is kept after the switch, so
// searches already running against it finish before it is deleted.
var swapGrace = 5 * time.Second

// RebuildOptions describes one rebuild of a base into a new generation.
type RebuildOptions struct {
	// Owner names the caller in the rebuild lock, shown to a conflicting
	// caller. Defaults to this program, pid and host.
	Owner string
	// Load fills the new generation: chunks are written to the generation
	// index itself and records with Generation set to it. It must not write
	// through the base name, which still serves the previous generation.
	Load func(ctx context.Context, generation string) error
	// ExpectedChunks and ExpectedSources, when set, are checked against the
	// loaded generation before the switch; a mismatch fails the rebuild.
	ExpectedChunks  *int
	ExpectedSources *int
	// ReadOnly sets whether the new generation is read-only. When nil, the
	// previous generation's flag is carried over (a new base is writable).
	ReadOnly *bool
}

// RebuildResult reports a completed rebuild.
type RebuildResult struct {
	// Generation now serves the base.
	Generation string
	// Previous is the generation that served it before ("" for a new base).
	Previous string
	// CleanupErr is set when the switch succeeded but removing the previous
	// generation or its records failed; `knowledge init` removes what is left.
	CleanupErr error
}

// Rebuild replaces the content of the base indexName with a new generation in
// one atomic switch:
//
//	lock → create generation → Load → refresh → count check → read-only flag
//	→ switch the alias → grace period → delete the previous generation's
//	records and index → unlock
//
// Until the switch, every read is served by the previous generation. On any
// failure or cancellation before the switch, the new generation and its
// records are removed and the base is unchanged. When the base does not exist
// yet, the first generation is built the same way and the alias is added at
// the end. Rebuild does not check whether the base is read-only: replacing a
// read-only base is how the feature that owns it updates it; user-initiated
// callers check CheckWritable first.
func (c *OpenSearchClient) Rebuild(ctx context.Context, indexName string, opts RebuildOptions) (RebuildResult, error) {
	if opts.Load == nil {
		return RebuildResult{}, errors.New("rebuild: no content loader")
	}
	kb, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return RebuildResult{}, err
	}
	owner := opts.Owner
	if owner == "" {
		owner = processOwner()
	}

	lock, err := c.acquireLock(ctx, kb, owner, time.Now())
	if err != nil {
		return RebuildResult{}, err
	}
	// Release must run even when ctx is cancelled.
	defer func() { _ = c.releaseLock(context.WithoutCancel(ctx), lock) }()

	return c.rebuildLocked(ctx, indexName, lock, opts)
}

// rebuildLocked is Rebuild for a caller that already holds kb's rebuild lock
// and keeps holding it around the rebuild, such as a Drive sync, which takes
// the lock before downloading. It does not release the lock. opts.Owner is
// unused: the lock is already taken.
func (c *OpenSearchClient) rebuildLocked(ctx context.Context, indexName string, lock *baseLock, opts RebuildOptions) (RebuildResult, error) {
	if opts.Load == nil {
		return RebuildResult{}, errors.New("rebuild: no content loader")
	}
	kb, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return RebuildResult{}, err
	}
	if lock == nil || !strings.EqualFold(lock.kb, kb) {
		return RebuildResult{}, fmt.Errorf("rebuild of '%s' without its rebuild lock", kb)
	}
	// Cleanup must run even when ctx is cancelled.
	bg := context.WithoutCancel(ctx)

	previous, err := c.currentGeneration(ctx, indexName)
	switch {
	case errors.Is(err, ErrKnowledgeBaseNotFound):
		previous = ""
	case err != nil:
		return RebuildResult{}, err
	}

	readOnly := false
	if previous != "" {
		if readOnly, err = c.IsReadOnly(ctx, previous); err != nil {
			return RebuildResult{}, err
		}
	}
	if opts.ReadOnly != nil {
		readOnly = *opts.ReadOnly
	}

	next := newGenerationName(kb, previous)
	if err := c.createGeneration(ctx, next); err != nil {
		return RebuildResult{}, err
	}

	switched := false
	defer func() {
		if !switched {
			_, _ = c.deleteGenerationRecords(bg, []string{next})
			_ = c.deleteConcreteIndex(bg, next)
		}
	}()

	if err := opts.Load(ctx, next); err != nil {
		return RebuildResult{}, fmt.Errorf("loading the new generation: %w", err)
	}
	if err := c.refresh(ctx, next, sourcesIndexName); err != nil {
		return RebuildResult{}, err
	}
	if err := c.checkLoadedCounts(ctx, next, opts); err != nil {
		return RebuildResult{}, err
	}
	if readOnly {
		if err := c.SetReadOnly(ctx, next, true); err != nil {
			return RebuildResult{}, err
		}
	}

	// Last checks before the switch: still ours, still wanted, and for a new
	// base, nobody created it meanwhile (the alias would then point at two
	// generations).
	if err := ctx.Err(); err != nil {
		return RebuildResult{}, err
	}
	if err := c.verifyLock(ctx, lock); err != nil {
		return RebuildResult{}, err
	}
	if previous == "" {
		if gen, err := c.ResolveGeneration(ctx, indexName); err != nil {
			return RebuildResult{}, err
		} else if gen != "" {
			return RebuildResult{}, fmt.Errorf("knowledge base '%s' was created while it was being built; try again", kb)
		}
	}
	if err := c.switchAlias(ctx, indexName, previous, next); err != nil {
		return RebuildResult{}, err
	}
	switched = true

	result := RebuildResult{Generation: next, Previous: previous}
	if previous != "" {
		time.Sleep(swapGrace)
		if _, err := c.deleteGenerationRecords(bg, []string{previous}); err != nil {
			result.CleanupErr = fmt.Errorf("removing the previous generation's records: %w", err)
			return result, nil
		}
		if err := c.deleteConcreteIndex(bg, previous); err != nil {
			result.CleanupErr = fmt.Errorf("removing the previous generation: %w", err)
		}
	}
	return result, nil
}

// newGenerationName names the next generation of kb, distinct from previous
// even when both are created in the same millisecond.
func newGenerationName(kb, previous string) string {
	t := time.Now()
	name := GenerationName(kb, t)
	for name == previous {
		t = t.Add(time.Millisecond)
		name = GenerationName(kb, t)
	}
	return name
}

// createGeneration creates an unaliased generation index; settings and
// mappings come from the index template.
func (c *OpenSearchClient) createGeneration(ctx context.Context, generation string) error {
	req, err := c.newAuthenticatedRequest(http.MethodPut, "/"+generation, nil)
	if err != nil {
		return fmt.Errorf("creating generation request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("creating generation %s: %w", generation, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("creating generation %s failed with status %d: %s", generation, resp.StatusCode, string(b))
	}
	return nil
}

// deleteConcreteIndex deletes one index by its own name (never through an
// alias). A missing index is not an error.
func (c *OpenSearchClient) deleteConcreteIndex(ctx context.Context, index string) error {
	req, err := c.newAuthenticatedRequest(http.MethodDelete, "/"+index, nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("deleting %s: %w", index, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("deleting %s failed with status %d: %s", index, resp.StatusCode, string(b))
	}
	return nil
}

// refresh makes everything written to the given indexes searchable.
func (c *OpenSearchClient) refresh(ctx context.Context, indexes ...string) error {
	path := "/"
	for i, idx := range indexes {
		if i > 0 {
			path += ","
		}
		path += idx
	}
	req, err := c.newAuthenticatedRequest(http.MethodPost, path+"/_refresh", nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("refreshing %v: %w", indexes, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("refresh failed with status %d: %s", resp.StatusCode, string(b))
	}
	return nil
}

// checkLoadedCounts compares the loaded generation with the expected counts.
func (c *OpenSearchClient) checkLoadedCounts(ctx context.Context, generation string, opts RebuildOptions) error {
	if opts.ExpectedChunks != nil {
		n, err := c.CountDocuments(ctx, generation)
		if err != nil {
			return fmt.Errorf("counting loaded chunks: %w", err)
		}
		if n != *opts.ExpectedChunks {
			return fmt.Errorf("loaded %d chunks, expected %d; the knowledge base was left unchanged", n, *opts.ExpectedChunks)
		}
	}
	if opts.ExpectedSources != nil {
		n, err := c.countRecords(ctx, []map[string]any{
			termFilter("record_type", RecordTypeSource),
			termFilter("generation", generation),
		})
		if err != nil {
			return fmt.Errorf("counting loaded sources: %w", err)
		}
		if n != *opts.ExpectedSources {
			return fmt.Errorf("loaded %d sources, expected %d; the knowledge base was left unchanged", n, *opts.ExpectedSources)
		}
	}
	return nil
}

// countRecords counts sources-index documents matching filter.
func (c *OpenSearchClient) countRecords(ctx context.Context, filter []map[string]any) (int, error) {
	body, err := json.Marshal(map[string]any{"query": map[string]any{"bool": map[string]any{"filter": filter}}})
	if err != nil {
		return 0, err
	}
	req, err := c.newAuthenticatedRequest(http.MethodPost, "/"+sourcesIndexName+"/_count", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("count failed with status %d: %s", resp.StatusCode, string(b))
	}
	var out struct {
		Count int `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	return out.Count, nil
}

// switchAlias moves the base alias from previous to next in one request, so
// no search sees zero or two generations. With no previous generation the
// alias is only added.
func (c *OpenSearchClient) switchAlias(ctx context.Context, alias, previous, next string) error {
	var actions []map[string]any
	if previous != "" {
		actions = append(actions, map[string]any{"remove": map[string]any{"index": previous, "alias": alias}})
	}
	actions = append(actions, map[string]any{"add": map[string]any{"index": next, "alias": alias}})
	body, err := json.Marshal(map[string]any{"actions": actions})
	if err != nil {
		return err
	}
	req, err := c.newAuthenticatedRequest(http.MethodPost, "/_aliases", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("switching %s to %s: %w", alias, next, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("switching %s to %s failed with status %d: %s", alias, next, resp.StatusCode, string(b))
	}
	return nil
}
