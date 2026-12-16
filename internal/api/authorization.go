package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/jpnorenam/rag-snap/internal/authz"
)

// ruleKind is how a route is authorized for a non-admin principal. Every /1.0
// route is registered through apiRoutes.handle with a rule, and a test fails
// when a route is registered any other way (see TestEveryRouteHasARule).
type ruleKind int

const (
	// ruleAuthenticated admits any admitted principal; the handler applies the
	// ownership rules (operations, events, chats) itself.
	ruleAuthenticated ruleKind = iota
	// ruleAdmin admits administrators only, whether or not OpenFGA is enabled.
	ruleAdmin
	// ruleKB needs a relation on the knowledge base in the {name} path value.
	// A base the caller cannot view is answered 404, as if it did not exist.
	ruleKB
	// ruleTeam needs a relation on the team in the {team} path value. A team
	// the caller is not a member of is answered 404.
	ruleTeam
	// ruleInstance needs a relation on instance:default.
	ruleInstance
	// ruleCustom leaves authorization to the handler: listings filtered to
	// what the caller can see, and requests that name several resources or a
	// team in their body, all checked before any work starts.
	ruleCustom
)

// rule is a route's authorization rule.
type rule struct {
	kind     ruleKind
	relation string
}

func authenticated() rule         { return rule{kind: ruleAuthenticated} }
func adminRule() rule             { return rule{kind: ruleAdmin} }
func onKB(relation string) rule   { return rule{kind: ruleKB, relation: relation} }
func onTeam(relation string) rule { return rule{kind: ruleTeam, relation: relation} }
func onInstance(rel string) rule  { return rule{kind: ruleInstance, relation: rel} }
func customRule() rule            { return rule{kind: ruleCustom} }

// routeMux is the part of http.ServeMux registerAPI needs, so a test can
// record what is registered.
type routeMux interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

// apiRoutes registers /1.0 routes, each with its authorization rule, and
// remembers the rules for the coverage test.
type apiRoutes struct {
	s     *Server
	mux   routeMux
	rules map[string]rule
}

// handle registers h for pattern behind authentication and rl.
func (a *apiRoutes) handle(pattern string, rl rule, h http.HandlerFunc) {
	if a.rules == nil {
		a.rules = map[string]rule{}
	}
	a.rules[pattern] = rl
	a.mux.HandleFunc(pattern, a.s.requireAuth(a.s.authorize(rl, h)))
}

// authzEnabled reports whether OpenFGA authorization is active.
func (s *Server) authzEnabled() bool { return s.authz != nil }

// authzPrincipal is the OpenFGA subject for an OIDC principal.
func authzPrincipal(p Principal) authz.Principal {
	return authz.Principal{Subject: p.Subject, Groups: p.Groups}
}

// authorize enforces rl for the principal requireAuth resolved.
// Administrators (every local principal, and OIDC principals in
// auth.admin.groups) skip OpenFGA entirely. A non-admin principal without
// OpenFGA is refused (admitRemote already refuses it; this keeps the rule
// closed on its own).
func (s *Server) authorize(rl rule, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := principalOf(r)
		if rl.kind == ruleAdmin {
			if !p.Admin {
				respondError(w, http.StatusForbidden, "this endpoint is restricted to administrators")
				return
			}
			next(w, r)
			return
		}
		if p.Admin {
			next(w, r)
			return
		}
		if !s.authzEnabled() {
			respondError(w, http.StatusForbidden, fmt.Sprintf("account %q is not authorized for this instance", p.Name))
			return
		}
		switch rl.kind {
		case ruleKB:
			if !s.checkKB(w, r, p, r.PathValue("name"), rl.relation) {
				return
			}
		case ruleTeam:
			if !s.checkTeam(w, r, p, r.PathValue("team"), rl.relation) {
				return
			}
		case ruleInstance:
			if !s.checkInstance(w, r, p, rl.relation) {
				return
			}
		case ruleAuthenticated, ruleCustom:
		}
		next(w, r)
	}
}

// respondAuthzError answers an OpenFGA failure with 503: authorization fails
// closed and never falls back to allowing the request.
func respondAuthzError(w http.ResponseWriter, err error) {
	log.Printf("authz: %v", err)
	msg := "the authorization service is unavailable; try again later"
	if !errors.Is(err, authz.ErrUnavailable) {
		msg = "authorization failed: " + err.Error()
	}
	respondError(w, http.StatusServiceUnavailable, msg)
}

// checkKB answers and returns false unless p has relation on base name: 404 if
// p cannot view it (its existence is not revealed), 403 naming the relation if
// p can view it but lacks relation.
func (s *Server) checkKB(w http.ResponseWriter, r *http.Request, p Principal, name, relation string) bool {
	obj := authz.KnowledgeBase(name)
	checks := []authz.Check{{Relation: authz.RelViewer, Object: obj}}
	if relation != authz.RelViewer {
		checks = append(checks, authz.Check{Relation: relation, Object: obj})
	}
	res, err := s.authz.BatchCheck(r.Context(), authzPrincipal(p), checks)
	if err != nil {
		respondAuthzError(w, err)
		return false
	}
	if !res[0] {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return false
	}
	if len(res) > 1 && !res[1] {
		respondError(w, http.StatusForbidden,
			fmt.Sprintf("this action requires the %s relation on knowledge base %q", relation, name))
		return false
	}
	return true
}

// checkTeam is checkKB for teams: 404 unless p is a member, 403 naming the
// role otherwise.
func (s *Server) checkTeam(w http.ResponseWriter, r *http.Request, p Principal, team, relation string) bool {
	obj := authz.Team(team)
	checks := []authz.Check{{Relation: authz.RelMember, Object: obj}}
	if relation != authz.RelMember {
		checks = append(checks, authz.Check{Relation: relation, Object: obj})
	}
	res, err := s.authz.BatchCheck(r.Context(), authzPrincipal(p), checks)
	if err != nil {
		respondAuthzError(w, err)
		return false
	}
	if !res[0] {
		respondError(w, http.StatusNotFound, "team not found: "+team)
		return false
	}
	if len(res) > 1 && !res[1] {
		respondError(w, http.StatusForbidden,
			fmt.Sprintf("this action requires the %s role on team %q", relation, team))
		return false
	}
	return true
}

// checkInstance answers 403 and returns false unless p has the instance role.
func (s *Server) checkInstance(w http.ResponseWriter, r *http.Request, p Principal, relation string) bool {
	ok, err := s.authz.Check(r.Context(), authzPrincipal(p), relation, authz.Instance)
	if err != nil {
		respondAuthzError(w, err)
		return false
	}
	if !ok {
		respondError(w, http.StatusForbidden, fmt.Sprintf("this action requires the %s role", relation))
		return false
	}
	return true
}

// unviewableBase returns the first of bases p cannot view ("" when p can view
// them all), checked in one batch. Administrators and an instance without
// OpenFGA see everything.
func (s *Server) unviewableBase(ctx context.Context, p Principal, bases []string) (string, error) {
	if p.Admin || !s.authzEnabled() || len(bases) == 0 {
		return "", nil
	}
	checks := make([]authz.Check, len(bases))
	for i, b := range bases {
		checks[i] = authz.Check{Relation: authz.RelViewer, Object: authz.KnowledgeBase(b)}
	}
	res, err := s.authz.BatchCheck(ctx, authzPrincipal(p), checks)
	if err != nil {
		return "", err
	}
	for i, ok := range res {
		if !ok {
			return bases[i], nil
		}
	}
	return "", nil
}

// viewableBases splits bases into those p can view and those it cannot.
func (s *Server) viewableBases(ctx context.Context, p Principal, bases []string) (kept, hidden []string, err error) {
	if p.Admin || !s.authzEnabled() || len(bases) == 0 {
		return bases, nil, nil
	}
	checks := make([]authz.Check, len(bases))
	for i, b := range bases {
		checks[i] = authz.Check{Relation: authz.RelViewer, Object: authz.KnowledgeBase(b)}
	}
	res, err := s.authz.BatchCheck(ctx, authzPrincipal(p), checks)
	if err != nil {
		return nil, nil, err
	}
	for i, ok := range res {
		if ok {
			kept = append(kept, bases[i])
		} else {
			hidden = append(hidden, bases[i])
		}
	}
	return kept, hidden, nil
}

// requireViewable answers and returns false unless p can view every base: 404
// naming the first that is not viewable (a request is never silently narrowed
// to the bases p can see), 503 when OpenFGA fails.
func (s *Server) requireViewable(w http.ResponseWriter, r *http.Request, bases []string) bool {
	hidden, err := s.unviewableBase(r.Context(), principalOf(r), bases)
	if err != nil {
		respondAuthzError(w, err)
		return false
	}
	if hidden != "" {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+hidden)
		return false
	}
	return true
}

// authorizeAnswerer answers and returns false unless the caller may run an
// answer batch over bases: the rfp_answerer instance role (403) and viewer on
// every base (404 naming the first hidden one), checked in one batch.
func (s *Server) authorizeAnswerer(w http.ResponseWriter, r *http.Request, bases []string) bool {
	p := principalOf(r)
	if p.Admin || !s.authzEnabled() {
		return true
	}
	checks := []authz.Check{{Relation: authz.RelRFPAnswerer, Object: authz.Instance}}
	for _, b := range bases {
		checks = append(checks, authz.Check{Relation: authz.RelViewer, Object: authz.KnowledgeBase(b)})
	}
	res, err := s.authz.BatchCheck(r.Context(), authzPrincipal(p), checks)
	if err != nil {
		respondAuthzError(w, err)
		return false
	}
	if !res[0] {
		respondError(w, http.StatusForbidden, "this action requires the "+authz.RelRFPAnswerer+" role")
		return false
	}
	for i, b := range bases {
		if !res[i+1] {
			respondError(w, http.StatusNotFound, "knowledge base not found: "+b)
			return false
		}
	}
	return true
}

// errAuthzOff is the 400 answer for team and grant requests while OpenFGA is
// not configured.
const errAuthzOff = "authorization is not configured on this instance"

// requireAuthzOn answers 400 and returns false when OpenFGA is not configured.
func (s *Server) requireAuthzOn(w http.ResponseWriter) bool {
	if s.authzEnabled() {
		return true
	}
	respondError(w, http.StatusBadRequest, errAuthzOff)
	return false
}

// kbAccess is the caller's access to a knowledge base, reported for the UI.
// Informational only: every route enforces its own rule.
type kbAccess struct {
	View   bool `json:"view"`
	Edit   bool `json:"edit"`
	Manage bool `json:"manage"`
}

var fullKBAccess = kbAccess{View: true, Edit: true, Manage: true}

// kbAccessFor returns p's access to each of bases, in one batch.
func (s *Server) kbAccessFor(ctx context.Context, p Principal, bases []string) ([]kbAccess, error) {
	out := make([]kbAccess, len(bases))
	if p.Admin {
		for i := range out {
			out[i] = fullKBAccess
		}
		return out, nil
	}
	checks := make([]authz.Check, 0, 3*len(bases))
	for _, b := range bases {
		obj := authz.KnowledgeBase(b)
		checks = append(checks,
			authz.Check{Relation: authz.RelViewer, Object: obj},
			authz.Check{Relation: authz.RelEditor, Object: obj},
			authz.Check{Relation: authz.RelManager, Object: obj})
	}
	res, err := s.authz.BatchCheck(ctx, authzPrincipal(p), checks)
	if err != nil {
		return nil, err
	}
	for i := range bases {
		out[i] = kbAccess{View: res[3*i], Edit: res[3*i+1], Manage: res[3*i+2]}
	}
	return out, nil
}

// kbTeams maps every knowledge base that has a team to its team: one read for
// the teams, then one per team for the bases it owns.
func (s *Server) kbTeams(ctx context.Context) (map[string]string, error) {
	teams, err := s.allTeams(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, t := range teams {
		owned, err := s.teamBases(ctx, t)
		if err != nil {
			return nil, err
		}
		for _, kb := range owned {
			out[kb] = t
		}
	}
	return out, nil
}

// allTeams lists every team (the existence tuples on the instance).
func (s *Server) allTeams(ctx context.Context) ([]string, error) {
	tuples, err := s.authz.Read(ctx, authz.Tuple{User: authz.Instance, Relation: authz.RelInstance, Object: authz.TypeTeam + ":"})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(tuples))
	for _, t := range tuples {
		_, id, _ := authz.SplitObject(t.Object)
		out = append(out, id)
	}
	return out, nil
}

// teamBases lists the knowledge bases team owns.
func (s *Server) teamBases(ctx context.Context, team string) ([]string, error) {
	tuples, err := s.authz.Read(ctx, authz.Tuple{User: authz.Team(team), Relation: authz.RelTeam, Object: authz.TypeKnowledgeBase + ":"})
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(tuples))
	for _, t := range tuples {
		_, id, _ := authz.SplitObject(t.Object)
		out = append(out, id)
	}
	return out, nil
}

// teamOf returns the team owning base name, or "" when it has none.
func (s *Server) teamOf(ctx context.Context, name string) (string, error) {
	tuples, err := s.authz.Read(ctx, authz.Tuple{Relation: authz.RelTeam, Object: authz.KnowledgeBase(name)})
	if err != nil {
		return "", err
	}
	for _, t := range tuples {
		if typ, id, _ := authz.SplitObject(t.User); typ == authz.TypeTeam {
			return id, nil
		}
	}
	return "", nil
}

// teamExists reports whether team exists.
func (s *Server) teamExists(ctx context.Context, team string) (bool, error) {
	return s.authz.Exists(ctx, authz.Tuple{User: authz.Instance, Relation: authz.RelInstance, Object: authz.Team(team)})
}

// capabilitiesView is identity.capabilities in GET /1.0.
type capabilitiesView struct {
	Admin        bool `json:"admin"`
	TeamCreator  bool `json:"team_creator"`
	RFPAnswerer  bool `json:"rfp_answerer"`
	PromptEditor bool `json:"prompt_editor"`
}

// capabilitiesOf returns p's instance capabilities. Administrators have them
// all; without OpenFGA only administrators are admitted, so the same holds.
func (s *Server) capabilitiesOf(ctx context.Context, p Principal) (capabilitiesView, error) {
	if p.Admin || !s.authzEnabled() {
		return capabilitiesView{Admin: p.Admin, TeamCreator: p.Admin, RFPAnswerer: p.Admin, PromptEditor: p.Admin}, nil
	}
	res, err := s.authz.BatchCheck(ctx, authzPrincipal(p), []authz.Check{
		{Relation: authz.RelTeamCreator, Object: authz.Instance},
		{Relation: authz.RelRFPAnswerer, Object: authz.Instance},
		{Relation: authz.RelPromptEditor, Object: authz.Instance},
	})
	if err != nil {
		return capabilitiesView{}, err
	}
	return capabilitiesView{TeamCreator: res[0], RFPAnswerer: res[1], PromptEditor: res[2]}, nil
}
