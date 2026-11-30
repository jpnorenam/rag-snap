package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	opensearchapi "github.com/opensearch-project/opensearch-go/v4/opensearchapi"
)

const (
	// sourcesIndexName holds the source and repository-group records of every v1
	// knowledge base. Records are keyed by generation, so a generation being
	// built never overwrites the records of the one being served.
	sourcesIndexName = "rag-snap-sources"

	// maxRecords caps a single listing (OpenSearch's default result window).
	maxRecords = 10000

	StatusProcessing = "processing"
	StatusCompleted  = "completed"
	StatusFailed     = "failed"

	// DateFormat matches the OpenSearch date mapping format.
	DateFormat  = "2006-01-02 15:04:05"
	dateMapping = "yyyy-MM-dd HH:mm:ss"
)

// Record types stored in the sources index.
const (
	RecordTypeSource = "source"
	RecordTypeGroup  = "group"
)

// Origin kinds: where a source's content came from.
const (
	OriginUpload = "upload"
	OriginURL    = "url"
	OriginGitHub = "github"
	OriginGitea  = "gitea"
)

// Description provenance values.
const (
	DescriptionManual = "manual"
	DescriptionAI     = "ai"
)

var (
	// ErrKnowledgeBaseNotFound reports a base with no alias and no index.
	ErrKnowledgeBaseNotFound = errors.New("knowledge base not found")
	// ErrLegacyKnowledgeBase reports a base created before v1 (a concrete
	// index, not an alias over a generation). It can only be deleted.
	ErrLegacyKnowledgeBase = errors.New("knowledge base was created before v1")
	// ErrSourceNotFound reports a source id with no record in the base.
	ErrSourceNotFound = errors.New("source not found")
)

// Origin records where a source's content came from.
type Origin struct {
	// Kind is one of OriginUpload, OriginURL, OriginGitHub or OriginGitea.
	Kind string `json:"kind"`
	// Location is the uploaded file name, the URL, or "<repository>:<path>"
	// for repository files (the repository is "owner/repo" for GitHub and
	// "host/owner/repo" for Gitea).
	Location string `json:"location"`
	// Version is the origin's own version marker, when it has one: the git
	// blob hash for repository files.
	Version string `json:"version,omitempty"`
	// GroupID references the repository group the file came from.
	GroupID string `json:"group_id,omitempty"`
}

// SourceMetadata is the record of one ingested source in one generation of a
// knowledge base.
type SourceMetadata struct {
	RecordType    string `json:"record_type"`
	KB            string `json:"kb"`
	Generation    string `json:"generation"`
	SourceID      string `json:"source_id"`
	FileName      string `json:"file_name"`
	ContentType   string `json:"content_type,omitempty"`
	Checksum      string `json:"checksum"`
	IndexName     string `json:"index_name"`
	ChunkCount    int    `json:"chunk_count"`
	ChunkSize     int    `json:"chunk_size"`
	ChunkOverlap  int    `json:"chunk_overlap"`
	ContentLength int64  `json:"content_length"`
	Label         string `json:"label,omitempty"`
	Status        string `json:"status"`
	Title         string `json:"title,omitempty"`
	Author        string `json:"author,omitempty"`
	Language      string `json:"language,omitempty"`
	Origin        Origin `json:"origin"`

	// IngestedAt is when the source first entered the base; a forced
	// re-ingest keeps it.
	IngestedAt string `json:"ingested_at"`
	// UpdatedAt is when the record last changed (status, re-ingest).
	UpdatedAt string `json:"updated_at"`
	// LastCheckedAt is when the origin was last read.
	LastCheckedAt string `json:"last_checked_at,omitempty"`
	// LastChangedAt is when the content (checksum) last changed.
	LastChangedAt string `json:"last_changed_at,omitempty"`

	// Verification, review and description fields are empty after ingest and
	// survive a forced re-ingest. They are filled by later features.
	LastVerifiedAt     *string `json:"last_verified_at"`
	VerifiedBy         string  `json:"verified_by"`
	ReviewIntervalDays *int    `json:"review_interval_days"`
	Description        string  `json:"description"`
	DescriptionSource  string  `json:"description_source"`

	// Check fields: the last comparison with the origin (refresh.go). Empty
	// until a URL or repository source is first checked or refreshed, and
	// cleared when the source is re-ingested.
	CheckResult string `json:"check_result,omitempty"`
	CheckError  string `json:"check_error,omitempty"`
	CheckAt     string `json:"check_at,omitempty"`
}

// RepoGroup records one repository ingest: the files it produced reference
// it through Origin.GroupID.
type RepoGroup struct {
	RecordType string `json:"record_type"`
	KB         string `json:"kb"`
	Generation string `json:"generation"`
	IndexName  string `json:"index_name"`
	GroupID    string `json:"group_id"`
	// Origin.Kind is OriginGitHub or OriginGitea; Origin.Location is the
	// repository ("owner/repo", or "host/owner/repo" for Gitea).
	Origin Origin `json:"origin"`
	// Source is the repository as the user gave it ("owner/repo" or a Gitea
	// URL), so a refresh can list it again. Empty for groups recorded before
	// refresh existed (see SpecForGroup).
	Source        string   `json:"source,omitempty"`
	Branch        string   `json:"branch"`
	PathFilter    string   `json:"path_filter"`
	Extensions    []string `json:"extensions"`
	IngestedAt    string   `json:"ingested_at"`
	LastCheckedAt string   `json:"last_checked_at"`

	// Check fields (refresh.go): how many files match the selection upstream
	// but are not ingested yet, the last check's error and its time.
	AddedUpstream int    `json:"added_upstream,omitempty"`
	CheckError    string `json:"check_error,omitempty"`
	CheckAt       string `json:"check_at,omitempty"`
}

// NewRepoGroup builds the group record for a repository ingest. Its id is
// derived from everything that selects the files, so ingesting the same
// selection again updates the same group.
func NewRepoGroup(kind, repository, branch, pathFilter string, extensions []string) RepoGroup {
	exts := append([]string(nil), extensions...)
	sort.Strings(exts)
	sum := sha256.Sum256([]byte(strings.Join([]string{kind, repository, branch, pathFilter, strings.Join(exts, ",")}, "\x00")))
	return RepoGroup{
		RecordType: RecordTypeGroup,
		GroupID:    hex.EncodeToString(sum[:8]),
		Origin:     Origin{Kind: kind, Location: repository},
		Branch:     branch,
		PathFilter: pathFilter,
		Extensions: exts,
	}
}

// RepoLocation is the origin location of a file in a repository.
func RepoLocation(repository, path string) string {
	return repository + ":" + path
}

// recordID is the document id of a record: unique per generation, record type
// and key, so the same source id can live in several bases, and a generation
// being built never collides with the one being served.
func recordID(generation, recordType, key string) string {
	sum := sha256.Sum256([]byte(generation + "\x00" + recordType + "\x00" + key))
	return hex.EncodeToString(sum[:])
}

// CreateSourcesIndex creates the sources index if it does not exist.
func (c *OpenSearchClient) CreateSourcesIndex(ctx context.Context) error {
	return c.getOrCreateSourcesIndex(ctx)
}

// getOrCreateSourcesIndex checks if the sources index exists and creates it if not.
func (c *OpenSearchClient) getOrCreateSourcesIndex(ctx context.Context) error {
	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndicesExistsReq{
			Indices: []string{sourcesIndexName},
		},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error checking if sources index exists: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil
	}

	body := buildSourcesIndexBody()
	bodyBytes, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("error marshaling sources index body: %w", err)
	}

	createResp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndicesCreateReq{
			Index: sourcesIndexName,
			Body:  bytes.NewReader(bodyBytes),
		},
		nil,
	)
	if err != nil {
		return fmt.Errorf("error creating sources index: %w", err)
	}
	defer createResp.Body.Close()

	if createResp.StatusCode != http.StatusOK && createResp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(createResp.Body)
		// Another process created it between our check and create.
		if createResp.StatusCode == http.StatusBadRequest && strings.Contains(string(bodyBytes), "resource_already_exists_exception") {
			return nil
		}
		return fmt.Errorf("create sources index failed with status %d: %s", createResp.StatusCode, string(bodyBytes))
	}

	return nil
}

func buildSourcesIndexBody() map[string]any {
	keyword := map[string]any{"type": "keyword"}
	date := map[string]any{"type": "date", "format": dateMapping}
	body := map[string]any{
		"settings": map[string]any{
			"index": map[string]any{
				"number_of_shards":   "1",
				"number_of_replicas": "1",
			},
		},
		"mappings": map[string]any{
			"properties": map[string]any{
				// Shared by every record type.
				"record_type": keyword,
				"kb":          keyword,
				"generation":  keyword,
				"index_name":  keyword,
				"origin": map[string]any{
					"properties": map[string]any{
						"kind":     keyword,
						"location": keyword,
						"version":  keyword,
						"group_id": keyword,
					},
				},
				"ingested_at":     date,
				"last_checked_at": date,

				// Source records.
				"source_id":            keyword,
				"file_name":            keyword,
				"content_type":         keyword,
				"checksum":             keyword,
				"chunk_count":          map[string]any{"type": "integer"},
				"chunk_size":           map[string]any{"type": "integer"},
				"chunk_overlap":        map[string]any{"type": "integer"},
				"content_length":       map[string]any{"type": "long"},
				"label":                keyword,
				"status":               keyword,
				"updated_at":           date,
				"title":                map[string]any{"type": "text"},
				"author":               keyword,
				"language":             keyword,
				"last_changed_at":      date,
				"last_verified_at":     date,
				"verified_by":          keyword,
				"review_interval_days": map[string]any{"type": "integer"},
				"description":          map[string]any{"type": "text"},
				"description_source":   keyword,

				// Repository groups.
				"group_id":    keyword,
				"branch":      keyword,
				"path_filter": keyword,
				"source":      keyword,
				"extensions":  keyword,

				// Per-base rebuild locks.
				"lock_owner":      keyword,
				"lock_action":     keyword,
				"lock_started_at": date,
			},
		},
	}
	// Drive subscriptions (subscriptions.go) and origin checks (refresh.go).
	props := body["mappings"].(map[string]any)["properties"].(map[string]any)
	for field, mapping := range subscriptionMappingProperties() {
		props[field] = mapping
	}
	for field, mapping := range checkMappingProperties() {
		props[field] = mapping
	}
	return body
}

// currentGeneration returns the generation the base indexName serves, or
// ErrKnowledgeBaseNotFound / ErrLegacyKnowledgeBase.
func (c *OpenSearchClient) currentGeneration(ctx context.Context, indexName string) (string, error) {
	gen, err := c.ResolveGeneration(ctx, indexName)
	if err != nil {
		return "", err
	}
	if gen != "" {
		return gen, nil
	}
	exists, err := c.IndexExists(ctx, indexName)
	if err != nil {
		return "", err
	}
	if exists {
		return "", LegacyError(indexName)
	}
	name, nameErr := KnowledgeBaseNameFromIndex(indexName)
	if nameErr != nil {
		name = indexName
	}
	return "", fmt.Errorf("%w: %s", ErrKnowledgeBaseNotFound, name)
}

// putRecord writes a record document under id.
func (c *OpenSearchClient) putRecord(ctx context.Context, id string, doc any) error {
	if err := c.getOrCreateSourcesIndex(ctx); err != nil {
		return fmt.Errorf("ensuring sources index: %w", err)
	}
	bodyBytes, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("error marshaling record: %w", err)
	}
	path := fmt.Sprintf("/%s/_doc/%s", sourcesIndexName, url.PathEscape(id))
	req, err := c.newAuthenticatedRequest(http.MethodPut, path, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("error creating request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("error writing record: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("writing record failed with status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// getRecord reads the record id into out. found is false when it does not
// exist (or the sources index does not exist yet).
func (c *OpenSearchClient) getRecord(ctx context.Context, id string, out any) (bool, error) {
	path := fmt.Sprintf("/%s/_doc/%s", sourcesIndexName, url.PathEscape(id))
	req, err := c.newAuthenticatedRequest(http.MethodGet, path, nil)
	if err != nil {
		return false, fmt.Errorf("error creating request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return false, fmt.Errorf("error reading record: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return false, fmt.Errorf("reading record failed with status %d: %s", resp.StatusCode, string(body))
	}
	var doc struct {
		Source json.RawMessage `json:"_source"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return false, fmt.Errorf("error decoding record: %w", err)
	}
	if err := json.Unmarshal(doc.Source, out); err != nil {
		return false, fmt.Errorf("error decoding record: %w", err)
	}
	return true, nil
}

// searchRecords returns the _source of every record matching the filter
// clauses, up to maxRecords.
func (c *OpenSearchClient) searchRecords(ctx context.Context, filter []map[string]any) ([]json.RawMessage, error) {
	query := map[string]any{
		"query": map[string]any{"bool": map[string]any{"filter": filter}},
		"size":  maxRecords,
	}
	bodyBytes, err := json.Marshal(query)
	if err != nil {
		return nil, fmt.Errorf("error marshaling search query: %w", err)
	}
	path := fmt.Sprintf("/%s/_search", sourcesIndexName)
	req, err := c.newAuthenticatedRequest(http.MethodPost, path, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("error listing records: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("listing records failed with status %d: %s", resp.StatusCode, string(body))
	}
	var searchResp struct {
		Hits struct {
			Hits []struct {
				Source json.RawMessage `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&searchResp); err != nil {
		return nil, fmt.Errorf("error decoding search response: %w", err)
	}
	out := make([]json.RawMessage, 0, len(searchResp.Hits.Hits))
	for _, hit := range searchResp.Hits.Hits {
		out = append(out, hit.Source)
	}
	return out, nil
}

// deleteRecordsByQuery deletes every record matching the filter clauses and
// returns how many were deleted.
func (c *OpenSearchClient) deleteRecordsByQuery(ctx context.Context, filter []map[string]any) (int, error) {
	query := map[string]any{"query": map[string]any{"bool": map[string]any{"filter": filter}}}
	bodyBytes, err := json.Marshal(query)
	if err != nil {
		return 0, fmt.Errorf("error marshaling delete query: %w", err)
	}
	path := fmt.Sprintf("/%s/_delete_by_query?refresh=true&conflicts=proceed", sourcesIndexName)
	req, err := c.newAuthenticatedRequest(http.MethodPost, path, bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, fmt.Errorf("error creating request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return 0, fmt.Errorf("error deleting records: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("deleting records failed with status %d: %s", resp.StatusCode, string(body))
	}
	var deleteResp struct {
		Deleted int `json:"deleted"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&deleteResp); err != nil {
		return 0, fmt.Errorf("error decoding delete response: %w", err)
	}
	return deleteResp.Deleted, nil
}

func termFilter(field, value string) map[string]any {
	return map[string]any{"term": map[string]any{field: value}}
}

func termsFilter(field string, values []string) map[string]any {
	return map[string]any{"terms": map[string]any{field: values}}
}

// IndexSourceMetadata writes (upserts) a source record. meta.Generation must
// be set: records belong to a generation, not to a base name.
func (c *OpenSearchClient) IndexSourceMetadata(ctx context.Context, meta SourceMetadata) error {
	if meta.Generation == "" {
		return fmt.Errorf("source %q has no generation", meta.SourceID)
	}
	meta.RecordType = RecordTypeSource
	return c.putRecord(ctx, recordID(meta.Generation, RecordTypeSource, meta.SourceID), meta)
}

// UpdateSourceStatus updates the status and updated_at fields of a source record.
func (c *OpenSearchClient) UpdateSourceStatus(ctx context.Context, generation, sourceID, status string) error {
	if err := c.updateSourceFields(ctx, generation, sourceID, map[string]any{"status": status, "updated_at": now()}); err != nil {
		return fmt.Errorf("updating source status: %w", err)
	}
	return nil
}

// updateSourceFields merges fields into a source record (a partial update).
func (c *OpenSearchClient) updateSourceFields(ctx context.Context, generation, sourceID string, fields map[string]any) error {
	return c.updateRecordFields(ctx, recordID(generation, RecordTypeSource, sourceID), fields)
}

// updateRecordFields merges fields into the sources-index record id; a nil
// value clears a field.
func (c *OpenSearchClient) updateRecordFields(ctx context.Context, id string, fields map[string]any) error {
	return c.updateRecord(ctx, id, fields, false)
}

// updateRecord merges fields into a record; with visible it returns only once
// the change is searchable, so a listing right after shows it.
func (c *OpenSearchClient) updateRecord(ctx context.Context, id string, fields map[string]any, visible bool) error {
	bodyBytes, err := json.Marshal(map[string]any{"doc": fields})
	if err != nil {
		return fmt.Errorf("error marshaling update body: %w", err)
	}

	path := fmt.Sprintf("/%s/_update/%s", sourcesIndexName, url.PathEscape(id))
	if visible {
		path += "?refresh=wait_for"
	}
	req, err := c.newAuthenticatedRequest(http.MethodPost, path, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("error creating request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("error updating source record: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("update source record failed with status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// sourceRecord reads a source's record in one generation. It returns nil
// when there is none.
func (c *OpenSearchClient) sourceRecord(ctx context.Context, generation, sourceID string) (*SourceMetadata, error) {
	var meta SourceMetadata
	found, err := c.getRecord(ctx, recordID(generation, RecordTypeSource, sourceID), &meta)
	if err != nil || !found {
		return nil, err
	}
	return &meta, nil
}

// GetSourceMetadata returns a source's record in the generation the base
// indexName currently serves.
func (c *OpenSearchClient) GetSourceMetadata(ctx context.Context, indexName, sourceID string) (*SourceMetadata, error) {
	gen, err := c.currentGeneration(ctx, indexName)
	if err != nil {
		return nil, err
	}
	meta, err := c.sourceRecord(ctx, gen, sourceID)
	if err != nil {
		return nil, err
	}
	if meta == nil {
		return nil, fmt.Errorf("%w: '%s'", ErrSourceNotFound, sourceID)
	}
	return meta, nil
}

// servedGenerations returns the generations to read records from: the one
// behind indexName, or those behind every base when indexName is empty.
// Legacy and missing bases have none.
func (c *OpenSearchClient) servedGenerations(ctx context.Context, indexName string) ([]string, error) {
	pattern := indexName
	if pattern == "" {
		pattern = aliasPattern
	}
	aliases, err := c.resolveAliases(ctx, pattern)
	if err != nil {
		return nil, err
	}
	var gens []string
	for _, g := range aliases {
		gens = append(gens, g...)
	}
	sort.Strings(gens)
	return gens, nil
}

// ListSourceMetadata lists the source records of the base indexName, or of
// every base when indexName is empty. Only records of the generations being
// served are returned.
func (c *OpenSearchClient) ListSourceMetadata(ctx context.Context, indexName string) ([]SourceMetadata, error) {
	gens, err := c.servedGenerations(ctx, indexName)
	if err != nil || len(gens) == 0 {
		return nil, err
	}
	raw, err := c.searchRecords(ctx, []map[string]any{
		termFilter("record_type", RecordTypeSource),
		termsFilter("generation", gens),
	})
	if err != nil {
		return nil, err
	}
	sources := make([]SourceMetadata, 0, len(raw))
	for _, r := range raw {
		var meta SourceMetadata
		if err := json.Unmarshal(r, &meta); err != nil {
			return nil, fmt.Errorf("error decoding source record: %w", err)
		}
		sources = append(sources, meta)
	}
	sort.Slice(sources, func(i, j int) bool {
		if sources[i].IndexName != sources[j].IndexName {
			return sources[i].IndexName < sources[j].IndexName
		}
		return sources[i].SourceID < sources[j].SourceID
	})
	return sources, nil
}

// IndexRepoGroup writes a repository group record. Ingesting the
// same selection again keeps the group's first ingest time.
func (c *OpenSearchClient) IndexRepoGroup(ctx context.Context, group RepoGroup) error {
	if group.Generation == "" {
		return fmt.Errorf("repository group %q has no generation", group.GroupID)
	}
	group.RecordType = RecordTypeGroup
	id := recordID(group.Generation, RecordTypeGroup, group.GroupID)
	var prev RepoGroup
	found, err := c.getRecord(ctx, id, &prev)
	if err != nil {
		return err
	}
	if found && prev.IngestedAt != "" {
		group.IngestedAt = prev.IngestedAt
	}
	return c.putRecord(ctx, id, group)
}

// ListRepoGroups lists the repository groups of the base indexName,
// or of every base when indexName is empty.
func (c *OpenSearchClient) ListRepoGroups(ctx context.Context, indexName string) ([]RepoGroup, error) {
	gens, err := c.servedGenerations(ctx, indexName)
	if err != nil || len(gens) == 0 {
		return nil, err
	}
	raw, err := c.searchRecords(ctx, []map[string]any{
		termFilter("record_type", RecordTypeGroup),
		termsFilter("generation", gens),
	})
	if err != nil {
		return nil, err
	}
	groups := make([]RepoGroup, 0, len(raw))
	for _, r := range raw {
		var g RepoGroup
		if err := json.Unmarshal(r, &g); err != nil {
			return nil, fmt.Errorf("error decoding repository group: %w", err)
		}
		groups = append(groups, g)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].GroupID < groups[j].GroupID })
	return groups, nil
}

// SourceCountsByIndex returns the number of sources per knowledge base (keyed
// by its full index name) via a terms aggregation over the served
// generations, so callers get exact per-base totals without an N+1 fan-out.
func (c *OpenSearchClient) SourceCountsByIndex(ctx context.Context) (map[string]int, error) {
	aliases, err := c.resolveAliases(ctx, aliasPattern)
	if err != nil {
		return nil, err
	}
	baseOf := make(map[string]string)
	var gens []string
	for alias, gs := range aliases {
		for _, g := range gs {
			baseOf[g] = alias
			gens = append(gens, g)
		}
	}
	counts := map[string]int{}
	if len(gens) == 0 {
		return counts, nil
	}

	query := map[string]any{
		"size": 0,
		"query": map[string]any{"bool": map[string]any{"filter": []map[string]any{
			termFilter("record_type", RecordTypeSource),
			termsFilter("generation", gens),
		}}},
		"aggs": map[string]any{
			"by_generation": map[string]any{
				"terms": map[string]any{"field": "generation", "size": maxRecords},
			},
		},
	}
	bodyBytes, err := json.Marshal(query)
	if err != nil {
		return nil, fmt.Errorf("error marshaling aggregation query: %w", err)
	}

	path := fmt.Sprintf("/%s/_search", sourcesIndexName)
	req, err := c.newAuthenticatedRequest(http.MethodPost, path, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("error aggregating source metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return counts, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("aggregate source metadata failed with status %d: %s", resp.StatusCode, string(body))
	}

	var aggResp struct {
		Aggregations struct {
			ByGeneration struct {
				Buckets []struct {
					Key      string `json:"key"`
					DocCount int    `json:"doc_count"`
				} `json:"buckets"`
			} `json:"by_generation"`
		} `json:"aggregations"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&aggResp); err != nil {
		return nil, fmt.Errorf("error decoding aggregation response: %w", err)
	}
	for _, b := range aggResp.Aggregations.ByGeneration.Buckets {
		counts[baseOf[b.Key]] += b.DocCount
	}
	return counts, nil
}

// DeleteSourceMetadata deletes a source's record from the generation the base
// indexName currently serves. Other bases are untouched.
func (c *OpenSearchClient) DeleteSourceMetadata(ctx context.Context, indexName, sourceID string) error {
	gen, err := c.currentGeneration(ctx, indexName)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/%s/_doc/%s", sourcesIndexName, url.PathEscape(recordID(gen, RecordTypeSource, sourceID)))
	req, err := c.newAuthenticatedRequest(http.MethodDelete, path, nil)
	if err != nil {
		return fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("error deleting source metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%w: '%s'", ErrSourceNotFound, sourceID)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete source metadata failed with status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// deleteGenerationRecords deletes every record (sources and groups) of the
// given generations and returns how many source records were removed.
func (c *OpenSearchClient) deleteGenerationRecords(ctx context.Context, generations []string) (int, error) {
	if len(generations) == 0 {
		return 0, nil
	}
	// Delete-by-query only matches refreshed documents; without this, records
	// written moments ago (a rebuild that failed mid-load, a base deleted right
	// after an ingest) would survive their generation.
	if err := c.refresh(ctx, sourcesIndexName); err != nil {
		return 0, err
	}
	sources, err := c.deleteRecordsByQuery(ctx, []map[string]any{
		termFilter("record_type", RecordTypeSource),
		termsFilter("generation", generations),
	})
	if err != nil {
		return 0, err
	}
	if _, err := c.deleteRecordsByQuery(ctx, []map[string]any{termsFilter("generation", generations)}); err != nil {
		return sources, err
	}
	return sources, nil
}

// DeleteKnowledgeBase deletes a base: its generation(s), the records of those
// generations, and the alias. It returns the number of source records removed.
// A subscribed base is refused with a SubscribedError (its subscription is
// removed with the base by unsubscribing), then a read-only one. A legacy (v0)
// base is deleted with its v0 records; the v0 records index goes once no
// legacy base remains.
func (c *OpenSearchClient) DeleteKnowledgeBase(ctx context.Context, indexName string) (int, error) {
	if err := c.CheckDeletable(ctx, indexName); err != nil {
		return 0, err
	}
	return c.deleteBase(ctx, indexName)
}

// CheckDeletable runs DeleteKnowledgeBase's checks without deleting, so a
// caller can refuse before asking for confirmation: a subscribed base is
// refused with a SubscribedError, then a read-only one with a ReadOnlyError.
func (c *OpenSearchClient) CheckDeletable(ctx context.Context, indexName string) error {
	kb, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return err
	}
	if err := c.refuseSubscribed(ctx, kb); err != nil {
		return err
	}
	return c.CheckWritable(ctx, indexName)
}

// deleteBase is DeleteKnowledgeBase without its checks, for unsubscribe,
// which deletes a read-only base it owns. Deleting an index is not stopped by
// its write block.
func (c *OpenSearchClient) deleteBase(ctx context.Context, indexName string) (int, error) {
	legacy, err := c.IsLegacy(ctx, indexName)
	if err != nil {
		return 0, err
	}
	if legacy {
		return c.deleteLegacyBase(ctx, indexName)
	}
	gens, err := c.servedGenerations(ctx, indexName)
	if err != nil {
		return 0, err
	}
	// Records first: if deleting the index fails, the base still lists and
	// can be deleted again; the reverse would leave records no base owns.
	removed, err := c.deleteGenerationRecords(ctx, gens)
	if err != nil {
		return 0, fmt.Errorf("deleting source metadata: %w", err)
	}
	if err := c.DeleteIndex(ctx, indexName); err != nil {
		return removed, fmt.Errorf("deleting index: %w", err)
	}
	return removed, nil
}

// DeleteChunksBySourceID deletes all chunks with the given source_id from a KNN index.
// Returns the number of deleted documents.
func (c *OpenSearchClient) DeleteChunksBySourceID(ctx context.Context, indexName string, sourceID string) (int, error) {
	return c.deleteChunks(ctx, indexName, map[string]any{"term": map[string]any{"source_id": sourceID}})
}

// deleteChunks deletes the chunks of indexName matching query and returns how
// many were deleted. Only documents visible to search (refreshed) match.
func (c *OpenSearchClient) deleteChunks(ctx context.Context, indexName string, query map[string]any) (int, error) {
	bodyBytes, err := json.Marshal(map[string]any{"query": query})
	if err != nil {
		return 0, fmt.Errorf("error marshaling delete query: %w", err)
	}

	path := fmt.Sprintf("/%s/_delete_by_query?conflicts=proceed", indexName)
	req, err := c.newAuthenticatedRequest(http.MethodPost, path, bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return 0, fmt.Errorf("error deleting chunks: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("delete chunks failed with status %d: %s", resp.StatusCode, string(body))
	}

	var deleteResp struct {
		Deleted int `json:"deleted"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&deleteResp); err != nil {
		return 0, fmt.Errorf("error decoding delete response: %w", err)
	}

	return deleteResp.Deleted, nil
}

// now returns the current UTC time formatted for OpenSearch date fields.
func now() string {
	return time.Now().UTC().Format(DateFormat)
}
