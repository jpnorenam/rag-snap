package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	DefaultSentenceTransformerName    = "huggingface/sentence-transformers/msmarco-distilbert-base-tas-b"
	defaultSentenceTransformerVersion = "1.0.2"

	// DefaultCrossEncoderName is the reranker `knowledge init` registers. Search's
	// MatchScoreThreshold assumes its output scale (a relevance logit, boundary 0):
	// changing the model means revisiting the threshold.
	DefaultCrossEncoderName    = "huggingface/cross-encoders/ms-marco-MiniLM-L-12-v2"
	defaultCrossEncoderVersion = "1.0.2"

	modelGroupName = "rag-snap-models"
)

// getOrCreateModelGroup searches for a model group named "rag-snap-models".
// If it exists, returns the model_group_id. If not, creates one and returns the new model_group_id.
func (c *OpenSearchClient) getOrCreateModelGroup(ctx context.Context) (string, error) {
	modelGroupID, err := c.findModelGroup(ctx, modelGroupName)
	if err != nil {
		return "", fmt.Errorf("error searching for model group: %w", err)
	}

	if modelGroupID != "" {
		return modelGroupID, nil
	}

	// Model group doesn't exist, create it
	modelGroupID, err = c.createModelGroup(ctx, modelGroupName)
	if err != nil {
		return "", fmt.Errorf("error creating model group: %w", err)
	}

	return modelGroupID, nil
}

// findModelGroup searches for a model group by name and returns its ID if found.
func (c *OpenSearchClient) findModelGroup(ctx context.Context, name string) (string, error) {
	searchBody := map[string]any{
		"query": map[string]any{
			"match": map[string]any{
				"name": name,
			},
		},
	}

	bodyBytes, err := json.Marshal(searchBody)
	if err != nil {
		return "", fmt.Errorf("error marshaling search query: %w", err)
	}

	req, err := c.newAuthenticatedRequest(http.MethodGet, "/_plugins/_ml/model_groups/_search", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("error executing search request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("search request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var searchResp modelGroupSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&searchResp); err != nil {
		return "", fmt.Errorf("error decoding search response: %w", err)
	}

	if searchResp.Hits.Total.Value > 0 {
		for _, hit := range searchResp.Hits.Hits {
			if hit.Source.Name == name {
				return hit.ID, nil
			}
		}
	}

	return "", nil
}

// createModelGroup creates a new model group with the given name and returns its ID.
func (c *OpenSearchClient) createModelGroup(ctx context.Context, name string) (string, error) {
	requestBody := map[string]any{
		"name":        name,
		"description": "Model group for RAG snap models",
	}

	bodyBytes, err := json.Marshal(requestBody)
	if err != nil {
		return "", fmt.Errorf("error marshaling request body: %w", err)
	}

	req, err := c.newAuthenticatedRequest(http.MethodPost, "/_plugins/_ml/model_groups/_register", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("error executing register request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("register request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var registerResp modelGroupRegisterResponse
	if err := json.NewDecoder(resp.Body).Decode(&registerResp); err != nil {
		return "", fmt.Errorf("error decoding register response: %w", err)
	}

	if registerResp.ModelGroupID == "" {
		return "", fmt.Errorf("model group created but no ID returned")
	}

	return registerResp.ModelGroupID, nil
}

// Response types for OpenSearch ML API

type modelGroupSearchResponse struct {
	Hits struct {
		Total struct {
			Value int `json:"value"`
		} `json:"total"`
		Hits []struct {
			ID     string `json:"_id"`
			Source struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"_source"`
		} `json:"hits"`
	} `json:"hits"`
}

type modelGroupRegisterResponse struct {
	ModelGroupID string `json:"model_group_id"`
	Status       string `json:"status"`
}

// registerAndDeploySentenceTransformer registers and deploys a TORCH_SCRIPT sentence transformer model.
// If modelName or modelVersion are empty, uses the default model.
// If the model is already deployed in the model group, returns the existing model ID.
func (c *OpenSearchClient) registerAndDeploySentenceTransformer(
	ctx context.Context,
	modelGroupID,
	modelName,
	modelVersion string,
) (string, error) {
	if modelName == "" {
		modelName = DefaultSentenceTransformerName
	}
	if modelVersion == "" {
		modelVersion = defaultSentenceTransformerVersion
	}

	// Check if model already exists in the model group
	existingModelID, err := c.findModelInGroup(ctx, modelGroupID, modelName)
	if err != nil {
		return "", fmt.Errorf("error checking for existing model: %w", err)
	}
	if existingModelID != "" {
		// Model already exists, check if it's deployed
		state, err := c.getModelState(ctx, existingModelID)
		if err != nil {
			return "", fmt.Errorf("error getting model state: %w", err)
		}
		if state == "DEPLOYED" {
			return existingModelID, nil
		}
		// Model exists but not deployed, deploy it
		if state == "REGISTERED" {
			if err := c.deployModel(ctx, existingModelID); err != nil {
				return "", fmt.Errorf("error deploying existing model: %w", err)
			}
			if err := c.waitForModelState(ctx, existingModelID, "DEPLOYED"); err != nil {
				return "", fmt.Errorf("error waiting for model deployment: %w", err)
			}
		}
		return existingModelID, nil
	}

	// Register the model
	modelID, err := c.registerModel(ctx, modelGroupID, modelName, modelVersion, "TORCH_SCRIPT", "TEXT_EMBEDDING")
	if err != nil {
		return "", fmt.Errorf("error registering sentence transformer model: %w", err)
	}

	// Wait for registration to complete
	if err := c.waitForModelState(ctx, modelID, "REGISTERED"); err != nil {
		return "", fmt.Errorf("error waiting for model registration: %w", err)
	}

	// Deploy the model
	if err := c.deployModel(ctx, modelID); err != nil {
		return "", fmt.Errorf("error deploying sentence transformer model: %w", err)
	}

	// Wait for deployment to complete
	if err := c.waitForModelState(ctx, modelID, "DEPLOYED"); err != nil {
		return "", fmt.Errorf("error waiting for model deployment: %w", err)
	}

	return modelID, nil
}

// registerAndDeployCrossEncoder registers and deploys a TORCH_SCRIPT cross-encoder model.
// If modelName or modelVersion are empty, uses the default model.
// If the model is already deployed in the model group, returns the existing model ID.
func (c *OpenSearchClient) registerAndDeployCrossEncoder(
	ctx context.Context,
	modelGroupID,
	modelName,
	modelVersion string,
) (string, error) {
	if modelName == "" {
		modelName = DefaultCrossEncoderName
	}
	if modelVersion == "" {
		modelVersion = defaultCrossEncoderVersion
	}

	// Check if model already exists in the model group
	existingModelID, err := c.findModelInGroup(ctx, modelGroupID, modelName)
	if err != nil {
		return "", fmt.Errorf("error checking for existing model: %w", err)
	}
	if existingModelID != "" {
		// Model already exists, check if it's deployed
		state, err := c.getModelState(ctx, existingModelID)
		if err != nil {
			return "", fmt.Errorf("error getting model state: %w", err)
		}
		if state == "DEPLOYED" {
			return existingModelID, nil
		}
		// Model exists but not deployed, deploy it
		if state == "REGISTERED" {
			if err := c.deployModel(ctx, existingModelID); err != nil {
				return "", fmt.Errorf("error deploying existing model: %w", err)
			}
			if err := c.waitForModelState(ctx, existingModelID, "DEPLOYED"); err != nil {
				return "", fmt.Errorf("error waiting for model deployment: %w", err)
			}
		}
		return existingModelID, nil
	}

	// Register the model
	modelID, err := c.registerModel(ctx, modelGroupID, modelName, modelVersion, "TORCH_SCRIPT", "TEXT_SIMILARITY")
	if err != nil {
		return "", fmt.Errorf("error registering cross-encoder model: %w", err)
	}

	// Wait for registration to complete
	if err := c.waitForModelState(ctx, modelID, "REGISTERED"); err != nil {
		return "", fmt.Errorf("error waiting for model registration: %w", err)
	}

	// Deploy the model
	if err := c.deployModel(ctx, modelID); err != nil {
		return "", fmt.Errorf("error deploying cross-encoder model: %w", err)
	}

	// Wait for deployment to complete
	if err := c.waitForModelState(ctx, modelID, "DEPLOYED"); err != nil {
		return "", fmt.Errorf("error waiting for model deployment: %w", err)
	}

	return modelID, nil
}

// findModelInGroup returns the model of the given name in a model group that
// init should reuse, or "" when there is none.
//
// It matches on name only. OpenSearch's model_version is a counter it assigns
// per model group (1, 2, ...), not the artifact version sent on register, so
// matching it against the artifact version never succeeded and every init
// registered and deployed another copy of the same model.
func (c *OpenSearchClient) findModelInGroup(ctx context.Context, modelGroupID, modelName string) (string, error) {
	searchBody := map[string]any{
		"size": 100,
		"query": map[string]any{
			"bool": map[string]any{
				"must": []map[string]any{
					{"term": map[string]any{"model_group_id": modelGroupID}},
					{"term": map[string]any{"name.keyword": modelName}},
				},
				// Registered weights are stored as extra documents with a
				// chunk_number; only the model documents carry a state.
				"must_not": []map[string]any{
					{"exists": map[string]any{"field": "chunk_number"}},
				},
			},
		},
	}

	bodyBytes, err := json.Marshal(searchBody)
	if err != nil {
		return "", fmt.Errorf("error marshaling search query: %w", err)
	}

	req, err := c.newAuthenticatedRequest(http.MethodGet, "/_plugins/_ml/models/_search", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("error executing search request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("search request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var searchResp modelSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&searchResp); err != nil {
		return "", fmt.Errorf("error decoding search response: %w", err)
	}

	candidates := make([]modelCandidate, 0, len(searchResp.Hits.Hits))
	for _, h := range searchResp.Hits.Hits {
		candidates = append(candidates, modelCandidate{ID: h.ID, State: h.Source.ModelState, Version: h.Source.ModelVersion})
	}
	return pickReusableModel(candidates), nil
}

// modelCandidate is one registered copy of a model, as pickReusableModel sees it.
type modelCandidate struct {
	ID, State, Version string
}

// pickReusableModel chooses which copy of a model init reuses: a deployed copy
// over a registered one, and among those the newest group version. Copies in
// any other state (failed, undeployed, still registering) are not reused.
func pickReusableModel(candidates []modelCandidate) string {
	rank := map[string]int{"DEPLOYED": 2, "REGISTERED": 1}
	best, bestRank, bestVersion := "", 0, -1
	for _, m := range candidates {
		r := rank[m.State]
		if r == 0 {
			continue
		}
		v, err := strconv.Atoi(m.Version)
		if err != nil {
			v = 0
		}
		if r > bestRank || (r == bestRank && v > bestVersion) {
			best, bestRank, bestVersion = m.ID, r, v
		}
	}
	return best
}

// DeployedModel describes an ML model that OpenSearch currently has deployed and can
// therefore serve. It is what a status view needs to tell the user which models are
// really available, as opposed to which model IDs are configured.
type DeployedModel struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Algorithm    string `json:"algorithm"`
	ModelVersion string `json:"model_version"`
	ModelGroupID string `json:"model_group_id"`
}

// maxDeployedModels caps the deployed-model search. A local RAG cluster deploys a
// handful of models, so this is effectively "all of them"; the result is not paginated.
const maxDeployedModels = 1000

// ListDeployedModels returns every ML model in state DEPLOYED. Models that are only
// registered are omitted: the question this answers is what can be used right now.
func (c *OpenSearchClient) ListDeployedModels(ctx context.Context) ([]DeployedModel, error) {
	searchBody := map[string]any{
		"size":    maxDeployedModels,
		"_source": []string{"name", "model_state", "algorithm", "model_version", "model_group_id"},
		"query": map[string]any{
			"term": map[string]any{
				"model_state": "DEPLOYED",
			},
		},
	}

	bodyBytes, err := json.Marshal(searchBody)
	if err != nil {
		return nil, fmt.Errorf("error marshaling search query: %w", err)
	}

	req, err := c.newAuthenticatedRequest(http.MethodPost, "/_plugins/_ml/models/_search", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("error executing search request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("search request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var searchResp modelSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&searchResp); err != nil {
		return nil, fmt.Errorf("error decoding search response: %w", err)
	}

	models := make([]DeployedModel, 0, len(searchResp.Hits.Hits))
	for _, hit := range searchResp.Hits.Hits {
		models = append(models, DeployedModel{
			ID:           hit.ID,
			Name:         hit.Source.Name,
			Algorithm:    hit.Source.Algorithm,
			ModelVersion: hit.Source.ModelVersion,
			ModelGroupID: hit.Source.ModelGroupID,
		})
	}

	return models, nil
}

// getModelState retrieves the current state of a model.
func (c *OpenSearchClient) getModelState(ctx context.Context, modelID string) (string, error) {
	req, err := c.newAuthenticatedRequest(http.MethodGet, fmt.Sprintf("/_plugins/_ml/models/%s", modelID), nil)
	if err != nil {
		return "", fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("error getting model: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("get model request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var modelResp modelStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&modelResp); err != nil {
		return "", fmt.Errorf("error decoding model response: %w", err)
	}

	return modelResp.ModelState, nil
}

// registerModel registers a model with OpenSearch ML plugin.
func (c *OpenSearchClient) registerModel(
	ctx context.Context,
	modelGroupID,
	modelName,
	modelVersion,
	modelFormat,
	functionName string,
) (string, error) {
	requestBody := map[string]any{
		"name":           modelName,
		"version":        modelVersion,
		"model_group_id": modelGroupID,
		"model_format":   modelFormat,
		"function_name":  functionName,
	}

	bodyBytes, err := json.Marshal(requestBody)
	if err != nil {
		return "", fmt.Errorf("error marshaling request body: %w", err)
	}

	req, err := c.newAuthenticatedRequest(http.MethodPost, "/_plugins/_ml/models/_register", bytes.NewReader(bodyBytes))
	if err != nil {
		return "", fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return "", fmt.Errorf("error executing register request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("register request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var registerResp modelRegisterResponse
	if err := json.NewDecoder(resp.Body).Decode(&registerResp); err != nil {
		return "", fmt.Errorf("error decoding register response: %w", err)
	}

	// Registration is async, we get a task_id. We need to poll for the model_id.
	if registerResp.ModelID != "" {
		return registerResp.ModelID, nil
	}

	if registerResp.TaskID != "" {
		return c.waitForTaskAndGetModelID(ctx, registerResp.TaskID)
	}

	return "", fmt.Errorf("no model_id or task_id returned from registration")
}

// deployModel deploys a registered model.
func (c *OpenSearchClient) deployModel(ctx context.Context, modelID string) error {
	req, err := c.newAuthenticatedRequest(http.MethodPost, fmt.Sprintf("/_plugins/_ml/models/%s/_deploy", modelID), nil)
	if err != nil {
		return fmt.Errorf("error creating request: %w", err)
	}

	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("error executing deploy request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("deploy request failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	return nil
}

// waitForTaskAndGetModelID polls a task until it completes and returns the model_id.
func (c *OpenSearchClient) waitForTaskAndGetModelID(ctx context.Context, taskID string) (string, error) {
	const (
		pollInterval = 2 * time.Second
		timeout      = 5 * time.Minute
	)

	start := time.Now()
	for {
		if time.Since(start) > timeout {
			return "", fmt.Errorf("timeout waiting for task %s to complete", taskID)
		}

		req, err := c.newAuthenticatedRequest(http.MethodGet, fmt.Sprintf("/_plugins/_ml/tasks/%s", taskID), nil)
		if err != nil {
			return "", fmt.Errorf("error creating request: %w", err)
		}

		resp, err := c.client.Client.Perform(req.WithContext(ctx))
		if err != nil {
			return "", fmt.Errorf("error getting task status: %w", err)
		}

		var taskResp taskStatusResponse
		if err := json.NewDecoder(resp.Body).Decode(&taskResp); err != nil {
			resp.Body.Close()
			return "", fmt.Errorf("error decoding task response: %w", err)
		}
		resp.Body.Close()

		switch taskResp.State {
		case "COMPLETED":
			if taskResp.ModelID != "" {
				return taskResp.ModelID, nil
			}
			return "", fmt.Errorf("task completed but no model_id returned")
		case "FAILED":
			return "", fmt.Errorf("task failed: %s", taskResp.Error)
		}

		time.Sleep(pollInterval)
	}
}

// waitForModelState polls the model status until it reaches the desired state.
func (c *OpenSearchClient) waitForModelState(ctx context.Context, modelID, desiredState string) error {
	const (
		pollInterval = 2 * time.Second
		timeout      = 5 * time.Minute
	)

	start := time.Now()
	for {
		if time.Since(start) > timeout {
			return fmt.Errorf("timeout waiting for model %s to reach state %s", modelID, desiredState)
		}

		req, err := c.newAuthenticatedRequest(http.MethodGet, fmt.Sprintf("/_plugins/_ml/models/%s", modelID), nil)
		if err != nil {
			return fmt.Errorf("error creating request: %w", err)
		}

		resp, err := c.client.Client.Perform(req.WithContext(ctx))
		if err != nil {
			return fmt.Errorf("error getting model status: %w", err)
		}

		var modelResp modelStatusResponse
		if err := json.NewDecoder(resp.Body).Decode(&modelResp); err != nil {
			resp.Body.Close()
			return fmt.Errorf("error decoding model response: %w", err)
		}
		resp.Body.Close()

		if modelResp.ModelState == desiredState {
			return nil
		}

		if modelResp.ModelState == "DEPLOY_FAILED" || modelResp.ModelState == "REGISTER_FAILED" {
			return fmt.Errorf("model reached failed state: %s", modelResp.ModelState)
		}

		time.Sleep(pollInterval)
	}
}

type modelRegisterResponse struct {
	TaskID  string `json:"task_id"`
	ModelID string `json:"model_id"`
	Status  string `json:"status"`
}

type modelSearchResponse struct {
	Hits struct {
		Total struct {
			Value int `json:"value"`
		} `json:"total"`
		Hits []struct {
			ID     string `json:"_id"`
			Source struct {
				Name         string `json:"name"`
				ModelVersion string `json:"model_version"`
				ModelGroupID string `json:"model_group_id"`
				ModelState   string `json:"model_state"`
				Algorithm    string `json:"algorithm"`
			} `json:"_source"`
		} `json:"hits"`
	} `json:"hits"`
}

type taskStatusResponse struct {
	ModelID string `json:"model_id"`
	State   string `json:"state"`
	Error   string `json:"error"`
}

type modelStatusResponse struct {
	ModelID    string `json:"model_id"`
	ModelState string `json:"model_state"`
}
