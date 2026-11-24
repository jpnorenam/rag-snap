package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	opensearchapi "github.com/opensearch-project/opensearch-go/v4/opensearchapi"
)

const (
	indexTemplateName = "rag-snap-index-template"
	// indexAlias prefixes every knowledge-base name: base "docs" is reachable as
	// the alias "rag-snap-context-docs". The alias is the base's stable name;
	// its content lives in a generation index (generationPrefix).
	indexAlias = "rag-snap-context"
	// aliasPattern matches every knowledge-base alias. Before v1 the same
	// pattern matched concrete per-base indexes, which are now legacy.
	aliasPattern = indexAlias + "-*"
	// generationPrefix names the concrete indexes that hold a base's content:
	// "rag-snap-gen-<kb>-<unix-millis>". The index template targets only these,
	// so a generation still being built never matches the alias pattern.
	generationPrefix   = "rag-snap-gen-"
	generationPattern  = generationPrefix + "*"
	indexDefaultSubfix = "default"
	embeddingDimension = 768
	efConstruction     = 256
	bidirectionalLinks = 16
)

// FullIndexName returns the full index name for a given suffix.
// The suffix is lowercased because OpenSearch rejects index names containing uppercase letters.
func FullIndexName(suffix string) string {
	return fmt.Sprintf("%s-%s", indexAlias, strings.ToLower(suffix))
}

// KnowledgeBaseNameFromIndex extracts the knowledge base name from a full index name.
// For example, "rag-snap-context-default" -> "default".
func KnowledgeBaseNameFromIndex(indexName string) (string, error) {
	prefix := indexAlias + "-"
	if !bytes.HasPrefix([]byte(indexName), []byte(prefix)) {
		return "", fmt.Errorf("index name %q does not start with expected prefix %q", indexName, prefix)
	}
	return indexName[len(prefix):], nil
}

// DefaultIndexName returns the full name of the default index.
func DefaultIndexName() string {
	return FullIndexName(indexDefaultSubfix)
}

// getOrCreateIndexTemplate checks if the index template exists and creates or updates it.
func (c *OpenSearchClient) getOrCreateIndexTemplate(ctx context.Context) error {
	template, err := c.getIndexTemplate(ctx)
	if err != nil {
		return fmt.Errorf("error getting index template: %w", err)
	}

	if template != nil {
		// Template exists, update it to ensure it matches the expected structure
		if err := c.updateIndexTemplate(ctx); err != nil {
			return fmt.Errorf("error updating index template: %w", err)
		}
		return nil
	}

	// Template doesn't exist, create it
	if err := c.createIndexTemplate(ctx); err != nil {
		return fmt.Errorf("error creating index template: %w", err)
	}

	return nil
}

// getIndexTemplate retrieves the index template if it exists.
// Returns nil if the template is not found (404).
func (c *OpenSearchClient) getIndexTemplate(ctx context.Context) (*indexTemplateResponse, error) {
	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndexTemplateGetReq{
			IndexTemplates: []string{indexTemplateName},
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("error executing get index template request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("get index template request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var templateResp indexTemplateResponse
	if err := json.NewDecoder(resp.Body).Decode(&templateResp); err != nil {
		return nil, fmt.Errorf("error decoding index template response: %w", err)
	}

	return &templateResp, nil
}

// createIndexTemplate creates a new index template.
func (c *OpenSearchClient) createIndexTemplate(ctx context.Context) error {
	body := buildIndexTemplateBody()

	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("error marshaling index template body: %w", err)
	}

	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndexTemplateCreateReq{
			IndexTemplate: indexTemplateName,
			Body:          bytes.NewReader(bodyBytes),
		},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error executing create index template request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("create index template request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	return nil
}

// updateIndexTemplate updates an existing index template.
// PUT is idempotent, so this uses the same logic as create.
func (c *OpenSearchClient) updateIndexTemplate(ctx context.Context) error {
	body := buildIndexTemplateBody()

	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("error marshaling index template body: %w", err)
	}

	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndexTemplateDeleteReq{
			IndexTemplate: indexTemplateName,
		},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error executing update index template request: %w", err)
	}
	defer resp.Body.Close()

	resp, err = c.client.Client.Do(
		ctx,
		opensearchapi.IndexTemplateCreateReq{
			IndexTemplate: indexTemplateName,
			Body:          bytes.NewReader(bodyBytes),
		},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error executing update index template request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("update index template request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	return nil
}

// buildIndexTemplateBody constructs the index template JSON body.
func buildIndexTemplateBody() map[string]any {
	return map[string]any{
		"index_patterns": []string{generationPattern},
		"template": map[string]any{
			"settings": map[string]any{
				"index": map[string]any{
					"knn":                      true,
					"knn.algo_param.ef_search": 100,
					"number_of_shards":         "2",
					"number_of_replicas":       "1",
				},
			},
			"mappings": map[string]any{
				"properties": map[string]any{
					"source_id": map[string]any{
						"type": "keyword",
					},
					"label": map[string]any{
						"type": "keyword",
					},
					// revision tells a source's chunks from the ones replacing
					// them (replace.go).
					"revision": map[string]any{
						"type": "keyword",
					},
					"content": map[string]any{
						"type": "text",
					},
					"embedding": map[string]any{
						"type":       "knn_vector",
						"dimension":  embeddingDimension,
						"space_type": "l2",
						"method": map[string]any{
							"name":   "hnsw",
							"engine": "faiss",
							"parameters": map[string]any{
								"encoder": map[string]any{
									"name": "sq",
									"parameters": map[string]any{
										"type": "fp16",
									},
								},
								"ef_construction": efConstruction,
								"m":               bidirectionalLinks,
							},
						},
					},
					"created_at": map[string]any{
						"type":   "date",
						"format": "yyyy-MM-dd HH:mm:ss",
					},
				},
			},
		},
	}
}

// indexTemplateResponse represents the response from GET /_index_template/{name}
type indexTemplateResponse struct {
	IndexTemplates []struct {
		Name          string `json:"name"`
		IndexTemplate struct {
			IndexPatterns []string `json:"index_patterns"`
			Template      struct {
				Settings map[string]any `json:"settings"`
				Mappings map[string]any `json:"mappings"`
				Aliases  map[string]any `json:"aliases"`
			} `json:"template"`
		} `json:"index_template"`
	} `json:"index_templates"`
}

// IndexInfo describes one knowledge base for listings. Name is the base's
// alias ("rag-snap-context-<kb>"), never a generation, so callers can keep
// deriving the base name with KnowledgeBaseNameFromIndex. Stats come from the
// generation the alias points at.
type IndexInfo struct {
	Name      string `json:"index"`
	Health    string `json:"health"`
	Status    string `json:"status"`
	DocsCount string `json:"docs.count"`
	StoreSize string `json:"store.size"`
	// Generation is the concrete index currently behind the alias; empty for
	// a legacy base.
	Generation string `json:"generation,omitempty"`
	// Legacy marks a base created before v1: a concrete index named like an
	// alias. It can only be deleted (see the v1 upgrade note).
	Legacy bool `json:"legacy,omitempty"`
	// ReadOnly marks a base whose changes are refused (see CheckWritable).
	ReadOnly bool `json:"read_only,omitempty"`
	// Subscription is set when the base is subscribed to a Drive archive.
	Subscription *SubscriptionSummary `json:"subscription,omitempty"`
}

// SubscriptionSummary is the part of a base's subscription shown with the
// base: its state (an interrupted sync reads as failed), the last sync time
// and the synced archive's modified time (DateFormat, UTC).
type SubscriptionSummary struct {
	State            string `json:"state"`
	SyncedAt         string `json:"synced_at,omitempty"`
	SyncedModifiedAt string `json:"synced_modified_at,omitempty"`
}

// attachSubscriptions sets each subscribed base's Subscription, from one
// search for every subscription rather than one per base.
func (c *OpenSearchClient) attachSubscriptions(ctx context.Context, bases []IndexInfo) error {
	subs, err := c.ListSubscriptions(ctx)
	if err != nil {
		return err
	}
	subscribed := make(map[string]*SubscriptionSummary, len(subs))
	for _, sub := range subs {
		subscribed[strings.ToLower(sub.KB)] = sub.Summary()
	}
	for i := range bases {
		if kb, err := KnowledgeBaseNameFromIndex(bases[i].Name); err == nil {
			bases[i].Subscription = subscribed[strings.ToLower(kb)]
		}
	}
	return nil
}

// Summary returns the part of s shown with its base.
func (s Subscription) Summary() *SubscriptionSummary {
	return &SubscriptionSummary{State: s.State, SyncedAt: s.SyncedAt, SyncedModifiedAt: s.SyncedModifiedAt}
}

// GenerationName returns the concrete index name for a new generation of the
// base kb, created at t. Names are never parsed back; the alias is the only
// link from a generation to its base.
func GenerationName(kb string, t time.Time) string {
	return fmt.Sprintf("%s%s-%d", generationPrefix, strings.ToLower(kb), t.UnixMilli())
}

// parseAliasResponse turns a GET /_alias response
// ({"<index>": {"aliases": {"<alias>": {}}}}) into alias → indexes, keeping
// only knowledge-base aliases. The shared "rag-snap-context" alias that v0
// attached to every base does not match the prefix and is ignored.
func parseAliasResponse(body []byte) (map[string][]string, error) {
	var raw map[string]struct {
		Aliases map[string]json.RawMessage `json:"aliases"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("decoding alias response: %w", err)
	}
	out := make(map[string][]string)
	for index, entry := range raw {
		for alias := range entry.Aliases {
			if strings.HasPrefix(alias, indexAlias+"-") {
				out[alias] = append(out[alias], index)
			}
		}
	}
	for alias := range out {
		sort.Strings(out[alias])
	}
	return out, nil
}

// resolveAliases returns every knowledge-base alias and the indexes it points
// at. A base normally points at exactly one generation.
func (c *OpenSearchClient) resolveAliases(ctx context.Context, pattern string) (map[string][]string, error) {
	req, err := c.newAuthenticatedRequest(http.MethodGet, "/_alias/"+pattern, nil)
	if err != nil {
		return nil, fmt.Errorf("creating alias request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("resolving knowledge base aliases: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading alias response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return map[string][]string{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("resolving aliases failed with status %d: %s", resp.StatusCode, string(body))
	}
	return parseAliasResponse(body)
}

// ResolveGeneration returns the generation index behind a knowledge-base
// alias, or "" when indexName is not an alias (a legacy concrete index, or a
// base that does not exist).
func (c *OpenSearchClient) ResolveGeneration(ctx context.Context, indexName string) (string, error) {
	aliases, err := c.resolveAliases(ctx, indexName)
	if err != nil {
		return "", err
	}
	if gens := aliases[indexName]; len(gens) > 0 {
		return gens[0], nil
	}
	return "", nil
}

// mergeListing joins _cat/indices rows with the alias map into one row per
// knowledge base: generations are reported under their alias, concrete
// indexes named like an alias are legacy bases, and generations no alias
// points at (being built, or orphaned) are left out.
func mergeListing(rows []IndexInfo, aliases map[string][]string) []IndexInfo {
	byGeneration := make(map[string]string)
	for alias, gens := range aliases {
		for _, gen := range gens {
			byGeneration[gen] = alias
		}
	}
	seen := make(map[string]bool)
	var out []IndexInfo
	for _, row := range rows {
		switch {
		case strings.HasPrefix(row.Name, generationPrefix):
			alias, ok := byGeneration[row.Name]
			if !ok || seen[alias] {
				continue
			}
			seen[alias] = true
			row.Generation = row.Name
			row.Name = alias
			out = append(out, row)
		case strings.HasPrefix(row.Name, indexAlias+"-"):
			if seen[row.Name] {
				continue
			}
			seen[row.Name] = true
			row.Legacy = true
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// catIndexes lists every knowledge base: v1 bases through their alias and
// legacy v0 bases as their concrete index.
func (c *OpenSearchClient) catIndexes(ctx context.Context) ([]IndexInfo, error) {
	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.CatIndicesReq{
			Indices: []string{generationPattern, aliasPattern},
			Params:  opensearchapi.CatIndicesParams{},
		},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("error listing indexes: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return []IndexInfo{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("list indexes request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var rows []IndexInfo
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return nil, fmt.Errorf("error decoding indexes response: %w", err)
	}

	aliases, err := c.resolveAliases(ctx, aliasPattern)
	if err != nil {
		return nil, err
	}
	readOnly, err := c.readOnlyGenerations(ctx)
	if err != nil {
		return nil, err
	}
	bases := mergeListing(rows, aliases)
	for i := range bases {
		bases[i].ReadOnly = readOnly[bases[i].Generation]
	}
	return bases, nil
}

// DeleteIndex deletes a knowledge base. For a v1 base (an alias) it deletes
// every generation the alias points at, which also removes the alias; for a
// legacy base it deletes the concrete index.
func (c *OpenSearchClient) DeleteIndex(ctx context.Context, indexName string) error {
	aliases, err := c.resolveAliases(ctx, indexName)
	if err != nil {
		return err
	}
	targets := aliases[indexName]
	if len(targets) == 0 {
		targets = []string{indexName}
	}

	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndicesDeleteReq{Indices: targets},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error deleting index: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete index request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}
	return nil
}

// getOrCreateIndex ensures the knowledge base named by the alias indexName
// exists. If the alias (or a legacy index of that name) already exists this is
// a no-op; otherwise it creates the first generation with the alias attached
// in the same request, so a base never exists without content or vice versa.
func (c *OpenSearchClient) getOrCreateIndex(ctx context.Context, indexName string) error {
	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndicesExistsReq{Indices: []string{indexName}},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error checking if index exists: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return nil
	}

	kb, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"aliases": map[string]any{indexName: map[string]any{}},
	})
	if err != nil {
		return fmt.Errorf("marshaling create index body: %w", err)
	}

	// Settings and mappings come from the index template (generationPattern).
	createResp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndicesCreateReq{
			Index: GenerationName(kb, time.Now()),
			Body:  bytes.NewReader(body),
		},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error creating index: %w", err)
	}
	defer createResp.Body.Close()

	if createResp.StatusCode != http.StatusOK && createResp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(createResp.Body)
		return fmt.Errorf("create index request failed with status %d: %s", createResp.StatusCode, string(bodyBytes))
	}
	return nil
}
