package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/authz"
)

// teamNamePattern is the team name syntax.
var teamNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// Subject kinds of the grant syntax: group:<name>, user:<sub>, team:<team>, *.
const (
	subjectGroup    = "group"
	subjectUser     = "user"
	subjectTeam     = "team"
	subjectEveryone = "*"
)

// grantable lists, per object type and relation, the subject kinds a grant may
// name. It mirrors the directly related types of model.fga.
var grantable = map[string]map[string][]string{
	authz.TypeTeam: {
		authz.RelMaintainer: {subjectGroup, subjectUser},
		authz.RelCurator:    {subjectGroup, subjectUser},
		authz.RelMember:     {subjectGroup, subjectUser},
	},
	authz.TypeKnowledgeBase: {
		authz.RelEditor: {subjectGroup, subjectUser, subjectTeam},
		authz.RelViewer: {subjectGroup, subjectUser, subjectTeam, subjectEveryone},
	},
	authz.TypeInstance: {
		authz.RelTeamCreator:  {subjectGroup, subjectUser},
		authz.RelRFPAnswerer:  {subjectGroup, subjectUser, subjectTeam},
		authz.RelPromptEditor: {subjectGroup, subjectUser},
	},
}

// grantView is one direct grant: a relation and the subject holding it.
type grantView struct {
	Relation string `json:"relation"`
	Subject  string `json:"subject"`
}

// grantRequest is the body of grant and revoke requests.
type grantRequest struct {
	Relation string `json:"relation"`
	Subject  string `json:"subject"`
}

// errBadSubject marks a subject the API rejects with 400.
var errBadSubject = errors.New("invalid subject")

// subjectUser turns grant syntax into the tuple user for relation on objType,
// rejecting a kind the relation does not accept and a team that does not
// exist.
func (s *Server) subjectUser(ctx context.Context, objType, relation, subject string) (string, error) {
	allowed, ok := grantable[objType][relation]
	if !ok {
		return "", fmt.Errorf("%w: unknown relation %q", errBadSubject, relation)
	}
	subject = strings.TrimSpace(subject)
	kind, value := subject, ""
	if subject != subjectEveryone {
		var found bool
		kind, value, found = strings.Cut(subject, ":")
		if !found || value == "" {
			return "", fmt.Errorf("%w %q: use group:<name>, user:<subject>, team:<team> or *", errBadSubject, subject)
		}
	}
	if !slices.Contains(allowed, kind) {
		return "", fmt.Errorf("%w: %s does not accept %q subjects (accepted: %s)", errBadSubject, relation, kind, strings.Join(allowed, ", "))
	}
	switch kind {
	case subjectGroup:
		return authz.GroupMembers(value), nil
	case subjectUser:
		return authz.User(value), nil
	case subjectTeam:
		ok, err := s.teamExists(ctx, value)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("%w: team not found: %s", errBadSubject, value)
		}
		return authz.TeamMembers(value), nil
	default:
		return authz.Everyone, nil
	}
}

// subjectOf renders a tuple user in grant syntax.
func subjectOf(user string) string {
	if user == authz.Everyone {
		return subjectEveryone
	}
	typ, id, rel := authz.SplitObject(user)
	switch {
	case typ == authz.TypeGroup && rel == authz.RelMember:
		return subjectGroup + ":" + id
	case typ == authz.TypeTeam && rel == authz.RelMember:
		return subjectTeam + ":" + id
	case typ == authz.TypeUser:
		return subjectUser + ":" + id
	}
	return user
}

// directGrants lists the grants on object for the given relations.
func (s *Server) directGrants(ctx context.Context, object string, relations ...string) ([]grantView, error) {
	tuples, err := s.authz.Read(ctx, authz.Tuple{Object: object})
	if err != nil {
		return nil, err
	}
	out := []grantView{}
	for _, t := range tuples {
		if slices.Contains(relations, t.Relation) {
			out = append(out, grantView{Relation: t.Relation, Subject: subjectOf(t.User)})
		}
	}
	return out, nil
}

// respondGrantError answers a grant failure: 400 for a bad subject or
// relation, 503 when OpenFGA fails.
func respondGrantError(w http.ResponseWriter, err error) {
	if errors.Is(err, errBadSubject) {
		respondError(w, http.StatusBadRequest, err.Error())
		return
	}
	respondAuthzError(w, err)
}

// decodeGrant reads a grant body.
func decodeGrant(w http.ResponseWriter, r *http.Request) (grantRequest, bool) {
	var req grantRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return req, false
	}
	req.Relation = strings.TrimSpace(req.Relation)
	return req, true
}

// grant writes the grant on object (idempotent: an existing grant succeeds
// unchanged).
func (s *Server) grant(w http.ResponseWriter, r *http.Request, objType, object string) {
	req, ok := decodeGrant(w, r)
	if !ok {
		return
	}
	user, err := s.subjectUser(r.Context(), objType, req.Relation, req.Subject)
	if err != nil {
		respondGrantError(w, err)
		return
	}
	t := authz.Tuple{User: user, Relation: req.Relation, Object: object}
	exists, err := s.authz.Exists(r.Context(), t)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	if !exists {
		if err := s.authz.Write(r.Context(), []authz.Tuple{t}, nil); err != nil {
			// A concurrent identical grant is still success.
			if again, rerr := s.authz.Exists(r.Context(), t); rerr != nil || !again {
				respondAuthzError(w, err)
				return
			}
		}
	}
	respondSync(w, grantView{Relation: req.Relation, Subject: subjectOf(user)})
}

// revoke deletes the grant on object, answering 404 when it does not exist.
// protect, when set, is consulted first and may refuse the revocation.
func (s *Server) revoke(w http.ResponseWriter, r *http.Request, objType, object string, protect func(authz.Tuple) (string, error)) {
	req, ok := decodeGrant(w, r)
	if !ok {
		return
	}
	user, err := s.subjectUser(r.Context(), objType, req.Relation, req.Subject)
	if err != nil {
		respondGrantError(w, err)
		return
	}
	t := authz.Tuple{User: user, Relation: req.Relation, Object: object}
	exists, err := s.authz.Exists(r.Context(), t)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	if !exists {
		respondError(w, http.StatusNotFound, fmt.Sprintf("no %s grant for %s", req.Relation, subjectOf(user)))
		return
	}
	if protect != nil {
		reason, err := protect(t)
		if err != nil {
			respondAuthzError(w, err)
			return
		}
		if reason != "" {
			respondError(w, http.StatusConflict, reason)
			return
		}
	}
	if err := s.authz.Write(r.Context(), nil, []authz.Tuple{t}); err != nil {
		respondAuthzError(w, err)
		return
	}
	respondSync(w, map[string]any{})
}

// teamAccess is the caller's access to a team, reported for the UI.
type teamAccess struct {
	Maintain bool `json:"maintain"`
	Curate   bool `json:"curate"`
}

// teamView is a team in API responses.
type teamView struct {
	Name   string     `json:"name"`
	Access teamAccess `json:"access"`
	// Grants and KnowledgeBases are returned by GET /1.0/teams/{team} only.
	Grants         []grantView `json:"grants,omitempty"`
	KnowledgeBases []string    `json:"knowledge_bases,omitempty"`
}

// teamAccessFor returns p's access to each team, in one batch.
func (s *Server) teamAccessFor(ctx context.Context, p Principal, teams []string) ([]teamAccess, error) {
	out := make([]teamAccess, len(teams))
	if p.Admin {
		for i := range out {
			out[i] = teamAccess{Maintain: true, Curate: true}
		}
		return out, nil
	}
	checks := make([]authz.Check, 0, 2*len(teams))
	for _, t := range teams {
		checks = append(checks,
			authz.Check{Relation: authz.RelMaintainer, Object: authz.Team(t)},
			authz.Check{Relation: authz.RelCurator, Object: authz.Team(t)})
	}
	res, err := s.authz.BatchCheck(ctx, authzPrincipal(p), checks)
	if err != nil {
		return nil, err
	}
	for i := range teams {
		out[i] = teamAccess{Maintain: res[2*i], Curate: res[2*i+1]}
	}
	return out, nil
}

// requireTeam answers 404 and returns false when team does not exist. Route
// rules already hide teams from non-members; this covers administrators,
// who skip those checks.
func (s *Server) requireTeam(w http.ResponseWriter, r *http.Request, team string) bool {
	ok, err := s.teamExists(r.Context(), team)
	if err != nil {
		respondAuthzError(w, err)
		return false
	}
	if !ok {
		respondError(w, http.StatusNotFound, "team not found: "+team)
		return false
	}
	return true
}

// swagger:route GET /1.0/teams teams teamsList
//
// List teams.
//
// Lists the teams the caller is a member of (every team for administrators),
// with the caller's access. Requires OpenFGA authorization (400 otherwise).
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  503: errorResponse
func (s *Server) handleTeamsList(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuthzOn(w) {
		return
	}
	p := principalOf(r)
	var (
		teams []string
		err   error
	)
	if p.Admin {
		teams, err = s.allTeams(r.Context())
	} else {
		teams, err = s.authz.ListObjects(r.Context(), authzPrincipal(p), authz.RelMember, authz.TypeTeam)
	}
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	slices.Sort(teams)
	access, err := s.teamAccessFor(r.Context(), p, teams)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	out := make([]teamView, len(teams))
	for i, t := range teams {
		out[i] = teamView{Name: t, Access: access[i]}
	}
	respondSync(w, out)
}

// createTeamRequest is the body of POST /1.0/teams.
type createTeamRequest struct {
	Name string `json:"name"`
	// Maintainers are subjects (group:<name> or user:<sub>). When omitted the
	// creating OIDC principal becomes the maintainer.
	Maintainers []string `json:"maintainers,omitempty"`
}

// swagger:route POST /1.0/teams teams teamCreate
//
// Create a team.
//
// Requires the team_creator role (administrators always may). The name must
// match ^[a-z0-9][a-z0-9-]{1,62}$. Without "maintainers" the creator becomes
// the team's maintainer; a local administrator, which has no OIDC subject,
// must name them.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  409: errorResponse
//	  503: errorResponse
func (s *Server) handleTeamCreate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuthzOn(w) {
		return
	}
	var req createTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if !teamNamePattern.MatchString(req.Name) {
		respondError(w, http.StatusBadRequest, "invalid team name: use 2-63 lowercase letters, digits and hyphens, starting with a letter or digit")
		return
	}
	p := principalOf(r)
	if !p.Admin && !s.checkInstance(w, r, p, authz.RelTeamCreator) {
		return
	}
	if len(req.Maintainers) == 0 {
		if p.Kind != PrincipalOIDC {
			respondError(w, http.StatusBadRequest, "maintainers is required: a local administrator has no OIDC identity to become the maintainer")
			return
		}
		req.Maintainers = []string{subjectUser + ":" + p.Subject}
	}
	writes := []authz.Tuple{{User: authz.Instance, Relation: authz.RelInstance, Object: authz.Team(req.Name)}}
	for _, m := range req.Maintainers {
		user, err := s.subjectUser(r.Context(), authz.TypeTeam, authz.RelMaintainer, m)
		if err != nil {
			respondGrantError(w, err)
			return
		}
		writes = append(writes, authz.Tuple{User: user, Relation: authz.RelMaintainer, Object: authz.Team(req.Name)})
	}
	if len(writes) > 100 {
		respondError(w, http.StatusBadRequest, "too many maintainers: grant at most 99 at creation")
		return
	}
	exists, err := s.teamExists(r.Context(), req.Name)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	if exists {
		respondError(w, http.StatusConflict, "team already exists: "+req.Name)
		return
	}
	if err := s.authz.Write(r.Context(), writes, nil); err != nil {
		// The existence tuple is written in the same transaction, so a
		// concurrent create of the same name fails here.
		if again, rerr := s.teamExists(r.Context(), req.Name); rerr == nil && again {
			respondError(w, http.StatusConflict, "team already exists: "+req.Name)
			return
		}
		respondAuthzError(w, err)
		return
	}
	access, err := s.teamAccessFor(r.Context(), p, []string{req.Name})
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	respondSync(w, teamView{Name: req.Name, Access: access[0]})
}

// swagger:route GET /1.0/teams/{team} teams teamGet
//
// Inspect a team.
//
// Requires membership. Returns the caller's access, the team's grants and the
// knowledge bases it owns.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleTeamGet(w http.ResponseWriter, r *http.Request) {
	team := r.PathValue("team")
	if !s.requireAuthzOn(w) || !s.requireTeam(w, r, team) {
		return
	}
	access, err := s.teamAccessFor(r.Context(), principalOf(r), []string{team})
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	grants, err := s.directGrants(r.Context(), authz.Team(team), authz.RelMaintainer, authz.RelCurator, authz.RelMember)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	bases, err := s.teamBases(r.Context(), team)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	slices.Sort(bases)
	if bases == nil {
		bases = []string{}
	}
	respondSync(w, map[string]any{
		"name":            team,
		"access":          access[0],
		"grants":          grants,
		"knowledge_bases": bases,
	})
}

// swagger:route DELETE /1.0/teams/{team} teams teamDelete
//
// Delete a team.
//
// Requires the maintainer role. Refused with 409 while the team owns
// knowledge bases. Removes every grant on the team and every grant naming its
// members (team:<team>) on knowledge bases and instance roles.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  503: errorResponse
func (s *Server) handleTeamDelete(w http.ResponseWriter, r *http.Request) {
	team := r.PathValue("team")
	if !s.requireAuthzOn(w) || !s.requireTeam(w, r, team) {
		return
	}
	ctx := r.Context()
	bases, err := s.teamBases(ctx, team)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	if len(bases) > 0 {
		slices.Sort(bases)
		respondError(w, http.StatusConflict, fmt.Sprintf("team %q still owns knowledge bases (%s): delete them or reassign them first", team, strings.Join(bases, ", ")))
		return
	}
	// Grants naming the team's members, then the team's own grants, and the
	// existence tuple last, so a partial failure leaves a team that can be
	// deleted again.
	var refs []authz.Tuple
	for _, obj := range []string{authz.TypeKnowledgeBase + ":", authz.Instance} {
		got, err := s.authz.Read(ctx, authz.Tuple{User: authz.TeamMembers(team), Object: obj})
		if err != nil {
			respondAuthzError(w, err)
			return
		}
		refs = append(refs, got...)
	}
	own, err := s.authz.Read(ctx, authz.Tuple{Object: authz.Team(team)})
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	var existence []authz.Tuple
	for _, t := range own {
		if t.Relation == authz.RelInstance {
			existence = append(existence, t)
		} else {
			refs = append(refs, t)
		}
	}
	if err := s.authz.DeleteAll(ctx, refs); err != nil {
		respondAuthzError(w, err)
		return
	}
	if err := s.authz.DeleteAll(ctx, existence); err != nil {
		respondAuthzError(w, err)
		return
	}
	respondSync(w, map[string]any{"name": team, "grants_removed": len(refs)})
}

// swagger:route GET /1.0/teams/{team}/grants teams teamGrantsList
//
// List a team's grants.
//
// Requires membership. Relations: maintainer, curator, member.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleTeamGrantsList(w http.ResponseWriter, r *http.Request) {
	team := r.PathValue("team")
	if !s.requireAuthzOn(w) || !s.requireTeam(w, r, team) {
		return
	}
	grants, err := s.directGrants(r.Context(), authz.Team(team), authz.RelMaintainer, authz.RelCurator, authz.RelMember)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	respondSync(w, grants)
}

// swagger:route POST /1.0/teams/{team}/grants teams teamGrantAdd
//
// Grant a team role.
//
// Requires the maintainer role. Body {relation, subject}: relation is
// maintainer, curator or member; subject is group:<name> or user:<sub>.
// Granting an existing grant succeeds unchanged.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleTeamGrantAdd(w http.ResponseWriter, r *http.Request) {
	team := r.PathValue("team")
	if !s.requireAuthzOn(w) || !s.requireTeam(w, r, team) {
		return
	}
	s.grant(w, r, authz.TypeTeam, authz.Team(team))
}

// swagger:route DELETE /1.0/teams/{team}/grants teams teamGrantRemove
//
// Revoke a team role.
//
// Requires the maintainer role. Body {relation, subject}. A missing grant is
// 404; revoking the team's last maintainer grant is refused with 409.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  409: errorResponse
//	  503: errorResponse
func (s *Server) handleTeamGrantRemove(w http.ResponseWriter, r *http.Request) {
	team := r.PathValue("team")
	if !s.requireAuthzOn(w) || !s.requireTeam(w, r, team) {
		return
	}
	s.revoke(w, r, authz.TypeTeam, authz.Team(team), func(t authz.Tuple) (string, error) {
		if t.Relation != authz.RelMaintainer {
			return "", nil
		}
		maintainers, err := s.authz.Read(r.Context(), authz.Tuple{Relation: authz.RelMaintainer, Object: t.Object})
		if err != nil {
			return "", err
		}
		if len(maintainers) <= 1 {
			return fmt.Sprintf("cannot remove the last maintainer of team %q: grant another maintainer first", team), nil
		}
		return "", nil
	})
}

// requireBase answers 404 and returns false when base name has no index.
// Route rules already hide bases from non-viewers; this covers
// administrators, who skip those checks.
func (s *Server) requireBase(w http.ResponseWriter, r *http.Request, name string) bool {
	client, err := s.clients.openSearchClient()
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	exists, err := client.IndexExists(r.Context(), knowledge.FullIndexName(name))
	if err != nil {
		respondError(w, http.StatusInternalServerError, err.Error())
		return false
	}
	if !exists {
		respondError(w, http.StatusNotFound, "knowledge base not found: "+name)
		return false
	}
	return true
}

// inheritedGrant is access to a knowledge base that comes from a role on its
// owning team rather than from a direct grant.
type inheritedGrant struct {
	Relation string `json:"relation"`
	Subject  string `json:"subject"`
	// Via is the team role the access comes from.
	Via string `json:"via"`
}

// swagger:route GET /1.0/knowledge/{name}/grants knowledge knowledgeGrantsList
//
// List a knowledge base's grants.
//
// Requires viewer. Reports direct grants (editor, viewer) separately from the
// access inherited from the owning team's roles (maintainer → manager,
// curator → editor, member → viewer).
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleKnowledgeGrantsList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !s.requireAuthzOn(w) || !s.requireBase(w, r, name) {
		return
	}
	direct, err := s.directGrants(r.Context(), authz.KnowledgeBase(name), authz.RelEditor, authz.RelViewer)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	team, err := s.teamOf(r.Context(), name)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	inherited := []inheritedGrant{}
	if team != "" {
		subject := subjectTeam + ":" + team
		inherited = append(inherited,
			inheritedGrant{Relation: authz.RelManager, Subject: subject, Via: authz.RelMaintainer},
			inheritedGrant{Relation: authz.RelEditor, Subject: subject, Via: authz.RelCurator},
			inheritedGrant{Relation: authz.RelViewer, Subject: subject, Via: authz.RelMember})
	}
	respondSync(w, map[string]any{
		"name":      name,
		"team":      teamRef(team),
		"direct":    direct,
		"inherited": inherited,
	})
}

// swagger:route POST /1.0/knowledge/{name}/grants knowledge knowledgeGrantAdd
//
// Grant access to a knowledge base.
//
// Requires manager. Body {relation, subject}: relation is editor or viewer;
// subject is group:<name>, user:<sub>, team:<team>, or * (viewer only).
// Granting an existing grant succeeds unchanged.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleKnowledgeGrantAdd(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !s.requireAuthzOn(w) || !s.requireBase(w, r, name) {
		return
	}
	s.grant(w, r, authz.TypeKnowledgeBase, authz.KnowledgeBase(name))
}

// swagger:route DELETE /1.0/knowledge/{name}/grants knowledge knowledgeGrantRemove
//
// Revoke access to a knowledge base.
//
// Requires manager. Body {relation, subject}. A missing grant is 404.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleKnowledgeGrantRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !s.requireAuthzOn(w) || !s.requireBase(w, r, name) {
		return
	}
	s.revoke(w, r, authz.TypeKnowledgeBase, authz.KnowledgeBase(name), nil)
}

// assignTeamRequest is the body of PUT /1.0/knowledge/{name}/team.
type assignTeamRequest struct {
	Team string `json:"team"`
}

// swagger:route PUT /1.0/knowledge/{name}/team knowledge knowledgeTeamAssign
//
// Assign a knowledge base to a team.
//
// Administrators only. Sets the owning team, replacing any previous one; this
// is how bases created before authorization was enabled are adopted.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleKnowledgeTeamAssign(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !s.requireAuthzOn(w) {
		return
	}
	var req assignTeamRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Team = strings.TrimSpace(req.Team)
	if req.Team == "" {
		respondError(w, http.StatusBadRequest, "team is required")
		return
	}
	if !s.requireBase(w, r, name) || !s.requireTeam(w, r, req.Team) {
		return
	}
	current, err := s.authz.Read(r.Context(), authz.Tuple{Relation: authz.RelTeam, Object: authz.KnowledgeBase(name)})
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	want := kbTeamTuple(name, req.Team)
	var deletes []authz.Tuple
	has := false
	for _, t := range current {
		if t == want {
			has = true
		} else {
			deletes = append(deletes, t)
		}
	}
	var writes []authz.Tuple
	if !has {
		writes = []authz.Tuple{want}
	}
	if err := s.authz.Write(r.Context(), writes, deletes); err != nil {
		respondAuthzError(w, err)
		return
	}
	respondSync(w, map[string]any{"name": name, "team": req.Team})
}

// instanceRelations are the grantable instance roles.
var instanceRelations = []string{authz.RelTeamCreator, authz.RelRFPAnswerer, authz.RelPromptEditor}

// swagger:route GET /1.0/grants grants instanceGrantsList
//
// List instance role grants.
//
// Administrators only. Relations: team_creator, rfp_answerer, prompt_editor.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  503: errorResponse
func (s *Server) handleInstanceGrantsList(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuthzOn(w) {
		return
	}
	grants, err := s.directGrants(r.Context(), authz.Instance, instanceRelations...)
	if err != nil {
		respondAuthzError(w, err)
		return
	}
	respondSync(w, grants)
}

// swagger:route POST /1.0/grants grants instanceGrantAdd
//
// Grant an instance role.
//
// Administrators only. Body {relation, subject}: relation is team_creator,
// rfp_answerer or prompt_editor; subject is group:<name> or user:<sub>, or
// team:<team> for rfp_answerer. Granting an existing grant succeeds unchanged.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  503: errorResponse
func (s *Server) handleInstanceGrantAdd(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuthzOn(w) {
		return
	}
	s.grant(w, r, authz.TypeInstance, authz.Instance)
}

// swagger:route DELETE /1.0/grants grants instanceGrantRemove
//
// Revoke an instance role.
//
// Administrators only. Body {relation, subject}. A missing grant is 404.
//
//	Responses:
//	  200: syncResponse
//	  400: errorResponse
//	  403: errorResponse
//	  404: errorResponse
//	  503: errorResponse
func (s *Server) handleInstanceGrantRemove(w http.ResponseWriter, r *http.Request) {
	if !s.requireAuthzOn(w) {
		return
	}
	s.revoke(w, r, authz.TypeInstance, authz.Instance, nil)
}
