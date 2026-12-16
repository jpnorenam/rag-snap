// Package authz is ragd's OpenFGA authorization backend: its configuration, the
// authorization model it owns (model.fga, compiled to model.json), and thin
// wrappers over the OpenFGA client for checks and tuple management.
//
// Group membership is never written to the store: every check about a user
// carries the user's IdP groups as contextual tuples. Administrators are not
// modeled at all; callers skip this package for them.
package authz

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Config keys and the environment variable carrying the API token. The keys are
// package-scoped and deliberately not registered by the snap's
// apps/package-config.sh: only the charmed rock renders them.
const (
	ConfAPIURL  = "auth.openfga.api.url"
	ConfStoreID = "auth.openfga.store.id"
	EnvAPIToken = "OPENFGA_API_TOKEN"
)

// Config is the OpenFGA connection. Authorization is enabled when APIURL is set.
type Config struct {
	APIURL  string
	StoreID string
	// Token is OPENFGA_API_TOKEN, read from the environment, never config.
	Token string
}

// Enabled reports whether authorization is configured at all.
func (c Config) Enabled() bool { return c.APIURL != "" }

// Validate reports every missing setting of an enabled configuration, naming
// each key, so an incomplete configuration fails closed and loudly.
func (c Config) Validate() error {
	if !c.Enabled() {
		return nil
	}
	var problems []string
	if c.StoreID == "" {
		problems = append(problems, ConfStoreID+" is not set")
	}
	if c.Token == "" {
		problems = append(problems, EnvAPIToken+" is not set in the environment")
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// Object types and the single instance object of the model.
const (
	TypeUser          = "user"
	TypeGroup         = "idp_group"
	TypeInstance      = "instance"
	TypeTeam          = "team"
	TypeKnowledgeBase = "knowledge_base"

	// Instance is the only instance object.
	Instance = TypeInstance + ":default"
	// Everyone is the public wildcard user (knowledge-base viewer only).
	Everyone = TypeUser + ":*"
)

// Relations of the model.
const (
	RelMember       = "member"
	RelInstance     = "instance"
	RelMaintainer   = "maintainer"
	RelCurator      = "curator"
	RelTeam         = "team"
	RelManager      = "manager"
	RelEditor       = "editor"
	RelViewer       = "viewer"
	RelTeamCreator  = "team_creator"
	RelRFPAnswerer  = "rfp_answerer"
	RelPromptEditor = "prompt_editor"
)

// MaxContextualGroups is OpenFGA's default cap on contextual tuples per request.
const MaxContextualGroups = 100

// escapeID percent-encodes the characters that would break OpenFGA's
// "type:id" and "object#relation" grammar: '%' (so encoding is reversible),
// '#', ':', '/' and whitespace. A bare "*" is encoded too, so a subject named
// "*" can never become the public wildcard.
func escapeID(id string) string {
	if id == "*" {
		return "%2A"
	}
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch c {
		case '%', '#', ':', '/', ' ', '\t', '\n', '\r', '\v', '\f':
			fmt.Fprintf(&b, "%%%02X", c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// unescapeID reverses escapeID. A malformed escape is kept verbatim.
func unescapeID(id string) string {
	if !strings.Contains(id, "%") {
		return id
	}
	var b strings.Builder
	for i := 0; i < len(id); i++ {
		if id[i] == '%' && i+2 < len(id) {
			if v, err := strconv.ParseUint(id[i+1:i+3], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 2
				continue
			}
		}
		b.WriteByte(id[i])
	}
	return b.String()
}

// Object builds "type:id" with the ID escaped.
func Object(typ, id string) string { return typ + ":" + escapeID(id) }

// User is the user object for an OIDC subject.
func User(sub string) string { return Object(TypeUser, sub) }

// GroupMembers is the userset of an IdP group's members.
func GroupMembers(group string) string { return Object(TypeGroup, group) + "#" + RelMember }

// Team is a team object.
func Team(name string) string { return Object(TypeTeam, name) }

// TeamMembers is the userset of a team's members.
func TeamMembers(name string) string { return Team(name) + "#" + RelMember }

// KnowledgeBase is a knowledge-base object. The name is lowercased, as the
// backing OpenSearch index name is, so "Docs" and "docs" (one base) can never
// carry separate grants.
func KnowledgeBase(name string) string { return Object(TypeKnowledgeBase, strings.ToLower(name)) }

// SplitObject splits "type:id" (optionally "type:id#relation") into its type,
// unescaped ID and relation.
func SplitObject(s string) (typ, id, relation string) {
	if i := strings.LastIndex(s, "#"); i >= 0 {
		s, relation = s[:i], s[i+1:]
	}
	typ, id, _ = strings.Cut(s, ":")
	if typ == TypeUser && id == "*" {
		return typ, id, relation
	}
	return typ, unescapeID(id), relation
}

// Principal is the subject of a check: an OIDC subject and its (already
// filtered) IdP groups.
type Principal struct {
	Subject string
	Groups  []string
}

// Tuple is a relationship tuple.
type Tuple struct {
	User     string `json:"user"`
	Relation string `json:"relation"`
	Object   string `json:"object"`
}

// Check is one item of a batch check.
type Check struct {
	Relation string
	Object   string
}

// ErrUnavailable wraps every failure to reach or use OpenFGA. Callers answer
// 503 for it and never fall back to allowing the request.
var ErrUnavailable = errors.New("authorization service unavailable")

func unavailable(op string, err error) error {
	return fmt.Errorf("%w: %s: %v", ErrUnavailable, op, err)
}
