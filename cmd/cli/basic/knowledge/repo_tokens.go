package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// Labeled repository tokens: credentials kept under a label and bound to the
// forge, host and (optionally) owner they may be sent to. A repository ingest
// records only the label; ListRepo resolves it through a RepoAuth.

// RepoTokenFile is the token store's file name, in $SNAP_COMMON/ragd for the
// daemon and $SNAP_USER_COMMON for the CLI.
const RepoTokenFile = "repo-tokens.json"

// GitHubHost is the host every GitHub token is bound to.
const GitHubHost = "github.com"

// TokenLabelNone is the token label of a repository ingest that is always
// read without a token, even when its forge has a default token. A
// repository ingest without a label uses the default.
const TokenLabelNone = "none"

var (
	// ErrInvalidTokenLabel is returned for a label outside [a-z0-9-]{1,40}.
	ErrInvalidTokenLabel = errors.New("token labels are 1 to 40 lowercase letters, digits and hyphens, starting with a letter or digit")
	// ErrTokenNotFound is returned for a label the store does not hold.
	ErrTokenNotFound = errors.New("repository token not found")
	// ErrTokenBinding is returned when a token would be used outside the host
	// or owner it was added for.
	ErrTokenBinding = errors.New("repository token not bound to this repository")
	// ErrInvalidRepoSource is returned for a repository reference that does
	// not parse.
	ErrInvalidRepoSource = errors.New("invalid repository source")
	// ErrInvalidTokenEntry is returned for a token with a bad forge, host or
	// an empty value.
	ErrInvalidTokenEntry = errors.New("invalid repository token")
)

var tokenLabelPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// ValidateTokenLabel checks a token label: a stored one, or TokenLabelNone
// when choosing a repository ingest's token.
func ValidateTokenLabel(label string) error {
	if !tokenLabelPattern.MatchString(label) {
		return fmt.Errorf("%w: %q", ErrInvalidTokenLabel, label)
	}
	return nil
}

// RepoToken is a stored token and its binding.
type RepoToken struct {
	Label string `json:"label"`
	// Forge is OriginGitHub or OriginGitea.
	Forge string `json:"forge"`
	// Host is "github.com" for GitHub, the server's host[:port] for Gitea.
	Host string `json:"host"`
	// Owner, when set, limits the token to that owner's repositories.
	Owner   string `json:"owner,omitempty"`
	Token   string `json:"token"`
	AddedAt string `json:"added_at"`
}

// RepoTokenInfo is a token as listings show it: never the token itself.
type RepoTokenInfo struct {
	Label   string `json:"label"`
	Forge   string `json:"forge"`
	Host    string `json:"host"`
	Owner   string `json:"owner,omitempty"`
	Last4   string `json:"last4"`
	AddedAt string `json:"added_at"`
	// Default marks the token repositories on its forge use when none is
	// chosen for them.
	Default bool `json:"default,omitempty"`
}

// Info is the token without its value.
func (t RepoToken) Info() RepoTokenInfo {
	last4 := t.Token
	if len(last4) > 4 {
		last4 = last4[len(last4)-4:]
	}
	return RepoTokenInfo{Label: t.Label, Forge: t.Forge, Host: t.Host, Owner: t.Owner, Last4: last4, AddedAt: t.AddedAt}
}

// NormalizeTokenHost returns host as tokens are bound to it: lowercase
// host[:port], from a bare host or a URL. GitHub is always github.com.
func NormalizeTokenHost(forge, host string) (string, error) {
	if forge == OriginGitHub {
		return GitHubHost, nil
	}
	h := strings.TrimSpace(host)
	if strings.Contains(h, "://") {
		u, err := url.Parse(h)
		if err != nil || u.Host == "" {
			return "", fmt.Errorf("%w: host %q", ErrInvalidTokenEntry, host)
		}
		h = u.Host
	}
	h = strings.ToLower(strings.TrimSuffix(h, "/"))
	if h == "" || strings.ContainsAny(h, "/ @?#") {
		return "", fmt.Errorf("%w: host %q", ErrInvalidTokenEntry, host)
	}
	return h, nil
}

// normalize checks and canonicalises an entry before it is stored.
func (t *RepoToken) normalize() error {
	if err := ValidateTokenLabel(t.Label); err != nil {
		return err
	}
	if t.Label == TokenLabelNone {
		return fmt.Errorf("%w: %q is reserved for reading a repository without a token", ErrInvalidTokenLabel, t.Label)
	}
	if t.Forge != OriginGitHub && t.Forge != OriginGitea {
		return fmt.Errorf("%w: forge must be %q or %q", ErrInvalidTokenEntry, OriginGitHub, OriginGitea)
	}
	host, err := NormalizeTokenHost(t.Forge, t.Host)
	if err != nil {
		return err
	}
	t.Host = host
	t.Owner = strings.TrimSpace(t.Owner)
	if strings.ContainsAny(t.Owner, "/ ") {
		return fmt.Errorf("%w: owner %q", ErrInvalidTokenEntry, t.Owner)
	}
	t.Token = strings.TrimSpace(t.Token)
	if t.Token == "" || strings.ContainsAny(t.Token, " \t\r\n") {
		return fmt.Errorf("%w: the token is empty or contains whitespace", ErrInvalidTokenEntry)
	}
	return nil
}

// TokenStore is a file of repository tokens, readable by its owner only.
type TokenStore struct {
	Path string
	mu   sync.Mutex
}

// NewTokenStore opens the store at path (the file need not exist).
func NewTokenStore(path string) *TokenStore { return &TokenStore{Path: path} }

type tokenFile struct {
	Tokens []RepoToken `json:"tokens"`
	// Defaults maps a forge to the label of its default token.
	Defaults map[string]string `json:"defaults,omitempty"`
}

// defaultFor returns the forge's default token, if one is set and stored.
func (f tokenFile) defaultFor(forge string) (RepoToken, bool) {
	label := f.Defaults[forge]
	if label == "" {
		return RepoToken{}, false
	}
	for _, t := range f.Tokens {
		if t.Label == label && t.Forge == forge {
			return t, true
		}
	}
	return RepoToken{}, false
}

// load reads the store, refusing a file that others could read or replace.
func (s *TokenStore) load() (tokenFile, error) {
	fi, err := os.Lstat(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return tokenFile{}, nil
	}
	if err != nil {
		return tokenFile{}, fmt.Errorf("token store %s: %w", s.Path, err)
	}
	if !fi.Mode().IsRegular() {
		return tokenFile{}, fmt.Errorf("token store %s must be a regular file, not a symlink or special file", s.Path)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return tokenFile{}, fmt.Errorf("token store %s must be owned by the current user (uid %d)", s.Path, os.Geteuid())
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return tokenFile{}, fmt.Errorf("token store %s must not be accessible by group or others (run: chmod 600 %s)", s.Path, s.Path)
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return tokenFile{}, fmt.Errorf("token store %s: %w", s.Path, err)
	}
	var f tokenFile
	if err := json.Unmarshal(data, &f); err != nil {
		// Never quote the content: it holds tokens.
		return tokenFile{}, fmt.Errorf("token store %s is not valid JSON", s.Path)
	}
	return f, nil
}

// save writes the store atomically with mode 600, dropping defaults whose
// token is gone or now for another forge.
func (s *TokenStore) save(f tokenFile) error {
	sort.Slice(f.Tokens, func(i, j int) bool { return f.Tokens[i].Label < f.Tokens[j].Label })
	for forge := range f.Defaults {
		if _, ok := f.defaultFor(forge); !ok {
			delete(f.Defaults, forge)
		}
	}
	if len(f.Defaults) == 0 {
		f.Defaults = nil
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".repo-tokens-*")
	if err != nil {
		return fmt.Errorf("writing token store: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing token store: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing token store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("writing token store: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.Path); err != nil {
		return fmt.Errorf("writing token store: %w", err)
	}
	return nil
}

// List returns the stored tokens without their values, sorted by label.
func (s *TokenStore) List() ([]RepoTokenInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return nil, err
	}
	out := make([]RepoTokenInfo, 0, len(f.Tokens))
	for _, t := range f.Tokens {
		info := t.Info()
		info.Default = f.Defaults[t.Forge] == t.Label
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

// Get returns the token stored under label.
func (s *TokenStore) Get(label string) (RepoToken, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return RepoToken{}, err
	}
	for _, t := range f.Tokens {
		if t.Label == label {
			return t, nil
		}
	}
	return RepoToken{}, fmt.Errorf("%w: %q in %s", ErrTokenNotFound, label, s.Path)
}

// Default returns the default token of forge, if one is set.
func (s *TokenStore) Default(forge string) (RepoToken, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return RepoToken{}, false, err
	}
	t, ok := f.defaultFor(forge)
	return t, ok, nil
}

// SetDefault makes the token stored under label the default of its forge,
// replacing any other. It returns the token's listing.
func (s *TokenStore) SetDefault(label string) (RepoTokenInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return RepoTokenInfo{}, err
	}
	for _, t := range f.Tokens {
		if t.Label != label {
			continue
		}
		if f.Defaults == nil {
			f.Defaults = map[string]string{}
		}
		f.Defaults[t.Forge] = label
		if err := s.save(f); err != nil {
			return RepoTokenInfo{}, err
		}
		info := t.Info()
		info.Default = true
		return info, nil
	}
	return RepoTokenInfo{}, fmt.Errorf("%w: %q in %s", ErrTokenNotFound, label, s.Path)
}

// ClearDefault removes forge's default token, if any: its repositories
// without a chosen token are then read without one.
func (s *TokenStore) ClearDefault(forge string) error {
	if forge != OriginGitHub && forge != OriginGitea {
		return fmt.Errorf("%w: forge must be %q or %q", ErrInvalidTokenEntry, OriginGitHub, OriginGitea)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	if f.Defaults[forge] == "" {
		return nil
	}
	delete(f.Defaults, forge)
	return s.save(f)
}

// Put adds t, or replaces the token stored under its label. It returns the
// stored entry's listing.
func (s *TokenStore) Put(t RepoToken, now time.Time) (RepoTokenInfo, error) {
	if err := t.normalize(); err != nil {
		return RepoTokenInfo{}, err
	}
	t.AddedAt = now.UTC().Format(DateFormat)
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return RepoTokenInfo{}, err
	}
	kept := f.Tokens[:0]
	for _, old := range f.Tokens {
		if old.Label != t.Label {
			kept = append(kept, old)
		}
	}
	kept = append(kept, t)
	f.Tokens = kept
	if err := s.save(f); err != nil {
		return RepoTokenInfo{}, err
	}
	info := t.Info()
	info.Default = f.Defaults[t.Forge] == t.Label
	return info, nil
}

// Delete removes the token stored under label.
func (s *TokenStore) Delete(label string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	n := len(f.Tokens)
	kept := f.Tokens[:0]
	for _, t := range f.Tokens {
		if t.Label != label {
			kept = append(kept, t)
		}
	}
	if len(kept) == n {
		return fmt.Errorf("%w: %q in %s", ErrTokenNotFound, label, s.Path)
	}
	// A default naming the removed token is dropped by save.
	f.Tokens = kept
	return s.save(f)
}

// RepoAuth chooses the token for a repository: the labeled one, within its
// binding; for a repository without a label, its forge's default token when
// one is set and its binding fits; otherwise (and always for
// TokenLabelNone) none, which is all a public repository needs.
type RepoAuth struct {
	// Store holds the labeled tokens; nil means none can be used.
	Store *TokenStore
}

// repoTarget is where a repository lives, for checking a token's binding.
type repoTarget struct {
	forge, host, owner string
	https              bool
}

func targetOf(spec RepoSpec) (repoTarget, error) {
	switch spec.Kind {
	case OriginGitHub:
		owner, _, err := processing.ParseGitHubSource(spec.Source)
		if err != nil {
			return repoTarget{}, fmt.Errorf("%w: %w", ErrInvalidRepoSource, err)
		}
		return repoTarget{forge: OriginGitHub, host: GitHubHost, owner: owner, https: true}, nil
	case OriginGitea:
		baseURL, owner, _, err := processing.ParseGiteaSource(spec.Source)
		if err != nil {
			return repoTarget{}, fmt.Errorf("%w: %w", ErrInvalidRepoSource, err)
		}
		u, _ := url.Parse(baseURL)
		return repoTarget{forge: OriginGitea, host: strings.ToLower(u.Host), owner: owner, https: u.Scheme == "https"}, nil
	default:
		return repoTarget{}, fmt.Errorf("%w: unsupported repository kind %q", ErrInvalidRepoSource, spec.Kind)
	}
}

// repoCredential is a resolved token and how to explain an access failure.
type repoCredential struct {
	token string
	// label is the token's label, "" when none is sent.
	label string
	// isDefault is set when the token is its forge's default.
	isDefault bool
	// hint is appended to a 401/403/404 from the forge.
	hint string
}

// forgeName is a forge as messages name it.
func forgeName(forge string) string {
	if forge == OriginGitea {
		return "Gitea"
	}
	return "GitHub"
}

// resolve returns the token to read spec's repository with: the labeled
// token when spec names one (failing before any request outside its
// binding), none for TokenLabelNone, else the forge's default token when
// its binding fits, else none.
func (a RepoAuth) resolve(spec RepoSpec) (repoCredential, error) {
	target, err := targetOf(spec)
	if err != nil {
		return repoCredential{}, err
	}
	switch spec.TokenLabel {
	case TokenLabelNone:
		return repoCredential{hint: " (the repository may be private: it is set to be read without a token; " +
			"choose a token for it with 'knowledge token assign')"}, nil
	case "":
		return a.resolveDefault(target)
	default:
		t, err := a.lookup(spec.TokenLabel)
		if err != nil {
			return repoCredential{}, err
		}
		if err := checkBinding(t, target); err != nil {
			return repoCredential{}, err
		}
		return repoCredential{token: t.Token, label: t.Label,
			hint: fmt.Sprintf(" (the repository may be private or gone: check that token %q can read it)", t.Label)}, nil
	}
}

// resolveDefault returns the forge's default token when it may be sent to
// target, else no token with a hint saying how to add or choose one.
func (a RepoAuth) resolveDefault(target repoTarget) (repoCredential, error) {
	flag := "--github"
	if target.forge == OriginGitea {
		flag = "--gitea " + target.host
	}
	if a.Store != nil {
		t, ok, err := a.Store.Default(target.forge)
		if err != nil {
			return repoCredential{}, err
		}
		if ok {
			if bindErr := checkBinding(t, target); bindErr == nil {
				return repoCredential{token: t.Token, label: t.Label, isDefault: true,
					hint: fmt.Sprintf(" (the repository may be private or gone: check that the default %s token %q can read it)", forgeName(t.Forge), t.Label)}, nil
			}
			// The default is never sent outside its binding: read without it.
			return repoCredential{hint: fmt.Sprintf(" (the repository may be private: it was read without a token, because the "+
				"default %s token %q is not for this repository; choose one for it with 'knowledge token assign')", forgeName(t.Forge), t.Label)}, nil
		}
	}
	return repoCredential{hint: fmt.Sprintf(" (the repository may be private: it was read without a token; add one with "+
		"'knowledge token add <label> %s', then make it the default with 'knowledge token default <label>' "+
		"or choose it for this repository)", flag)}, nil
}

func (a RepoAuth) lookup(label string) (RepoToken, error) {
	if a.Store == nil {
		return RepoToken{}, fmt.Errorf("%w: %q (no token store here)", ErrTokenNotFound, label)
	}
	return a.Store.Get(label)
}

// checkBinding refuses a token outside the forge, host and owner it was
// added for, or over plain http.
func checkBinding(t RepoToken, target repoTarget) error {
	label := t.Label
	switch {
	case t.Forge != target.forge:
		return fmt.Errorf("%w: token %q is for %s, not %s", ErrTokenBinding, label, t.Forge, target.forge)
	case t.Host != target.host:
		return fmt.Errorf("%w: token %q is for %s, not %s", ErrTokenBinding, label, t.Host, target.host)
	case t.Owner != "" && !strings.EqualFold(t.Owner, target.owner):
		return fmt.Errorf("%w: token %q is for %s's repositories, not %s's", ErrTokenBinding, label, t.Owner, target.owner)
	case !target.https:
		return fmt.Errorf("%w: token %q is only sent over https", ErrTokenBinding, label)
	}
	return nil
}

// CheckLabel reports whether label is stored and usable for spec, without
// any request: for assigning a label to an existing repository ingest.
func (a RepoAuth) CheckLabel(spec RepoSpec) error {
	_, err := a.resolve(spec)
	return err
}

// TokenInUse says which token reads spec's repository, without any request:
// its label ("" for none) and whether it is the forge's default. A label
// that cannot be used is reported as the label, for the check to fail on.
func (a RepoAuth) TokenInUse(spec RepoSpec) (label string, isDefault bool) {
	cred, err := a.resolve(spec)
	if err != nil {
		if spec.TokenLabel != TokenLabelNone {
			return spec.TokenLabel, false
		}
		return "", false
	}
	return cred.label, cred.isDefault
}

// UserTokenStorePath is the CLI's (direct mode) token store: in
// $SNAP_USER_COMMON inside the snap, ~/.config/rag-cli otherwise.
func UserTokenStorePath() (string, error) {
	if dir := os.Getenv("SNAP_USER_COMMON"); dir != "" {
		return filepath.Join(dir, RepoTokenFile), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locating home directory: %w", err)
	}
	return filepath.Join(home, ".config", "rag-cli", RepoTokenFile), nil
}

// LocalRepoAuth is the CLI's (direct mode) token choice: the per-user store.
func LocalRepoAuth() (RepoAuth, error) {
	path, err := UserTokenStorePath()
	if err != nil {
		return RepoAuth{}, err
	}
	return RepoAuth{Store: NewTokenStore(path)}, nil
}

// SetGroupTokenLabel sets the token label of the repository ingest groupID
// in indexName, so its next check and refresh use that token: a stored
// label, TokenLabelNone for no token, or "" for its forge's default. Nothing is re-ingested. The label must be usable for the
// ingest's repository in auth's store; legacy and read-only bases are
// refused. It returns the updated record.
func (c *OpenSearchClient) SetGroupTokenLabel(ctx context.Context, indexName, groupID, label string, auth RepoAuth) (*RepoGroup, error) {
	if err := c.RefuseLegacy(ctx, indexName); err != nil {
		return nil, err
	}
	if err := c.CheckWritable(ctx, indexName); err != nil {
		return nil, err
	}
	if label != "" {
		if err := ValidateTokenLabel(label); err != nil {
			return nil, err
		}
	}
	gen, err := c.currentGeneration(ctx, indexName)
	if err != nil {
		return nil, err
	}
	var g RepoGroup
	found, err := c.getRecord(ctx, recordID(gen, RecordTypeGroup, groupID), &g)
	if err != nil {
		return nil, err
	}
	if !found || g.RecordType != RecordTypeGroup {
		return nil, fmt.Errorf("%w: '%s'", ErrGroupNotFound, groupID)
	}
	if label != "" && label != TokenLabelNone {
		spec := SpecForGroup(g)
		spec.TokenLabel = label
		if err := auth.CheckLabel(spec); err != nil {
			return nil, err
		}
	}
	if err := c.updateRecord(ctx, recordID(gen, RecordTypeGroup, groupID), map[string]any{"token_label": label}, true); err != nil {
		return nil, fmt.Errorf("setting the token label: %w", err)
	}
	g.TokenLabel = label
	return &g, nil
}
