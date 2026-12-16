package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os/user"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// transportKind identifies which listener accepted a connection, so the auth
// seam can pick the right check: peercred for the unix socket, the localhost
// token for the loopback listener.
type transportKind int

const (
	// transportUnix is the unix-socket transport (SO_PEERCRED). It is the zero
	// value so an unmarked connection (e.g. an older test dialing directly)
	// defaults to the historical peercred path.
	transportUnix transportKind = iota
	// transportLoopback is the loopback TCP transport (bearer-token auth).
	transportLoopback
	// transportRemote is the remote listener (OIDC bearer token or session
	// cookie). It never accepts peercred or the localhost token.
	transportRemote
)

// transportContextKey is the context key under which a connection's transport
// kind is stored by connContext and read by authenticate.
type transportContextKey struct{}

// uiTokenCookie is the cookie name carrying the localhost token for clients that
// cannot set an Authorization header (notably a browser websocket upgrade). The
// name is retained from the UI branch for continuity (design Decision 3).
const uiTokenCookie = "rag_ui_token"

// transportFromRequest returns the transport the request's connection arrived
// on. An unmarked connection defaults to transportUnix, preserving the original
// single-listener behavior and keeping the existing peercred tests valid.
func transportFromRequest(r *http.Request) transportKind {
	if t, ok := r.Context().Value(transportContextKey{}).(transportKind); ok {
		return t
	}
	return transportUnix
}

// peerCred holds the operating-system credentials of a unix-socket peer, read
// via SO_PEERCRED at accept time. err records any failure to read the creds so
// the auth middleware can deny cleanly rather than panic.
type peerCred struct {
	uid uint32
	gid uint32
	pid int32
	err error
}

// credContextKey is the context key under which the accepted connection's
// peerCred is stored by the listener and read by the auth middleware.
type credContextKey struct{}

// peerCredListener wraps a unix net.Listener so each accepted connection is a
// credConn carrying its peer's SO_PEERCRED credentials. The HTTP server then
// threads those credentials into each request's context via ConnContext, which
// is the seam the auth middleware reads. This mirrors how LXD propagates peer
// identity from the listener into handlers.
type peerCredListener struct {
	net.Listener
}

// credConn pairs an accepted connection with the peer credentials captured when
// it was accepted.
type credConn struct {
	net.Conn
	cred peerCred
}

func (l peerCredListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &credConn{Conn: conn, cred: readPeerCred(conn)}, nil
}

// readPeerCred extracts SO_PEERCRED from a unix connection.
func readPeerCred(conn net.Conn) peerCred {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return peerCred{err: fmt.Errorf("connection is not a unix socket")}
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return peerCred{err: fmt.Errorf("accessing socket fd: %w", err)}
	}
	var cred peerCred
	ctrlErr := raw.Control(func(fd uintptr) {
		ucred, err := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if err != nil {
			cred.err = fmt.Errorf("reading SO_PEERCRED: %w", err)
			return
		}
		cred.uid, cred.gid, cred.pid = ucred.Uid, ucred.Gid, ucred.Pid
	})
	if ctrlErr != nil && cred.err == nil {
		cred.err = fmt.Errorf("controlling socket fd: %w", ctrlErr)
	}
	return cred
}

// connContext stamps each connection's transport (and, for the unix socket, its
// captured peer credentials) onto the per-connection base context, so the auth
// seam can pick the right check. Wired into http.Server.ConnContext for both
// listeners.
func connContext(ctx context.Context, c net.Conn) context.Context {
	switch cc := c.(type) {
	case *credConn:
		ctx = context.WithValue(ctx, transportContextKey{}, transportUnix)
		return context.WithValue(ctx, credContextKey{}, cc.cred)
	case *loopbackConn:
		return context.WithValue(ctx, transportContextKey{}, transportLoopback)
	case *remoteConn:
		return context.WithValue(ctx, transportContextKey{}, transportRemote)
	default:
		return ctx
	}
}

// credFromRequest returns the peer credentials captured for the request's
// connection, and whether they were present (a non-unix transport, e.g. a
// test using a TCP loopback, yields ok=false).
func credFromRequest(r *http.Request) (peerCred, bool) {
	cred, ok := r.Context().Value(credContextKey{}).(peerCred)
	return cred, ok
}

// authError is an authentication or admission failure, carrying the HTTP status
// to answer with and, for a missing remote credential, the "login_required"
// reason the UI keys its sign-in redirect on.
type authError struct {
	status int
	reason string
	msg    string
}

func (e *authError) Error() string { return e.msg }

// errLoginRequired is the reason sent with a 401 for an unauthenticated remote
// request, so the UI knows to start the OIDC login.
const errLoginRequired = "login_required"

func denied(msg string) error { return &authError{status: http.StatusForbidden, msg: msg} }

func unauthenticated(msg string) error {
	return &authError{status: http.StatusUnauthorized, msg: msg}
}

// authenticate resolves a request to a principal. It is the single auth seam,
// transport-aware:
//   - a unix-socket request is authenticated by SO_PEERCRED (root or a member of
//     the configured access group) and becomes a local principal;
//   - a loopback request is authenticated by the localhost bearer token and
//     becomes a local principal;
//   - a remote request is authenticated by OIDC (bearer JWT or session cookie)
//     and becomes an OIDC principal. w, when non-nil, lets a session refresh
//     reissue the cookie.
//
// Credentials of one transport are never accepted on another: the remote
// listener ignores the localhost token and its cookie, and the local transports
// never look at OIDC credentials.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (Principal, error) {
	switch transportFromRequest(r) {
	case transportLoopback:
		return s.authenticateToken(r)
	case transportRemote:
		return s.authenticateRemote(w, r)
	}
	cred, ok := credFromRequest(r)
	if !ok {
		// No peer credentials available. This only happens off the unix
		// socket (e.g. tests dialing a loopback). Treat as untrusted.
		return Principal{}, denied("peer credentials unavailable")
	}
	if cred.err != nil {
		return Principal{}, denied(fmt.Sprintf("could not read peer credentials: %v", cred.err))
	}
	if cred.uid == 0 {
		return localPrincipal(authMethodPeercred), nil
	}
	member, err := userInGroup(cred.uid, s.socket.Group)
	if err != nil {
		return Principal{}, denied(fmt.Sprintf("could not resolve group membership: %v", err))
	}
	if member {
		return localPrincipal(authMethodPeercred), nil
	}
	return Principal{}, denied(fmt.Sprintf("permission denied: user must be a member of the %q group", s.socket.Group))
}

// authenticateToken authenticates a loopback request by the localhost bearer
// token, presented as an "Authorization: Bearer <token>" header or the
// rag_ui_token cookie (the cookie path lets a browser websocket upgrade, which
// cannot set headers, carry the token). Comparison is constant-time.
func (s *Server) authenticateToken(r *http.Request) (Principal, error) {
	if s.token == "" {
		return Principal{}, denied("localhost token is not configured")
	}
	presented := bearerToken(r)
	if presented == "" {
		presented = uiTokenFromCookie(r)
	}
	if presented == "" {
		return Principal{}, denied("missing localhost token")
	}
	if subtle.ConstantTimeCompare([]byte(presented), []byte(s.token)) == 1 {
		return localPrincipal(authMethodToken), nil
	}
	return Principal{}, denied("invalid localhost token")
}

// bearerToken extracts the token from an "Authorization: Bearer <token>" header,
// or "" if the header is absent or not a bearer credential.
func bearerToken(r *http.Request) string {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(h[len(prefix):])
}

// uiTokenFromCookie returns the localhost token carried in the rag_ui_token
// cookie, or "" when the cookie is absent.
func uiTokenFromCookie(r *http.Request) string {
	c, err := r.Cookie(uiTokenCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// userInGroup reports whether the user with the given uid is a member of the
// named group, resolved from the host passwd/group databases. The user's
// primary group counts as membership.
func userInGroup(uid uint32, group string) (bool, error) {
	if group == "" {
		return false, fmt.Errorf("no access group configured")
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return false, fmt.Errorf("looking up group %q: %w", group, err)
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return false, fmt.Errorf("looking up uid %d: %w", uid, err)
	}
	if u.Gid == g.Gid {
		return true, nil
	}
	gids, err := u.GroupIds()
	if err != nil {
		return false, fmt.Errorf("listing groups for uid %d: %w", uid, err)
	}
	for _, gid := range gids {
		if gid == g.Gid {
			return true, nil
		}
	}
	return false, nil
}

// respondAuthError writes the error response for a failed authenticate.
func respondAuthError(w http.ResponseWriter, err error) {
	var ae *authError
	if errors.As(err, &ae) {
		respondErrorReason(w, ae.status, ae.reason, ae.msg)
		return
	}
	respondError(w, http.StatusForbidden, err.Error())
}

// requireAuth wraps a handler so a request is served only if it resolves to an
// admitted principal, which is then stored in the request context (read it with
// principalFrom). Local principals are always admitted. Remote principals must
// pass the Origin check when they come from the session cookie, and must be
// administrators (until an authorization backend admits others). Mutating
// remote requests are audit-logged.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(w, r)
		if err != nil {
			respondAuthError(w, err)
			return
		}
		if p.Kind == PrincipalOIDC {
			if err := s.admitRemote(r, p); err != nil {
				respondAuthError(w, err)
				return
			}
		}
		r = r.WithContext(withPrincipal(r.Context(), p))
		if p.Kind == PrincipalOIDC && !safeMethod(r.Method) {
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next(rec, r)
			auditLog(r, p, rec.status)
			return
		}
		next(w, r)
	}
}

// requireAdmin is requireAuth for routes an OIDC principal may use only as an
// administrator (instance-wide surfaces such as the Drive connection and the
// config). Local principals are always administrators.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(adminOnly(next))
}

// adminOnly answers 403 unless the request's principal is an administrator.
func adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !principalOf(r).Admin {
			respondError(w, http.StatusForbidden, "this endpoint is restricted to administrators")
			return
		}
		next(w, r)
	}
}

// safeMethod reports whether a method is read-only (exempt from the Origin check
// and from the audit log).
func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead
}
