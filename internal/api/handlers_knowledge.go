package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/authz"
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
	// Team and Access are reported only when OpenFGA authorization is enabled:
	// the owning team (null when the base has none) and the caller's access.
	Team   *teamRef  `json:"team,omitempty"`
	Access *kbAccess `json:"access,omitempty"`
}

// teamRef is a knowledge base's owning team, encoded as null when it has none
// (so "team": null tells an administrator the base is unassigned).
type teamRef string

func (t teamRef) MarshalJSON() ([]byte, error) {
	if t == "" {
		return []byte("null"), nil
	}
	return json.Marshal(string(t))
}

// createKnowledgeRequest is the body of POST /1.0/knowledge.
type createKnowledgeRequest struct {
	Name         string `json:"name"`
	DefaultLabel string `json:"default_label"`
	// Team owns the new base. It is required for non-admin principals when
	// OpenFGA authorization is enabled, and rejected when it is not.
	Team string `json:"team,omitempty"`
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
// With OpenFGA authorization enabled a non-admin caller sees only the bases it
// can view, and each base reports its team (null when unassigned) and the
// caller's access.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  500: errorResponse
//	  503: errorResponse
func (s *Server) handleKnowledgeList(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	// visible is nil when the caller sees every base.
	var visible map[string]bool
	if !p.Admin && s.authzEnabled() {
		ids, err := s.authz.ListObjects(r.Context(), authzPrincipal(p), authz.RelViewer, authz.TypeKnowledgeBase)
		if err != nil {
			respondAuthzError(w, err)
			return
		}
		visible = make(map[string]bool, len(ids))
		for _, id := range ids {
			visible[id] = true
		}
	}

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
		if visible != nil && !visible[name] {
			continue
		}
		bases = append(bases, knowledgeBaseSummary{
			Name:        name,
			Index:       idx.Name,
			Health:      idx.Health,
			Status:      idx.Status,
			DocsCount:   idx.DocsCount,
			StoreSize:   idx.StoreSize,
			SourceCount: sourceCounts[idx.Name],
		})
	}
	if err := s.annotateBases(r.Context(), p, bases); err != nil {
		respondAuthzError(w, err)
		return
	}
	respondSync(w, bases)
}

// annotateBases fills in Team and Access when OpenFGA authorization is
// enabled. For an administrator a failure to read teams is logged and the
// teams left out, so local and admin listing keeps working during an outage;
// for anyone else it is an error (fail closed).
func (s *Server) annotateBases(ctx context.Context, p Principal, bases []knowledgeBaseSummary) error {
	if !s.authzEnabled() || len(bases) == 0 {
		return nil
	}
	names := make([]string, len(bases))
	for i := range bases {
		names[i] = bases[i].Name
	}
	access, err := s.kbAccessFor(ctx, p, names)
	if err != nil {
		return err
	}
	teams, err := s.kbTeams(ctx)
	if err != nil {
		if !p.Admin {
			return err
		}
		log.Printf("authz: listing teams for knowledge bases: %v", err)
	}
	for i := range bases {
		bases[i].Access = &access[i]
		if teams != nil {
			t := teamRef(teams[bases[i].Name])
			bases[i].Team = &t
		}
	}
	return nil
}

// swagger:route POST /1.0/knowledge knowledge knowledgeCreate
//
// Create a knowledge base.
//
// With OpenFGA authorization enabled, "team" names the owning team: required
// for non-admin callers (who must be its maintainer), optional for
// administrators (a base without a team is visible to administrators only).
// The name is refused while grants left over from a deleted base remain; the
// team is recorded after the index is created, and the index is deleted again
// if that fails. Without authorization a "team" is rejected with 400.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
//	  503: errorResponse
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
	req.Team = strings.TrimSpace(req.Team)
	if !s.authorizeNewBase(w, r, req.Name, req.Team) {
		return
	}

	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	index := knowledge.FullIndexName(req.Name)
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
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if req.Team != "" {
		if err := s.authz.Write(r.Context(), []authz.Tuple{kbTeamTuple(req.Name, req.Team)}, nil); err != nil {
			// Roll back: a base nobody but administrators can see is worse than
			// no base at all.
			if derr := client.DeleteIndex(context.WithoutCancel(r.Context()), index); derr != nil {
				log.Printf("authz: recording team %q for new knowledge base %q failed (%v), and deleting its index failed too: %v", req.Team, req.Name, err, derr)
			}
			respondAuthzError(w, err)
			return
		}
	}
	if req.DefaultLabel != "" {
		if err := client.SetDefaultLabel(r.Context(), index, req.DefaultLabel); err != nil {
			respondError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	out := knowledgeBaseSummary{Name: req.Name, Index: index, DefaultLabel: req.DefaultLabel}
	if s.authzEnabled() {
		// The creator is an administrator or a maintainer of the owning team,
		// and either way manages the new base.
		t := teamRef(req.Team)
		out.Team, out.Access = &t, &fullKBAccess
	}
	respondSync(w, out)
}

// kbTeamTuple records that team owns base.
func kbTeamTuple(base, team string) authz.Tuple {
	return authz.Tuple{User: authz.Team(team), Relation: authz.RelTeam, Object: authz.KnowledgeBase(base)}
}

// authorizeNewBase applies the team rules for creating or importing base name
// into team, answering and returning false on refusal:
//   - without OpenFGA, a team is rejected (400);
//   - a non-admin must name a team (400) and be its maintainer (403/404);
//   - an administrator's team must exist (404);
//   - grants left over from a deleted base with this name block it (409).
func (s *Server) authorizeNewBase(w http.ResponseWriter, r *http.Request, name, team string) bool {
	if !s.authzEnabled() {
		if team != "" {
			respondError(w, http.StatusBadRequest, errAuthzOff+": remove the team")
			return false
		}
		return true
	}
	p := principalOf(r)
	switch {
	case team == "" && !p.Admin:
		respondError(w, http.StatusBadRequest, "team is required: name the team that will own the knowledge base")
		return false
	case team != "" && p.Admin:
		ok, err := s.teamExists(r.Context(), team)
		if err != nil {
			respondAuthzError(w, err)
			return false
		}
		if !ok {
			respondError(w, http.StatusNotFound, "team not found: "+team)
			return false
		}
	case team != "":
		if !s.checkTeam(w, r, p, team, authz.RelMaintainer) {
			return false
		}
	}
	leftovers, err := s.authz.Read(r.Context(), authz.Tuple{Object: authz.KnowledgeBase(name)})
	if err != nil {
		respondAuthzError(w, err)
		return false
	}
	if len(leftovers) > 0 {
		respondError(w, http.StatusConflict, fmt.Sprintf(
			"the name %q is reserved by grants left over from a deleted knowledge base; an administrator must delete it (DELETE /1.0/knowledge/%s) before it can be reused",
			name, name))
		return false
	}
	return true
}

// swagger:route PATCH /1.0/knowledge/{name} knowledge knowledgePatch
//
// Set a knowledge base's default label.
//
// Stores the default label. With apply_to_existing, unlabeled chunks and
// source records are backfilled as an async operation (explicit per-source
// labels are never overwritten); otherwise the update is synchronous.
//
//	Responses:
//	  200: syncResponse
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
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
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if !req.ApplyToExisting {
		respondSync(w, map[string]any{"name": name, "default_label": req.DefaultLabel})
		return
	}

	// Backfill rewrites bulk data via _update_by_query, so it runs as an
	// operation like ingest and export do.
	op, err := s.ops.runTask(principalOf(r),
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
	out := map[string]any{
		"name":                 name,
		"index":                index,
		"chunk_count":          count,
		"source_count":         sourceCounts[index],
		"default_label":        defaultLabel,
		"default_label_stored": labelStored,
	}
	if s.authzEnabled() {
		p := principalOf(r)
		access, err := s.kbAccessFor(r.Context(), p, []string{name})
		if err != nil {
			respondAuthzError(w, err)
			return
		}
		out["access"] = access[0]
		team, err := s.teamOf(r.Context(), name)
		switch {
		case err == nil:
			out["team"] = teamRef(team)
		case !p.Admin:
			respondAuthzError(w, err)
			return
		default:
			log.Printf("authz: reading the team of %q: %v", name, err)
		}
	}
	respondSync(w, out)
}

// swagger:route DELETE /1.0/knowledge/{name} knowledge knowledgeDelete
//
// Delete a knowledge base.
//
// Deletes the base and its source metadata. No interactive confirmation at the
// API layer. With OpenFGA authorization enabled it also removes every grant on
// the base; an administrator's delete of a name with no index but leftover
// grants removes those grants (the cleanup path after a partial failure).
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  500: errorResponse
//	  503: errorResponse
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
		if s.authzEnabled() && principalOf(r).Admin {
			removed, err := s.removeBaseGrants(r.Context(), name)
			if err != nil {
				respondAuthzError(w, err)
				return
			}
			if removed > 0 {
				respondSync(w, map[string]any{"name": name, "sources_removed": 0, "grants_removed": removed})
				return
			}
		}
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return
	}
	if err := client.DeleteIndex(r.Context(), index); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	deleted, err := client.DeleteSourceMetadataByIndex(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]any{
		"name":            name,
		"sources_removed": deleted,
	}
	if s.authzEnabled() {
		removed, err := s.removeBaseGrants(r.Context(), name)
		if err != nil {
			log.Printf("authz: knowledge base %q deleted, but removing its grants failed: %v", name, err)
			respondError(w, http.StatusServiceUnavailable, fmt.Sprintf(
				"knowledge base %q was deleted, but its grants could not be removed; an administrator must delete it again to clean them up", name))
			return
		}
		out["grants_removed"] = removed
	}
	respondSync(w, out)
}

// removeBaseGrants deletes every tuple on base name and returns how many.
func (s *Server) removeBaseGrants(ctx context.Context, name string) (int, error) {
	tuples, err := s.authz.Read(ctx, authz.Tuple{Object: authz.KnowledgeBase(name)})
	if err != nil {
		return 0, err
	}
	if err := s.authz.DeleteAll(ctx, tuples); err != nil {
		return 0, err
	}
	return len(tuples), nil
}

// swagger:route GET /1.0/knowledge/{name}/sources knowledge sourcesList
//
// List the sources in a knowledge base.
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
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  500: errorResponse
func (s *Server) handleSourceGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	id := r.PathValue("id")
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	meta, err := client.GetSourceMetadata(r.Context(), id)
	if err != nil {
		respondError(w, http.StatusNotFound, err.Error())
		return
	}
	// Source IDs are global: one in another base is not found here, so a
	// caller allowed on this base cannot reach another base's sources.
	if meta.IndexName != knowledge.FullIndexName(name) {
		respondError(w, http.StatusNotFound, "source not found in knowledge base "+name+": "+id)
		return
	}
	meta.Label = knowledge.ResolveLabel(meta.IndexName, meta.Label)
	respondSync(w, meta)
}

// swagger:route DELETE /1.0/knowledge/{name}/sources/{id} knowledge sourceDelete
//
// Forget a source.
//
// Removes the source's chunks and metadata from the knowledge base.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  500: errorResponse
func (s *Server) handleSourceDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	id := r.PathValue("id")
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	meta, err := client.GetSourceMetadata(r.Context(), id)
	if err != nil {
		respondError(w, http.StatusNotFound, err.Error())
		return
	}
	index := knowledge.FullIndexName(name)
	if meta.IndexName != index {
		respondError(w, http.StatusNotFound, "source not found in knowledge base "+name+": "+id)
		return
	}
	deleted, err := client.DeleteChunksBySourceID(r.Context(), index, id)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := client.DeleteSourceMetadata(r.Context(), id); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondSync(w, map[string]any{
		"source_id":      id,
		"chunks_removed": deleted,
	})
}
