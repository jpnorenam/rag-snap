package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// publishRequest is the body of POST /1.0/knowledge/{name}/publish.
type publishRequest struct {
	FolderURL string `json:"folder_url"`
}

// publishErrorStatus maps a publish refusal to its HTTP status.
func publishErrorStatus(err error) int {
	switch {
	case errors.Is(err, knowledge.ErrNotFolderURL), errors.Is(err, knowledge.ErrPublishEmpty),
		errors.Is(err, knowledge.ErrPublishNotConnected):
		return http.StatusBadRequest
	case errors.Is(err, knowledge.ErrRebuildInProgress):
		return http.StatusConflict
	case errors.Is(err, knowledge.ErrDriveNotConfigured):
		return http.StatusPreconditionFailed
	default:
		return sourceErrorStatus(err)
	}
}

// swagger:route POST /1.0/knowledge/{name}/publish knowledge knowledgePublish
//
// Publish a knowledge base to a Google Drive folder.
//
// Exports the base and uploads the archive to the Drive folder named by
// "folder_url" as <name>-export.tar.gz, the name subscriptions match, using
// the publish connection (drive.file; see gdrive/publish/connect). Runs as an
// operation reporting bytes_done and bytes_total while uploading; its metadata
// ends with the uploaded file (file: id, name, size, web_link), removed (this
// account's older uploads moved to the trash) and warnings (the base's health
// warning, if any). Refused before starting: 404 for an unknown base, 400 for
// a missing or non-folder URL, an empty base or no publish connection, 409
// for a subscribed or legacy base or one already locked, 412 when Google
// Drive is not configured.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  412: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgePublish(w http.ResponseWriter, r *http.Request) {
	var req publishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	name := r.PathValue("name")
	publisher := &knowledge.Publisher{
		Client:     client,
		ReviewDays: knowledge.ReviewDays(s.ctx.Config),
		AccessToken: func(ctx context.Context) (string, error) {
			if !knowledge.DriveConfigured(s.ctx.Config) {
				return "", knowledge.ErrDriveNotConfigured
			}
			return knowledge.DriveAccessTokenFor(ctx, s.ctx.Config, knowledge.DrivePublish)
		},
	}
	pending, err := publisher.Begin(r.Context(), name, req.FolderURL)
	if err != nil {
		respondError(w, publishErrorStatus(err), err.Error())
		return
	}
	op, err := s.ops.runTask(fmt.Sprintf("Publishing knowledge base %q to Google Drive", name),
		map[string][]string{"knowledge": {"/1.0/knowledge/" + name}}, true,
		func(ctx context.Context, op *Operation) error {
			publisher.Progress = func(done, total int64) {
				op.UpdateMetadata(map[string]any{"bytes_done": done, "bytes_total": total})
			}
			report, err := pending.Run(ctx)
			if report != nil {
				b, _ := json.Marshal(report)
				var m map[string]any
				_ = json.Unmarshal(b, &m)
				op.UpdateMetadata(m)
			}
			return err
		})
	if err != nil {
		pending.Release()
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}
