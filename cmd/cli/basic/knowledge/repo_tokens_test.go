package knowledge

import (
	"errors"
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
	auth := RepoAuth{Store: s, Getenv: func(string) string { return "env-token" }}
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

func TestRepoAuthDefaults(t *testing.T) {
	env := map[string]string{"GITHUB_TOKEN": "gh-default", "GITEA_TOKEN": "gt-default"}
	auth := RepoAuth{Getenv: func(k string) string { return env[k] }, GiteaHost: "git.example.com"}

	if cred, _ := auth.resolve(RepoSpec{Kind: OriginGitHub, Source: "a/b"}); cred.token != "gh-default" {
		t.Errorf("github default: %q", cred.token)
	}
	if cred, _ := auth.resolve(RepoSpec{Kind: OriginGitea, Source: "https://git.example.com/a/b"}); cred.token != "gt-default" {
		t.Errorf("gitea default on its host: %q", cred.token)
	}
	cred, err := auth.resolve(RepoSpec{Kind: OriginGitea, Source: "https://opendev.org/a/b"})
	if err != nil || cred.token != "" || !strings.Contains(cred.hint, "repo.gitea.host=opendev.org") {
		t.Errorf("gitea default on another host: %q, %q, %v", cred.token, cred.hint, err)
	}
	if cred, _ := auth.resolve(RepoSpec{Kind: OriginGitea, Source: "http://git.example.com/a/b"}); cred.token != "" {
		t.Error("the default Gitea token was sent over plain http")
	}
	if cred, _ := (RepoAuth{Getenv: func(k string) string { return env[k] }}).resolve(RepoSpec{Kind: OriginGitea, Source: "https://git.example.com/a/b"}); cred.token != "" {
		t.Error("the default Gitea token was sent with no host configured")
	}
	none := RepoAuth{Getenv: func(string) string { return "" }}
	if cred, _ := none.resolve(RepoSpec{Kind: OriginGitHub, Source: "a/b"}); cred.token != "" || !strings.Contains(cred.hint, "GITHUB_TOKEN is not set") {
		t.Errorf("no default: %+v", cred)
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
