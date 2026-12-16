package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
)

// PrincipalKind distinguishes callers authenticated on a local transport (the
// unix socket or the loopback listener) from callers authenticated by OIDC on
// the remote listener.
type PrincipalKind string

const (
	// PrincipalLocal is a peercred or localhost-token caller. Local principals
	// are always administrators.
	PrincipalLocal PrincipalKind = "local"
	// PrincipalOIDC is a remote caller identified by an OIDC (iss, sub) pair.
	PrincipalOIDC PrincipalKind = "oidc"
)

// Authentication methods reported in GET /1.0 "auth.method".
const (
	authMethodPeercred = "peercred"
	authMethodToken    = "token"
	authMethodOIDC     = "oidc"
)

// localOwnerKey is the owner key recorded for operations started by a local
// principal. It cannot collide with an OIDC key, which is a 64-character hex
// digest.
const localOwnerKey = "local"

// Principal is the authenticated identity behind a request. It replaces the
// former "trusted" boolean so ownership (operations, events, chats) and, later,
// authorization can be attached to who the caller is rather than to how it
// connected.
type Principal struct {
	Kind PrincipalKind
	// Subject and Issuer identify an OIDC principal; both are empty for local
	// principals. The pair (Issuer, Subject) is the stable identity: never the
	// email, which an IdP may change or reassign.
	Subject string
	Issuer  string
	// Name is the display name: name > preferred_username > email > sub.
	Name string
	// Groups are the IdP groups, after auth.oidc.groups.filter is applied.
	Groups []string
	// Admin is true for every local principal and for OIDC principals in one of
	// auth.admin.groups.
	Admin bool
	// Method is how the principal was authenticated (peercred, token, oidc).
	Method string

	// viaCookie marks an OIDC principal authenticated by the session cookie
	// rather than a bearer token, which subjects it to the Origin check.
	viaCookie bool
}

// localPrincipal returns the principal for a caller trusted by a local transport.
func localPrincipal(method string) Principal {
	return Principal{Kind: PrincipalLocal, Name: "local", Admin: true, Method: method}
}

// principalKey returns the principal's stable storage and ownership key:
// "local" for local principals, and the hex SHA-256 of issuer, a zero byte and
// subject for OIDC principals. The zero byte keeps ("a", "bc") and ("ab", "c")
// apart.
func principalKey(p Principal) string {
	if p.Kind != PrincipalOIDC {
		return localOwnerKey
	}
	h := sha256.New()
	h.Write([]byte(p.Issuer))
	h.Write([]byte{0})
	h.Write([]byte(p.Subject))
	return hex.EncodeToString(h.Sum(nil))
}

// principalContextKey is the request-context key requireAuth stores the
// authenticated principal under.
type principalContextKey struct{}

// withPrincipal returns ctx carrying p.
func withPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// principalFrom returns the principal requireAuth stored in ctx. A context that
// never went through requireAuth (only possible for internal callers and tests
// that call handlers directly) yields a local principal, which matches the
// behavior before principals existed.
func principalFrom(ctx context.Context) Principal {
	if p, ok := ctx.Value(principalContextKey{}).(Principal); ok {
		return p
	}
	return localPrincipal(authMethodPeercred)
}

// principalOf is principalFrom for a request.
func principalOf(r *http.Request) Principal {
	return principalFrom(r.Context())
}

// canSee reports whether viewer may see something owned by ownerKey:
// administrators see everything, everyone else only what they own.
func canSee(viewer Principal, ownerKey string) bool {
	return viewer.Admin || principalKey(viewer) == ownerKey
}
