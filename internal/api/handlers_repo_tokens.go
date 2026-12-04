package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// repoTokenRequest is the body of PUT /1.0/repo-tokens/{label}.
type repoTokenRequest struct {
	// Forge is "github" or "gitea".
	Forge string `json:"forge"`
	// Host is the Gitea server's host[:port]; ignored for GitHub.
	Host  string `json:"host,omitempty"`
	Owner string `json:"owner,omitempty"`
	Token string `json:"token"`
}

// groupPatchRequest is the body of PATCH /1.0/knowledge/{name}/groups/{id}.
type groupPatchRequest struct {
	// TokenLabel is a stored token's label, "none" for no token, or "" for
	// the forge's default.
	TokenLabel *string `json:"token_label"`
}

// repoTokenDefaultRequest is the body of PUT /1.0/repo-token-defaults/{forge}.
type repoTokenDefaultRequest struct {
	// Label is the stored token to make the forge's default.
	Label string `json:"label"`
}

// repoTokenStatus maps token store errors to HTTP statuses.
func repoTokenStatus(err error) int {
	switch {
	case errors.Is(err, knowledge.ErrTokenNotFound):
		return http.StatusNotFound
	case errors.Is(err, knowledge.ErrInvalidTokenLabel), errors.Is(err, knowledge.ErrInvalidTokenEntry):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

// fromSocket refuses a request that did not come over the unix socket: tokens
// are entered from the CLI, never through the browser's loopback listener.
func fromSocket(w http.ResponseWriter, r *http.Request) bool {
	if transportFromRequest(r) != transportUnix {
		respondError(w, http.StatusForbidden, "repository tokens can only be added or removed from the CLI (rag-cli.rag knowledge token)")
		return false
	}
	return true
}

// swagger:route GET /1.0/repo-tokens knowledge repoTokensList
//
// List repository tokens.
//
// The daemon's labeled repository tokens: label, forge, host, owner, the last
// four characters ("last4"), when each was added, and "default" for each
// forge's default token. Tokens themselves are never returned.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleRepoTokensList(w http.ResponseWriter, _ *http.Request) {
	list, err := s.repoTokens.List()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondSync(w, list)
}

// swagger:route PUT /1.0/repo-tokens/{label} knowledge repoTokenPut
//
// Add or replace a repository token.
//
// Stores the token under the label, bound to its forge ("github" or
// "gitea"), host (Gitea only) and optional owner; it is only ever sent there.
// Only accepted on the unix socket (403 on the loopback listener). Returns
// the token's listing, without the token. 400 for an invalid label, forge,
// host or token.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleRepoTokenPut(w http.ResponseWriter, r *http.Request) {
	if !fromSocket(w, r) {
		return
	}
	var req repoTokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	info, err := s.repoTokens.Put(knowledge.RepoToken{
		Label: r.PathValue("label"), Forge: req.Forge, Host: req.Host, Owner: req.Owner, Token: req.Token,
	}, time.Now())
	if err != nil {
		respondError(w, repoTokenStatus(err), err.Error())
		return
	}
	respondSync(w, info)
}

// swagger:route DELETE /1.0/repo-tokens/{label} knowledge repoTokenDelete
//
// Remove a repository token.
//
// Repository ingests that name the label fail their next check until another
// label is assigned. Only accepted on the unix socket (403 on the loopback
// listener); 404 for an unknown label.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  500: errorResponse
func (s *Server) handleRepoTokenDelete(w http.ResponseWriter, r *http.Request) {
	if !fromSocket(w, r) {
		return
	}
	if err := s.repoTokens.Delete(r.PathValue("label")); err != nil {
		respondError(w, repoTokenStatus(err), err.Error())
		return
	}
	respondSync(w, map[string]string{})
}

// swagger:route PUT /1.0/repo-token-defaults/{forge} knowledge repoTokenDefaultPut
//
// Set a forge's default repository token.
//
// Makes the stored token "label" the default of its forge ("github" or
// "gitea"): repository ingests with no token chosen are read with it, where
// its host and owner binding fits. The token never leaves the daemon. 400
// when the token is for another forge; 404 for an unknown label.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  500: errorResponse
func (s *Server) handleRepoTokenDefaultPut(w http.ResponseWriter, r *http.Request) {
	var req repoTokenDefaultRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || req.Label == "" {
		respondError(w, http.StatusBadRequest, `the body must set "label"`)
		return
	}
	forge := r.PathValue("forge")
	t, err := s.repoTokens.Get(req.Label)
	if err != nil {
		respondError(w, repoTokenStatus(err), err.Error())
		return
	}
	if t.Forge != forge {
		respondError(w, http.StatusBadRequest, "token "+req.Label+" is for "+t.Forge+", not "+forge)
		return
	}
	info, err := s.repoTokens.SetDefault(req.Label)
	if err != nil {
		respondError(w, repoTokenStatus(err), err.Error())
		return
	}
	respondSync(w, info)
}

// swagger:route DELETE /1.0/repo-token-defaults/{forge} knowledge repoTokenDefaultDelete
//
// Clear a forge's default repository token.
//
// Repository ingests on the forge with no token chosen are then read without
// one. 400 for an unknown forge.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleRepoTokenDefaultDelete(w http.ResponseWriter, r *http.Request) {
	if err := s.repoTokens.ClearDefault(r.PathValue("forge")); err != nil {
		respondError(w, repoTokenStatus(err), err.Error())
		return
	}
	respondSync(w, map[string]string{})
}

// swagger:route DELETE /1.0/knowledge/{name}/groups/{id} knowledge knowledgeGroupDelete
//
// Forget a repository ingest.
//
// Removes every source ingested from the repository (chunks and records)
// and the ingest itself, so checks and refreshes no longer read it. Returns
// group_id, repository, sources_removed and chunks_removed. 404 for an
// unknown base or ingest; 409 for a read-only or legacy base, or while the
// base is being checked, refreshed or rebuilt.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeGroupDelete(w http.ResponseWriter, r *http.Request) {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	index := knowledge.FullIndexName(name)
	if exists, err := client.IndexExists(r.Context(), index); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	} else if !exists {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return
	}
	res, err := client.ForgetGroup(r.Context(), index, r.PathValue("id"))
	if err != nil {
		respondError(w, refreshErrorStatus(err), err.Error())
		return
	}
	respondSync(w, res)
}

// swagger:route PATCH /1.0/knowledge/{name}/groups/{id} knowledge knowledgeGroupPatch
//
// Set a repository ingest's token.
//
// Sets "token_label" (a stored token's label, "none" for no token, or ""
// for the forge's default token);
// the ingest's next check and refresh use it, and nothing is re-ingested. 400
// for a label the daemon does not hold or that is not bound to the ingest's
// repository; 404 for an unknown base or ingest; 409 for a read-only or
// legacy base.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeGroupPatch(w http.ResponseWriter, r *http.Request) {
	var req groupPatchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil || req.TokenLabel == nil {
		respondError(w, http.StatusBadRequest, `the body must set "token_label"`)
		return
	}
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	index := knowledge.FullIndexName(name)
	if exists, err := client.IndexExists(r.Context(), index); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	} else if !exists {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return
	}
	g, err := client.SetGroupTokenLabel(r.Context(), index, r.PathValue("id"), *req.TokenLabel, s.repoAuth())
	if err != nil {
		status := refreshErrorStatus(err)
		if errors.Is(err, knowledge.ErrTokenNotFound) || errors.Is(err, knowledge.ErrTokenBinding) || errors.Is(err, knowledge.ErrInvalidTokenLabel) {
			status = http.StatusBadRequest
		}
		respondError(w, status, err.Error())
		return
	}
	respondSync(w, map[string]string{"group_id": g.GroupID, "token_label": g.TokenLabel})
}
