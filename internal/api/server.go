package api

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/cmd/cli/config"
	"github.com/jpnorenam/rag-snap/internal/authz"
	"github.com/jpnorenam/rag-snap/internal/buildinfo"
	"github.com/jpnorenam/rag-snap/internal/chatstore"
	"github.com/jpnorenam/rag-snap/internal/webui"
)

// apiVersion is the single supported major API version. New backward-compatible
// features are advertised through apiExtensions rather than a version bump.
const apiVersion = "1.0"

// apiExtensions names backward-compatible features clients can detect. It grows
// as later phases land (e.g. "operations", "chat_websocket", "batch_answer").
var apiExtensions = []string{
	"etag",
	"operations",
	"events",
	"knowledge",
	"knowledge_sources",
	"knowledge_ingest",
	"knowledge_export",
	"knowledge_import",
	"knowledge_engine_init",
	"search",
	"chat_websocket",
	"chat_history",
	"batch_answer",
	"answer_build",
	"answer_build_columns",
	"answer_check",
	"prompts",
	"prompt_variants",
	"status",
	"config",
	"kapa_source_groups",
}

// Server is the ragd HTTP API server. It owns the configuration snapshot, the
// long-lived backend readiness tracker, the unix-socket listener, the async
// operations registry, and the events hub.
type Server struct {
	ctx      *common.Context
	socket   SocketConfig
	loopback LoopbackConfig
	backends *backendState
	clients  *clientCache
	// kapa is the kapa.ai client resolved at startup, or nil when kapa.ai is
	// disabled or not configured.
	kapa   *knowledge.KapaClient
	events *eventsHub
	ops    *operations
	// prompts is the daemon-owned store of prompt-template overrides. Chat
	// sessions and batch operations are seeded from it at start, so a
	// customization applies to work started after it was saved.
	prompts *promptStore
	// chats is the daemon-owned store of saved chat conversations, shared by the
	// UI and the CLI's remote mode. Sessions save into it and resume from it.
	chats *chatstore.Store
	// userChats holds the per-principal chat stores of OIDC principals.
	userChats userChatStores
	// builds stages parsed spreadsheet/CSV tables between the two answer-build
	// passes (inspect → extract) so the document is parsed once, not re-uploaded.
	builds *buildStore
	// analyses stages conveyed RFP documents between the two analysis passes
	// (triage → generate). Unlike builds it holds the document content itself
	// rather than parsed rows, since conveyance produces base64 bytes with no
	// server-side handle to point at, so it is bounded by bytes as well as count.
	analyses *analysisStore
	httpSrv  *http.Server
	listener net.Listener
	// token is the localhost bearer token authenticating loopback requests. It
	// is populated by startLoopback when the loopback listener is enabled and
	// left empty otherwise (no token → no token-authenticated surface).
	token string
	// loopbackSrv and loopbackListenAddr are the loopback HTTP server and its
	// resolved listen address, set when the loopback listener is enabled.
	loopbackSrv        *http.Server
	loopbackListenAddr string
	// remote is the opt-in remote listener's config; remoteSt records whether it
	// started (and why not), remoteSrv is its HTTP server and oidc its OIDC
	// state, all set only when it is enabled and valid.
	remote    RemoteConfig
	remoteSt  remoteState
	remoteSrv *http.Server
	oidc      *oidcAuth
	// authz is the OpenFGA client, pinned to the embedded model, when
	// authorization is enabled and the remote listener started; nil otherwise
	// (then only administrators reach the API, see admitRemote).
	authz *authz.Client
	// authzHTTPClient overrides the client used to reach OpenFGA (tests).
	authzHTTPClient *http.Client
	// oidcHTTPClient overrides the client used to reach the IdP (tests).
	oidcHTTPClient *http.Client
	// egressClient is the guarded client for fetches by remote principals,
	// built once from api.remote.egress.allow (see egress.go).
	egressOnce   sync.Once
	egressClient *http.Client
	// gdrive holds at most one in-progress Google Drive OAuth flow, guarded by
	// gdriveMu. See handlers_gdrive.go.
	gdriveMu sync.Mutex
	gdrive   gdriveFlowState
	// kapaGroups caches the kapa.ai source-group listing. See handlers_kapa.go.
	kapaGroups kapaGroupsCache
}

// Options configure a Server.
type Options struct {
	// Context carries the snapctl-backed config the daemon reads at startup.
	Context *common.Context
	// Socket describes the unix socket path/group/mode.
	Socket SocketConfig
	// Loopback describes the opt-in loopback TCP listener (disabled by default).
	Loopback LoopbackConfig
	// Remote describes the opt-in remote (OIDC) listener (disabled by default).
	Remote RemoteConfig
	// BackendURLs maps service name ("opensearch"/"openai"/"tika") to base URL.
	BackendURLs map[string]string
	// Kapa is the kapa.ai client resolved by ResolveKapaClient, or nil when
	// kapa.ai is disabled or not configured.
	Kapa *knowledge.KapaClient

	// oidcHTTPClient overrides the HTTP client used to reach the identity
	// provider. Tests only.
	oidcHTTPClient *http.Client
}

// New constructs a Server from already-resolved options. It does not bind the
// socket or start polling; call Serve for that.
func New(opts Options) *Server {
	s := &Server{
		ctx:      opts.Context,
		socket:   opts.Socket,
		loopback: opts.Loopback,
		remote:   opts.Remote,
		backends: newBackendState(opts.BackendURLs),
		clients:  newClientCache(opts.Context, opts.BackendURLs),
		kapa:     opts.Kapa,
		events:   newEventsHub(),
		prompts:  newPromptStore(),
		chats:    newChatStore(),
		builds:   newBuildStore(),
		analyses: newAnalysisStore(),

		oidcHTTPClient: opts.oidcHTTPClient,
	}
	s.httpSrv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		// Thread each connection's peer credentials into request contexts so
		// the auth middleware can authorize by SO_PEERCRED.
		ConnContext: connContext,
	}
	return s
}

// Serve binds the unix socket, starts background backend readiness polling, and
// serves the API until ctx is cancelled. Backend reachability never blocks the
// listener: the socket is served as soon as it is bound.
func (s *Server) Serve(ctx context.Context) error {
	// The operations registry is bound to the serve context so in-flight work
	// is cancelled on shutdown/reload.
	s.ops = newOperations(ctx, s.events)

	ln, err := listenUnix(s.socket)
	if err != nil {
		return err
	}
	s.listener = ln

	// Open the opt-in loopback listener before serving the socket, so a
	// misconfigured (non-loopback) bind is a fatal startup error rather than a
	// silent downgrade. Close the unix listener if it fails.
	var loopbackLn net.Listener
	if s.loopback.Enabled {
		loopbackLn, err = s.startLoopback()
		if err != nil {
			_ = ln.Close()
			return err
		}
	}

	// The remote listener fails closed without failing the daemon: an invalid
	// configuration or a bind error is logged and reported in GET /1.0/status,
	// and the local listeners keep serving. A SIGHUP reload re-runs this.
	var remoteLn net.Listener
	if s.remote.Enabled {
		remoteLn, err = s.startRemote(ctx)
		if err != nil {
			log.Printf("%v", err)
			s.remoteSt.set(false, "", err.Error())
		} else {
			s.remoteSt.set(true, remoteLn.Addr().String(), "")
			log.Printf("serving remote API on %s (external URL %s)", remoteLn.Addr(), s.remote.URL)
		}
	}

	go s.backends.poll(ctx, 10*time.Second)

	// Shut all HTTP servers down when the context is cancelled.
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.httpSrv.Shutdown(shutCtx)
		if s.loopbackSrv != nil {
			_ = s.loopbackSrv.Shutdown(shutCtx)
		}
		if s.remoteSrv != nil {
			_ = s.remoteSrv.Shutdown(shutCtx)
		}
	}()

	if remoteLn != nil {
		go func() {
			if err := s.remoteSrv.Serve(remoteLn); err != nil && err != http.ErrServerClosed {
				log.Printf("remote listener stopped: %v", err)
				s.remoteSt.set(false, "", err.Error())
			}
		}()
	}

	// Serve the loopback listener in the background; the unix socket remains the
	// primary blocking serve loop.
	if loopbackLn != nil {
		go func() {
			if err := s.loopbackSrv.Serve(loopbackLn); err != nil && err != http.ErrServerClosed {
				log.Printf("loopback listener stopped: %v", err)
			}
		}()
	}

	if err := s.httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// startLoopback ensures the localhost token, builds the loopback router, binds
// the loopback listener, and prepares the loopback HTTP server (records the
// resolved address and logs it). It returns the listener for Serve to serve in a
// goroutine. Any error is fatal to startup.
func (s *Server) startLoopback() (net.Listener, error) {
	_, token, err := localhostToken()
	if err != nil {
		return nil, fmt.Errorf("preparing localhost token: %w", err)
	}
	s.token = token

	ln, err := listenLoopback(s.loopback)
	if err != nil {
		return nil, err
	}
	s.loopbackListenAddr = ln.Addr().String()

	handler, err := s.loopbackRoutes()
	if err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("building loopback routes: %w", err)
	}
	s.loopbackSrv = &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// Tag each connection as loopback so the auth seam uses token auth.
		ConnContext: connContext,
	}
	log.Printf("serving loopback API on %s", s.loopbackListenAddr)
	return ln, nil
}

// routes builds the HTTP router. The version root GET / is reachable by an
// untrusted caller (so a client can discover whether it has access); every
// other endpoint requires a trusted peer. Later phases register knowledge,
// chat, and answer handlers on this mux.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()

	// Discovery: open to untrusted callers.
	mux.HandleFunc("GET /{$}", s.handleRoot)

	s.registerAPI(mux)

	return mux
}

// loopbackRoutes builds the router served on the loopback listener. It registers
// the same /1.0/... API as the unix socket (via registerAPI) plus, unlike the
// socket, the embedded browser UI: static assets under /ui/ (unauthenticated so
// the shell can load), a GET / redirect into /ui/, and the /ui/login token
// handoff. The loopback listener carries no peer credentials, so requireAuth
// resolves to the token check on this transport while /ui/ assets stay open.
func (s *Server) loopbackRoutes() (http.Handler, error) {
	uiHandler, err := webui.Handler()
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()

	// Discovery root: redirect a browser hitting / into the UI.
	mux.HandleFunc("GET /{$}", s.handleRootRedirect)

	// Token handoff: `rag ui` opens /ui/login?token=... which sets a loopback
	// cookie and redirects into the SPA, so same-origin API/websocket calls
	// authenticate automatically without the token touching the SPA's JS.
	mux.HandleFunc("GET /ui/login", s.handleUILogin)

	// Static UI assets (unauthenticated). StripPrefix so the embedded FS sees
	// paths rooted at the SPA root.
	mux.Handle("/ui/", http.StripPrefix("/ui", uiHandler))

	s.registerAPI(mux)

	return mux, nil
}

// handleRootRedirect sends a browser hitting / on the loopback listener to the
// UI under /ui/.
func (s *Server) handleRootRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/ui/", http.StatusFound)
}

// handleUILogin is the token handoff endpoint `rag ui` opens. It validates the
// token in the query string against the daemon token, sets it as an HttpOnly
// cookie scoped to the loopback origin, and redirects into the SPA. This keeps
// the token out of the SPA's JavaScript and out of the address bar (the cookie
// then travels with every same-origin API call and the chat websocket upgrade).
// It is reachable without prior authentication so a freshly launched browser can
// present the token it was given.
func (s *Server) handleUILogin(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if s.token == "" || token == "" ||
		subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
		http.Error(w, "invalid token", http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     uiTokenCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	http.Redirect(w, r, "/ui/", http.StatusFound)
}

// registerAPI registers the /1.0/... handlers on mux. It is called from
// routes() (unix socket), loopbackRoutes() (loopback listener) and
// remoteRoutes() (remote listener) so the transports always expose an identical
// API surface and can never drift.
//
// Every route is registered through apiRoutes.handle with its authorization
// rule (see authorization.go and the rest-api-authorization spec): the rule
// only ever restricts OIDC principals, since local principals are always
// administrators. It returns the rules, which TestEveryRouteHasARule checks
// against what was registered.
func (s *Server) registerAPI(mux routeMux) map[string]rule {
	a := &apiRoutes{s: s, mux: mux}
	// Server info.
	a.handle("GET /1.0", authenticated(), s.handleServerInfo)
	a.handle("GET /1.0/{$}", authenticated(), s.handleServerInfo)

	// Operations & events.
	a.handle("GET /1.0/operations", authenticated(), s.handleOperationsList)
	a.handle("GET /1.0/operations/{id}", authenticated(), s.handleOperationGet)
	a.handle("DELETE /1.0/operations/{id}", authenticated(), s.handleOperationDelete)
	a.handle("GET /1.0/operations/{id}/wait", authenticated(), s.handleOperationWait)
	a.handle("GET /1.0/operations/{id}/websocket", authenticated(), s.handleChatConnect)
	a.handle("GET /1.0/events", authenticated(), s.handleEvents)

	// Knowledge bases.
	a.handle("GET /1.0/knowledge", customRule(), s.handleKnowledgeList)
	a.handle("POST /1.0/knowledge", customRule(), s.handleKnowledgeCreate)
	a.handle("POST /1.0/knowledge/import", customRule(), s.handleKnowledgeImport)
	a.handle("GET /1.0/knowledge/{name}", onKB(authz.RelViewer), s.handleKnowledgeGet)
	a.handle("PATCH /1.0/knowledge/{name}", onKB(authz.RelEditor), s.handleKnowledgePatch)
	a.handle("DELETE /1.0/knowledge/{name}", onKB(authz.RelManager), s.handleKnowledgeDelete)
	a.handle("POST /1.0/knowledge/{name}/export", onKB(authz.RelManager), s.handleKnowledgeExport)
	a.handle("GET /1.0/knowledge/{name}/export/{opId}/archive", onKB(authz.RelManager), s.handleKnowledgeExportDownload)

	// Knowledge-base grants and team assignment (OpenFGA authorization).
	a.handle("GET /1.0/knowledge/{name}/grants", onKB(authz.RelViewer), s.handleKnowledgeGrantsList)
	a.handle("POST /1.0/knowledge/{name}/grants", onKB(authz.RelManager), s.handleKnowledgeGrantAdd)
	a.handle("DELETE /1.0/knowledge/{name}/grants", onKB(authz.RelManager), s.handleKnowledgeGrantRemove)
	a.handle("PUT /1.0/knowledge/{name}/team", adminRule(), s.handleKnowledgeTeamAssign)

	// Google Drive import (OAuth lifecycle, resolution, and archive import).
	a.handle("GET /1.0/knowledge/gdrive/status", adminRule(), s.handleGdriveStatus)
	a.handle("POST /1.0/knowledge/gdrive/connect", adminRule(), s.handleGdriveConnect)
	a.handle("POST /1.0/knowledge/gdrive/disconnect", adminRule(), s.handleGdriveDisconnect)
	a.handle("POST /1.0/knowledge/gdrive/resolve", adminRule(), s.handleGdriveResolve)
	a.handle("POST /1.0/knowledge/gdrive/import", adminRule(), s.handleGdriveImport)

	// Sources.
	a.handle("POST /1.0/knowledge/repo-preview", authenticated(), s.handleRepoPreview)
	a.handle("GET /1.0/knowledge/{name}/sources", onKB(authz.RelViewer), s.handleSourcesList)
	a.handle("POST /1.0/knowledge/{name}/sources", onKB(authz.RelEditor), s.handleSourcesIngest)
	a.handle("GET /1.0/knowledge/{name}/sources/{id}", onKB(authz.RelViewer), s.handleSourceGet)
	a.handle("DELETE /1.0/knowledge/{name}/sources/{id}", onKB(authz.RelEditor), s.handleSourceDelete)

	// Search and engine init.
	a.handle("POST /1.0/search", customRule(), s.handleSearch)
	a.handle("POST /1.0/knowledge-engine", adminRule(), s.handleEngineInit)
	a.handle("GET /1.0/knowledge-engine/models", adminRule(), s.handleEngineModelsList)
	a.handle("DELETE /1.0/knowledge-engine/models/{id}", adminRule(), s.handleEngineModelDelete)

	// kapa.ai (a peer retrieval source, not a local knowledge base, so it is not
	// nested under /1.0/knowledge/{name} where a literal segment would shadow a
	// knowledge base of that name).
	a.handle("GET /1.0/kapa/source-groups", authenticated(), s.handleKapaSourceGroups)

	// Chat (interactive websocket session).
	a.handle("POST /1.0/chat", customRule(), s.handleChatStart)

	// Saved chats (local history: list/search, get, delete).
	a.handle("GET /1.0/chats", authenticated(), s.handleChatsList)
	a.handle("GET /1.0/chats/{id}", authenticated(), s.handleChatGet)
	a.handle("DELETE /1.0/chats/{id}", authenticated(), s.handleChatDelete)

	// Batch answering (prepared manifest, async operation).
	a.handle("POST /1.0/answer/batch", customRule(), s.handleAnswerBatch)
	// Building a manifest from a document (Tika extraction + optional LLM
	// refinement, async operation). Does not persist or run the manifest.
	a.handle("POST /1.0/answer/build", onInstance(authz.RelRFPAnswerer), s.handleAnswerBuild)
	// Column-scoped extraction for spreadsheet/CSV builds: extract questions
	// from a chosen column of tables staged by POST /1.0/answer/build.
	a.handle("POST /1.0/answer/build/extract", onInstance(authz.RelRFPAnswerer), s.handleAnswerBuildExtract)

	// RFP analysis: triage an uploaded document set, then generate a complete
	// manifest from the staged conveyance. Two passes for the same reason the build
	// path has two — the interview between them is conditioned on what triage found.
	a.handle("POST /1.0/answer/analyze", onInstance(authz.RelRFPAnswerer), s.handleAnswerAnalyze)
	a.handle("POST /1.0/answer/analyze/generate", onInstance(authz.RelRFPAnswerer), s.handleAnswerAnalyzeGenerate)
	a.handle("POST /1.0/answer/analyze/sheets", onInstance(authz.RelRFPAnswerer), s.handleAnswerAnalyzeSheets)

	// Check a manifest without running it. Synchronous: no model call, no run.
	a.handle("POST /1.0/answer/check", onInstance(authz.RelRFPAnswerer), s.handleAnswerCheck)

	// Prompt slots (daemon-owned; seed chat sessions and batch runs). The
	// slot-level endpoints keep their pre-variants semantics; the nested variant
	// endpoints add named variants and version history on the generation slots.
	a.handle("GET /1.0/prompts", authenticated(), s.handlePromptsList)
	a.handle("GET /1.0/prompts/{name}", authenticated(), s.handlePromptGet)
	a.handle("PUT /1.0/prompts/{name}", onInstance(authz.RelPromptEditor), s.handlePromptUpdate)
	a.handle("DELETE /1.0/prompts/{name}", onInstance(authz.RelPromptEditor), s.handlePromptReset)
	a.handle("PATCH /1.0/prompts/{slot}", onInstance(authz.RelPromptEditor), s.handleSlotActivate)
	a.handle("GET /1.0/prompts/{slot}/variants", authenticated(), s.handleVariantsList)
	a.handle("POST /1.0/prompts/{slot}/variants", onInstance(authz.RelPromptEditor), s.handleVariantCreate)
	a.handle("GET /1.0/prompts/{slot}/variants/{name}", authenticated(), s.handleVariantGet)
	a.handle("PUT /1.0/prompts/{slot}/variants/{name}", onInstance(authz.RelPromptEditor), s.handleVariantUpdate)
	a.handle("DELETE /1.0/prompts/{slot}/variants/{name}", onInstance(authz.RelPromptEditor), s.handleVariantDelete)
	a.handle("GET /1.0/prompts/{slot}/variants/{name}/versions", authenticated(), s.handleVariantVersions)
	a.handle("POST /1.0/prompts/{slot}/variants/{name}/restore", onInstance(authz.RelPromptEditor), s.handleVariantRestore)

	// Service status (live probes of the three backends plus the daemon itself).
	a.handle("GET /1.0/status", authenticated(), s.handleStatus)

	// Configuration (snapctl-backed; writes land in the user layer).
	a.handle("GET /1.0/config", adminRule(), s.handleConfigList)
	a.handle("PUT /1.0/config/{key}", adminRule(), s.handleConfigSet)
	a.handle("DELETE /1.0/config/{key}", adminRule(), s.handleConfigUnset)

	// Teams and instance roles (OpenFGA authorization; 400 when it is off).
	a.handle("GET /1.0/teams", customRule(), s.handleTeamsList)
	a.handle("POST /1.0/teams", customRule(), s.handleTeamCreate)
	a.handle("GET /1.0/teams/{team}", onTeam(authz.RelMember), s.handleTeamGet)
	a.handle("DELETE /1.0/teams/{team}", onTeam(authz.RelMaintainer), s.handleTeamDelete)
	a.handle("GET /1.0/teams/{team}/grants", onTeam(authz.RelMember), s.handleTeamGrantsList)
	a.handle("POST /1.0/teams/{team}/grants", onTeam(authz.RelMaintainer), s.handleTeamGrantAdd)
	a.handle("DELETE /1.0/teams/{team}/grants", onTeam(authz.RelMaintainer), s.handleTeamGrantRemove)
	a.handle("GET /1.0/grants", adminRule(), s.handleInstanceGrantsList)
	a.handle("POST /1.0/grants", adminRule(), s.handleInstanceGrantAdd)
	a.handle("DELETE /1.0/grants", adminRule(), s.handleInstanceGrantRemove)
	return a.rules
}

// swagger:route GET / server apiRoot
//
// Discover the API.
//
// Advertises the supported version(s), the caller's auth state, and the
// api_extensions list. Reachable by an untrusted caller so a client can
// discover whether it has access.
//
//	Responses:
//	  200: syncResponse
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	respondSync(w, map[string]any{
		"api_status":     "stable",
		"api_version":    apiVersion,
		"auth":           s.authState(r),
		"api_extensions": s.extensions(),
	})
}

// swagger:route GET /1.0 server serverInfo
//
// Return server information.
//
// Server metadata plus a read-only, secret-free summary of effective config and
// backend readiness for diagnostics. "version" is the installed snap version
// ("dev" outside a snap) and "commit" the source commit the daemon was built
// from (a "-dirty" suffix marks uncommitted changes; omitted when unknown).
// "identity" describes the caller: method (peercred, token, oidc), kind (local,
// oidc), admin, for OIDC principals name, subject and groups, and capabilities
// (admin, team_creator, rfp_answerer, prompt_editor; all true for
// administrators). The localhost token appears in config.loopback for local
// callers only. The "teams" extension is advertised when OpenFGA authorization
// is enabled.
//
//	Responses:
//	  200: syncResponse
//	  403: errorResponse
//	  503: errorResponse
func (s *Server) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	p := principalOf(r)
	identity := identityOf(p)
	caps, err := s.capabilitiesOf(r.Context(), p)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	identity.Capabilities = &caps
	info := map[string]any{
		"version":        buildinfo.Version(),
		"api_version":    apiVersion,
		"api_extensions": s.extensions(),
		"auth":           s.authState(r),
		"identity":       identity,
		"backends":       s.backends.snapshot(),
		"config":         s.configSummary(p),
	}
	if c := buildinfo.Commit(); c != "" {
		info["commit"] = c
	}
	respondSync(w, info)
}

// extensions returns the advertised feature list for this daemon.
//
// Most entries are static, but "answer_analyze" is advertised only when analysis can
// actually run — it needs analysis enabled, a Gemini model id and a GEMINI_API_KEY that
// a given installation may not have. A client uses this to present the analysis path as
// unavailable rather than offering it and failing at submit time, so advertising it
// unconditionally would defeat the point of advertising it at all.
func (s *Server) extensions() []string {
	out := make([]string, len(apiExtensions), len(apiExtensions)+3)
	copy(out, apiExtensions)
	if ok, _ := s.analysisAvailable(); ok {
		out = append(out, "answer_analyze")
	}
	// Advertised on the same terms: only when batch runs will actually be judged.
	if ok, _ := s.judgeAvailable(); ok {
		out = append(out, "answer_judge")
	}
	// Teams, grants and per-base access exist only with OpenFGA authorization.
	if s.authzEnabled() {
		out = append(out, "teams")
	}
	return out
}

// authState reports whether the caller is trusted ("trusted") or not
// ("untrusted"): whether it authenticates on its transport and, for a remote
// principal, is admitted. It never refreshes a session.
func (s *Server) authState(r *http.Request) string {
	p, err := s.authenticate(nil, r)
	if err == nil && p.Kind == PrincipalOIDC {
		err = s.admitRemote(r, p)
	}
	if err == nil {
		return "trusted"
	}
	return "untrusted"
}

// identityView is the "identity" object of GET /1.0: who the caller is. It
// never carries tokens, cookies or the refresh token.
type identityView struct {
	Method  string   `json:"method"`
	Kind    string   `json:"kind"`
	Admin   bool     `json:"admin"`
	Name    string   `json:"name,omitempty"`
	Subject string   `json:"subject,omitempty"`
	Groups  []string `json:"groups,omitempty"`
	// Capabilities are the caller's instance roles (all true for
	// administrators), so the UI can hide what the caller cannot do.
	Capabilities *capabilitiesView `json:"capabilities,omitempty"`
}

func identityOf(p Principal) identityView {
	v := identityView{Method: p.Method, Kind: string(p.Kind), Admin: p.Admin}
	if p.Kind == PrincipalOIDC {
		v.Name, v.Subject, v.Groups = p.Name, p.Subject, p.Groups
	}
	return v
}

// configSummary returns a read-only, secret-free view of the effective config
// for diagnostics. It exposes backend URLs and the socket group/mode only; no
// credentials are read or returned (secrets live in env vars, never config).
//
// The localhost token is included only for local principals: it grants
// local-principal access, so handing it to a remote principal (even an
// administrator) would be an escalation.
func (s *Server) configSummary(p Principal) map[string]any {
	summary := map[string]any{
		"backend_urls": s.backends.urls,
		"socket": map[string]any{
			"path":  s.socket.Path,
			"group": s.socket.Group,
			"mode":  fmt.Sprintf("%#o", s.socket.Mode),
		},
	}

	// Report the loopback listener state. When enabled, expose the resolved
	// address/url and the localhost token so a trusted client (this endpoint is
	// peercred-gated to exactly the token's grantees) can reach the listener
	// without reading the owner-only token file. Kept out of the summary when
	// disabled so no token is ever returned for an inactive listener.
	loopback := map[string]any{"enabled": s.loopback.Enabled}
	if s.loopback.Enabled {
		loopback["address"] = s.loopbackListenAddr
		loopback["url"] = "http://" + s.loopbackListenAddr
		if p.Kind == PrincipalLocal {
			loopback["token"] = s.token
			if path, err := tokenPath(); err == nil {
				loopback["token_path"] = path
			}
		}
	}
	summary["loopback"] = loopback

	// Report whether the knowledge engine has been initialized, so the UI can
	// show its init gate. Both model IDs being set is the signal that
	// `knowledge init` (or POST /1.0/knowledge-engine) has run. Model IDs are not
	// secrets, but only their presence is reported here.
	embedding, _ := config.GetString(s.ctx.Config, knowledge.ConfEmbeddingModelID)
	rerank, _ := config.GetString(s.ctx.Config, knowledge.ConfRerankModelID)
	summary["knowledge"] = map[string]any{
		"initialized": embedding != "" && rerank != "",
	}

	return summary
}
