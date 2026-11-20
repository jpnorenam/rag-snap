package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
	"github.com/jpnorenam/rag-snap/cmd/cli/config"
	"github.com/jpnorenam/rag-snap/pkg/storage"
)

// Operation metadata keys reporting what a knowledge-engine init resolved. The
// CLI and the browser UI read these; the "_persisted" companion says whether the
// daemon managed to write the ID to package config, so a client knows whether the
// operator still has to do it by hand.
const (
	metaEmbeddingModelID = "embedding_model_id"
	metaRerankModelID    = "rerank_model_id"
	metaPersistedSuffix  = "_persisted"
)

// recordModelID publishes a resolved model ID to the operation and persists it to
// package config. Persistence is best-effort and never fails the operation: an
// operator can always set the key by hand, but losing the ID because a config
// write failed leaves them with nothing to set.
func (s *Server) recordModelID(op *Operation, confKey, metaKey, id string) {
	if id == "" {
		return
	}

	persisted := true
	if err := s.ctx.Config.Set(confKey, id, storage.PackageConfig); err != nil {
		persisted = false
		log.Printf("knowledge engine init: could not persist %s=%s: %v", confKey, id, err)
	} else {
		log.Printf("knowledge engine init: %s=%s (saved to package config)", confKey, id)
	}

	op.UpdateMetadata(map[string]any{
		metaKey:                       id,
		metaKey + metaPersistedSuffix: persisted,
	})
}

// swagger:route POST /1.0/knowledge-engine knowledge engineInit
//
// Initialize the knowledge engine.
//
// Sets up models, pipelines, and indexes as an async operation. The operation
// metadata reports each resolved model ID as soon as it is known — including when
// a later step fails — along with whether it was persisted to package config.
//
//	Responses:
//	  202: asyncResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleEngineInit(w http.ResponseWriter, _ *http.Request) {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	op, err := s.ops.runTask(
		"Initializing knowledge engine",
		map[string][]string{"knowledge": {"/1.0/knowledge"}}, false,
		func(ctx context.Context, op *Operation) error {
			// Record each model ID the moment init resolves it, rather than after
			// the whole task: the IDs are known a third of the way in, and a
			// failure in a later step must not leave the caller with nothing to
			// configure. There is no operator watching the daemon's stdout.
			hooks := knowledge.InitHooks{
				OnEmbeddingModel: func(id string) {
					s.recordModelID(op, knowledge.ConfEmbeddingModelID, metaEmbeddingModelID, id)
				},
				OnRerankModel: func(id string) {
					s.recordModelID(op, knowledge.ConfRerankModelID, metaRerankModelID, id)
				},
				OnSweptGenerations: func(gens []string) {
					log.Printf("knowledge engine init: removed %d unused generation(s): %s", len(gens), strings.Join(gens, ", "))
				},
			}
			initErr := client.InitPipelines(ctx, hooks)

			// Safety net for a hook that never fired (an ID resolved but reported
			// as empty, or a future init path that skips the hooks): take what the
			// client holds so the operation still reports the IDs.
			if op.MetadataString(metaEmbeddingModelID) == "" {
				s.recordModelID(op, knowledge.ConfEmbeddingModelID, metaEmbeddingModelID, client.EmbeddingModelID())
			}
			if op.MetadataString(metaRerankModelID) == "" {
				s.recordModelID(op, knowledge.ConfRerankModelID, metaRerankModelID, client.RerankModelID())
			}
			return initErr
		},
	)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}

// swagger:route GET /1.0/knowledge-engine/models knowledge engineModelsList
//
// List the engine's registered models.
//
// Returns every model registered in the snap's model group with its deployment
// state, size, and worker-node count, plus the engine role it serves
// ("embedding", "rerank", or none). Models with no role are not referenced by the
// engine and are what a prune reclaims.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleEngineModelsList(w http.ResponseWriter, r *http.Request) {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	embedding, _ := config.GetString(s.ctx.Config, knowledge.ConfEmbeddingModelID)
	rerank, _ := config.GetString(s.ctx.Config, knowledge.ConfRerankModelID)

	models, err := client.ListModels(r.Context(), embedding, rerank)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if models == nil {
		models = []knowledge.ModelInfo{}
	}

	respondSync(w, models)
}

// swagger:route DELETE /1.0/knowledge-engine/models/{id} knowledge engineModelDelete
//
// Undeploy and delete a model.
//
// Frees the model's memory on the ML nodes and removes it. A model the engine
// currently uses is refused unless "force=true" is given, since removing it
// breaks ingest and search until the engine is initialized again.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleEngineModelDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	embedding, _ := config.GetString(s.ctx.Config, knowledge.ConfEmbeddingModelID)
	rerank, _ := config.GetString(s.ctx.Config, knowledge.ConfRerankModelID)

	if role := knowledge.ModelRole(id, embedding, rerank); role != "" && r.URL.Query().Get("force") != "true" {
		respondError(w, http.StatusBadRequest,
			fmt.Sprintf("model %s is the engine's %s model; pass force=true to remove it anyway", id, role))
		return
	}

	if err := client.DeleteModel(r.Context(), id); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	log.Printf("knowledge engine: deleted model %s", id)
	respondSync(w, map[string]string{"id": id})
}

// exportRequest is the body of POST /1.0/knowledge/{name}/export.
type exportRequest struct {
	OutputDir string `json:"output_dir"`
	Compress  bool   `json:"compress"`
}

// swagger:route POST /1.0/knowledge/{name}/export knowledge knowledgeExport
//
// Export a knowledge base.
//
// Exports a base as an async operation, reusing the elasticdump-based exporter.
// The archive is format version 2: data.json (chunks with embeddings),
// sources.json (source and repository-group records) and manifest.json (counts,
// embedding model, settings). A read-only base can be exported; a legacy
// (pre-v1) base fails the operation.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeExport(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req exportRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err.Error() != "EOF" {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// A daemon-local caller may pass output_dir; a browser client omits it and
	// gets a compressed archive staged where the download handler can stream it.
	op, err := s.ops.runTask(
		"Exporting knowledge base "+name,
		map[string][]string{"knowledge": {"/1.0/knowledge/" + name}}, false,
		func(ctx context.Context, op *Operation) error {
			opts := knowledge.ExportOptions{OutputDir: req.OutputDir, Compress: req.Compress}
			if opts.OutputDir == "" {
				parent := filepath.Join(os.TempDir(), "ragd-exports")
				if err := os.MkdirAll(parent, 0o755); err != nil {
					return fmt.Errorf("preparing export directory: %w", err)
				}
				opts.OutputDir = filepath.Join(parent, name+"-"+op.view().ID)
				opts.Compress = true
			}
			if err := knowledge.ExportKnowledgeBase(ctx, client, name, opts); err != nil {
				return err
			}
			if opts.Compress {
				op.UpdateMetadata(map[string]any{
					"archive_path": opts.OutputDir + ".tar.gz",
					"archive_name": name + ".tar.gz",
				})
			}
			return nil
		},
	)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}

// swagger:route GET /1.0/knowledge/{name}/export/{opId}/archive knowledge knowledgeExportDownload
//
// Download a completed export archive.
//
// Streams the compressed archive produced by a finished export operation, so a
// browser can download it without filesystem access to the daemon.
//
// On success the response body is the raw gzip archive (application/gzip) with a
// Content-Disposition attachment header.
//
//	Responses:
//	  403: errorResponse
//	  404: errorResponse
func (s *Server) handleKnowledgeExportDownload(w http.ResponseWriter, r *http.Request) {
	opID := r.PathValue("opId")
	op := s.ops.get(opID)
	if op == nil {
		respondError(w, http.StatusNotFound, "export operation not found: "+opID)
		return
	}
	meta := op.view().Metadata
	archivePath, _ := meta["archive_path"].(string)
	if archivePath == "" {
		respondError(w, http.StatusNotFound, "export archive not ready")
		return
	}
	f, err := os.Open(archivePath)
	if err != nil {
		respondError(w, http.StatusNotFound, "export archive unavailable: "+err.Error())
		return
	}
	defer f.Close()

	archiveName, _ := meta["archive_name"].(string)
	if archiveName == "" {
		archiveName = filepath.Base(archivePath)
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", archiveName))
	if _, err := io.Copy(w, f); err != nil {
		// Response is already streaming; nothing more we can signal to the client.
		return
	}
}

// importRequest is the body of POST /1.0/knowledge:import.
type importRequest struct {
	Name     string `json:"name"`
	InputDir string `json:"input_dir"`
	Force    bool   `json:"force"`
}

// swagger:route POST /1.0/knowledge/import knowledge knowledgeImport
//
// Import a knowledge base.
//
// Imports a base from a previously exported artifact as an async operation. This
// endpoint handles local uploads; Google Drive import has its own endpoints under
// /1.0/knowledge/gdrive (see handlers_gdrive.go).
//
// Import replaces, it does not merge. A new base is created with the archive's
// content. An existing base with content is refused unless "force" is set; with
// force it is switched to the archive's content in one step once it is loaded,
// so afterwards it holds exactly the archive's sources, and until then (or if
// the import fails) it keeps serving its previous content. Before anything is
// written, the operation fails when the archive is not format version 2, was
// built with a different embedding model (the error names both), or holds
// different counts than its manifest records. A read-only target, or a name
// used by a Drive subscription, fails with 409 before the operation starts
// when the name is given; a legacy target fails the operation.
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  409: errorResponse
//	  500: errorResponse
func (s *Server) handleKnowledgeImport(w http.ResponseWriter, r *http.Request) {
	var (
		name        string
		inputPath   string
		force       bool
		uploadClean func()
	)

	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		staged, n, f, cleanup, err := stageImportUpload(r)
		if err != nil {
			respondError(w, http.StatusBadRequest, err.Error())
			return
		}
		name, inputPath, force, uploadClean = n, staged, f, cleanup
	} else {
		var req importRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
		if strings.TrimSpace(req.InputDir) == "" {
			respondError(w, http.StatusBadRequest, "input_dir is required")
			return
		}
		name, inputPath, force = req.Name, req.InputDir, req.Force
	}

	client, err := s.clients.openSearchClient()
	if err != nil {
		if uploadClean != nil {
			uploadClean()
		}
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Refuse a subscribed or read-only target before starting an operation.
	// Without a name the target comes from the archive's manifest and the
	// import checks it.
	if name != "" {
		if err := client.CheckImportTarget(r.Context(), name); err != nil {
			if uploadClean != nil {
				uploadClean()
			}
			respondError(w, sourceErrorStatus(err), err.Error())
			return
		}
	}

	opts := knowledge.ImportOptions{InputDir: inputPath, Force: force}
	op, err := s.ops.runTask(
		"Importing knowledge base",
		map[string][]string{"knowledge": {"/1.0/knowledge"}}, false,
		func(ctx context.Context, _ *Operation) error {
			if uploadClean != nil {
				defer uploadClean()
			}
			return knowledge.ImportKnowledgeBase(ctx, client, name, opts)
		},
	)
	if err != nil {
		if uploadClean != nil {
			uploadClean()
		}
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	respondAsync(w, op.url(), op.view())
}

// stageImportUpload reads a multipart import request, streaming the uploaded
// archive to a temp .tar.gz path. It returns the staged path, the optional
// target name, the force flag, and a cleanup func.
func stageImportUpload(r *http.Request) (path, name string, force bool, cleanup func(), err error) {
	if perr := r.ParseMultipartForm(processing.MaxIngestFileSize); perr != nil {
		return "", "", false, nil, fmt.Errorf("parsing upload: %w", perr)
	}
	name = r.FormValue("name")
	force = r.FormValue("force") == "true"

	file, _, ferr := r.FormFile("archive")
	if ferr != nil {
		return "", "", false, nil, fmt.Errorf("missing archive upload field %q: %w", "archive", ferr)
	}
	defer file.Close()

	tmp, terr := os.CreateTemp("", "ragd-import-*.tar.gz")
	if terr != nil {
		return "", "", false, nil, fmt.Errorf("staging upload: %w", terr)
	}
	if _, cerr := io.Copy(tmp, file); cerr != nil {
		tmp.Close()
		_ = os.Remove(tmp.Name())
		return "", "", false, nil, fmt.Errorf("staging upload: %w", cerr)
	}
	tmp.Close()

	staged := tmp.Name()
	return staged, name, force, func() { _ = os.Remove(staged) }, nil
}
