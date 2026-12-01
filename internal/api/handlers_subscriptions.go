package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// errDriveNotConnected is returned by driveSource when the daemon holds no
// Drive token; handlers answer it with 412 like resolve.
var errDriveNotConnected = errors.New("not connected to Google Drive: connect a Google account first")

// driveSourceFunc returns the Drive connection subscription handlers use.
type driveSourceFunc func(ctx context.Context) (knowledge.DriveSource, error)

// driveSource returns the daemon's Drive connection, or errDriveNotConnected.
// Tests replace it with setDriveSource.
func (s *Server) driveSource(ctx context.Context) (knowledge.DriveSource, error) {
	s.gdriveMu.Lock()
	hook := s.driveSourceHook
	s.gdriveMu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	token, err := knowledge.DriveAccessToken(ctx, s.ctx.Config)
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", errDriveNotConnected, err)
	}
	if token == "" {
		return nil, errDriveNotConnected
	}
	return knowledge.TokenDrive{AccessToken: token}, nil
}

// setDriveSource replaces the Drive connection (tests only).
func (s *Server) setDriveSource(f driveSourceFunc) {
	s.gdriveMu.Lock()
	s.driveSourceHook = f
	s.gdriveMu.Unlock()
}

// subscriptionView is a subscription as the API returns it.
type subscriptionView struct {
	Name             string `json:"name"`
	FolderID         string `json:"folder_id"`
	FolderURL        string `json:"folder_url"`
	FolderName       string `json:"folder_name,omitempty"`
	ArchiveName      string `json:"archive_name"`
	State            string `json:"state"`
	SyncedFileID     string `json:"synced_file_id,omitempty"`
	SyncedMD5        string `json:"synced_md5,omitempty"`
	SyncedModifiedAt string `json:"synced_modified_at,omitempty"`
	SyncedExportedAt string `json:"synced_exported_at,omitempty"`
	SyncedAt         string `json:"synced_at,omitempty"`
	SyncStartedAt    string `json:"sync_started_at,omitempty"`
	LastCheckResult  string `json:"last_check_result,omitempty"`
	LastCheckedAt    string `json:"last_checked_at,omitempty"`
	LastError        string `json:"last_error,omitempty"`
	CreatedAt        string `json:"created_at,omitempty"`
}

func toSubscriptionView(s knowledge.Subscription) subscriptionView {
	return subscriptionView{
		Name: s.KB, FolderID: s.FolderID, FolderURL: s.FolderURL, FolderName: s.FolderName, ArchiveName: s.ArchiveName,
		State: s.State, SyncedFileID: s.SyncedFileID, SyncedMD5: s.SyncedMD5,
		SyncedModifiedAt: s.SyncedModifiedAt, SyncedExportedAt: s.SyncedExportedAt, SyncedAt: s.SyncedAt,
		SyncStartedAt: s.SyncStartedAt, LastCheckResult: s.LastCheckResult, LastCheckedAt: s.LastCheckedAt,
		LastError: s.LastError, CreatedAt: s.CreatedAt,
	}
}

// subscriptionErrorStatus maps a subscription error to a status and message:
// unknown subscription or archive 404, taken name, subscribed base and a sync
// in progress 409, no Drive connection 412, Drive API errors as in resolve,
// anything else 500.
func subscriptionErrorStatus(err error) (status int, message string) {
	switch {
	case errors.Is(err, knowledge.ErrSubscriptionNotFound), errors.Is(err, knowledge.ErrArchiveMissing):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, knowledge.ErrNameTaken), errors.Is(err, knowledge.ErrSubscribed),
		errors.Is(err, knowledge.ErrRebuildInProgress), errors.Is(err, knowledge.ErrLegacyKnowledgeBase):
		return http.StatusConflict, err.Error()
	case errors.Is(err, errDriveNotConnected):
		return http.StatusPreconditionFailed, err.Error()
	case errors.Is(err, knowledge.ErrInvalidBaseName):
		return http.StatusBadRequest, err.Error()
	case strings.Contains(err.Error(), "Drive returned HTTP"), strings.Contains(err.Error(), "Drive API returned HTTP"):
		return driveErrorStatus(err), driveErrorMessage(err)
	default:
		return http.StatusInternalServerError, err.Error()
	}
}

func respondSubscriptionError(w http.ResponseWriter, err error) {
	status, msg := subscriptionErrorStatus(err)
	respondError(w, status, msg)
}

// subscriptionResources are the resources a subscription operation touches.
func subscriptionResources(name string) map[string][]string {
	return map[string][]string{
		"knowledge":               {"/1.0/knowledge/" + name},
		"knowledge-subscriptions": {"/1.0/knowledge-subscriptions/" + name},
	}
}

// runSync runs a pending sync as an operation, recording its outcome in the
// operation metadata. If the operation cannot be created the lock is
// released.
func (s *Server) runSync(w http.ResponseWriter, p *knowledge.PendingSync, description string) {
	op, err := s.ops.runTask(description, subscriptionResources(p.KB()), false,
		func(ctx context.Context, op *Operation) error {
			op.UpdateMetadata(map[string]any{"name": p.KB(), "archive_id": p.Archive().ID})
			res, err := p.Run(ctx)
			if err != nil {
				return err
			}
			op.UpdateMetadata(map[string]any{
				"up_to_date": res.UpToDate,
				"chunks":     res.Chunks,
				"sources":    res.Sources,
			})
			return nil
		})
	if err != nil {
		p.Release()
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}

// swagger:route GET /1.0/knowledge-subscriptions knowledge-subscriptions subscriptionsList
//
// List Drive subscriptions.
//
// Lists every subscription with its folder, archive, state, synced archive,
// last sync and last check. A sync that stopped without recording its outcome
// is reported as failed ("the last sync was interrupted").
//
//	Responses:
//	  200: syncResponse
//	  500: errorResponse
func (s *Server) handleSubscriptionsList(w http.ResponseWriter, r *http.Request) {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	subs, err := client.ListSubscriptions(r.Context())
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	views := make([]subscriptionView, 0, len(subs))
	for _, sub := range subs {
		views = append(views, toSubscriptionView(sub))
	}
	respondSync(w, views)
}

// swagger:route GET /1.0/knowledge-subscriptions/{name} knowledge-subscriptions subscriptionGet
//
// Get a Drive subscription.
//
//	Responses:
//	  200: syncResponse
//	  404: errorResponse
//	  500: errorResponse
func (s *Server) handleSubscriptionGet(w http.ResponseWriter, r *http.Request) {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	sub, err := client.GetSubscription(r.Context(), r.PathValue("name"))
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	respondSync(w, toSubscriptionView(*sub))
}

// subscriptionAddRequest is the body of POST /1.0/knowledge-subscriptions.
type subscriptionAddRequest struct {
	// URL is the Drive folder's URL.
	URL string `json:"url"`
	// Archive is the archive file name to follow, matched exactly.
	Archive string `json:"archive"`
	// Name is the local knowledge base name; it defaults to the archive name
	// without its -export.tar.gz suffix.
	Name string `json:"name,omitempty"`
}

// swagger:route POST /1.0/knowledge-subscriptions knowledge-subscriptions subscriptionAdd
//
// Subscribe to an archive in a Drive folder.
//
// Validates synchronously (the name is free, Drive is connected, the folder
// holds an archive of that name), records the subscription, then runs the
// first sync, which creates the base read-only, as an async operation. A
// failed first sync keeps the subscription, recorded as failed.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  412: errorResponse
//	  500: errorResponse
//	  502: errorResponse
func (s *Server) handleSubscriptionAdd(w http.ResponseWriter, r *http.Request) {
	var req subscriptionAddRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Archive = strings.TrimSpace(req.Archive)
	if strings.TrimSpace(req.URL) == "" || req.Archive == "" {
		respondError(w, http.StatusBadRequest, "url and archive are required")
		return
	}
	kind, folderID, err := knowledge.ParseDriveURL(req.URL)
	if err != nil {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	if kind != knowledge.DriveKindFolder {
		respondError(w, http.StatusBadRequest, "url must be a Drive folder: a subscription follows an archive name in a folder")
		return
	}
	drive, err := s.driveSource(r.Context())
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	p, err := client.BeginSubscribe(r.Context(), knowledge.SubscribeOptions{
		FolderID: folderID, FolderURL: strings.TrimSpace(req.URL), ArchiveName: req.Archive,
		Name: req.Name, Drive: drive,
	})
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	s.runSync(w, p, fmt.Sprintf("Subscribing to %q as %q", req.Archive, p.KB()))
}

// subscriptionCheckRequest is the body of POST /1.0/knowledge-subscriptions/check.
type subscriptionCheckRequest struct {
	// Names are the subscriptions to check; all when empty.
	Names []string `json:"names,omitempty"`
}

// subscriptionCheckView is one subscription's check result.
type subscriptionCheckView struct {
	Name string `json:"name"`
	// Result is up_to_date, update_available or archive_missing; absent when
	// Error is set.
	Result string `json:"result,omitempty"`
	// Archive is the newest matching archive in the folder.
	Archive *gdriveArchiveView `json:"archive,omitempty"`
	Error   string             `json:"error,omitempty"`
}

// swagger:route POST /1.0/knowledge-subscriptions/check knowledge-subscriptions subscriptionsCheck
//
// Check Drive subscriptions for updates.
//
// Checks the named subscriptions (all when names is empty) against Drive,
// records each result and returns it. A subscription that cannot be checked
// carries its error and the others are still checked.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  412: errorResponse
//	  500: errorResponse
func (s *Server) handleSubscriptionsCheck(w http.ResponseWriter, r *http.Request) {
	var req subscriptionCheckRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
	}
	drive, err := s.driveSource(r.Context())
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	outcomes, err := client.CheckSubscriptions(r.Context(), req.Names, drive)
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	views := make([]subscriptionCheckView, 0, len(outcomes))
	for _, o := range outcomes {
		v := subscriptionCheckView{Name: o.KB, Result: o.Result}
		if o.Err != nil {
			_, v.Error = subscriptionErrorStatus(o.Err)
			v.Result = ""
		}
		if o.Archive.ID != "" {
			a := toArchiveViews([]knowledge.DriveArchive{o.Archive})[0]
			v.Archive = &a
		}
		views = append(views, v)
	}
	respondSync(w, views)
}

// subscriptionSyncRequest is the body of POST /1.0/knowledge-subscriptions/{name}/sync.
type subscriptionSyncRequest struct {
	// Force syncs even when the newest archive is already synced.
	Force bool `json:"force,omitempty"`
}

// swagger:route POST /1.0/knowledge-subscriptions/{name}/sync knowledge-subscriptions subscriptionSync
//
// Sync a Drive subscription.
//
// Replaces the base with the newest matching archive as an async operation;
// until the switch the base keeps serving its previous content. When the
// newest archive is already synced the operation succeeds without
// downloading, unless force is set. A sync already running answers 409.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  412: errorResponse
//	  500: errorResponse
//	  502: errorResponse
func (s *Server) handleSubscriptionSync(w http.ResponseWriter, r *http.Request) {
	var req subscriptionSyncRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
	}
	drive, err := s.driveSource(r.Context())
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	p, err := client.BeginSync(r.Context(), r.PathValue("name"), knowledge.SyncOptions{Drive: drive, Force: req.Force})
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	s.runSync(w, p, fmt.Sprintf("Syncing %q from Google Drive", p.KB()))
}

// swagger:route DELETE /1.0/knowledge-subscriptions/{name} knowledge-subscriptions subscriptionDelete
//
// Remove a Drive subscription.
//
// Deletes the subscribed base and the subscription. Refused with 409 while
// the subscription syncs. If the base cannot be deleted the subscription is
// kept, so the request can be retried.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleSubscriptionDelete(w http.ResponseWriter, r *http.Request) {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	removed, err := client.Unsubscribe(r.Context(), name, "")
	if err != nil {
		respondSubscriptionError(w, err)
		return
	}
	respondSync(w, map[string]any{"name": name, "sources_removed": removed})
}
