package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// refreshRequest is the body of POST /1.0/knowledge/{name}/check and
// /refresh: an optional source ID, list of source IDs or repository ingest
// ID; none means the whole base.
type refreshRequest struct {
	Source  string   `json:"source"`
	Sources []string `json:"sources"`
	Group   string   `json:"group"`
}

// refreshErrorStatus maps the refresher's refusals to HTTP statuses.
func refreshErrorStatus(err error) int {
	switch {
	case errors.Is(err, knowledge.ErrNotRefreshable), errors.Is(err, knowledge.ErrScopeAmbiguous):
		return http.StatusBadRequest
	case errors.Is(err, knowledge.ErrGroupNotFound):
		return http.StatusNotFound
	case errors.Is(err, knowledge.ErrRebuildInProgress):
		return http.StatusConflict
	default:
		return sourceErrorStatus(err)
	}
}

// swagger:route POST /1.0/knowledge/{name}/check knowledge knowledgeCheck
//
// Check sources for updates.
//
// Compares the base's URL sources (extracted-content checksum) and
// repository ingests (each file's blob hash) with their origin, without
// re-embedding anything, and records the result on each source
// ("check_result": up_to_date, update_available or removed_upstream) and
// ingest ("added_upstream"). A source found unchanged is verified. Send
// "source" or "group" to check just one source or repository ingest, or
// "sources" (a list of source IDs) to check those of them that can be
// checked, where a repository file is compared on its own; send none for the
// whole base. Uploaded files are skipped. Runs as an
// operation whose metadata reports up_to_date, update_available,
// removed_upstream, added_upstream, skipped, failed and failures, with
// progress in sources_done / sources_total. An unknown base, source or group
// is 404; an uploaded source given as "source", or more than one field, 400; a read-only or legacy
// base, or a check or refresh of the base already running, 409.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeCheck(w http.ResponseWriter, r *http.Request) {
	s.startRefresh(w, r, knowledge.LockCheck)
}

// swagger:route POST /1.0/knowledge/{name}/refresh knowledge knowledgeRefresh
//
// Refresh sources from their origin.
//
// Re-ingests what changed: a changed URL source or repository file is
// replaced (its new chunks are written before the old ones are removed, so a
// failure leaves it serving its previous content and records the error),
// files new to a repository ingest's selection are ingested, and files gone
// from it are forgotten. Unchanged sources are not re-embedded; they are
// verified. Scope, statuses and progress as for check; the metadata reports
// updated, added, removed, unchanged, skipped, failed and failures.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeRefresh(w http.ResponseWriter, r *http.Request) {
	s.startRefresh(w, r, knowledge.LockRefresh)
}

// startRefresh validates the request and takes the base lock synchronously,
// then runs the check or refresh as an operation.
func (s *Server) startRefresh(w http.ResponseWriter, r *http.Request, action string) {
	var req refreshRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
	}
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	refresher := &knowledge.Refresher{Client: client, TikaURL: s.clients.tikaURL(), Auth: s.repoAuth()}
	pending, err := refresher.Begin(r.Context(), name, knowledge.RefreshScope{SourceID: req.Source, SourceIDs: req.Sources, GroupID: req.Group}, action)
	if err != nil {
		respondError(w, refreshErrorStatus(err), err.Error())
		return
	}

	what := fmt.Sprintf("knowledge base %q", name)
	switch {
	case req.Source != "":
		what = fmt.Sprintf("source %q of %q", req.Source, name)
	case len(req.Sources) == 1:
		what = fmt.Sprintf("source %q of %q", req.Sources[0], name)
	case len(req.Sources) > 1:
		what = fmt.Sprintf("%d sources of %q", len(req.Sources), name)
	case req.Group != "":
		what = fmt.Sprintf("repository ingest %s of %q", req.Group, name)
	}
	op, err := s.runRefreshOp(name, what, refresher, pending)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}

// runRefreshOp runs a begun check or refresh as an operation described
// "Checking <what>" or "Refreshing <what>", releasing the lock when the
// operation cannot be created.
func (s *Server) runRefreshOp(name, what string, refresher *knowledge.Refresher, pending *knowledge.PendingRefresh) (*Operation, error) {
	verb := "Checking"
	if pending.Action() == knowledge.LockRefresh {
		verb = "Refreshing"
	}
	op, err := s.ops.runTask(verb+" "+what, map[string][]string{"knowledge": {"/1.0/knowledge/" + name}}, true,
		func(ctx context.Context, op *Operation) error {
			refresher.Progress = func(done, total int) {
				op.UpdateMetadata(map[string]any{"sources_done": done, "sources_total": total})
			}
			report, err := pending.Run(ctx)
			if report != nil {
				op.UpdateMetadata(reportMetadata(report))
			}
			return err
		})
	if err != nil {
		pending.Release()
		return nil, err
	}
	return op, nil
}

// reportMetadata flattens a report into operation metadata.
func reportMetadata(rep *knowledge.RefreshReport) map[string]any {
	b, _ := json.Marshal(rep)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// groupView is a repository ingest with its file count and last check.
type groupView struct {
	GroupID string           `json:"group_id"`
	Origin  knowledge.Origin `json:"origin"`
	Source  string           `json:"source,omitempty"`
	// TokenLabel is the chosen token: a label, "none", or "" for the
	// forge's default.
	TokenLabel string `json:"token_label,omitempty"`
	// TokenInUse is the label of the token its checks and refreshes send,
	// "" when none is sent; TokenDefault says it is the forge's default.
	TokenInUse    string      `json:"token_in_use,omitempty"`
	TokenDefault  bool        `json:"token_default,omitempty"`
	Branch        string      `json:"branch"`
	PathFilter    string      `json:"path_filter"`
	Extensions    []string    `json:"extensions"`
	Files         int         `json:"files"`
	IngestedAt    string      `json:"ingested_at"`
	LastCheckedAt string      `json:"last_checked_at"`
	Check         *groupCheck `json:"check,omitempty"`
}

// groupCheck is a repository ingest's last check.
type groupCheck struct {
	CheckedAt     string `json:"checked_at"`
	AddedUpstream int    `json:"added_upstream"`
	Error         string `json:"error,omitempty"`
}

// swagger:route GET /1.0/knowledge/{name}/groups knowledge knowledgeGroups
//
// List repository ingests.
//
// Each repository ingest of the base: its repository ("origin"), branch,
// path filter and extensions, how many of the base's sources came from it
// ("files"), its token ("token_label": a label, "none", or empty for the
// forge's default; "token_in_use", the label actually sent, empty for none,
// and "token_default"), and its last check ("check": checked_at, added_upstream, the
// number of matching files not yet ingested, and error when the check
// failed). Use "group_id" to check or refresh one ingest.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeGroups(w http.ResponseWriter, r *http.Request) {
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
	if err := client.RefuseLegacy(r.Context(), index); err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	groups, err := client.ListRepoGroups(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sources, err := client.ListSourceMetadata(r.Context(), index)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	files := map[string]int{}
	for _, src := range sources {
		files[src.Origin.GroupID]++
	}
	auth := s.repoAuth()
	views := make([]groupView, 0, len(groups))
	for _, g := range groups {
		v := groupView{
			GroupID: g.GroupID, Origin: g.Origin, Source: g.Source, TokenLabel: g.TokenLabel, Branch: g.Branch,
			PathFilter: g.PathFilter, Extensions: g.Extensions, Files: files[g.GroupID],
			IngestedAt: g.IngestedAt, LastCheckedAt: g.LastCheckedAt,
		}
		v.TokenInUse, v.TokenDefault = auth.TokenInUse(knowledge.SpecForGroup(g))
		if g.CheckAt != "" {
			v.Check = &groupCheck{CheckedAt: g.CheckAt, AddedUpstream: g.AddedUpstream, Error: g.CheckError}
		}
		views = append(views, v)
	}
	respondSync(w, views)
}
