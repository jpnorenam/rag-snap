// Package knowledge manages the OpenSearch-backed knowledge bases: their
// generations and aliases, source records, ingest, search, export and import.
package knowledge

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/pkg/credentials"
	opensearch "github.com/opensearch-project/opensearch-go/v4"
	opensearchapi "github.com/opensearch-project/opensearch-go/v4/opensearchapi"
)

const (
	envOpenSearchUsername = "OPENSEARCH_USERNAME"
	envOpenSearchPassword = "OPENSEARCH_PASSWORD"

	// ConfEmbeddingModelID is the config key holding the deployed embedding model's ID.
	ConfEmbeddingModelID = "knowledge.model.embedding"
	// ConfRerankModelID is the config key holding the deployed rerank model's ID.
	ConfRerankModelID = "knowledge.model.rerank"
)

// OpenSearchClient talks to the OpenSearch knowledge store: indexes, ingest and
// search pipelines, ML models, and source metadata.
type OpenSearchClient struct {
	client           *opensearchapi.Client
	url              string
	username         string
	password         string
	embeddingModelID string
	ingestPipeline   string
	rerankModelID    string
	searchPipeline   string

	// subscriptionMappingReady records that EnsureSubscriptionMapping has
	// added the subscription fields to the sources index.
	subscriptionMappingReady atomic.Bool
	// checkMappingReady records that EnsureCheckMapping has added the origin
	// check fields to the sources index.
	checkMappingReady atomic.Bool
}

// URL returns the OpenSearch server URL.
func (c *OpenSearchClient) URL() string {
	return c.url
}

// EmbeddingModelID returns the embedding model id resolved during Init, if any.
func (c *OpenSearchClient) EmbeddingModelID() string {
	return c.embeddingModelID
}

// RerankModelID returns the rerank model id resolved during Init, if any.
func (c *OpenSearchClient) RerankModelID() string {
	return c.rerankModelID
}

// headerTransport wraps an http.RoundTripper and adds default headers to all requests.
type headerTransport struct {
	transport http.RoundTripper
}

// InitHooks receives facts Init resolves early, so a caller can surface them
// before the later steps run — and before they can fail. The model IDs are known
// a third of the way into Init but are useless to an operator who only learns
// them if every remaining step succeeds. Individual fields may be nil.
type InitHooks struct {
	OnEmbeddingModel func(id string)
	OnRerankModel    func(id string)
	// OnSweptGenerations receives the unused generations init removed (left
	// behind by an interrupted rebuild); it is not called when none were.
	OnSweptGenerations func(generations []string)
}

// InitPipelines initializes OpenSearch pipelines, models, indexes, and templates.
func (c *OpenSearchClient) InitPipelines(ctx context.Context, hooks InitHooks) error {
	if err := c.Init(ctx, hooks); err != nil {
		return fmt.Errorf("error initializing OpenSearch client: %w", err)
	}
	return nil
}

// ListIndexes retrieves all indexes matching the knowledge base pattern, with
// each subscribed base's subscription summary.
func (c *OpenSearchClient) ListIndexes(ctx context.Context) ([]IndexInfo, error) {
	bases, err := c.catIndexes(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.attachSubscriptions(ctx, bases); err != nil {
		return nil, fmt.Errorf("listing subscriptions: %w", err)
	}
	return bases, nil
}

// CreateIndex ensures the named base exists. A legacy (v0) base of the same
// name is refused: it must be deleted first. A name used by a subscription is
// refused with a NameTakenError.
func (c *OpenSearchClient) CreateIndex(ctx context.Context, indexName string) error {
	if name, err := KnowledgeBaseNameFromIndex(indexName); err == nil {
		if err := ValidateBaseName(name); err != nil {
			return err
		}
	}
	legacy, err := c.IsLegacy(ctx, indexName)
	if err != nil {
		return err
	}
	if legacy {
		return LegacyError(indexName)
	}
	// A subscribed name is taken even before its first sync creates the base.
	kb, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return err
	}
	if err := c.refuseSubscribedName(ctx, kb); err != nil {
		return err
	}
	return c.getOrCreateIndex(ctx, indexName)
}

// NewClient creates and validates an OpenSearch client connection. It waits for the
// server to become ready (see checkServer), so it suits callers that can afford to
// block while a starting OpenSearch comes up — ingest, search, init.
func NewClient(baseURL string) (*OpenSearchClient, error) {
	if err := common.Handshake(context.Background(), baseURL, "Connecting to OpenSearch", "9200"); err != nil {
		return nil, err
	}

	client, err := newClient(baseURL)
	if err != nil {
		return nil, err
	}

	if err := checkServer(client.client); err != nil {
		return nil, err
	}

	return client, nil
}

// NewClientNoWait creates an OpenSearch client and checks readiness exactly once,
// bounded by ctx. Unlike NewClient it never waits for a starting server: a caller
// that must answer promptly — a status probe, where "unreachable" is a valid answer
// and a minute-long stall is not — cannot use NewClient's retry-until-ready loop.
func NewClientNoWait(ctx context.Context, baseURL string) (*OpenSearchClient, error) {
	client, err := newClient(baseURL)
	if err != nil {
		return nil, err
	}

	if err := client.Ping(ctx); err != nil {
		return nil, err
	}

	return client, nil
}

// newClient builds the client from the environment credentials without contacting
// the server. Reachability is the caller's decision: see NewClient (wait) and
// NewClientNoWait (fail fast).
func newClient(baseURL string) (*OpenSearchClient, error) {
	username, err := lookupCredential(envOpenSearchUsername)
	if err != nil {
		return nil, err
	}
	password, err := lookupCredential(envOpenSearchPassword)
	if err != nil {
		return nil, err
	}

	osClient, err := newOpenSearchClient(baseURL, username, password)
	if err != nil {
		return nil, fmt.Errorf("error creating OpenSearch client: %w", err)
	}

	return &OpenSearchClient{
		client:   osClient,
		username: username,
		password: password,
		url:      baseURL,
	}, nil
}

// withProgress runs fn while displaying a progress spinner with the given message.
func withProgress(message string, fn func() error) error {
	stop := common.StartProgressSpinner(message)
	err := fn()
	stop()
	return err
}

// Init initializes the OpenSearch client by setting up models and pipelines.
// It creates or retrieves the model group, deploys models, and creates pipelines.
// Resolved model IDs are reported through hooks as soon as they are known; what
// the caller does with them (print, persist) is its own concern.
func (c *OpenSearchClient) Init(ctx context.Context, hooks InitHooks) error {
	// Get or create the model group
	var modelGroupID string
	if err := withProgress("Creating model group", func() error {
		var err error
		modelGroupID, err = c.getOrCreateModelGroup(ctx)
		return err
	}); err != nil {
		return fmt.Errorf("error setting up model group: %w", err)
	}

	// Register and deploy the sentence transformer for embeddings
	if err := withProgress("Setting up embedding model", func() error {
		embeddingModelID, err := c.registerAndDeploySentenceTransformer(ctx, modelGroupID, "", "")
		if err != nil {
			return err
		}
		c.embeddingModelID = embeddingModelID
		return nil
	}); err != nil {
		return fmt.Errorf("error setting up embedding model: %w", err)
	}
	// Report outside the closure: the spinner is stopped by then, so a hook that
	// writes to the terminal does not fight it for the line.
	if hooks.OnEmbeddingModel != nil {
		hooks.OnEmbeddingModel(c.embeddingModelID)
	}

	// Register and deploy the cross-encoder for reranking
	if err := withProgress("Setting up rerank model", func() error {
		rerankModelID, err := c.registerAndDeployCrossEncoder(ctx, modelGroupID, "", "")
		if err != nil {
			return err
		}
		c.rerankModelID = rerankModelID
		return nil
	}); err != nil {
		return fmt.Errorf("error setting up rerank model: %w", err)
	}
	if hooks.OnRerankModel != nil {
		hooks.OnRerankModel(c.rerankModelID)
	}

	// Create or update the ingest pipeline
	if err := withProgress("Setting up ingest pipeline", func() error {
		return c.getOrCreateIngestPipeline(ctx, c.embeddingModelID)
	}); err != nil {
		return fmt.Errorf("error setting up ingest pipeline: %w", err)
	}
	c.ingestPipeline = ingestPipelineName

	// Create or update the search pipeline
	if err := withProgress("Setting up search pipeline", func() error {
		return c.getOrCreateSearchPipeline(ctx, c.rerankModelID)
	}); err != nil {
		return fmt.Errorf("error setting up search pipeline: %w", err)
	}
	c.searchPipeline = searchPipelineName

	// Create or update the index template
	if err := withProgress("Setting up index template", func() error {
		return c.getOrCreateIndexTemplate(ctx)
	}); err != nil {
		return fmt.Errorf("error setting up index template: %w", err)
	}

	// Ensure the default index exists
	if err := withProgress("Setting up default index", func() error {
		return c.getOrCreateIndex(ctx, DefaultIndexName())
	}); err != nil {
		return fmt.Errorf("error setting up default index: %w", err)
	}

	// Ensure the sources metadata index exists
	if err := withProgress("Setting up sources metadata index", func() error {
		if err := c.getOrCreateSourcesIndex(ctx); err != nil {
			return err
		}
		// An index created before subscriptions gains their fields here.
		return c.EnsureSubscriptionMapping(ctx)
	}); err != nil {
		return fmt.Errorf("error setting up sources metadata index: %w", err)
	}

	// Remove generations an interrupted rebuild left behind.
	var swept []string
	if err := withProgress("Removing unused generations", func() error {
		var err error
		if swept, err = c.SweepGenerations(ctx); err != nil {
			return err
		}
		// v0 records outlive their bases if those were deleted by an older release.
		_, err = c.dropLegacyMetadataIndex(ctx)
		return err
	}); err != nil {
		return fmt.Errorf("error removing unused generations: %w", err)
	}
	if len(swept) > 0 && hooks.OnSweptGenerations != nil {
		hooks.OnSweptGenerations(swept)
	}

	return nil
}

// lookupCredential resolves an OpenSearch secret from the environment or, in the
// CLI, the credentials file (see pkg/credentials).
func lookupCredential(name string) (string, error) {
	v, found, err := credentials.Lookup(name)
	if err != nil {
		return "", err
	}
	if !found {
		if p := credentials.Path(); p != "" {
			return "", fmt.Errorf("%q env var is not set (or add it to %s)", name, p)
		}
		return "", fmt.Errorf("%q env var is not set", name)
	}
	return v, nil
}

func newOpenSearchClient(baseURL, username, password string) (*opensearchapi.Client, error) {
	client, err := opensearchapi.NewClient(opensearchapi.Config{
		Client: opensearch.Config{
			Addresses: []string{baseURL},
			Username:  username,
			Password:  password,
			Transport: &headerTransport{
				transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						InsecureSkipVerify: true,
					},
				},
			},
		},
	})
	if err != nil {
		return nil, err
	}
	return client, nil
}

func checkServer(client *opensearchapi.Client) error {
	stopProgress := common.StartProgressSpinner("Waiting for OpenSearch to be ready")
	defer stopProgress()

	const (
		retryInterval = 5 * time.Second
		waitTimeout   = 60 * time.Second
	)
	start := time.Now()
	for {
		resp, err := client.Cluster.Health(context.Background(), nil)
		if err != nil {
			if time.Since(start) > waitTimeout {
				return fmt.Errorf("opensearch not available\n\n%s\n%s",
					common.SuggestServerStartup(),
					common.SuggestServerLogs())
			}
			time.Sleep(retryInterval)
			continue
		}

		if resp.Inspect().Response.StatusCode == http.StatusOK {
			return nil
		}

		if time.Since(start) > waitTimeout {
			return fmt.Errorf("opensearch cluster not healthy\n\n%s\n%s",
				common.SuggestServerStartup(),
				common.SuggestServerLogs())
		}
		time.Sleep(retryInterval)
	}
}

func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return t.transport.RoundTrip(req)
}

// AuthenticatedURL returns the base URL with credentials embedded, and the given
// index path appended. Used to pass credentials to external tools like elasticdump.
func (c *OpenSearchClient) AuthenticatedURL(indexPath string) string {
	parsed, err := url.Parse(c.url)
	if err != nil {
		return c.url + indexPath
	}
	parsed.User = url.UserPassword(c.username, c.password)
	parsed.Path = indexPath
	return parsed.String()
}

// IndexExists returns true if the given index exists in OpenSearch.
func (c *OpenSearchClient) IndexExists(ctx context.Context, indexName string) (bool, error) {
	resp, err := c.client.Client.Do(
		ctx,
		opensearchapi.IndicesExistsReq{
			Indices: []string{indexName},
		},
		nil,
	)
	if err != nil {
		return false, fmt.Errorf("checking if index exists: %w", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

// CountDocuments returns the number of documents in the given index.
// Returns 0 and no error if the index does not yet exist.
func (c *OpenSearchClient) CountDocuments(ctx context.Context, indexName string) (int, error) {
	path := fmt.Sprintf("/%s/_count", indexName)
	resp, err := c.perform(ctx, http.MethodGet, path, nil)
	if err != nil {
		return 0, fmt.Errorf("counting documents: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return 0, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("count documents failed with status %d: %s", resp.StatusCode, string(body))
	}

	var countResp struct {
		Count int `json:"count"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&countResp); err != nil {
		return 0, fmt.Errorf("decoding count response: %w", err)
	}
	return countResp.Count, nil
}

// Ping reports whether OpenSearch answers an authenticated request. It is an
// HTTP-level health check: unlike a TCP dial it also proves the server is serving
// and the credentials are accepted, which is what a status view needs to claim the
// knowledge store is usable.
func (c *OpenSearchClient) Ping(ctx context.Context) error {
	resp, err := c.perform(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return fmt.Errorf("pinging OpenSearch: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("ping failed with status %d: %s", resp.StatusCode, string(body))
	}
	return nil
}

// perform builds a basic-authenticated request for path on the OpenSearch base URL and
// sends it. Use it for every raw REST call so none can drop ctx or the credentials.
func (c *OpenSearchClient) perform(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	return c.performAs(ctx, method, path, "", body)
}

// performAs is perform with an explicit Content-Type; "" keeps the JSON default
// that headerTransport applies.
func (c *OpenSearchClient) performAs(ctx context.Context, method, path, contentType string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, body)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	req.SetBasicAuth(c.username, c.password)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return c.client.Client.Perform(req)
}
