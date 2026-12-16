package api

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/jpnorenam/rag-snap/internal/authz"
	"github.com/jpnorenam/rag-snap/internal/webui"
)

// remoteConn tags an accepted TCP connection as belonging to the remote
// listener, so connContext stamps transportRemote and the auth seam uses OIDC.
type remoteConn struct {
	net.Conn
}

// remoteListener wraps the remote TCP listener so each accepted connection is a
// remoteConn (the same seam as loopbackListener and peerCredListener).
type remoteListener struct {
	net.Listener
}

func (l remoteListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &remoteConn{Conn: conn}, nil
}

// remoteState is the remote listener's outcome for this serve cycle, reported in
// GET /1.0/status. It is written while Serve starts and read by handlers.
type remoteState struct {
	mu      sync.Mutex
	running bool
	address string
	err     string
}

func (rs *remoteState) set(running bool, address, errMsg string) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.running, rs.address, rs.err = running, address, errMsg
}

// remoteListenerStatus is the remote listener entry of GET /1.0/status.
type remoteListenerStatus struct {
	Running bool   `json:"running"`
	Address string `json:"address,omitempty"`
	URL     string `json:"url,omitempty"`
	// Error is why the listener is not running (failed validation or bind).
	Error string `json:"error,omitempty"`
	// OIDC is "ready" once discovery succeeded, otherwise the last discovery
	// error (remote requests are answered 503 until then).
	OIDC string `json:"oidc,omitempty"`
	// Authorization is "disabled" (admins only), or "openfga" with the pinned
	// model in AuthorizationModel.
	Authorization      string `json:"authorization,omitempty"`
	AuthorizationModel string `json:"authorization_model,omitempty"`
}

// remoteStatus reports the remote listener, or nil when it is not enabled (so a
// snap, which can never enable it, shows nothing new).
func (s *Server) remoteStatus() *remoteListenerStatus {
	if !s.remote.Enabled {
		return nil
	}
	s.remoteSt.mu.Lock()
	st := &remoteListenerStatus{
		Running: s.remoteSt.running,
		Address: s.remoteSt.address,
		URL:     s.remote.URL,
		Error:   s.remoteSt.err,
	}
	s.remoteSt.mu.Unlock()
	if st.Running && s.oidc != nil {
		st.OIDC = s.oidc.state()
	}
	if st.Running {
		st.Authorization = "disabled"
		if s.authz != nil {
			st.Authorization, st.AuthorizationModel = "openfga", s.authz.ModelID()
		}
	}
	return st
}

// startRemote validates the remote configuration, prepares OIDC, binds the
// remote listener and builds its server. Unlike the loopback listener a failure
// here is never fatal: the caller records it and the local listeners keep
// serving (the remote listener fails closed, not the daemon).
func (s *Server) startRemote(ctx context.Context) (net.Listener, error) {
	if err := s.remote.Validate(); err != nil {
		return nil, err
	}
	key, err := loadSessionKey()
	if err != nil {
		return nil, fmt.Errorf("remote listener not started: %w", err)
	}
	auth, err := newOIDCAuth(s.remote, key, s.oidcHTTPClient)
	if err != nil {
		return nil, fmt.Errorf("remote listener not started: %w", err)
	}
	// Authorization fails closed: a model that cannot be read or written keeps
	// the listener down rather than silently falling back to admin-only.
	var az *authz.Client
	if s.remote.Authz.Enabled() {
		az, err = authz.New(ctx, s.remote.Authz, s.authzHTTPClient)
		if err != nil {
			return nil, fmt.Errorf("remote listener not started: authorization: %w", err)
		}
		log.Printf("authorization enabled: OpenFGA store %s, model %s", s.remote.Authz.StoreID, az.ModelID())
	}

	handler, err := s.remoteRoutes()
	if err != nil {
		return nil, fmt.Errorf("building remote routes: %w", err)
	}

	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", s.remote.Address)
	if err != nil {
		return nil, fmt.Errorf("remote listener not started: listening on %s: %w", s.remote.Address, err)
	}

	s.oidc = auth
	s.authz = az
	// Discovery runs in the background with retry, so an IdP outage never stops
	// the daemon; remote requests get 503 until it succeeds.
	go auth.discoverLoop(ctx)

	s.remoteSrv = &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext:       connContext,
	}
	return remoteListener{Listener: ln}, nil
}

// remoteRoutes builds the router served on the remote listener: the shared
// /1.0 API (registerAPI), the OIDC endpoints, and the embedded UI. It has no
// /ui/login: the localhost-token handoff is a local-only surface.
func (s *Server) remoteRoutes() (http.Handler, error) {
	uiHandler, err := webui.Handler()
	if err != nil {
		return nil, err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleRootRedirect)
	mux.HandleFunc("GET /oidc/login", s.handleOIDCLogin)
	mux.HandleFunc("GET /oidc/callback", s.handleOIDCCallback)
	mux.HandleFunc("POST /oidc/logout", s.handleOIDCLogout)
	mux.Handle("/ui/", http.StripPrefix("/ui", uiHandler))
	s.registerAPI(mux)
	return mux, nil
}

// admitRemote applies the remote-only admission rules to an authenticated OIDC
// principal: the Origin check for cookie-authenticated state-changing requests
// and websocket upgrades (CSRF and cross-site websocket hijacking), then
// admin-only admission unless an authorization backend is configured.
func (s *Server) admitRemote(r *http.Request, p Principal) error {
	if p.viaCookie && (!safeMethod(r.Method) || isWebsocketUpgrade(r)) {
		if origin := r.Header.Get("Origin"); origin == "" || origin != s.remote.origin() {
			return denied("cross-origin request refused: the Origin header must match " + s.remote.origin())
		}
	}
	// Without an authorization backend only administrators are admitted. With
	// one, every authenticated principal is admitted and each route enforces its
	// own rule (see authorize).
	if !p.Admin && !s.authzEnabled() {
		return denied(fmt.Sprintf("account %q is not authorized for this instance", p.Name))
	}
	return nil
}

// wsAcceptOptions returns the websocket accept options for r. On the remote
// listener the external host is an allowed Origin: behind an ingress the
// request Host may be an internal name, and admitRemote has already checked a
// cookie-authenticated upgrade's Origin against api.remote.url.
func (s *Server) wsAcceptOptions(r *http.Request) *websocket.AcceptOptions {
	if transportFromRequest(r) != transportRemote {
		return nil
	}
	u, err := url.Parse(s.remote.URL)
	if err != nil || u.Host == "" {
		return nil
	}
	return &websocket.AcceptOptions{OriginPatterns: []string{u.Host}}
}

// isWebsocketUpgrade reports whether r asks to upgrade to a websocket.
func isWebsocketUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// statusRecorder captures the response status for the audit log while passing
// everything through (Unwrap keeps http.ResponseController features working).
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = code, true
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// auditLog writes one line for a mutating request by an OIDC principal: method,
// route pattern, identity and status. Bodies, tokens and cookies are never
// logged.
func auditLog(r *http.Request, p Principal, status int) {
	route := r.Pattern
	if route == "" {
		route = r.Method + " " + r.URL.Path
	}
	log.Printf("audit: route=%q iss=%q sub=%q name=%q status=%d", route, p.Issuer, p.Subject, p.Name, status)
}
