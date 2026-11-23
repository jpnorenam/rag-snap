package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// knowledgeBaseSummary is the API view of a knowledge base, derived from its
// backing index.
type knowledgeBaseSummary struct {
	Name         string `json:"name"`
	Index        string `json:"index"`
	Health       string `json:"health"`
	Status       string `json:"status"`
	DocsCount    string `json:"docs_count"`
	StoreSize    string `json:"store_size"`
	SourceCount  int    `json:"source_count"`
	DefaultLabel string `json:"default_label,omitempty"`
	// Legacy marks a base created before v1; it can only be deleted.
	Legacy bool `json:"legacy"`
	// ReadOnly marks a base whose sources, labels and existence cannot be
	// changed through the API (409); it can still be searched and exported.
	ReadOnly bool `json:"read_only"`
	// Subscription is set for a base subscribed to a Drive archive: its
	// state, last sync time and synced archive modified time.
	Subscription *knowledge.SubscriptionSummary `json:"subscription,omitempty"`
}

// createKnowledgeRequest is the body of POST /1.0/knowledge.
type createKnowledgeRequest struct {
	Name         string `json:"name"`
	DefaultLabel string `json:"default_label"`
}

// patchKnowledgeRequest is the body of PATCH /1.0/knowledge/{name}: set the
// base's default label, optionally backfilling unlabeled data.
type patchKnowledgeRequest struct {
	DefaultLabel    string `json:"default_label"`
	ApplyToExisting bool   `json:"apply_to_existing"`
}

// swagger:route GET /1.0/knowledge knowledge knowledgeList
//
// List knowledge bases.
//
// Each base carries two flags. "legacy": the base was created before v1; it
// can only be deleted, and every other request on it fails with 409.
// "read_only": the base is maintained by the feature that owns it; it can be
// searched and exported, but ingest, forget, label changes, delete and import
// into it fail with 409.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeList(w http.ResponseWriter, r *http.Request) {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	indexes, err := client.ListIndexes(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Exact source counts per index via a single terms aggregation (listing is
	// page-capped, so it would under-count large bases and starve others).
	sourceCounts, err := client.SourceCountsByIndex(r.Context())
	if err != nil {
		sourceCounts = map[string]int{}
	}

	bases := make([]knowledgeBaseSummary, 0, len(indexes))
	for _, idx := range indexes {
		name, _ := knowledge.KnowledgeBaseNameFromIndex(idx.Name)
		bases = append(bases, knowledgeBaseSummary{
			Name:         name,
			Index:        idx.Name,
			Health:       idx.Health,
			Status:       idx.Status,
			DocsCount:    idx.DocsCount,
			StoreSize:    idx.StoreSize,
			SourceCount:  sourceCounts[idx.Name],
			Legacy:       idx.Legacy,
			ReadOnly:     idx.ReadOnly,
			Subscription: idx.Subscription,
		})
	}
	respondSync(w, bases)
}

// swagger:route POST /1.0/knowledge knowledge knowledgeCreate
//
// Create a knowledge base.
//
// Fails with 409 when the base exists, when a legacy (pre-v1) base of the
// same name exists (delete the legacy base first), or when a Drive
// subscription uses the name.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeCreate(w http.ResponseWriter, r *http.Request) {
	var req createKnowledgeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		respondError(w, http.StatusBadRequest, "knowledge base name is required")
		return
	}
	if req.DefaultLabel != "" {
		if err := knowledge.ValidateLabel(req.DefaultLabel); err != nil {
			respondError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	index := knowledge.FullIndexName(req.Name)
	if err := client.RefuseLegacy(r.Context(), index); err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	exists, err := client.IndexExists(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if exists {
		respondError(w, http.StatusConflict, "knowledge base already exists: "+req.Name)
		return
	}
	if err := client.CreateIndex(r.Context(), index); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, knowledge.ErrNameTaken) {
			status = http.StatusConflict
		}
		respondError(w, status, err.Error())
		return
	}
	if req.DefaultLabel != "" {
		if err := client.SetDefaultLabel(r.Context(), index, req.DefaultLabel); err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	respondSync(w, knowledgeBaseSummary{Name: req.Name, Index: index, DefaultLabel: req.DefaultLabel})
}

// swagger:route PATCH /1.0/knowledge/{name} knowledge knowledgePatch
//
// Set a knowledge base's default label.
//
// Stores the default label. With apply_to_existing, unlabeled chunks and
// source records are backfilled as an async operation (explicit per-source
// labels are never overwritten); otherwise the update is synchronous. A
// read-only or legacy base fails with 409.
//
//	Responses:
//	  200: syncResponse
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgePatch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req patchKnowledgeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if err := knowledge.ValidateLabel(req.DefaultLabel); err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index := knowledge.FullIndexName(name)
	exists, err := client.IndexExists(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !exists {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return
	}

	if err := client.SetDefaultLabel(r.Context(), index, req.DefaultLabel); err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}

	if !req.ApplyToExisting {
		respondSync(w, map[string]any{"name": name, "default_label": req.DefaultLabel})
		return
	}

	// Backfill rewrites bulk data via _update_by_query, so it runs as an
	// operation like ingest and export do.
	op, err := s.ops.runTask(
		"Backfilling label for knowledge base "+name,
		map[string][]string{"knowledge": {"/1.0/knowledge/" + name}}, false,
		func(ctx context.Context, op *Operation) error {
			updated, err := client.BackfillLabel(ctx, index, req.DefaultLabel)
			if err != nil {
				return err
			}
			op.UpdateMetadata(map[string]any{"chunks_labeled": updated})
			return nil
		},
	)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}

// swagger:route GET /1.0/knowledge/{name} knowledge knowledgeGet
//
// Return knowledge base detail.
//
// Includes the chunk and source counts, the default label (and whether it is
// stored), and the "legacy" and "read_only" flags described under the list.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index := knowledge.FullIndexName(name)
	exists, err := client.IndexExists(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !exists {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return
	}

	legacy, err := client.IsLegacy(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	readOnly, err := client.IsReadOnly(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	count, err := client.CountDocuments(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sourceCounts, err := client.SourceCountsByIndex(r.Context())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defaultLabel, labelStored, err := client.GetDefaultLabel(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	view := map[string]any{
		"name":                 name,
		"index":                index,
		"chunk_count":          count,
		"source_count":         sourceCounts[index],
		"default_label":        defaultLabel,
		"default_label_stored": labelStored,
		"legacy":               legacy,
		"read_only":            readOnly,
	}
	switch sub, err := client.GetSubscription(r.Context(), name); {
	case err == nil:
		view["subscription"] = sub.Summary()
	case !errors.Is(err, knowledge.ErrSubscriptionNotFound):
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondSync(w, view)
}

// swagger:route DELETE /1.0/knowledge/{name} knowledge knowledgeDelete
//
// Delete a knowledge base.
//
// Deletes the base and its source metadata. No interactive confirmation at the
// API layer. A read-only base fails with 409, and so does a base subscribed to
// a Drive archive (remove the subscription instead). Deleting a legacy
// (pre-v1) base also removes its v0 source records.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index := knowledge.FullIndexName(name)
	exists, err := client.IndexExists(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !exists {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return
	}
	deleted, err := client.DeleteKnowledgeBase(r.Context(), index)
	if err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	respondSync(w, map[string]any{
		"name":            name,
		"sources_removed": deleted,
	})
}

// swagger:route GET /1.0/knowledge/{name}/sources knowledge sourcesList
//
// List the sources in a knowledge base.
//
// Each source has the fields described under source detail. A legacy (pre-v1)
// base lists no sources.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  500: errorResponse
func (s *Server) handleSourcesList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index := knowledge.FullIndexName(name)
	exists, err := client.IndexExists(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !exists {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return
	}
	sources, err := client.ListSourceMetadata(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Sources ingested before labels existed have no stored label; expose the
	// effective fallback so clients never re-derive it.
	for i := range sources {
		sources[i].Label = knowledge.ResolveLabel(sources[i].IndexName, sources[i].Label)
	}
	respondSync(w, sources)
}

// swagger:route GET /1.0/knowledge/{name}/sources/{id} knowledge sourceGet
//
// Return source metadata.
//
// Besides the extraction fields (file name, checksum, chunk counts, content
// type, title, label, status), a source reports where it came from in
// "origin": "kind" (upload, url, github or gitea), "location" (the file name,
// the URL, or "<repository>:<path>"), "version" (a repository file's blob
// hash) and "group_id" (the repository ingest it belongs to). Freshness:
// "ingested_at" (first ingest), "last_checked_at" (last ingest),
// "last_changed_at" (last ingest that changed the content). Review fields,
// kept across re-ingests: "last_verified_at" and "review_interval_days"
// (null until set), "verified_by", "description", "description_source".
// Times are "yyyy-MM-dd HH:mm:ss" in UTC. A legacy (pre-v1) base fails with
// 409.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleSourceGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	id := r.PathValue("id")
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	meta, err := client.GetSourceMetadata(r.Context(), knowledge.FullIndexName(name), id)
	if err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	meta.Label = knowledge.ResolveLabel(meta.IndexName, meta.Label)
	respondSync(w, meta)
}

// swagger:route DELETE /1.0/knowledge/{name}/sources/{id} knowledge sourceDelete
//
// Forget a source.
//
// Removes the source's chunks and metadata from the knowledge base. Other
// bases holding the same source ID are untouched. A read-only or legacy base
// fails with 409.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleSourceDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	id := r.PathValue("id")
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	index := knowledge.FullIndexName(name)
	deleted, err := client.ForgetSource(r.Context(), index, id)
	if err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	respondSync(w, map[string]any{
		"source_id":      id,
		"chunks_removed": deleted,
	})
}

// sourceErrorStatus maps a knowledge error to an HTTP status: a missing base
// or source is 404, a legacy (pre-v1), read-only or subscribed base, or a
// name used by a subscription, is 409, anything else 500.
func sourceErrorStatus(err error) int {
	switch {
	case errors.Is(err, knowledge.ErrKnowledgeBaseNotFound), errors.Is(err, knowledge.ErrSourceNotFound):
		return http.StatusNotFound
	case errors.Is(err, knowledge.ErrLegacyKnowledgeBase), errors.Is(err, knowledge.ErrReadOnly), errors.Is(err, knowledge.ErrSubscribed),
		errors.Is(err, knowledge.ErrNameTaken):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
