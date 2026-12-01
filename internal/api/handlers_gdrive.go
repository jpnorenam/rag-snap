package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// gdriveFlowTimeout bounds how long the daemon waits for the user to complete
// Google's consent screen before the pending flow is abandoned.
const gdriveFlowTimeout = 5 * time.Minute

// gdriveFlowState holds at most one in-progress OAuth flow. A second connect
// supersedes any prior pending flow. It is guarded by the enclosing mutex.
type gdriveFlowState struct {
	flow      *knowledge.DriveOAuthFlow
	pending   bool
	lastError string
	cancel    context.CancelFunc
}

// gdriveStatusView is the body of GET /1.0/knowledge/gdrive/status.
type gdriveStatusView struct {
	Configured bool   `json:"configured"`
	Connected  bool   `json:"connected"`
	Pending    bool   `json:"pending"`
	Account    string `json:"account,omitempty"`
	Error      string `json:"error,omitempty"`
	// Publish is the separate publish (drive.file) connection.
	Publish gdriveConnectionView `json:"publish"`
}

// gdriveConnectionView is one Drive connection's state.
type gdriveConnectionView struct {
	Connected bool   `json:"connected"`
	Pending   bool   `json:"pending"`
	Account   string `json:"account,omitempty"`
	Error     string `json:"error,omitempty"`
}

// flowSlot is the flow state of a connection kind. The caller holds gdriveMu.
func (s *Server) flowSlot(kind knowledge.DriveTokenKind) *gdriveFlowState {
	if kind == knowledge.DrivePublish {
		return &s.gdrivePublish
	}
	return &s.gdrive
}

// connectionStatus reports one connection: its flow state, and whether a
// usable token is stored (with the account, best-effort).
func (s *Server) connectionStatus(ctx context.Context, kind knowledge.DriveTokenKind, configured bool) gdriveConnectionView {
	s.gdriveMu.Lock()
	slot := s.flowSlot(kind)
	view := gdriveConnectionView{Pending: slot.pending, Error: slot.lastError}
	s.gdriveMu.Unlock()
	if configured && !view.Pending {
		if token, err := knowledge.DriveAccessTokenFor(ctx, s.ctx.Config, kind); err == nil && token != "" {
			view.Connected = true
			if email, err := knowledge.GetDriveAccountEmail(ctx, token); err == nil {
				view.Account = email
			}
		}
	}
	return view
}

// swagger:route GET /1.0/knowledge/gdrive/status knowledge gdriveStatus
//
// Report Google Drive connection status.
//
// Reports whether Drive import is configured, whether a valid token is stored,
// whether an OAuth flow is pending, and the connected account when available.
// The token itself is never returned.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
func (s *Server) handleGdriveStatus(w http.ResponseWriter, r *http.Request) {
	configured := knowledge.DriveConfigured(s.ctx.Config)
	read := s.connectionStatus(r.Context(), knowledge.DriveReadOnly, configured)
	respondSync(w, gdriveStatusView{
		Configured: configured,
		Connected:  read.Connected, Pending: read.Pending, Account: read.Account, Error: read.Error,
		Publish: s.connectionStatus(r.Context(), knowledge.DrivePublish, configured),
	})
}

// gdriveConnectView is the body of POST /1.0/knowledge/gdrive/connect.
type gdriveConnectView struct {
	ConsentURL string `json:"consent_url"`
}

// swagger:route POST /1.0/knowledge/gdrive/connect knowledge gdriveConnect
//
// Start the Google Drive OAuth flow.
//
// Starts a loopback OAuth flow in the background and returns the Google consent
// URL for the UI to open in a new tab. Does not block for consent; the UI polls
// status for completion.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  412: errorResponse
//	  500: errorResponse
func (s *Server) handleGdriveConnect(w http.ResponseWriter, _ *http.Request) {
	s.startGdriveFlow(w, knowledge.DriveReadOnly)
}

// swagger:route POST /1.0/knowledge/gdrive/publish/connect knowledge gdrivePublishConnect
//
// Start the Google Drive publish OAuth flow.
//
// Like gdrive/connect, but asks for the drive.file scope (only files this app
// creates) and stores a separate publish token. It never supersedes a pending
// read-only flow, nor the reverse.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  412: errorResponse
//	  500: errorResponse
func (s *Server) handleGdrivePublishConnect(w http.ResponseWriter, _ *http.Request) {
	s.startGdriveFlow(w, knowledge.DrivePublish)
}

// startGdriveFlow starts a background OAuth flow for kind and responds with
// its consent URL.
func (s *Server) startGdriveFlow(w http.ResponseWriter, kind knowledge.DriveTokenKind) {
	if !knowledge.DriveConfigured(s.ctx.Config) {
		respondError(w, http.StatusPreconditionFailed,
			"Google Drive is not configured: set gdrive.client.id and gdrive.client.secret (package config)")
		return
	}

	flow, err := knowledge.StartDriveOAuthFlowFor(s.ctx.Config, kind)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// A background context (not the request's) so the flow outlives the HTTP
	// request; a timeout bounds an abandoned consent.
	ctx, cancel := context.WithTimeout(context.Background(), gdriveFlowTimeout)

	s.gdriveMu.Lock()
	// Supersede any prior pending flow of the same kind.
	slot := s.flowSlot(kind)
	if slot.cancel != nil {
		slot.cancel()
	}
	*slot = gdriveFlowState{flow: flow, pending: true, cancel: cancel}
	s.gdriveMu.Unlock()

	go s.awaitGdriveFlow(ctx, cancel, flow, kind)

	respondSync(w, gdriveConnectView{ConsentURL: flow.ConsentURL()})
}

// awaitGdriveFlow blocks on the OAuth callback, persists the token on success,
// and records the outcome — but only while this flow is still the active one, so
// a superseded flow cannot clobber a newer flow's state.
func (s *Server) awaitGdriveFlow(ctx context.Context, cancel context.CancelFunc, flow *knowledge.DriveOAuthFlow, kind knowledge.DriveTokenKind) {
	defer cancel()
	tok, err := flow.Await(ctx, gdriveFlowTimeout)
	s.finishGdriveFlow(flow, kind, tok, err)
}

// finishGdriveFlow records a flow's outcome and stores its token, unless a
// newer flow of the same kind superseded it.
func (s *Server) finishGdriveFlow(flow *knowledge.DriveOAuthFlow, kind knowledge.DriveTokenKind, tok *knowledge.DriveToken, err error) {
	s.gdriveMu.Lock()
	defer s.gdriveMu.Unlock()
	slot := s.flowSlot(kind)
	if slot.flow != flow {
		return // superseded by a newer flow; leave its state untouched
	}
	slot.pending = false
	slot.cancel = nil
	if err != nil {
		slot.lastError = err.Error()
		return
	}
	if err := knowledge.SaveDriveTokenFor(kind, tok); err != nil {
		slot.lastError = err.Error()
		return
	}
	slot.lastError = ""
}

// swagger:route POST /1.0/knowledge/gdrive/disconnect knowledge gdriveDisconnect
//
// Disconnect Google Drive.
//
// Deletes the stored Drive token, disconnecting the account.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleGdriveDisconnect(w http.ResponseWriter, _ *http.Request) {
	s.disconnectGdrive(w, knowledge.DriveReadOnly)
}

// swagger:route POST /1.0/knowledge/gdrive/publish/disconnect knowledge gdrivePublishDisconnect
//
// Disconnect Google Drive publishing.
//
// Deletes only the publish token; the read-only connection is unchanged.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleGdrivePublishDisconnect(w http.ResponseWriter, _ *http.Request) {
	s.disconnectGdrive(w, knowledge.DrivePublish)
}

// disconnectGdrive deletes kind's token.
func (s *Server) disconnectGdrive(w http.ResponseWriter, kind knowledge.DriveTokenKind) {
	if err := knowledge.DeleteDriveTokenFor(kind); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.gdriveMu.Lock()
	s.flowSlot(kind).lastError = ""
	s.gdriveMu.Unlock()
	respondSync(w, map[string]string{"status": "disconnected"})
}

// gdriveResolveRequest is the body of POST /1.0/knowledge/gdrive/resolve.
type gdriveResolveRequest struct {
	URL string `json:"url"`
}

// gdriveArchiveView describes one discovered archive.
type gdriveArchiveView struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified,omitempty"`
	// MD5 is Drive's content checksum for the file, when Drive reports one.
	MD5 string `json:"md5,omitempty"`
	// Created is when the file was created in Drive, when Drive reports it.
	Created string `json:"created,omitempty"`
}

// gdriveResolveView is the body returned by resolve.
type gdriveResolveView struct {
	Kind     string              `json:"kind"` // "file" or "folder"
	Archives []gdriveArchiveView `json:"archives"`
}

// swagger:route POST /1.0/knowledge/gdrive/resolve knowledge gdriveResolve
//
// Resolve a Google Drive URL into archives.
//
// Resolves a Drive folder or file URL into the list of discovered .tar.gz
// archives, distinguishing not found, no access, and unrecognized-URL errors.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  412: errorResponse
//	  502: errorResponse
func (s *Server) handleGdriveResolve(w http.ResponseWriter, r *http.Request) {
	var req gdriveResolveRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		respondError(w, http.StatusBadRequest, "url is required")
		return
	}

	kind, resourceID, err := knowledge.ParseDriveURL(req.URL)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}

	token, err := knowledge.DriveAccessToken(r.Context(), s.ctx.Config)
	if err != nil {
		respondError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	if token == "" {
		respondError(w, http.StatusPreconditionFailed,
			"not connected to Google Drive: connect a Google account first")
		return
	}

	switch kind {
	case knowledge.DriveKindFolder:
		archives, err := knowledge.ListDriveArchives(r.Context(), resourceID, token)
		if err != nil {
			respondError(w, driveErrorStatus(err), driveErrorMessage(err))
			return
		}
		respondSync(w, gdriveResolveView{Kind: "folder", Archives: toArchiveViews(archives)})
	case knowledge.DriveKindFile:
		archive, err := knowledge.GetDriveFile(r.Context(), resourceID, token)
		if err != nil {
			respondError(w, driveErrorStatus(err), driveErrorMessage(err))
			return
		}
		respondSync(w, gdriveResolveView{Kind: "file", Archives: toArchiveViews([]knowledge.DriveArchive{archive})})
	}
}

// toArchiveViews maps Drive archives to their JSON views.
func toArchiveViews(archives []knowledge.DriveArchive) []gdriveArchiveView {
	views := make([]gdriveArchiveView, 0, len(archives))
	for _, a := range archives {
		views = append(views, gdriveArchiveView{ID: a.ID, Name: a.Name, Size: a.Size, Modified: a.Modified, MD5: a.MD5, Created: a.Created})
	}
	return views
}

// driveErrorStatus classifies a Drive API error into an HTTP status so the UI
// can render a specific message (not found / no access / other).
func driveErrorStatus(err error) int {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "HTTP 404"):
		return http.StatusNotFound
	case strings.Contains(msg, "HTTP 401"), strings.Contains(msg, "HTTP 403"):
		return http.StatusForbidden
	default:
		return http.StatusBadGateway
	}
}

// driveErrorMessage turns a raw Drive error into an actionable sentence.
func driveErrorMessage(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "HTTP 404"):
		return "not found in Google Drive with this account — check the URL and that the account has access"
	case strings.Contains(msg, "HTTP 401"), strings.Contains(msg, "HTTP 403"):
		return "the connected Google account cannot access this URL — reconnect with an account that has access"
	default:
		return err.Error()
	}
}

// gdriveImportRequest is the body of POST /1.0/knowledge/gdrive/import. Each
// call imports one archive; the UI issues one call per selected archive so each
// becomes an independently tracked operation.
type gdriveImportRequest struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Target string `json:"target,omitempty"`
	Force  bool   `json:"force,omitempty"`
}

// swagger:route POST /1.0/knowledge/gdrive/import knowledge gdriveImport
//
// Import a Google Drive archive.
//
// Downloads a single Drive archive and imports it as a tracked async operation.
// The UI issues one call per selected archive so each is tracked independently.
// The import follows the same replace semantics and archive checks as
// POST /1.0/knowledge/import; a read-only target, or a name used by a Drive
// subscription, fails with 409 before the operation starts.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  409: errorResponse
//	  412: errorResponse
//	  500: errorResponse
func (s *Server) handleGdriveImport(w http.ResponseWriter, r *http.Request) {
	var req gdriveImportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		respondError(w, http.StatusBadRequest, "id is required")
		return
	}

	token, err := knowledge.DriveAccessToken(r.Context(), s.ctx.Config)
	if err != nil {
		respondError(w, http.StatusPreconditionFailed, err.Error())
		return
	}
	if token == "" {
		respondError(w, http.StatusPreconditionFailed,
			"not connected to Google Drive: connect a Google account first")
		return
	}

	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Derive the target knowledge-base name from the archive filename when the
	// caller does not override it, mirroring the CLI's Drive import.
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = knowledge.ArchiveStem(req.Name)
	}
	if err := client.CheckImportTarget(r.Context(), target); err != nil {
		respondError(w, sourceErrorStatus(err), err.Error())
		return
	}
	archive := knowledge.DriveArchive{ID: req.ID, Name: req.Name}
	force := req.Force

	op, err := s.ops.runTask(
		fmt.Sprintf("Importing %q from Google Drive", req.Name),
		map[string][]string{"knowledge": {"/1.0/knowledge"}}, false,
		func(ctx context.Context, _ *Operation) error {
			tmpPath, cleanup, err := knowledge.DownloadDriveArchive(ctx, archive, token)
			if err != nil {
				return fmt.Errorf("downloading %q: %w", req.Name, err)
			}
			defer cleanup()
			return knowledge.ImportKnowledgeBase(ctx, client, target, knowledge.ImportOptions{
				InputDir: tmpPath,
				Force:    force,
			})
		},
	)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}
