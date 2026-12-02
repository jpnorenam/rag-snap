package processing

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const gitHubAPIBase = "https://api.github.com"

// RepoEntry represents a single file from a remote git repository.
type RepoEntry struct {
	Path     string // file path within the repo (e.g. "docs/overview.md")
	RawURL   string // URL to fetch the raw file content
	SourceID string // repo-qualified id used for source metadata (see RepoSourceID)
	SHA      string // the file's git blob hash; changes exactly when its content does
}

// RepoListing is the result of listing a repository's matching files.
type RepoListing struct {
	Entries []RepoEntry
	// Branch is the branch that was actually read: the requested one, or the
	// repository's default branch when none was requested.
	Branch string
	// Truncated reports that the upstream tree listing was cut short, so some
	// matching files may be missing from Entries.
	Truncated bool
}

// repoTree is the part of a GitHub or Gitea git-trees response we use; both
// forges return the same shape.
type repoTree struct {
	Tree []struct {
		Path string `json:"path"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	} `json:"tree"`
	Truncated bool `json:"truncated"`
}

// parseRepoTree decodes a git-trees response and keeps the blobs under
// pathFilter whose extension is in extensions. entry builds the forge-specific
// URL and source id for a path; parseRepoTree fills in Path and SHA.
func parseRepoTree(r io.Reader, pathFilter string, extensions []string, entry func(path string) RepoEntry) ([]RepoEntry, bool, error) {
	var tree repoTree
	if err := json.NewDecoder(r).Decode(&tree); err != nil {
		return nil, false, fmt.Errorf("parsing tree response: %w", err)
	}
	return filterRepoTree(tree, pathFilter, extensions, entry), tree.Truncated, nil
}

// filterRepoTree keeps the blobs of a decoded tree under pathFilter whose
// extension is in extensions.
func filterRepoTree(tree repoTree, pathFilter string, extensions []string, entry func(path string) RepoEntry) []RepoEntry {
	extSet := make(map[string]struct{}, len(extensions))
	for _, ext := range extensions {
		extSet[ext] = struct{}{}
	}

	var entries []RepoEntry
	for _, item := range tree.Tree {
		if item.Type != "blob" {
			continue
		}
		if pathFilter != "" && !strings.HasPrefix(item.Path, pathFilter) {
			continue
		}
		if _, ok := extSet[filepath.Ext(item.Path)]; !ok {
			continue
		}
		e := entry(item.Path)
		e.Path = item.Path
		e.SHA = item.SHA
		entries = append(entries, e)
	}
	return entries
}

// RepoSourceID returns the source id for a file within a repository: the
// repository namespace ("owner/repo" for GitHub, "host/owner/repo" for Gitea)
// joined with the in-repo path, e.g. "canonical/k8s-snap/README.md". Source
// ids are unique within a knowledge base, and one base can hold several
// repositories, so a bare repo-relative path would let one repo's "README.md"
// suppress or overwrite another's.
func RepoSourceID(namespace, path string) string {
	return namespace + "/" + path
}

// ParseGitHubSource parses a GitHub source string into owner and repo.
// Accepts "owner/repo" or "https://github.com/owner/repo[/...]".
func ParseGitHubSource(source string) (owner, repo string, err error) {
	source = strings.TrimSuffix(source, "/")
	source = strings.TrimPrefix(source, "https://github.com/")
	parts := strings.SplitN(source, "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("invalid GitHub source %q: expected \"owner/repo\" or \"https://github.com/owner/repo\"", source)
	}
	return parts[0], parts[1], nil
}

// ListGitHubRepoFiles lists the files in a GitHub repository matching the
// given extensions and optional path prefix. It uses the Trees API to fetch
// the entire tree in a single call; the listing is truncated above 100k files.
func ListGitHubRepoFiles(owner, repo, branch, pathFilter string, extensions []string, token string) (RepoListing, error) {
	if branch == "" {
		var err error
		branch, err = fetchDefaultBranch(owner, repo, token)
		if err != nil {
			return RepoListing{}, fmt.Errorf("fetching default branch: %w", err)
		}
	}

	url := fmt.Sprintf("%s/repos/%s/%s/git/trees/%s?recursive=1", gitHubAPIBase, owner, repo, branch)
	body, err := githubGET(url, token)
	if err != nil {
		return RepoListing{}, fmt.Errorf("fetching repository tree: %w", err)
	}
	defer body.Close()

	entries, truncated, err := parseRepoTree(body, pathFilter, extensions, func(path string) RepoEntry {
		return RepoEntry{
			RawURL:   fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s", owner, repo, branch, path),
			SourceID: RepoSourceID(owner+"/"+repo, path),
		}
	})
	if err != nil {
		return RepoListing{}, err
	}
	return RepoListing{Entries: entries, Branch: branch, Truncated: truncated}, nil
}

// FetchRepoFile downloads a raw file from a remote repository and writes it to a temp file.
// The caller must call the returned cleanup function when done.
func FetchRepoFile(rawURL, filePath, token string) (tempPath string, cleanup func(), err error) {
	body, err := githubGET(rawURL, token)
	if err != nil {
		return "", nil, fmt.Errorf("fetching file: %w", err)
	}
	defer body.Close()

	ext := filepath.Ext(filePath)
	if ext == "" {
		ext = ".txt"
	}
	tmpFile, err := os.CreateTemp("", "rag-github-*"+ext)
	if err != nil {
		return "", nil, fmt.Errorf("creating temp file: %w", err)
	}
	cleanupFn := func() { _ = os.Remove(tmpFile.Name()) }

	n, copyErr := io.Copy(tmpFile, io.LimitReader(body, MaxIngestFileSize+1))
	if closeErr := tmpFile.Close(); closeErr != nil {
		cleanupFn()
		return "", nil, fmt.Errorf("closing temp file: %w", closeErr)
	}
	if copyErr != nil {
		cleanupFn()
		return "", nil, fmt.Errorf("writing temp file: %w", copyErr)
	}
	if err := ValidateFileSize(n); err != nil {
		cleanupFn()
		return "", nil, err
	}

	return tmpFile.Name(), cleanupFn, nil
}

// fetchDefaultBranch returns the default branch name for the given repository.
func fetchDefaultBranch(owner, repo, token string) (string, error) {
	url := fmt.Sprintf("%s/repos/%s/%s", gitHubAPIBase, owner, repo)
	body, err := githubGET(url, token)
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

// githubGET performs an authenticated GET to the GitHub API or raw.githubusercontent.com.
func githubGET(rawURL, token string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, rawURL, http.NoBody) //nolint:gosec // URL is constructed from validated user input
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")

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

// HTTPStatusError is a forge (GitHub or Gitea) request answered with a status
// other than 200.
type HTTPStatusError struct {
	Code int
	// Status is the response's status line, e.g. "404 Not Found".
	Status string
}

func (e *HTTPStatusError) Error() string { return "HTTP " + e.Status }

// Denied reports whether the forge refused or hid the resource: GitHub and
// Gitea answer 404 for a private repository the caller cannot see.
func (e *HTTPStatusError) Denied() bool {
	return e.Code == http.StatusNotFound || e.Code == http.StatusUnauthorized || e.Code == http.StatusForbidden
}
