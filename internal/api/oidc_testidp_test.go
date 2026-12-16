package api

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

const (
	testClientID     = "rag-client"
	testClientSecret = "s3cret"
)

// testIDP is a minimal OIDC provider for tests: discovery, JWKS, a token
// endpoint (authorization_code with PKCE, and refresh_token), userinfo, and an
// optional end-session endpoint. It never renders a login page: a test drives
// the browser leg itself by issuing a code with issueCode.
type testIDP struct {
	t      *testing.T
	srv    *httptest.Server
	key    *rsa.PrivateKey
	signer jose.Signer

	// endSession controls whether discovery advertises end_session_endpoint.
	endSession bool

	mu     sync.Mutex
	users  map[string]testUser // sub -> claims source
	codes  map[string]testCode // code -> grant
	rtSubs map[string]string   // refresh token -> sub
	// failRefresh makes refresh_token grants fail.
	failRefresh bool
	// refreshCalls counts refresh_token grants.
	refreshCalls int
	// rotate invalidates a refresh token once used, as Hydra does.
	rotate bool
}

type testUser struct {
	name   string
	groups []string
}

type testCode struct {
	sub       string
	nonce     string
	challenge string
}

func newTestIDP(t *testing.T, endSession bool) *testIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	idp := &testIDP{
		t: t, key: key, signer: signer, endSession: endSession,
		users: map[string]testUser{}, codes: map[string]testCode{}, rtSubs: map[string]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", idp.discovery)
	mux.HandleFunc("GET /jwks", idp.jwks)
	mux.HandleFunc("POST /token", idp.token)
	mux.HandleFunc("GET /userinfo", idp.userinfo)
	idp.srv = httptest.NewServer(mux)
	t.Cleanup(idp.srv.Close)
	return idp
}

func (idp *testIDP) issuer() string { return idp.srv.URL }

func (idp *testIDP) setUser(sub, name string, groups ...string) {
	idp.mu.Lock()
	defer idp.mu.Unlock()
	idp.users[sub] = testUser{name: name, groups: groups}
}

// issueCode records an authorization code for sub, as the IdP would after the
// user signs in, bound to the request's nonce and PKCE challenge.
func (idp *testIDP) issueCode(sub, nonce, challenge string) string {
	idp.mu.Lock()
	defer idp.mu.Unlock()
	code := randomTestString()
	idp.codes[code] = testCode{sub: sub, nonce: nonce, challenge: challenge}
	return code
}

func randomTestString() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// sign returns a signed JWT for claims.
func (idp *testIDP) sign(claims map[string]any) string {
	payload, err := json.Marshal(claims)
	if err != nil {
		idp.t.Fatal(err)
	}
	obj, err := idp.signer.Sign(payload)
	if err != nil {
		idp.t.Fatal(err)
	}
	raw, err := obj.CompactSerialize()
	if err != nil {
		idp.t.Fatal(err)
	}
	return raw
}

// accessToken returns a JWT access token for sub with the given audience and
// lifetime (negative for an expired token).
func (idp *testIDP) accessToken(sub, aud string, ttl time.Duration) string {
	idp.mu.Lock()
	u := idp.users[sub]
	idp.mu.Unlock()
	now := time.Now()
	return idp.sign(map[string]any{
		"iss": idp.issuer(), "sub": sub, "aud": []string{aud},
		"iat": now.Unix(), "exp": now.Add(ttl).Unix(),
		"name": u.name, "groups": u.groups,
	})
}

func (idp *testIDP) idToken(sub, nonce string) string {
	idp.mu.Lock()
	u := idp.users[sub]
	idp.mu.Unlock()
	now := time.Now()
	claims := map[string]any{
		"iss": idp.issuer(), "sub": sub, "aud": testClientID,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
		"name": u.name, "groups": u.groups,
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	return idp.sign(claims)
}

func (idp *testIDP) discovery(w http.ResponseWriter, _ *http.Request) {
	doc := map[string]any{
		"issuer":                                idp.issuer(),
		"authorization_endpoint":                idp.issuer() + "/authorize",
		"token_endpoint":                        idp.issuer() + "/token",
		"jwks_uri":                              idp.issuer() + "/jwks",
		"userinfo_endpoint":                     idp.issuer() + "/userinfo",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	}
	if idp.endSession {
		doc["end_session_endpoint"] = idp.issuer() + "/logout"
	}
	_ = json.NewEncoder(w).Encode(doc)
}

func (idp *testIDP) jwks(w http.ResponseWriter, _ *http.Request) {
	_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
		Key: &idp.key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig",
	}}})
}

func (idp *testIDP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != testClientID || secret != testClientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
		return
	}

	var sub, nonce string
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		idp.mu.Lock()
		grant, found := idp.codes[r.PostForm.Get("code")]
		delete(idp.codes, r.PostForm.Get("code"))
		idp.mu.Unlock()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !found || base64.RawURLEncoding.EncodeToString(sum[:]) != grant.challenge {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		sub, nonce = grant.sub, grant.nonce
	case "refresh_token":
		idp.mu.Lock()
		s, found := idp.rtSubs[r.PostForm.Get("refresh_token")]
		fail := idp.failRefresh
		idp.refreshCalls++
		if idp.rotate {
			delete(idp.rtSubs, r.PostForm.Get("refresh_token"))
		}
		idp.mu.Unlock()
		if !found || fail {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		sub = s
	default:
		http.Error(w, "unsupported grant", http.StatusBadRequest)
		return
	}

	rt := randomTestString()
	idp.mu.Lock()
	idp.rtSubs[rt] = sub
	idp.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"access_token":  idp.accessToken(sub, testClientID, time.Hour),
		"token_type":    "Bearer",
		"expires_in":    3600,
		"refresh_token": rt,
		"id_token":      idp.idToken(sub, nonce),
	})
}

func (idp *testIDP) userinfo(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "not used", http.StatusNotFound)
}
