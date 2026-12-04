package knowledge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

func testStore(t *testing.T) *TokenStore {
	t.Helper()
	return NewTokenStore(filepath.Join(t.TempDir(), "sub", RepoTokenFile))
}

func TestTokenStorePutListDelete(t *testing.T) {
	s := testStore(t)
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	if list, err := s.List(); err != nil || len(list) != 0 {
		t.Fatalf("empty store: %v, %v", list, err)
	}
	info, err := s.Put(RepoToken{Label: "canonical", Forge: OriginGitHub, Host: "ignored", Owner: "canonical", Token: " ghp_secretABCD\n"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if info.Host != GitHubHost || info.Last4 != "ABCD" || info.AddedAt == "" {
		t.Errorf("info = %+v", info)
	}
	if _, err := s.Put(RepoToken{Label: "work", Forge: OriginGitea, Host: "https://Git.Example.com:3000/", Token: "t1"}, now); err != nil {
		t.Fatal(err)
	}
	// Re-adding a label replaces it.
	if _, err := s.Put(RepoToken{Label: "work", Forge: OriginGitea, Host: "git.example.com:3000", Token: "t2xyz"}, now); err != nil {
		t.Fatal(err)
	}
	list, err := s.List()
	if err != nil || len(list) != 2 || list[0].Label != "canonical" || list[1].Host != "git.example.com:3000" || list[1].Last4 != "2xyz" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	got, err := s.Get("canonical")
	if err != nil || got.Token != "ghp_secretABCD" {
		t.Fatalf("get = %+v, %v", got, err)
	}

	fi, err := os.Stat(s.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("store mode = %v, %v", fi.Mode().Perm(), err)
	}
	if err := s.Delete("work"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("work"); !errors.Is(err, ErrTokenNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	if _, err := s.Get("work"); !errors.Is(err, ErrTokenNotFound) {
		t.Errorf("get after delete: %v", err)
	}
}

func TestTokenStoreRefusesBadInput(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	for name, tok := range map[string]RepoToken{
		"label with space": {Label: "Canonical Token", Forge: OriginGitHub, Token: "x"},
		"label too long":   {Label: strings.Repeat("a", 41), Forge: OriginGitHub, Token: "x"},
		"unknown forge":    {Label: "a", Forge: "svn", Token: "x"},
		"gitea no host":    {Label: "a", Forge: OriginGitea, Token: "x"},
		"gitea bad host":   {Label: "a", Forge: OriginGitea, Host: "git.example.com/owner", Token: "x"},
		"empty token":      {Label: "a", Forge: OriginGitHub, Token: "  "},
		"token with space": {Label: "a", Forge: OriginGitHub, Token: "a b"},
		"owner with slash": {Label: "a", Forge: OriginGitHub, Owner: "a/b", Token: "x"},
	} {
		if _, err := s.Put(tok, now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
		t.Error("a refused token created the store")
	}
}

func TestTokenStoreRefusesLoosePermissions(t *testing.T) {
	s := testStore(t)
	if _, err := s.Put(RepoToken{Label: "a", Forge: OriginGitHub, Token: "x"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.Path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("a"); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("group-readable store: %v", err)
	}
	if err := os.Chmod(s.Path, 0o600); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(t.TempDir(), RepoTokenFile)
	if err := os.Symlink(s.Path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := NewTokenStore(link).List(); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Errorf("symlinked store: %v", err)
	}

	if err := os.WriteFile(s.Path, []byte(`{"tokens": [{"token": "ghp_leak`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(); err == nil || strings.Contains(err.Error(), "ghp_leak") {
		t.Errorf("corrupt store: %v (must not quote the content)", err)
	}
}

func TestRepoAuthLabeled(t *testing.T) {
	s := testStore(t)
	now := time.Now()
	for _, tok := range []RepoToken{
		{Label: "canonical", Forge: OriginGitHub, Owner: "Canonical", Token: "gh-canonical"},
		{Label: "any-gh", Forge: OriginGitHub, Token: "gh-any"},
		{Label: "work", Forge: OriginGitea, Host: "git.example.com", Token: "gt-work"},
	} {
		if _, err := s.Put(tok, now); err != nil {
			t.Fatal(err)
		}
	}
	auth := RepoAuth{Store: s}
	ok := map[string]struct {
		spec RepoSpec
		want string
	}{
		"owner matches, any case": {RepoSpec{Kind: OriginGitHub, Source: "canonical/maas-bot", TokenLabel: "canonical"}, "gh-canonical"},
		"no owner binding":        {RepoSpec{Kind: OriginGitHub, Source: "https://github.com/jessi/notes", TokenLabel: "any-gh"}, "gh-any"},
		"gitea host":              {RepoSpec{Kind: OriginGitea, Source: "https://GIT.example.com/team/docs", TokenLabel: "work"}, "gt-work"},
	}
	for name, tc := range ok {
		cred, err := auth.resolve(tc.spec)
		if err != nil || cred.token != tc.want {
			t.Errorf("%s: %q, %v", name, cred.token, err)
		}
	}
	refused := map[string]RepoSpec{
		"wrong owner":  {Kind: OriginGitHub, Source: "jessi/notes", TokenLabel: "canonical"},
		"wrong forge":  {Kind: OriginGitea, Source: "https://git.example.com/a/b", TokenLabel: "canonical"},
		"wrong host":   {Kind: OriginGitea, Source: "https://git.other.org/team/docs", TokenLabel: "work"},
		"plain http":   {Kind: OriginGitea, Source: "http://git.example.com/team/docs", TokenLabel: "work"},
		"port differs": {Kind: OriginGitea, Source: "https://git.example.com:3000/team/docs", TokenLabel: "work"},
	}
	for name, spec := range refused {
		if cred, err := auth.resolve(spec); !errors.Is(err, ErrTokenBinding) || cred.token != "" {
			t.Errorf("%s: %q, %v", name, cred.token, err)
		}
	}
	if _, err := auth.resolve(RepoSpec{Kind: OriginGitHub, Source: "a/b", TokenLabel: "missing"}); !errors.Is(err, ErrTokenNotFound) {
		t.Errorf("unknown label: %v", err)
	}
	if _, err := (RepoAuth{}).resolve(RepoSpec{Kind: OriginGitHub, Source: "a/b", TokenLabel: "canonical"}); !errors.Is(err, ErrTokenNotFound) {
		t.Errorf("no store: %v", err)
	}
}

// Without a label a repository is read without a token, whatever tokens are
// stored or set in the environment.
func TestRepoAuthNoLabelIsAnonymous(t *testing.T) {
	// Environment tokens are never read.
	t.Setenv("GITHUB_TOKEN", "gh-env")
	t.Setenv("GITEA_TOKEN", "gt-env")
	s := NewTokenStore(filepath.Join(t.TempDir(), RepoTokenFile))
	if _, err := s.Put(RepoToken{Label: "any-gh", Forge: OriginGitHub, Token: "gh-any"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	auth := RepoAuth{Store: s}
	for _, spec := range []RepoSpec{
		{Kind: OriginGitHub, Source: "a/b"},
		{Kind: OriginGitea, Source: "https://git.example.com/a/b"},
	} {
		cred, err := auth.resolve(spec)
		if err != nil || cred.token != "" || !strings.Contains(cred.hint, "read without a token") || !strings.Contains(cred.hint, "knowledge token add") {
			t.Errorf("%s: %+v, %v", spec.Source, cred, err)
		}
	}
	if cred, _ := auth.resolve(RepoSpec{Kind: OriginGitea, Source: "https://git.example.com/a/b"}); !strings.Contains(cred.hint, "--gitea git.example.com") {
		t.Errorf("gitea hint: %q", cred.hint)
	}
}

// A repository with no token chosen uses its forge's default where the
// default's binding fits, and none otherwise; "none" never sends one.
func TestRepoAuthDefaults(t *testing.T) {
	s := NewTokenStore(filepath.Join(t.TempDir(), RepoTokenFile))
	for _, tok := range []RepoToken{
		{Label: "canonical", Forge: OriginGitHub, Owner: "canonical", Token: "gh-canonical"},
		{Label: "ops", Forge: OriginGitea, Host: "git.example.com", Token: "gt-ops"},
	} {
		if _, err := s.Put(tok, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	auth := RepoAuth{Store: s}
	inUse := func(spec RepoSpec) string {
		label, def := auth.TokenInUse(spec)
		return fmt.Sprintf("%s/%v", label, def)
	}
	canonical := RepoSpec{Kind: OriginGitHub, Source: "canonical/maas"}
	if got := inUse(canonical); got != "/false" {
		t.Fatalf("no default set: %s", got)
	}

	if _, err := s.SetDefault("canonical"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetDefault("ops"); err != nil {
		t.Fatal(err)
	}
	cred, err := auth.resolve(canonical)
	if err != nil || cred.token != "gh-canonical" || !cred.isDefault || !strings.Contains(cred.hint, "default GitHub token") {
		t.Fatalf("default: %+v, %v", cred, err)
	}
	// Outside the default's owner binding: read without it.
	cred, err = auth.resolve(RepoSpec{Kind: OriginGitHub, Source: "openstack/nova"})
	if err != nil || cred.token != "" || !strings.Contains(cred.hint, "not for this repository") {
		t.Fatalf("other owner: %+v, %v", cred, err)
	}
	// The Gitea default is only sent to its host.
	if got := inUse(RepoSpec{Kind: OriginGitea, Source: "https://git.example.com/a/b"}); got != "ops/true" {
		t.Errorf("gitea default: %s", got)
	}
	if got := inUse(RepoSpec{Kind: OriginGitea, Source: "https://other.example.com/a/b"}); got != "/false" {
		t.Errorf("gitea other host: %s", got)
	}
	// "none" is read without a token even with a default.
	none := canonical
	none.TokenLabel = TokenLabelNone
	if cred, err := auth.resolve(none); err != nil || cred.token != "" {
		t.Errorf("none: %+v, %v", cred, err)
	}

	list, err := s.List()
	if err != nil || len(list) != 2 || !list[0].Default || !list[1].Default {
		t.Fatalf("list: %+v, %v", list, err)
	}
	// Removing the default token clears the default; clearing a forge's
	// default leaves the other.
	if err := s.Delete("canonical"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Default(OriginGitHub); ok {
		t.Error("removed token is still the GitHub default")
	}
	if err := s.ClearDefault(OriginGitea); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.Default(OriginGitea); ok {
		t.Error("cleared Gitea default remains")
	}
	if _, err := s.Put(RepoToken{Label: TokenLabelNone, Forge: OriginGitHub, Token: "x"}, time.Now()); !errors.Is(err, ErrInvalidTokenLabel) {
		t.Errorf("reserved label stored: %v", err)
	}
	if _, err := s.SetDefault("missing"); !errors.Is(err, ErrTokenNotFound) {
		t.Errorf("unknown default: %v", err)
	}
}

// ListRepo checks the label before listing anything, and records it on the
// group it returns.
func TestListRepoWithLabel(t *testing.T) {
	origGH := listGitHubRepo
	t.Cleanup(func() { listGitHubRepo = origGH })
	var used []string
	listGitHubRepo = func(_, _, _, _ string, _ []string, token string) (processing.RepoListing, error) {
		used = append(used, token)
		return processing.RepoListing{Branch: "main"}, nil
	}
	s := testStore(t)
	if _, err := s.Put(RepoToken{Label: "canonical", Forge: OriginGitHub, Owner: "canonical", Token: "gh-c"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	auth := RepoAuth{Store: s}
	g, _, token, err := ListRepo(RepoSpec{Kind: OriginGitHub, Source: "canonical/maas-bot", TokenLabel: "canonical"}, auth)
	if err != nil || token != "gh-c" || g.TokenLabel != "canonical" || SpecForGroup(g).TokenLabel != "canonical" {
		t.Fatalf("labeled: %+v, %q, %v", g, token, err)
	}
	if _, _, _, err := ListRepo(RepoSpec{Kind: OriginGitHub, Source: "jessi/notes", TokenLabel: "canonical"}, auth); !errors.Is(err, ErrTokenBinding) {
		t.Errorf("outside the binding: %v", err)
	}
	if len(used) != 1 {
		t.Errorf("the forge was called %d times, want 1 (a refused label sends nothing)", len(used))
	}
}

// An exported repository ingest record carries no token label.
func TestStripRecordScopeDropsTokenLabel(t *testing.T) {
	line, recordType, err := stripRecordScope([]byte(`{"record_type":"group","kb":"maas","generation":"g1","index_name":"i",` +
		`"group_id":"31f4","token_label":"canonical","source":"canonical/maas-bot"}`))
	if err != nil || recordType != RecordTypeGroup {
		t.Fatalf("%q, %v", recordType, err)
	}
	if s := string(line); strings.Contains(s, "token_label") || strings.Contains(s, `"kb"`) || !strings.Contains(s, "31f4") {
		t.Errorf("exported record: %s", s)
	}
}
