package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// flowCookiePath scopes the login-flow cookie to the OIDC endpoints.
const flowCookiePath = "/oidc/"

// defaultNext is where a login lands when no (safe) next path was given.
const defaultNext = "/ui/"

// randomHex returns n random bytes, hex-encoded.
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// safeNext returns next when it is a same-origin relative path, else
// defaultNext. It refuses absolute URLs, scheme-relative ("//host") and
// backslash tricks ("/\host"), which browsers treat as another origin.
func safeNext(next string) string {
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") ||
		strings.ContainsAny(next, "\\\r\n\t") {
		return defaultNext
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return defaultNext
	}
	return next
}

// loginPage is the page logout returns to: the login redirect, flagged so the
// IdP is asked to show its login form rather than reuse its session.
func (s *Server) loginPage() string {
	return s.remote.URL + "/oidc/login?logged_out=1"
}

// swagger:route GET /oidc/login oidc oidcLogin
//
// Start the browser login.
//
// Redirects to the identity provider with an authorization-code request using
// PKCE (S256), state and nonce. An optional relative "next" path is where the
// callback lands; anything else lands on /ui/. With logged_out=1 the request
// carries prompt=login, so an active IdP session cannot sign the user straight
// back in after a logout. Remote listener only.
//
//	Responses:
//	  302: redirectResponse
//	  503: errorResponse
func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	d, err := s.oidc.discovery()
	if err != nil {
		respondAuthError(w, err)
		return
	}
	state, err1 := randomHex(32)
	nonce, err2 := randomHex(32)
	if err1 != nil || err2 != nil {
		respondError(w, http.StatusInternalServerError, "generating login state")
		return
	}
	verifier := oauth2.GenerateVerifier()
	flow := flowData{
		State:    state,
		Nonce:    nonce,
		Verifier: verifier,
		Next:     safeNext(r.URL.Query().Get("next")),
		Exp:      s.oidc.now().Add(flowMaxAge).Unix(),
	}
	if err := s.oidc.setCookie(w, flowCookie, flowCookiePath, flow, flowMaxAge); err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}

	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce)}
	if r.URL.Query().Get("logged_out") == "1" {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "login"))
	}
	http.Redirect(w, r, d.oauth.AuthCodeURL(state, opts...), http.StatusFound)
}

// swagger:route GET /oidc/callback oidc oidcCallback
//
// Complete the browser login.
//
// Validates state against the flow cookie, exchanges the code (with the PKCE
// verifier and the client secret), verifies the ID token and its nonce, reads
// groups from the ID token (userinfo as fallback), sets the encrypted session
// cookie and redirects to the flow's next path. Remote listener only.
//
//	Responses:
//	  302: redirectResponse
//	  400: errorResponse
//	  503: errorResponse
func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	d, err := s.oidc.discovery()
	if err != nil {
		respondAuthError(w, err)
		return
	}
	q := r.URL.Query()
	clearCookie(w, flowCookie, flowCookiePath)

	if e := q.Get("error"); e != "" {
		msg := "login failed: " + e
		if desc := q.Get("error_description"); desc != "" {
			msg += ": " + desc
		}
		respondError(w, http.StatusBadRequest, msg)
		return
	}

	var flow flowData
	c, err := r.Cookie(flowCookie)
	if err != nil || s.oidc.open(flowCookie, c.Value, &flow) != nil {
		respondError(w, http.StatusBadRequest, "login flow not found or expired: start again at /oidc/login")
		return
	}
	if s.oidc.now().After(time.Unix(flow.Exp, 0)) {
		respondError(w, http.StatusBadRequest, "login flow expired: start again at /oidc/login")
		return
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(flow.State)) != 1 {
		respondError(w, http.StatusBadRequest, "login state mismatch")
		return
	}

	ctx := s.oidc.clientCtx(r.Context())
	tok, err := d.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(flow.Verifier))
	if err != nil {
		respondError(w, http.StatusBadRequest, "exchanging the authorization code: "+err.Error())
		return
	}
	claims, iss, sub, err := s.oidc.tokenClaims(ctx, d, tok, flow.Nonce)
	if err != nil {
		respondError(w, http.StatusBadRequest, "verifying the login: "+err.Error())
		return
	}
	p := s.oidc.principal(iss, sub, claims)
	now := s.oidc.now()
	if err := s.oidc.issueSession(w, p, tok.RefreshToken, now, now.Add(sessionMaxAge)); err != nil {
		log.Printf("oidc: refusing to issue session for sub=%q: %v", sub, err)
		respondError(w, http.StatusInternalServerError, err.Error())
		return
	}
	log.Printf("oidc: signed in iss=%q sub=%q name=%q admin=%t", iss, sub, p.Name, p.Admin)
	http.Redirect(w, r, flow.Next, http.StatusFound)
}

// swagger:route POST /oidc/logout oidc oidcLogout
//
// Sign out.
//
// Clears the session cookie and sends the browser back to the login page
// (/oidc/login?logged_out=1), through the identity provider's end-session
// endpoint when it advertises one. Meant to be submitted as a form from the UI
// (a navigation), so the 303 can leave the origin. Remote listener only.
//
//	Responses:
//	  303: redirectResponse
//	  403: errorResponse
func (s *Server) handleOIDCLogout(w http.ResponseWriter, r *http.Request) {
	if origin := r.Header.Get("Origin"); origin != "" && origin != s.remote.origin() {
		respondError(w, http.StatusForbidden, "cross-origin request refused")
		return
	}
	clearCookie(w, sessionCookie, "/")

	target := s.loginPage()
	if d, err := s.oidc.discovery(); err == nil && d.endSession != "" {
		if u, err := url.Parse(d.endSession); err == nil {
			v := u.Query()
			v.Set("post_logout_redirect_uri", target)
			v.Set("client_id", s.remote.ClientID)
			u.RawQuery = v.Encode()
			target = u.String()
		}
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}
