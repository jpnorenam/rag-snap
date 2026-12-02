package processing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// ParseGiteaSource parses a full Gitea URL into baseURL, owner, and repo.
// source must be a full URL: "https://{host}/{owner}/{repo}[/...]".
func ParseGiteaSource(source string) (baseURL, owner, repo string, err error) {
	source = strings.TrimSuffix(source, "/")
	u, err := url.Parse(source)
	if err != nil || u.Host == "" {
		return "", "", "", fmt.Errorf("invalid Gitea source %q: must be a full URL (e.g. https://opendev.org/owner/repo)", source)
	}
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", "", fmt.Errorf("invalid Gitea source %q: expected https://{host}/{owner}/{repo}", source)
	}
	return fmt.Sprintf("%s://%s", u.Scheme, u.Host), parts[0], parts[1], nil
}

// GiteaRepoNamespace returns the source-id namespace for a Gitea repository:
// "host/owner/repo". The host is included because, unlike GitHub, Gitea sources
// can come from different instances that may share an owner/repo pair.
func GiteaRepoNamespace(baseURL, owner, repo string) string {
	host := baseURL
	if u, err := url.Parse(baseURL); err == nil && u.Host != "" {
		host = u.Host
	}
	return fmt.Sprintf("%s/%s/%s", host, owner, repo)
}

// ListGiteaRepoFiles lists the files in a Gitea repository matching the given
// extensions and optional path prefix. It resolves the branch to a commit SHA
// then fetches the full recursive tree in a single API call.
func ListGiteaRepoFiles(baseURL, owner, repo, branch, pathFilter string, extensions []string, token string) (RepoListing, error) {
	if branch == "" {
		var err error
		branch, err = giteaDefaultBranch(baseURL, owner, repo, token)
		if err != nil {
			return RepoListing{}, fmt.Errorf("fetching default branch: %w", err)
		}
	}

	commitSHA, err := giteaBranchCommit(baseURL, owner, repo, branch, token)
	if err != nil {
		return RepoListing{}, fmt.Errorf("resolving branch to commit: %w", err)
	}

	namespace := GiteaRepoNamespace(baseURL, owner, repo)
	entry := func(path string) RepoEntry {
		return RepoEntry{
			RawURL: fmt.Sprintf("%s/api/v1/repos/%s/%s/raw/%s?ref=%s",
				baseURL, owner, repo, path, url.QueryEscape(branch)),
			SourceID: RepoSourceID(namespace, path),
		}
	}

	// Gitea pages the recursive tree (at most 1000 entries per page on
	// default settings) and sets "truncated" while more pages follow, so read
	// pages until one is not truncated. A large repository's docs can sit
	// entirely past the first page.
	var entries []RepoEntry
	truncated := true
	for page := 1; truncated && page <= giteaMaxTreePages; page++ {
		pageEntries, pageTruncated, count, err := giteaTreePage(baseURL, owner, repo, commitSHA, page, pathFilter, extensions, token, entry)
		if err != nil {
			return RepoListing{}, err
		}
		entries = append(entries, pageEntries...)
		truncated = pageTruncated && count > 0
	}
	return RepoListing{Entries: entries, Branch: branch, Truncated: truncated}, nil
}

// giteaMaxTreePages bounds the tree pagination loop: 1000 pages of 1000
// entries is far beyond any documentation repository.
const giteaMaxTreePages = 1000

// giteaTreePage fetches one page of a recursive git tree and returns the
// matching entries, whether more pages follow, and how many tree items the
// page held.
func giteaTreePage(baseURL, owner, repo, commitSHA string, page int, pathFilter string, extensions []string, token string, entry func(path string) RepoEntry) (entries []RepoEntry, more bool, items int, err error) {
	treeURL := fmt.Sprintf("%s/api/v1/repos/%s/%s/git/trees/%s?recursive=true&page=%d", baseURL, owner, repo, commitSHA, page)
	body, err := giteaGET(treeURL, token)
	if err != nil {
		return nil, false, 0, fmt.Errorf("fetching repository tree (page %d): %w", page, err)
	}
	defer body.Close()

	var tree repoTree
	if err := json.NewDecoder(body).Decode(&tree); err != nil {
		return nil, false, 0, fmt.Errorf("parsing tree response (page %d): %w", page, err)
	}
	return filterRepoTree(tree, pathFilter, extensions, entry), tree.Truncated, len(tree.Tree), nil
}

// giteaDefaultBranch returns the default branch of a Gitea repository.
func giteaDefaultBranch(baseURL, owner, repo, token string) (string, error) {
	apiURL := fmt.Sprintf("%s/api/v1/repos/%s/%s", baseURL, owner, repo)
	body, err := giteaGET(apiURL, token)
	if err != nil {
		return "", err
	}
	defer body.Close()

	var repoResp struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(body).Decode(&repoResp); err != nil {
		return "", fmt.Errorf("parsing repository response: %w", err)
	}
	if repoResp.DefaultBranch == "" {
		return "", fmt.Errorf("default branch not found in repository response")
	}
	return repoResp.DefaultBranch, nil
}

// giteaBranchCommit returns the commit SHA at the tip of a Gitea branch.
func giteaBranchCommit(baseURL, owner, repo, branch, token string) (string, error) {
	apiURL := fmt.Sprintf("%s/api/v1/repos/%s/%s/branches/%s", baseURL, owner, repo, url.PathEscape(branch))
	body, err := giteaGET(apiURL, token)
	if err != nil {
		return "", err
	}
	defer body.Close()

	var branchResp struct {
		Commit struct {
			ID string `json:"id"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(body).Decode(&branchResp); err != nil {
		return "", fmt.Errorf("parsing branch response: %w", err)
	}
	if branchResp.Commit.ID == "" {
		return "", fmt.Errorf("commit SHA not found in branch response")
	}
	return branchResp.Commit.ID, nil
}

// giteaGET performs an authenticated GET request to a Gitea instance.
func giteaGET(rawURL, token string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, http.NoBody) //nolint:gosec // URL is constructed from validated user input
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "token "+token)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &HTTPStatusError{Code: resp.StatusCode, Status: resp.Status}
	}
	return resp.Body, nil
}
