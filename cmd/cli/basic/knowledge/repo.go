package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// RepoSpec is a repository selection: which repository, branch (empty for
// the default), path prefix and extensions.
type RepoSpec struct {
	Kind       string // OriginGitHub or OriginGitea
	Source     string // "owner/repo" or "https://github.com/owner/repo"; a full URL for Gitea
	Branch     string
	Path       string
	Extensions []string
}

// The forge calls, replaceable in tests.
var (
	listGitHubRepo = processing.ListGitHubRepoFiles
	listGiteaRepo  = processing.ListGiteaRepoFiles
	fetchRepoFile  = processing.FetchRepoFile
)

// RepoTokenEnv names the environment variable holding the token for a forge.
func RepoTokenEnv(kind string) string {
	if kind == OriginGitea {
		return "GITEA_TOKEN"
	}
	return "GITHUB_TOKEN"
}

// repoAccessHint explains a forge refusing a repository (404 included: a
// private repository looks missing without access). It is "" for any other
// error. The token comes from the environment of the process listing, which
// for the UI and daemon mode is the ragd service, not the user's shell.
func repoAccessHint(err error, kind, token string) string {
	var status *processing.HTTPStatusError
	if !errors.As(err, &status) || !status.Denied() {
		return ""
	}
	env := RepoTokenEnv(kind)
	if token == "" {
		return fmt.Sprintf(" (the repository may be private: %s is not set where this ran; "+
			"for the UI and daemon mode, set it in the ragd service environment)", env)
	}
	return fmt.Sprintf(" (the repository may be private or gone: check that the %s in use can read it)", env)
}

// ListRepo lists the files a repository selection matches now, and returns
// the group record describing the selection (not yet stored) and the token
// used, for fetching the files.
func ListRepo(spec RepoSpec) (RepoGroup, processing.RepoListing, string, error) {
	token := os.Getenv(RepoTokenEnv(spec.Kind))
	switch spec.Kind {
	case OriginGitHub:
		owner, repo, err := processing.ParseGitHubSource(spec.Source)
		if err != nil {
			return RepoGroup{}, processing.RepoListing{}, "", fmt.Errorf("parsing GitHub source: %w", err)
		}
		listing, err := listGitHubRepo(owner, repo, spec.Branch, spec.Path, spec.Extensions, token)
		if err != nil {
			return RepoGroup{}, processing.RepoListing{}, "", fmt.Errorf("listing repository files: %w%s", err, repoAccessHint(err, spec.Kind, token))
		}
		group := NewRepoGroup(OriginGitHub, owner+"/"+repo, listing.Branch, spec.Path, spec.Extensions)
		group.Source = spec.Source
		return group, listing, token, nil
	case OriginGitea:
		baseURL, owner, repo, err := processing.ParseGiteaSource(spec.Source)
		if err != nil {
			return RepoGroup{}, processing.RepoListing{}, "", fmt.Errorf("parsing Gitea source: %w", err)
		}
		listing, err := listGiteaRepo(baseURL, owner, repo, spec.Branch, spec.Path, spec.Extensions, token)
		if err != nil {
			return RepoGroup{}, processing.RepoListing{}, "", fmt.Errorf("listing repository files: %w%s", err, repoAccessHint(err, spec.Kind, token))
		}
		group := NewRepoGroup(OriginGitea, processing.GiteaRepoNamespace(baseURL, owner, repo), listing.Branch, spec.Path, spec.Extensions)
		group.Source = spec.Source
		return group, listing, token, nil
	default:
		return RepoGroup{}, processing.RepoListing{}, "", fmt.Errorf("unsupported repository kind %q", spec.Kind)
	}
}

// SpecForGroup is the selection a recorded group was ingested with, on the
// branch that was read. A group recorded before groups kept their source
// rebuilds it from the repository: "owner/repo" for GitHub, and
// "https://host/owner/repo" for Gitea (the scheme was not recorded).
func SpecForGroup(g RepoGroup) RepoSpec {
	source := g.Source
	if source == "" {
		source = g.Origin.Location
		if g.Origin.Kind == OriginGitea && !strings.Contains(source, "://") {
			source = "https://" + source
		}
	}
	return RepoSpec{
		Kind:       g.Origin.Kind,
		Source:     source,
		Branch:     g.Branch,
		Path:       g.PathFilter,
		Extensions: g.Extensions,
	}
}

// IngestRepoFile fetches one listed file and ingests it into indexName as a
// source of group (whose base fields must be set, see RecordRepoGroup).
func (c *OpenSearchClient) IngestRepoFile(ctx context.Context, tikaURL, indexName string, group RepoGroup,
	entry processing.RepoEntry, token, label string) (*SourceMetadata, error) {
	tempPath, cleanup, err := fetchRepoFile(entry.RawURL, entry.Path, token)
	if err != nil {
		return nil, fmt.Errorf("fetching %q: %w", entry.Path, err)
	}
	defer cleanup()
	meta, err := c.IngestSource(ctx, tikaURL, IngestOptions{
		FilePath:    tempPath,
		FileName:    filepath.Base(entry.Path),
		SourceID:    entry.SourceID,
		TargetIndex: indexName,
		Label:       label,
		Origin:      RepoFileOrigin(group, entry),
	})
	if err != nil {
		return nil, fmt.Errorf("ingesting %q: %w", entry.Path, err)
	}
	return meta, nil
}
