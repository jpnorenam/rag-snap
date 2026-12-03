package knowledge

import (
	"context"
	"errors"
	"fmt"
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
	// TokenLabel names the stored token to read the repository with; empty
	// uses the forge's default (see RepoAuth).
	TokenLabel string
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

// accessHint is hint when err is the forge refusing the repository (404
// included: a private repository looks missing without access), else "".
func accessHint(err error, hint string) string {
	var status *processing.HTTPStatusError
	if !errors.As(err, &status) || !status.Denied() {
		return ""
	}
	return hint
}

// ListRepo lists the files a repository selection matches now, and returns
// the group record describing the selection (not yet stored, carrying the
// spec's token label) and the token to fetch the files with, chosen by auth.
// A labeled token outside its binding fails before any request.
func ListRepo(spec RepoSpec, auth RepoAuth) (RepoGroup, processing.RepoListing, string, error) {
	cred, err := auth.resolve(spec)
	if err != nil {
		return RepoGroup{}, processing.RepoListing{}, "", err
	}
	token := cred.token
	var group RepoGroup
	var listing processing.RepoListing
	switch spec.Kind {
	case OriginGitHub:
		owner, repo, _ := processing.ParseGitHubSource(spec.Source) // checked by resolve
		listing, err = listGitHubRepo(owner, repo, spec.Branch, spec.Path, spec.Extensions, token)
		if err != nil {
			return RepoGroup{}, processing.RepoListing{}, "", fmt.Errorf("listing repository files: %w%s", err, accessHint(err, cred.hint))
		}
		group = NewRepoGroup(OriginGitHub, owner+"/"+repo, listing.Branch, spec.Path, spec.Extensions)
	case OriginGitea:
		baseURL, owner, repo, _ := processing.ParseGiteaSource(spec.Source)
		listing, err = listGiteaRepo(baseURL, owner, repo, spec.Branch, spec.Path, spec.Extensions, token)
		if err != nil {
			return RepoGroup{}, processing.RepoListing{}, "", fmt.Errorf("listing repository files: %w%s", err, accessHint(err, cred.hint))
		}
		group = NewRepoGroup(OriginGitea, processing.GiteaRepoNamespace(baseURL, owner, repo), listing.Branch, spec.Path, spec.Extensions)
	}
	group.Source = spec.Source
	group.TokenLabel = spec.TokenLabel
	return group, listing, token, nil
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
		TokenLabel: g.TokenLabel,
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
