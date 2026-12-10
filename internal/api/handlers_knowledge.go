package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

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
	// SourceHealth summarizes a custom base's source health; absent for
	// subscribed and legacy bases. (Health above is OpenSearch's index health.)
	SourceHealth *knowledge.BaseHealth `json:"source_health,omitempty"`
}

// createKnowledgeRequest is the body of POST /1.0/knowledge.
type createKnowledgeRequest struct {
	Name         string `json:"name"`
	DefaultLabel string `json:"default_label"`
}

// patchKnowledgeRequest is the body of PATCH /1.0/knowledge/{name}, a partial
// update: each field is optional and an absent field is left unchanged.
// default_label sets the base's default label, optionally backfilling
// unlabeled data (apply_to_existing). review_interval_days sets the base's own
// review interval, or clears it when null.
type patchKnowledgeRequest struct {
	DefaultLabel    *string `json:"default_label"`
	ApplyToExisting bool    `json:"apply_to_existing"`
	// ReviewIntervalDays is kept raw to tell an absent field from null.
	ReviewIntervalDays json.RawMessage `json:"review_interval_days"`
}

// reviewInterval reads review_interval_days: set reports whether the field
// was sent, and days is nil when it was null (clear the override).
func (p patchKnowledgeRequest) reviewInterval() (days *int, set bool, err error) {
	if len(p.ReviewIntervalDays) == 0 {
		return nil, false, nil
	}
	if string(p.ReviewIntervalDays) == "null" {
		return nil, true, nil
	}
	var n int
	if err := json.Unmarshal(p.ReviewIntervalDays, &n); err != nil {
		return nil, true, fmt.Errorf("review_interval_days must be a whole number of days from %d to %d, or null", knowledge.MinReviewDays, knowledge.MaxReviewDays)
	}
	if err := knowledge.ValidateReviewDays(n); err != nil {
		return nil, true, err
	}
	return &n, true, nil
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
// A custom base also carries "source_health": "review_interval_days" (its own
// interval, or knowledge.review.days), "interval_overridden", "counts" of its
// sources per state ("fresh", "aging", "stale", "update_available", "error")
// and "worst", the worst state present (absent when no source has a state). A
// source is aging past 75% of the interval and stale past all of it, measured
// from the later of its last change and its last verification; a source whose
// last check found its origin changed or gone is "update_available" until
// refreshed; a failed ingest is "error"; a source still being ingested is not
// counted. "auto_check_hours" is how often ragd checks web pages and
// repositories automatically (knowledge.check.hours), 0 when it does not.
// Subscribed and legacy bases have no "source_health". ("health" is OpenSearch's index health.)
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

	// Source health is a summary: when it cannot be computed the list is
	// still returned, without it.
	health, err := client.SourceHealthByBase(r.Context(), indexes, s.reviewDays(), time.Now())
	if err != nil {
		health = map[string]knowledge.BaseHealth{}
	}

	checkHours := s.checkHours()
	bases := make([]knowledgeBaseSummary, 0, len(indexes))
	for _, idx := range indexes {
		name, _ := knowledge.KnowledgeBaseNameFromIndex(idx.Name)
		var sourceHealth *knowledge.BaseHealth
		if h, ok := health[idx.Name]; ok {
			h.AutoCheckHours = checkHours
			sourceHealth = &h
		}
		bases = append(bases, knowledgeBaseSummary{
			SourceHealth: sourceHealth,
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
		switch {
		case errors.Is(err, knowledge.ErrNameTaken):
			status = http.StatusConflict
		case errors.Is(err, knowledge.ErrInvalidBaseName):
			status = http.StatusBadRequest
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
// Update a knowledge base's settings.
//
// A partial update: send any of default_label (with optional
// apply_to_existing) and review_interval_days; fields left out are unchanged.
// review_interval_days is a whole number of days from 1 to 3650 that the
// base's sources are judged against instead of knowledge.review.days, or null
// to go back to that default. With apply_to_existing, unlabeled chunks and
// source records are backfilled as an async operation (explicit per-source
// labels are never overwritten); otherwise the update is synchronous. A body
// with no field, or an invalid value, fails with 400; a read-only or legacy
// base fails with 409.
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
	days, intervalSet, err := req.reviewInterval()
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.DefaultLabel == nil && !intervalSet {
		respondError(w, http.StatusBadRequest, "nothing to update: send default_label or review_interval_days")
		return
	}
	if req.DefaultLabel == nil && req.ApplyToExisting {
		respondError(w, http.StatusBadRequest, "apply_to_existing needs default_label")
		return
	}
	if req.DefaultLabel != nil {
		if err := knowledge.ValidateLabel(*req.DefaultLabel); err != nil {
			respondError(w, http.StatusBadRequest, err.Error())
			return
		}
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

	result := map[string]any{"name": name}
	if intervalSet {
		if err := client.SetReviewInterval(r.Context(), index, days); err != nil {
			respondError(w, sourceErrorStatus(err), err.Error())
			return
		}
		result["review_interval_days"] = days
	}
	if req.DefaultLabel == nil {
		respondSync(w, result)
		return
	}

	label := *req.DefaultLabel
	if err := client.SetDefaultLabel(r.Context(), index, label); err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	result["default_label"] = label

	if !req.ApplyToExisting {
		respondSync(w, result)
		return
	}

	// Backfill rewrites bulk data via _update_by_query, so it runs as an
	// operation like ingest and export do.
	op, err := s.ops.runTask(
		"Backfilling label for knowledge base "+name,
		map[string][]string{"knowledge": {"/1.0/knowledge/" + name}}, false,
		func(ctx context.Context, op *Operation) error {
			updated, err := client.BackfillLabel(ctx, index, label)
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
// stored), and the "legacy" and "read_only" flags and "source_health"
// described under the list.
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
	days, overridden, ok, err := client.HealthInterval(r.Context(), index, s.reviewDays())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ok {
		sources, err := client.ListSourceMetadata(r.Context(), index)
		if err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
		health := knowledge.ComputeBaseHealth(sources, days, overridden, time.Now())
		health.AutoCheckHours = s.checkHours()
		view["source_health"] = health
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
	days, _, ok, err := client.HealthInterval(r.Context(), index, s.reviewDays())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		days = 0
	}
	// Sources ingested before labels existed have no stored label; the view
	// exposes the effective fallback so clients never re-derive it.
	now := time.Now()
	views := make([]sourceView, 0, len(sources))
	for _, src := range sources {
		views = append(views, newSourceView(src, days, now))
	}
	respondSync(w, views)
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
// Times are "yyyy-MM-dd HH:mm:ss" in UTC. In a custom base, a source also
// carries "health": "state" (fresh, aging, stale, update_available or error),
// "age_days" and "due_at", when it passes its review interval; it is absent
// while the source is being ingested and in a subscribed base. A URL or
// repository source that has been checked against its origin carries
// "check": "result" (up_to_date, update_available or removed_upstream),
// "checked_at", and "error" when the last check or refresh failed. A legacy (pre-v1) base fails
// with 409.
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
	index := knowledge.FullIndexName(name)
	meta, err := client.GetSourceMetadata(r.Context(), index, id)
	if err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	days, _, ok, err := client.HealthInterval(r.Context(), index, s.reviewDays())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		days = 0
	}
	respondSync(w, newSourceView(*meta, days, time.Now()))
}

// swagger:route POST /1.0/knowledge/{name}/sources/{id}/verify knowledge sourceVerify
//
// Verify a source.
//
// Records that the source was checked and is still right: last_verified_at
// becomes now, which restarts its review clock (its health becomes fresh).
// Only the time is recorded; verified_by stays empty. Returns the source's
// metadata with its health. A read-only or legacy base, a source still being
// ingested, or a web page or repository source (checked against its origin
// instead) fails with 409.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleSourceVerify(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	id := r.PathValue("id")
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
	now := time.Now()
	meta, err := client.VerifySource(r.Context(), index, id, now)
	if err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	days, _, ok, err := client.HealthInterval(r.Context(), index, s.reviewDays())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !ok {
		days = 0
	}
	respondSync(w, newSourceView(*meta, days, now))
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
	case errors.Is(err, knowledge.ErrInvalidBaseName):
		return http.StatusBadRequest
	case errors.Is(err, knowledge.ErrLegacyKnowledgeBase), errors.Is(err, knowledge.ErrReadOnly), errors.Is(err, knowledge.ErrSubscribed),
		errors.Is(err, knowledge.ErrNameTaken), errors.Is(err, knowledge.ErrSourceProcessing),
		errors.Is(err, knowledge.ErrVerifyRefreshable):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
