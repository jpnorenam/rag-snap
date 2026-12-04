package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// maxPreviewFiles caps the sampled paths returned by a repo preview; Total
// always carries the full match count.
const maxPreviewFiles = 200

// repoPreviewRequest is the body of POST /1.0/knowledge/repo-preview,
// mirroring the repo fields of an ingest batch item.
type repoPreviewRequest struct {
	Type       string   `json:"type"` // "github" or "gitea"
	Source     string   `json:"source"`
	Branch     string   `json:"branch,omitempty"`
	Path       string   `json:"path,omitempty"`
	Extensions []string `json:"extensions,omitempty"`
	// TokenLabel names a stored repository token; empty uses the default.
	TokenLabel string `json:"token_label,omitempty"`
}

// repoPreviewResponse lists the files a repo ingest would match.
type repoPreviewResponse struct {
	Files     []string `json:"files"`
	Total     int      `json:"total"`
	Truncated bool     `json:"truncated"`
}

// swagger:route POST /1.0/knowledge/repo-preview knowledge repoPreview
//
// Preview the files a repository ingest would match.
//
// Lists the files of a GitHub or Gitea repository that match the given branch,
// path prefix, and extensions, without ingesting anything. Uses the same source
// parsing, filtering and token choice (token_label, "none", or the forge's default) as
// ingestion. An unknown or unbound token label fails with 400. Returns a bounded sample of paths plus the full match count.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleRepoPreview(w http.ResponseWriter, r *http.Request) {
	var req repoPreviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Source = strings.TrimSpace(req.Source)
	if req.Source == "" {
		respondError(w, http.StatusBadRequest, "source is required")
		return
	}

	var kind string
	switch req.Type {
	case "github":
		kind = knowledge.OriginGitHub
	case "gitea":
		kind = knowledge.OriginGitea
	default:
		respondError(w, http.StatusBadRequest, `type must be "github" or "gitea"`)
		return
	}
	spec := knowledge.RepoSpec{Kind: kind, Source: req.Source, Branch: req.Branch, Path: req.Path,
		Extensions: req.Extensions, TokenLabel: req.TokenLabel}
	if err := s.repoAuth().CheckLabel(spec); err != nil {
		respondError(w, repoTokenErrorStatus(err), err.Error())
		return
	}
	_, listing, _, err := knowledge.ListRepo(spec, s.repoAuth())
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	entries, truncated := listing.Entries, listing.Truncated
	files := make([]string, 0, min(len(entries), maxPreviewFiles))
	for _, entry := range entries {
		if len(files) == maxPreviewFiles {
			break
		}
		files = append(files, entry.Path)
	}
	respondSync(w, repoPreviewResponse{Files: files, Total: len(entries), Truncated: truncated})
}

// repoTokenErrorStatus maps a token choice error: a bad source, label or
// binding is the request's fault (400); anything else, such as an unreadable
// store, is the daemon's (500).
func repoTokenErrorStatus(err error) int {
	if errors.Is(err, knowledge.ErrTokenNotFound) || errors.Is(err, knowledge.ErrTokenBinding) ||
		errors.Is(err, knowledge.ErrInvalidTokenLabel) || errors.Is(err, knowledge.ErrInvalidRepoSource) {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}
