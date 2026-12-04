package apiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/url"
	"os"
	"path/filepath"
)

// KnowledgeBase is the client view of a knowledge base summary from
// GET/POST /1.0/knowledge.
type KnowledgeBase struct {
	Name         string `json:"name"`
	Index        string `json:"index"`
	Health       string `json:"health"`
	Status       string `json:"status"`
	DocsCount    string `json:"docs_count"`
	StoreSize    string `json:"store_size"`
	DefaultLabel string `json:"default_label,omitempty"`
	Legacy       bool   `json:"legacy"`
	ReadOnly     bool   `json:"read_only"`
	// Subscription is set for a base kept in step with a Drive archive.
	Subscription *SubscriptionSummary `json:"subscription,omitempty"`
	// SourceHealth summarizes a custom base's source health; nil for
	// subscribed and legacy bases. (Health is OpenSearch's index health.)
	SourceHealth *BaseHealth `json:"source_health,omitempty"`
}

// HealthCounts is the number of a base's sources in each health state.
type HealthCounts struct {
	Fresh           int `json:"fresh"`
	Aging           int `json:"aging"`
	Stale           int `json:"stale"`
	UpdateAvailable int `json:"update_available"`
	Error           int `json:"error"`
}

// BaseHealth is a custom base's source health summary.
type BaseHealth struct {
	ReviewIntervalDays int          `json:"review_interval_days"`
	IntervalOverridden bool         `json:"interval_overridden"`
	Counts             HealthCounts `json:"counts"`
	Worst              string       `json:"worst,omitempty"`
}

// SourceHealth is a source's health state, age and review due date.
type SourceHealth struct {
	State   string `json:"state"`
	AgeDays int    `json:"age_days"`
	DueAt   string `json:"due_at"`
}

// SourceOrigin is where a source's content came from.
type SourceOrigin struct {
	Kind     string `json:"kind"`
	Location string `json:"location"`
	Version  string `json:"version,omitempty"`
	GroupID  string `json:"group_id,omitempty"`
}

// Source is the client view of source metadata.
type Source struct {
	SourceID           string       `json:"source_id"`
	KB                 string       `json:"kb"`
	FileName           string       `json:"file_name"`
	ContentType        string       `json:"content_type,omitempty"`
	Checksum           string       `json:"checksum"`
	IndexName          string       `json:"index_name"`
	ChunkCount         int          `json:"chunk_count"`
	ChunkSize          int          `json:"chunk_size"`
	ChunkOverlap       int          `json:"chunk_overlap"`
	ContentLength      int64        `json:"content_length"`
	Label              string       `json:"label,omitempty"`
	Status             string       `json:"status"`
	Title              string       `json:"title,omitempty"`
	Author             string       `json:"author,omitempty"`
	Language           string       `json:"language,omitempty"`
	Origin             SourceOrigin `json:"origin"`
	IngestedAt         string       `json:"ingested_at"`
	UpdatedAt          string       `json:"updated_at"`
	LastCheckedAt      string       `json:"last_checked_at,omitempty"`
	LastChangedAt      string       `json:"last_changed_at,omitempty"`
	LastVerifiedAt     *string      `json:"last_verified_at"`
	VerifiedBy         string       `json:"verified_by"`
	ReviewIntervalDays *int         `json:"review_interval_days"`
	Description        string       `json:"description"`
	DescriptionSource  string       `json:"description_source"`
	// Health is nil while the source is being ingested and in a subscribed base.
	Health *SourceHealth `json:"health,omitempty"`
	// Check is the last check against the origin; nil until the first.
	Check *SourceCheck `json:"check,omitempty"`
}

// SourceCheck is a source's last check against its origin.
type SourceCheck struct {
	Result    string `json:"result,omitempty"`
	CheckedAt string `json:"checked_at"`
	Error     string `json:"error,omitempty"`
}

// LoopbackInfo is the client view of the loopback listener's state from the
// GET /1.0 config summary. When Enabled, Address/URL give the resolved listen
// address and Token is the localhost bearer token — obtained here over the
// trusted unix socket so a client never reads the owner-only token file.
type LoopbackInfo struct {
	Enabled   bool   `json:"enabled"`
	Address   string `json:"address,omitempty"`
	URL       string `json:"url,omitempty"`
	Token     string `json:"token,omitempty"`
	TokenPath string `json:"token_path,omitempty"`
}

// ServerInfo fetches GET /1.0 and returns the loopback section of its config
// summary, so a trusted unix-socket client can discover the loopback listener's
// (OS-assigned) port and its bearer token.
func (c *Client) ServerInfo(ctx context.Context) (*LoopbackInfo, error) {
	var info struct {
		Config struct {
			Loopback LoopbackInfo `json:"loopback"`
		} `json:"config"`
	}
	if err := c.Sync(ctx, "GET", "/1.0", nil, &info); err != nil {
		return nil, err
	}
	return &info.Config.Loopback, nil
}

// SearchHit is the client view of a single search result. Label is the hit's
// resolved knowledge label (stored chunk label, or the daemon's index-name
// fallback for unlabeled chunks).
type SearchHit struct {
	Score     float64 `json:"score"`
	Base      string  `json:"base"`
	SourceID  string  `json:"source_id"`
	CreatedAt string  `json:"created_at"`
	Label     string  `json:"label"`
	Content   string  `json:"content"`
	// Matched is the daemon's verdict on whether the hit matches the query. It
	// is nil when the daemon predates the field.
	Matched *bool `json:"matched"`
}

// IsMatched reports whether the hit matches the query. A hit from a daemon
// that predates the matched field counts as matching, which shows every hit,
// as those daemons' clients did.
func (h SearchHit) IsMatched() bool {
	return h.Matched == nil || *h.Matched
}

// ListKnowledge returns all knowledge bases.
func (c *Client) ListKnowledge(ctx context.Context) ([]KnowledgeBase, error) {
	var bases []KnowledgeBase
	if err := c.Sync(ctx, "GET", "/1.0/knowledge", nil, &bases); err != nil {
		return nil, err
	}
	return bases, nil
}

// KapaSourceGroup is a kapa.ai source group: the id to select it by and its
// display name.
type KapaSourceGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// KapaSourceGroups is the daemon's kapa.ai listing. Configured is false when
// kapa.ai is disabled or not configured on the daemon.
type KapaSourceGroups struct {
	Configured bool              `json:"configured"`
	Groups     []KapaSourceGroup `json:"groups"`
}

// ListKapaSourceGroups returns the kapa.ai project's source groups.
func (c *Client) ListKapaSourceGroups(ctx context.Context) (*KapaSourceGroups, error) {
	var out KapaSourceGroups
	if err := c.Sync(ctx, "GET", "/1.0/kapa/source-groups", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateKnowledge creates a knowledge base by name. defaultLabel optionally
// sets the base's default knowledge label; empty leaves the convention-derived
// default in place.
func (c *Client) CreateKnowledge(ctx context.Context, name, defaultLabel string) (*KnowledgeBase, error) {
	var kb KnowledgeBase
	body := map[string]string{"name": name}
	if defaultLabel != "" {
		body["default_label"] = defaultLabel
	}
	if err := c.Sync(ctx, "POST", "/1.0/knowledge", body, &kb); err != nil {
		return nil, err
	}
	return &kb, nil
}

// GetKnowledge returns a single knowledge base's detail.
func (c *Client) GetKnowledge(ctx context.Context, name string) (*KnowledgeBase, error) {
	var kb KnowledgeBase
	if err := c.Sync(ctx, "GET", "/1.0/knowledge/"+name, nil, &kb); err != nil {
		return nil, err
	}
	return &kb, nil
}

// SetKnowledgeLabel sets a base's default knowledge label. When
// applyToExisting is set the daemon backfills unlabeled chunks and source
// records as an async operation and the operation URL is returned; otherwise
// the update is synchronous and the returned URL is empty.
func (c *Client) SetKnowledgeLabel(ctx context.Context, name, label string, applyToExisting bool) (string, error) {
	body := map[string]any{"default_label": label, "apply_to_existing": applyToExisting}
	if applyToExisting {
		return c.Async(ctx, "PATCH", "/1.0/knowledge/"+name, body)
	}
	return "", c.Sync(ctx, "PATCH", "/1.0/knowledge/"+name, body, nil)
}

// SetReviewInterval sets a base's own review interval in days, or clears it
// (days nil) so the base uses knowledge.review.days.
func (c *Client) SetReviewInterval(ctx context.Context, name string, days *int) error {
	return c.Sync(ctx, "PATCH", "/1.0/knowledge/"+name, map[string]any{"review_interval_days": days}, nil)
}

// VerifySource records that a source was checked and is still right,
// restarting its review clock, and returns its updated metadata.
func (c *Client) VerifySource(ctx context.Context, name, id string) (*Source, error) {
	var src Source
	// Repository source IDs contain slashes: escape so the ID stays one segment.
	path := sourcePath(name, id) + "/verify"
	if err := c.Sync(ctx, "POST", path, nil, &src); err != nil {
		return nil, err
	}
	return &src, nil
}

// DeleteKnowledge deletes a knowledge base and its sources.
func (c *Client) DeleteKnowledge(ctx context.Context, name string) error {
	return c.Sync(ctx, "DELETE", "/1.0/knowledge/"+name, nil, nil)
}

// ListSources lists the sources in a knowledge base.
func (c *Client) ListSources(ctx context.Context, name string) ([]Source, error) {
	var sources []Source
	if err := c.Sync(ctx, "GET", "/1.0/knowledge/"+name+"/sources", nil, &sources); err != nil {
		return nil, err
	}
	return sources, nil
}

// GetSource returns a single source's metadata.
func (c *Client) GetSource(ctx context.Context, name, id string) (*Source, error) {
	var src Source
	if err := c.Sync(ctx, "GET", sourcePath(name, id), nil, &src); err != nil {
		return nil, err
	}
	return &src, nil
}

// ForgottenRepoIngest is what forgetting a repository ingest removed.
type ForgottenRepoIngest struct {
	GroupID        string `json:"group_id"`
	Repository     string `json:"repository"`
	SourcesRemoved int    `json:"sources_removed"`
	ChunksRemoved  int    `json:"chunks_removed"`
}

// ForgetRepoIngest forgets a repository ingest and every file ingested from it.
func (c *Client) ForgetRepoIngest(ctx context.Context, name, groupID string) (*ForgottenRepoIngest, error) {
	var out ForgottenRepoIngest
	path := "/1.0/knowledge/" + url.PathEscape(name) + "/groups/" + url.PathEscape(groupID)
	if err := c.Sync(ctx, "DELETE", path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSource forgets a source (removes its chunks and metadata).
func (c *Client) DeleteSource(ctx context.Context, name, id string) error {
	return c.Sync(ctx, "DELETE", sourcePath(name, id), nil, nil)
}

// sourcePath is a source's path. Repository source IDs contain slashes, so the
// ID is escaped to stay one path segment.
func sourcePath(name, id string) string {
	return "/1.0/knowledge/" + url.PathEscape(name) + "/sources/" + url.PathEscape(id)
}

// Search runs hybrid search over the named bases and, when kapaGroups is
// non-empty, kapa.ai scoped to those source-group ids. warnings lists problems
// the daemon reported without failing the search, such as kapa.ai being
// unavailable.
func (c *Client) Search(ctx context.Context, query string, bases []string, count int, kapaGroups []string) (hits []SearchHit, warnings []string, err error) {
	body := map[string]any{"query": query, "bases": bases, "count": count}
	if len(kapaGroups) > 0 {
		body["kapa_groups"] = kapaGroups
	}
	env, err := c.doJSON(ctx, "POST", "/1.0/search", body)
	if err != nil {
		return nil, nil, err
	}
	if env.Type == responseTypeError {
		return nil, nil, apiError(env)
	}
	if len(env.Metadata) > 0 {
		if err := json.Unmarshal(env.Metadata, &hits); err != nil {
			return nil, nil, err
		}
	}
	return hits, env.Warnings, nil
}

// IngestURL starts an ingest operation for a single URL source and returns the
// operation URL. label optionally overrides the base's default knowledge label.
func (c *Client) IngestURL(ctx context.Context, name, sourceID, pageURL, label string) (string, error) {
	body := map[string]any{"source_id": sourceID, "url": pageURL}
	if label != "" {
		body["label"] = label
	}
	return c.Async(ctx, "POST", "/1.0/knowledge/"+name+"/sources", body)
}

// IngestFile uploads a local file to a knowledge base as a multipart ingest
// operation and returns the operation URL. label optionally overrides the
// base's default knowledge label.
func (c *Client) IngestFile(ctx context.Context, name, sourceID, path, label string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("opening file: %w", err)
	}
	defer f.Close()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if sourceID != "" {
		if err := mw.WriteField("source_id", sourceID); err != nil {
			return "", err
		}
	}
	if label != "" {
		if err := mw.WriteField("label", label); err != nil {
			return "", err
		}
	}
	part, err := mw.CreateFormFile("file", filepath.Base(path))
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(part, f); err != nil {
		return "", err
	}
	if err := mw.Close(); err != nil {
		return "", err
	}

	env, err := c.doRaw(ctx, "POST", "/1.0/knowledge/"+name+"/sources", &buf, mw.FormDataContentType())
	if err != nil {
		return "", err
	}
	if env.Type == responseTypeError {
		return "", apiError(env)
	}
	if env.Operation == "" {
		return "", fmt.Errorf("expected an async operation but got a %q response", env.Type)
	}
	return env.Operation, nil
}

// EngineInit starts the knowledge-engine init operation and returns the
// operation URL.
func (c *Client) EngineInit(ctx context.Context) (string, error) {
	return c.Async(ctx, "POST", "/1.0/knowledge-engine", nil)
}

// EngineModel is the client view of a model registered in the engine's model
// group, from GET /1.0/knowledge-engine/models.
type EngineModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	State       string `json:"state"`
	SizeBytes   int64  `json:"size_bytes"`
	WorkerNodes int    `json:"worker_nodes"`
	Role        string `json:"role"`
}

// ListEngineModels returns the engine's registered models with their deployment
// state and engine role.
func (c *Client) ListEngineModels(ctx context.Context) ([]EngineModel, error) {
	var models []EngineModel
	if err := c.Sync(ctx, "GET", "/1.0/knowledge-engine/models", nil, &models); err != nil {
		return nil, err
	}
	return models, nil
}

// DeleteEngineModel undeploys and deletes a model. force removes a model the
// engine currently uses.
func (c *Client) DeleteEngineModel(ctx context.Context, id string, force bool) error {
	path := "/1.0/knowledge-engine/models/" + id
	if force {
		path += "?force=true"
	}
	return c.Sync(ctx, "DELETE", path, nil, nil)
}

// Export starts an export operation for a knowledge base and returns the
// operation URL.
func (c *Client) Export(ctx context.Context, name, outputDir string, compress bool) (string, error) {
	body := map[string]any{"output_dir": outputDir, "compress": compress}
	return c.Async(ctx, "POST", "/1.0/knowledge/"+name+"/export", body)
}

// Import starts an import operation from a local export directory and returns
// the operation URL.
func (c *Client) Import(ctx context.Context, name, inputDir string, force bool) (string, error) {
	body := map[string]any{"name": name, "input_dir": inputDir, "force": force}
	return c.Async(ctx, "POST", "/1.0/knowledge/import", body)
}

// AnswerBatch posts a prepared batch manifest and returns the operation URL.
// The manifest is passed through as-is (it must match the API's expected JSON).
func (c *Client) AnswerBatch(ctx context.Context, manifest any) (string, error) {
	return c.Async(ctx, "POST", "/1.0/answer/batch", manifest)
}

// Prompt is the client view of one prompt slot: its effective value, the
// built-in default it falls back to, and whether an override is active. For
// generation slots it also carries the active variant name and the stored
// variant names. The daemon store is what chat sessions and batch runs are
// seeded from.
type Prompt struct {
	Name       string   `json:"name"`
	Value      string   `json:"value"`
	Default    string   `json:"default"`
	Customized bool     `json:"customized"`
	Active     string   `json:"active,omitempty"`
	Variants   []string `json:"variants,omitempty"`
}

// PromptVariant is the client view of one named variant's head value and
// metadata.
type PromptVariant struct {
	Name    string `json:"name"`
	Slot    string `json:"slot"`
	Value   string `json:"value"`
	Version int    `json:"version"`
	Active  bool   `json:"active"`
}

// PromptVariantSummary is the transcript-free view of a variant in a listing.
type PromptVariantSummary struct {
	Name     string `json:"name"`
	Versions int    `json:"versions"`
	Active   bool   `json:"active"`
}

// PromptVersion is one entry in a variant's version history.
type PromptVersion struct {
	Version int    `json:"version"`
	Value   string `json:"value"`
}

// ListPrompts returns the prompt templates in the daemon's canonical order.
func (c *Client) ListPrompts(ctx context.Context) ([]Prompt, error) {
	var prompts []Prompt
	if err := c.Sync(ctx, "GET", "/1.0/prompts", nil, &prompts); err != nil {
		return nil, err
	}
	return prompts, nil
}

// GetPrompt returns a single prompt template.
func (c *Client) GetPrompt(ctx context.Context, name string) (*Prompt, error) {
	var prompt Prompt
	if err := c.Sync(ctx, "GET", "/1.0/prompts/"+name, nil, &prompt); err != nil {
		return nil, err
	}
	return &prompt, nil
}

// SetPrompt stores a customization for a prompt template. An empty value is
// rejected by the daemon: reset a prompt with ResetPrompt instead.
func (c *Client) SetPrompt(ctx context.Context, name, value string) (*Prompt, error) {
	var prompt Prompt
	body := map[string]string{"value": value}
	if err := c.Sync(ctx, "PUT", "/1.0/prompts/"+name, body, &prompt); err != nil {
		return nil, err
	}
	return &prompt, nil
}

// ResetPrompt drops a prompt's customization so it resolves to the built-in
// default again. Resetting an uncustomized prompt succeeds as a no-op.
func (c *Client) ResetPrompt(ctx context.Context, name string) (*Prompt, error) {
	var prompt Prompt
	if err := c.Sync(ctx, "DELETE", "/1.0/prompts/"+name, nil, &prompt); err != nil {
		return nil, err
	}
	return &prompt, nil
}

// ListPromptVariants returns the variants of a generation slot.
func (c *Client) ListPromptVariants(ctx context.Context, slot string) ([]PromptVariantSummary, error) {
	var out []PromptVariantSummary
	if err := c.Sync(ctx, "GET", "/1.0/prompts/"+slot+"/variants", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetPromptVariant returns one variant's head value and metadata.
func (c *Client) GetPromptVariant(ctx context.Context, slot, name string) (*PromptVariant, error) {
	var v PromptVariant
	if err := c.Sync(ctx, "GET", "/1.0/prompts/"+slot+"/variants/"+name, nil, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// SavePromptVariant appends a new version to a variant, creating it if absent.
func (c *Client) SavePromptVariant(ctx context.Context, slot, name, value string) (*PromptVariant, error) {
	var v PromptVariant
	body := map[string]string{"value": value}
	if err := c.Sync(ctx, "PUT", "/1.0/prompts/"+slot+"/variants/"+name, body, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// CreatePromptVariant stores a new variant from an initial value, failing if the
// name is already in use.
func (c *Client) CreatePromptVariant(ctx context.Context, slot, name, value string) (*PromptVariant, error) {
	var v PromptVariant
	body := map[string]string{"name": name, "value": value}
	if err := c.Sync(ctx, "POST", "/1.0/prompts/"+slot+"/variants", body, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// DeletePromptVariant removes a variant. The active variant cannot be deleted.
func (c *Client) DeletePromptVariant(ctx context.Context, slot, name string) error {
	return c.Sync(ctx, "DELETE", "/1.0/prompts/"+slot+"/variants/"+name, nil, nil)
}

// PromptVariantVersions returns a variant's full version history.
func (c *Client) PromptVariantVersions(ctx context.Context, slot, name string) ([]PromptVersion, error) {
	var out []PromptVersion
	if err := c.Sync(ctx, "GET", "/1.0/prompts/"+slot+"/variants/"+name+"/versions", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RestorePromptVariant appends a new head version carrying an earlier version's
// content.
func (c *Client) RestorePromptVariant(ctx context.Context, slot, name string, version int) (*PromptVariant, error) {
	var v PromptVariant
	body := map[string]int{"version": version}
	if err := c.Sync(ctx, "POST", "/1.0/prompts/"+slot+"/variants/"+name+"/restore", body, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// ActivatePrompt points a slot's active pointer at a variant, or at the built-in
// default when name is empty.
func (c *Client) ActivatePrompt(ctx context.Context, slot, name string) (*Prompt, error) {
	var prompt Prompt
	body := map[string]string{"active": name}
	if err := c.Sync(ctx, "PATCH", "/1.0/prompts/"+slot, body, &prompt); err != nil {
		return nil, err
	}
	return &prompt, nil
}

// CheckKnowledge starts a check of a base, or of one source or repository
// ingest of it, and returns the operation URL.
func (c *Client) CheckKnowledge(ctx context.Context, name, source, group string) (string, error) {
	return c.Async(ctx, "POST", "/1.0/knowledge/"+url.PathEscape(name)+"/check", refreshBody(source, group))
}

// RefreshKnowledge starts a refresh of a base, or of one source or
// repository ingest of it, and returns the operation URL.
func (c *Client) RefreshKnowledge(ctx context.Context, name, source, group string) (string, error) {
	return c.Async(ctx, "POST", "/1.0/knowledge/"+url.PathEscape(name)+"/refresh", refreshBody(source, group))
}

// PublishKnowledge starts publishing a base to a Drive folder and returns the
// operation URL.
func (c *Client) PublishKnowledge(ctx context.Context, name, folderURL string) (string, error) {
	return c.Async(ctx, "POST", "/1.0/knowledge/"+url.PathEscape(name)+"/publish", map[string]any{"folder_url": folderURL})
}

func refreshBody(source, group string) map[string]any {
	body := map[string]any{}
	if source != "" {
		body["source"] = source
	}
	if group != "" {
		body["group"] = group
	}
	return body
}

// RepoIngest is a base's repository ingest from GET .../groups.
type RepoIngest struct {
	GroupID string `json:"group_id"`
	Origin  struct {
		Kind     string `json:"kind"`
		Location string `json:"location"`
	} `json:"origin"`
	TokenLabel    string   `json:"token_label,omitempty"`
	TokenInUse    string   `json:"token_in_use,omitempty"`
	TokenDefault  bool     `json:"token_default,omitempty"`
	Branch        string   `json:"branch"`
	PathFilter    string   `json:"path_filter"`
	Extensions    []string `json:"extensions"`
	Files         int      `json:"files"`
	LastCheckedAt string   `json:"last_checked_at"`
	Check         *struct {
		CheckedAt     string `json:"checked_at"`
		AddedUpstream int    `json:"added_upstream"`
		Error         string `json:"error,omitempty"`
	} `json:"check,omitempty"`
}

// ListRepoIngests lists a base's repository ingests.
func (c *Client) ListRepoIngests(ctx context.Context, name string) ([]RepoIngest, error) {
	var out []RepoIngest
	if err := c.Sync(ctx, "GET", "/1.0/knowledge/"+url.PathEscape(name)+"/groups", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RepoToken is a stored repository token as the daemon lists it: never the
// token itself.
type RepoToken struct {
	Label   string `json:"label"`
	Forge   string `json:"forge"`
	Host    string `json:"host"`
	Owner   string `json:"owner,omitempty"`
	Last4   string `json:"last4"`
	AddedAt string `json:"added_at"`
	Default bool   `json:"default,omitempty"`
}

// ListRepoTokens lists the daemon's repository tokens.
func (c *Client) ListRepoTokens(ctx context.Context) ([]RepoToken, error) {
	var out []RepoToken
	if err := c.Sync(ctx, "GET", "/1.0/repo-tokens", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// PutRepoToken stores token under label in the daemon, bound to forge
// ("github" or "gitea"), host (Gitea) and owner (optional).
func (c *Client) PutRepoToken(ctx context.Context, label, forge, host, owner, token string) (*RepoToken, error) {
	var out RepoToken
	body := map[string]string{"forge": forge, "host": host, "owner": owner, "token": token}
	if err := c.Sync(ctx, "PUT", "/1.0/repo-tokens/"+url.PathEscape(label), body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteRepoToken removes the daemon's token stored under label.
func (c *Client) DeleteRepoToken(ctx context.Context, label string) error {
	return c.Sync(ctx, "DELETE", "/1.0/repo-tokens/"+url.PathEscape(label), nil, nil)
}

// SetRepoTokenDefault makes the daemon's token label the default of forge.
func (c *Client) SetRepoTokenDefault(ctx context.Context, forge, label string) error {
	return c.Sync(ctx, "PUT", "/1.0/repo-token-defaults/"+url.PathEscape(forge), map[string]string{"label": label}, nil)
}

// ClearRepoTokenDefault removes the daemon's default token of forge.
func (c *Client) ClearRepoTokenDefault(ctx context.Context, forge string) error {
	return c.Sync(ctx, "DELETE", "/1.0/repo-token-defaults/"+url.PathEscape(forge), nil, nil)
}

// SetRepoIngestToken sets a repository ingest's token label: a stored label,
// "none" for no token, or "" for the forge's default.
func (c *Client) SetRepoIngestToken(ctx context.Context, name, groupID, label string) error {
	path := "/1.0/knowledge/" + url.PathEscape(name) + "/groups/" + url.PathEscape(groupID)
	return c.Sync(ctx, "PATCH", path, map[string]string{"token_label": label}, nil)
}
