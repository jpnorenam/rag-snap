package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/chat"
	"github.com/jpnorenam/rag-snap/internal/chatstore"
)

// chatIdleTimeout ends a chat session after this period without a client
// message, releasing the server-side session state.
const chatIdleTimeout = 30 * time.Minute

// chatStartRequest is the body of POST /1.0/chat. All fields are optional: the
// model falls back to config/server lookup, and the active bases and
// temperature default to the chat REPL's behavior. Resume, when set, seeds the
// session from the saved chat with that id (its transcript and active bases).
type chatStartRequest struct {
	Model       string   `json:"model,omitempty"`
	Bases       []string `json:"bases,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	Resume      string   `json:"resume,omitempty"`
	// KapaSourceGroups is the initial kapa.ai source-group selection (ids), the
	// start-time equivalent of set-active-kapa-groups. A session starts with none
	// unless a client names some here (or resumes a chat that had some).
	KapaSourceGroups []string `json:"kapa_source_groups,omitempty"`
	// Prompt optionally names a variant of chat_system_prompt to run this session
	// on (the slot is implied). It overrides the slot's active pointer for this
	// session only; an unknown variant fails the request. Empty uses the active
	// selection (or the built-in default).
	Prompt string `json:"prompt,omitempty"`
}

// chatControlMessage is a client→server control frame on the chat websocket.
// Type "prompt" submits a question; type "set-active-kbs" changes the active
// knowledge bases (the API equivalent of the in-REPL /use-knowledge); type
// "set-active-kapa-groups" changes the selected kapa.ai source groups (the
// equivalent of /use-kapa), independently of the bases; type "save" persists the
// running conversation to the saved-chat store.
type chatControlMessage struct {
	Type    string   `json:"type"`
	Content string   `json:"content,omitempty"`
	Bases   []string `json:"bases,omitempty"`
	// KapaGroups is the kapa.ai source-group selection (ids) carried by a
	// "set-active-kapa-groups" message.
	KapaGroups []string `json:"kapa_groups,omitempty"`
	Title      string   `json:"title,omitempty"`
}

// kapaSelectionUnavailable explains why a kapa.ai source-group selection was
// not applied to a session.
const kapaSelectionUnavailable = "kapa.ai is not configured on the daemon (set kapa.project.id and " +
	"KAPA_API_KEY, then restart ragd); the selection was not applied and answers use local knowledge only"

// chatServerMessage is a server→client frame on the chat websocket: streamed
// "token"/"think" content, a non-fatal "warning" (for example a failed kapa.ai
// request; the turn still completes), a terminal "done" per answer, an "active-kbs"
// acknowledgement, an "active-kapa-groups" acknowledgement (carrying the
// effective selection, or an error when kapa.ai is not configured), a "saved"
// acknowledgement (carrying the saved chat's id and title), or an "error".
type chatServerMessage struct {
	Type    string   `json:"type"`
	Content string   `json:"content,omitempty"`
	Bases   []string `json:"bases,omitempty"`
	// KapaGroups is the effective kapa.ai selection on an "active-kapa-groups"
	// acknowledgement; absent means none is active.
	KapaGroups []string `json:"kapa_groups,omitempty"`
	Error      string   `json:"error,omitempty"`
	ChatID     string   `json:"id,omitempty"`
	Title      string   `json:"title,omitempty"`
}

// defaultChatTemperature matches the chat REPL's default sampling temperature.
const defaultChatTemperature = 0.3

// swagger:route POST /1.0/chat chat chatStart
//
// Start a chat session.
//
// Starts a chat session as a websocket-class operation. The operation metadata
// carries the websocket connect URL and one-time secret; the client dials it to
// hold the interactive, multi-turn session.
//
// The body may name initial kapa.ai source groups by id in
// "kapa_source_groups" (a session otherwise starts with none). The metadata's
// "kapa_groups" is the effective selection; "kapa_unavailable" is true when
// groups were requested (or restored from a resumed chat) but kapa.ai is not
// configured on the daemon. Change the selection mid-session with a
// "set-active-kapa-groups" message, acknowledged by "active-kapa-groups".
//
//	Responses:
//	  202: asyncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  500: errorResponse
func (s *Server) handleChatStart(w http.ResponseWriter, r *http.Request) {
	var req chatStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err.Error() != "EOF" {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	// Resume: load the saved chat first so an unknown id fails before any session
	// is started, and so its saved bases seed the active set below.
	store := s.chatStore(principalOf(r))
	var resumed *chatstore.Chat
	if req.Resume != "" {
		saved, err := store.Get(req.Resume)
		if err != nil {
			respondChatStoreError(w, err)
			return
		}
		resumed = &saved
	} else if !s.requireViewable(w, r, req.Bases) {
		// A requested base the caller cannot view fails the request (404 naming
		// it), exactly as if it did not exist.
		return
	}
	caller := principalOf(r)

	baseURL := s.clients.openAIURL()
	if baseURL == "" {
		respondError(w, http.StatusInternalServerError, "inference backend URL is not configured")
		return
	}

	// RAG is enabled only when the knowledge backend and an embedding model are
	// both available; otherwise the session answers without retrieval.
	knowledgeClient, _ := s.clients.openSearchClient()
	embeddingModelID := ""
	if knowledgeClient != nil {
		if id, err := s.clients.embeddingModelID(); err == nil {
			embeddingModelID = id
		} else {
			// No embedding model: retrieval is unavailable, so do not wire the
			// knowledge client (mirrors retrieveContext's guard).
			knowledgeClient = nil
		}
	}

	model := req.Model
	if model == "" {
		model = s.clients.chatModelID()
	}
	temperature := defaultChatTemperature
	if req.Temperature != nil {
		temperature = *req.Temperature
	}

	// Resolved once, here: the session keeps the prompts it started with, so a
	// customization saved mid-conversation applies to the *next* session rather
	// than shifting this one's behavior under the user. The configured prompt
	// is sent unconditionally — retrieval availability never swaps in a hidden
	// substitute, so what the prompts API shows is what runs. An explicit
	// req.Prompt selects a named variant for this session only; an unknown one
	// fails the request before any session is started. Resuming re-resolves fresh
	// here too, so a resumed chat picks up the user's latest prompt iteration.
	systemPrompt, promptRef, err := s.prompts.resolveSlot(promptChatSystem, req.Prompt)
	if err != nil {
		respondError(w, http.StatusNotFound, "unknown prompt variant: "+req.Prompt)
		return
	}

	// Initial active bases: a resumed session restores the saved set (dropping any
	// base whose index no longer exists), otherwise the request's bases are used.
	initialBases := req.Bases
	var droppedBases []string
	if resumed != nil {
		initialBases, droppedBases = filterExistingBases(r.Context(), knowledgeClient, resumed.Bases)
		// A saved base the caller can no longer view is dropped like a deleted
		// one, without revealing that it still exists.
		var hidden []string
		initialBases, hidden, err = s.viewableBases(r.Context(), caller, initialBases)
		if err != nil {
			respondAuthzError(w, err)
			return
		}
		droppedBases = append(droppedBases, hidden...)
	}

	live, err := chat.NewLiveSession(s.clients.chatBackend(), model, knowledgeClient, s.kapa, embeddingModelID, initialBases, systemPrompt, temperature, s.ctx.Verbose)
	if err != nil {
		respondError(w, http.StatusInternalServerError, "starting chat session: "+err.Error())
		return
	}
	live.SetPromptRef(promptRef)

	// Initial kapa.ai selection: the resumed chat's saved groups (restored as-is:
	// kapa.ai has no local record to validate them against), otherwise the
	// request's. Without a kapa client the selection cannot be applied, which is
	// reported in the metadata rather than dropped silently.
	initialKapa := req.KapaSourceGroups
	if resumed != nil {
		initialKapa = resumed.KapaGroups
	}
	kapaUnavailable := len(initialKapa) > 0 && !live.KapaAvailable()
	if live.KapaAvailable() {
		live.SetActiveKapaGroups(initialKapa)
	}

	if resumed != nil {
		// Seed the conversation history and pin the record so a later save updates
		// it in place rather than creating a duplicate.
		live.Restore(resumed.Turns, resumed.ID)
	}

	op, err := s.ops.createWebsocket(principalOf(r),
		"Chat session",
		map[string][]string{"knowledge": {"/1.0/knowledge"}},
		func(ctx context.Context, conn *websocket.Conn) error {
			return s.runChatSession(ctx, conn, live, store, func(ctx context.Context, bases []string) (string, error) {
				return s.unviewableBase(ctx, caller, bases)
			})
		},
	)
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Advertise the connect URL and one-time secret in the operation metadata,
	// mirroring LXD's interactive-exec operation.
	meta := map[string]any{
		"model": live.Model(),
		"websocket": map[string]any{
			"url":    op.url() + "/websocket",
			"secret": op.secretValue(),
		},
		"kapa_groups": live.ActiveKapaGroups(),
	}
	if kapaUnavailable {
		meta["kapa_unavailable"] = true
	}
	if resumed != nil {
		// Carry the restored transcript and effective bases so the client can
		// render where the conversation left off without a second request.
		meta["chat"] = map[string]any{
			"id":            resumed.ID,
			"title":         resumed.Title,
			"turns":         resumed.Turns,
			"bases":         live.ActiveBases(),
			"dropped_bases": droppedBases,
			// The effective kapa.ai selection, and whether a saved one could not
			// be applied because kapa.ai is not configured.
			"kapa_groups":      live.ActiveKapaGroups(),
			"kapa_unavailable": kapaUnavailable,
		}
	}
	op.UpdateMetadata(meta)
	respondAsync(w, op.url(), op.view())
}

// swagger:route GET /1.0/operations/{id}/websocket operations chatConnect
//
// Connect to an operation's websocket.
//
// Upgrades to the websocket for a websocket-class operation (e.g. a chat
// session) after checking the one-time secret. The interaction runs until the
// connection closes, an idle timeout fires, or the operation is cancelled.
//
//	Responses:
//	  101: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
func (s *Server) handleChatConnect(w http.ResponseWriter, r *http.Request) {
	op := s.ops.getFor(principalOf(r), r.PathValue("id"))
	if op == nil {
		respondError(w, http.StatusNotFound, "operation not found")
		return
	}
	if op.class != operationClassWebsocket {
		respondError(w, http.StatusBadRequest, "operation is not a websocket operation")
		return
	}
	if !op.matchesSecret(r.URL.Query().Get("secret")) {
		respondError(w, http.StatusForbidden, "invalid or missing websocket secret")
		return
	}

	conn, err := websocket.Accept(w, r, s.wsAcceptOptions(r))
	if err != nil {
		return // Accept already wrote the error to the client.
	}
	// Generous read limit so large pasted prompts are not rejected.
	conn.SetReadLimit(1 << 20)

	op.runConnection(conn)
}

// runChatSession runs the multi-turn chat loop over conn: it reads control
// frames, drives one RAG turn per prompt streaming tokens back, and handles
// active-KB changes. It returns when the client disconnects, an idle timeout
// elapses, or ctx is cancelled. The daemon owns the LiveSession for the
// connection's lifetime, so history and active bases persist across turns.
// Saves go to store, the starting principal's own chat store. hidden returns
// the first of the given bases the starting principal cannot view: it is
// re-checked at each question and on each change of active bases, so a revoked
// grant applies within one turn.
func (s *Server) runChatSession(ctx context.Context, conn *websocket.Conn, live *chat.LiveSession, store *chatstore.Store, hidden func(context.Context, []string) (string, error)) error {
	defer conn.Close(websocket.StatusNormalClosure, "session closed")

	for {
		readCtx, cancel := context.WithTimeout(ctx, chatIdleTimeout)
		var msg chatControlMessage
		err := wsjson.Read(readCtx, conn, &msg)
		cancel()
		if err != nil {
			// A closed connection or elapsed idle timeout ends the session
			// cleanly; surface a context error so cancellation is recorded.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			status := websocket.CloseStatus(err)
			if status == websocket.StatusNormalClosure || status == websocket.StatusGoingAway || status == -1 {
				return nil
			}
			return nil
		}

		switch strings.TrimSpace(msg.Type) {
		case "prompt":
			text := strings.TrimSpace(msg.Content)
			if text == "" {
				_ = writeChat(ctx, conn, chatServerMessage{Type: "error", Error: "empty prompt"})
				continue
			}
			if errMsg := hiddenBaseError(ctx, hidden, live.ActiveBases()); errMsg != "" {
				_ = writeChat(ctx, conn, chatServerMessage{Type: "error", Error: errMsg})
				continue
			}
			emit := func(kind chat.TokenKind, content string) error {
				return writeChat(ctx, conn, chatServerMessage{Type: string(kind), Content: content})
			}
			if err := live.Prompt(ctx, text, emit); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				_ = writeChat(ctx, conn, chatServerMessage{Type: "error", Error: err.Error()})
				continue
			}
			if err := writeChat(ctx, conn, chatServerMessage{Type: "done"}); err != nil {
				return nil
			}

		case "set-active-kbs":
			if errMsg := hiddenBaseError(ctx, hidden, msg.Bases); errMsg != "" {
				// Not applied: the acknowledgement carries the unchanged set.
				if err := writeChat(ctx, conn, chatServerMessage{Type: "active-kbs", Bases: live.ActiveBases(), Error: errMsg}); err != nil {
					return nil
				}
				continue
			}
			live.SetActiveBases(msg.Bases)
			if err := writeChat(ctx, conn, chatServerMessage{Type: "active-kbs", Bases: live.ActiveBases()}); err != nil {
				return nil
			}

		case "set-active-kapa-groups":
			// The API equivalent of /use-kapa, independent of set-active-kbs. With
			// no kapa.ai client the selection cannot be applied: say so in the
			// acknowledgement rather than accepting it silently.
			ack := chatServerMessage{Type: "active-kapa-groups"}
			if live.KapaAvailable() {
				live.SetActiveKapaGroups(msg.KapaGroups)
				ack.KapaGroups = live.ActiveKapaGroups()
			} else if len(msg.KapaGroups) > 0 {
				ack.Error = kapaSelectionUnavailable
			}
			if err := writeChat(ctx, conn, ack); err != nil {
				return nil
			}

		case "save":
			saved, err := store.Save(chatstore.Chat{
				ID:         live.ChatID(),
				Title:      strings.TrimSpace(msg.Title),
				Model:      live.Model(),
				Bases:      live.ActiveBases(),
				KapaGroups: live.ActiveKapaGroups(),
				Turns:      live.Turns(),
				Prompt:     live.PromptRef(),
			})
			if err != nil {
				// A store failure (or an empty session) is reported without ending
				// the session: the conversation keeps working.
				if writeErr := writeChat(ctx, conn, chatServerMessage{Type: "error", Error: chatSaveErrorMessage(err)}); writeErr != nil {
					return nil
				}
				continue
			}
			live.SetChatID(saved.ID)
			if err := writeChat(ctx, conn, chatServerMessage{Type: "saved", ChatID: saved.ID, Title: saved.Title}); err != nil {
				return nil
			}

		default:
			_ = writeChat(ctx, conn, chatServerMessage{Type: "error", Error: fmt.Sprintf("unknown control message type %q", msg.Type)})
		}
	}
}

// hiddenBaseError returns the error to report when one of bases is hidden from
// the session's principal (or the check fails), and "" when all are viewable.
func hiddenBaseError(ctx context.Context, hidden func(context.Context, []string) (string, error), bases []string) string {
	if hidden == nil {
		return ""
	}
	name, err := hidden(ctx, bases)
	if err != nil {
		log.Printf("authz: chat session check: %v", err)
		return "the authorization service is unavailable; try again later"
	}
	if name != "" {
		return "knowledge base not found: " + name
	}
	return ""
}

// writeChat sends a server frame with a bounded write deadline so a stuck
// client cannot block the session goroutine indefinitely.
func writeChat(ctx context.Context, conn *websocket.Conn, msg chatServerMessage) error {
	writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return wsjson.Write(writeCtx, conn, msg)
}
