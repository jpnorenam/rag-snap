package knowledge

import (
	"fmt"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

func TestListRepoBuildsTheGroup(t *testing.T) {
	origGH, origGT := listGitHubRepo, listGiteaRepo
	t.Cleanup(func() { listGitHubRepo, listGiteaRepo = origGH, origGT })
	listGitHubRepo = func(owner, repo, branch, path string, _ []string, _ string) (processing.RepoListing, error) {
		if owner != "canonical" || repo != "lxd" || branch != "" || path != "doc/" {
			t.Errorf("listed %s/%s@%q %q", owner, repo, branch, path)
		}
		return processing.RepoListing{Branch: "main", Entries: []processing.RepoEntry{{Path: "doc/a.md", SHA: "1"}}}, nil
	}
	listGiteaRepo = func(baseURL, owner, repo, _, _ string, _ []string, _ string) (processing.RepoListing, error) {
		if baseURL != "https://opendev.org" || owner != "openstack" || repo != "nova" {
			t.Errorf("listed %s %s/%s", baseURL, owner, repo)
		}
		return processing.RepoListing{Branch: "master"}, nil
	}

	g, listing, _, err := ListRepo(RepoSpec{Kind: OriginGitHub, Source: "canonical/lxd", Path: "doc/", Extensions: []string{".md"}}, RepoAuth{})
	if err != nil || len(listing.Entries) != 1 {
		t.Fatalf("github: %v, %+v", err, listing)
	}
	if g.Origin != (Origin{Kind: OriginGitHub, Location: "canonical/lxd"}) || g.Branch != "main" || g.Source != "canonical/lxd" || g.GroupID == "" {
		t.Errorf("github group: %+v", g)
	}
	// The same selection gives the same group id, so a re-ingest updates it.
	again, _, _, _ := ListRepo(RepoSpec{Kind: OriginGitHub, Source: "canonical/lxd", Path: "doc/", Extensions: []string{".md"}}, RepoAuth{})
	if again.GroupID != g.GroupID {
		t.Error("the group id is not stable")
	}

	gt, _, _, err := ListRepo(RepoSpec{Kind: OriginGitea, Source: "https://opendev.org/openstack/nova", Extensions: []string{".rst"}}, RepoAuth{})
	if err != nil || gt.Origin.Location != "opendev.org/openstack/nova" || gt.Branch != "master" {
		t.Errorf("gitea group: %+v, %v", gt, err)
	}
	if _, _, _, err := ListRepo(RepoSpec{Kind: "svn", Source: "x"}, RepoAuth{}); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

func TestSpecForGroup(t *testing.T) {
	g := RepoGroup{Origin: Origin{Kind: OriginGitHub, Location: "canonical/lxd"}, Source: "https://github.com/canonical/lxd",
		Branch: "main", PathFilter: "doc/", Extensions: []string{".md"}}
	spec := SpecForGroup(g)
	if spec.Source != g.Source || spec.Branch != "main" || spec.Path != "doc/" || len(spec.Extensions) != 1 {
		t.Errorf("spec: %+v", spec)
	}
	// Groups recorded before the source was kept fall back to the location.
	old := RepoGroup{Origin: Origin{Kind: OriginGitea, Location: "opendev.org/openstack/nova"}, Branch: "master"}
	if got := SpecForGroup(old).Source; got != "https://opendev.org/openstack/nova" {
		t.Errorf("old gitea source: %q", got)
	}
	oldGH := RepoGroup{Origin: Origin{Kind: OriginGitHub, Location: "canonical/lxd"}}
	if got := SpecForGroup(oldGH).Source; got != "canonical/lxd" {
		t.Errorf("old github source: %q", got)
	}
}

// A private repository listed without a token looks missing (404); the error
// names the variable to set and where.
func TestListRepoAccessHint(t *testing.T) {
	origGH := listGitHubRepo
	t.Cleanup(func() { listGitHubRepo = origGH })
	listGitHubRepo = func(_, _, _, _ string, _ []string, _ string) (processing.RepoListing, error) {
		return processing.RepoListing{}, fmt.Errorf("fetching repository tree: %w", &processing.HTTPStatusError{Code: 404, Status: "404 Not Found"})
	}
	spec := RepoSpec{Kind: OriginGitHub, Source: "canonical/private"}

	t.Setenv("GITHUB_TOKEN", "")
	_, _, _, err := ListRepo(spec, RepoAuth{})
	if err == nil || !strings.Contains(err.Error(), "HTTP 404 Not Found") || !strings.Contains(err.Error(), "GITHUB_TOKEN is not set") ||
		!strings.Contains(err.Error(), "ragd service environment") || strings.Contains(err.Error(), "404 404") {
		t.Errorf("without a token: %v", err)
	}

	t.Setenv("GITHUB_TOKEN", "tok")
	if _, _, _, err := ListRepo(spec, RepoAuth{}); err == nil || !strings.Contains(err.Error(), "check that GITHUB_TOKEN can read it") {
		t.Errorf("with a token: %v", err)
	}

	listGitHubRepo = func(_, _, _, _ string, _ []string, _ string) (processing.RepoListing, error) {
		return processing.RepoListing{}, &processing.HTTPStatusError{Code: 500, Status: "500 Internal Server Error"}
	}
	if _, _, _, err := ListRepo(spec, RepoAuth{}); err == nil || strings.Contains(err.Error(), "private") {
		t.Errorf("a server error got an access hint: %v", err)
	}
}
