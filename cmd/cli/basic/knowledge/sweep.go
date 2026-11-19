package knowledge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// kbFromGeneration returns the base name inside a generation name
// (rag-snap-gen-<kb>-<unix-millis>), or false when name is not one.
func kbFromGeneration(name string) (string, bool) {
	rest, ok := strings.CutPrefix(name, generationPrefix)
	if !ok {
		return "", false
	}
	i := strings.LastIndexByte(rest, '-')
	if i <= 0 || i == len(rest)-1 {
		return "", false
	}
	if _, err := strconv.ParseInt(rest[i+1:], 10, 64); err != nil {
		return "", false
	}
	return rest[:i], true
}

// unaliasedGenerations returns the generations no base alias points at.
func unaliasedGenerations(generations []string, aliases map[string][]string) []string {
	served := make(map[string]bool)
	for _, gens := range aliases {
		for _, g := range gens {
			served[g] = true
		}
	}
	var out []string
	for _, g := range generations {
		if !served[g] {
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out
}

// listGenerations returns every generation index.
func (c *OpenSearchClient) listGenerations(ctx context.Context) ([]string, error) {
	req, err := c.newAuthenticatedRequest(http.MethodGet, "/_cat/indices/"+generationPattern+"?format=json&h=index", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("listing generations: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("listing generations failed with status %d: %s", resp.StatusCode, string(b))
	}
	var rows []struct {
		Index string `json:"index"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, fmt.Errorf("decoding generation list: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Index)
	}
	return out, nil
}

// SweepGenerations removes generations that no base serves and no live
// rebuild lock protects, with their source records: what a crashed or
// interrupted rebuild leaves behind. A generation of a base being rebuilt
// right now is kept. It returns the removed generations.
func (c *OpenSearchClient) SweepGenerations(ctx context.Context) ([]string, error) {
	generations, err := c.listGenerations(ctx)
	if err != nil {
		return nil, err
	}
	aliases, err := c.resolveAliases(ctx, aliasPattern)
	if err != nil {
		return nil, err
	}

	at := time.Now()
	locked := make(map[string]bool)
	var removed []string
	for _, gen := range unaliasedGenerations(generations, aliases) {
		kb, ok := kbFromGeneration(gen)
		if !ok {
			continue // not named by us; leave it alone
		}
		isLocked, seen := locked[kb]
		if !seen {
			if isLocked, err = c.liveLock(ctx, kb, at); err != nil {
				return removed, err
			}
			locked[kb] = isLocked
		}
		if isLocked {
			continue
		}
		// Records first, as in DeleteKnowledgeBase: an interrupted sweep then
		// leaves an index the next sweep finds, never records nobody owns.
		if _, err := c.deleteGenerationRecords(ctx, []string{gen}); err != nil {
			return removed, fmt.Errorf("removing records of %s: %w", gen, err)
		}
		if err := c.deleteConcreteIndex(ctx, gen); err != nil {
			return removed, err
		}
		removed = append(removed, gen)
	}
	return removed, nil
}
