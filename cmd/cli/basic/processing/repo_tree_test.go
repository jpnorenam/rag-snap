package processing

import (
	"reflect"
	"strings"
	"testing"
)

// A recorded (trimmed) git-trees response; GitHub and Gitea share the shape.
const recordedTree = `{
  "sha": "9fb037999f264ba9a7fc6274d15fa3ae2ab98312",
  "tree": [
    {"path": "README.md", "mode": "100644", "type": "blob", "sha": "a1b2c3"},
    {"path": "docs", "mode": "040000", "type": "tree", "sha": "d0d0d0"},
    {"path": "docs/install.md", "mode": "100644", "type": "blob", "sha": "e4f5a6"},
    {"path": "docs/logo.png", "mode": "100644", "type": "blob", "sha": "b7c8d9"},
    {"path": "docs/ref/api.rst", "mode": "100644", "type": "blob", "sha": "0a1b2c"},
    {"path": "vendor", "mode": "160000", "type": "commit", "sha": "ffffff"}
  ],
  "truncated": false
}`

func TestParseRepoTreeKeepsMatchingBlobsWithTheirHash(t *testing.T) {
	entries, truncated, err := parseRepoTree(strings.NewReader(recordedTree), "docs/", []string{".md", ".rst"},
		func(path string) RepoEntry {
			return RepoEntry{RawURL: "raw/" + path, SourceID: RepoSourceID("o/r", path)}
		})
	if err != nil {
		t.Fatal(err)
	}
	if truncated {
		t.Error("truncated = true, want false")
	}
	want := []RepoEntry{
		{Path: "docs/install.md", RawURL: "raw/docs/install.md", SourceID: "o/r/docs/install.md", SHA: "e4f5a6"},
		{Path: "docs/ref/api.rst", RawURL: "raw/docs/ref/api.rst", SourceID: "o/r/docs/ref/api.rst", SHA: "0a1b2c"},
	}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("entries =\n%+v\nwant\n%+v", entries, want)
	}
}

func TestParseRepoTreeWithoutPathFilter(t *testing.T) {
	entries, _, err := parseRepoTree(strings.NewReader(recordedTree), "", []string{".md"},
		func(string) RepoEntry { return RepoEntry{} })
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path+"@"+e.SHA)
	}
	if want := []string{"README.md@a1b2c3", "docs/install.md@e4f5a6"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
}

func TestParseRepoTreeReportsTruncation(t *testing.T) {
	_, truncated, err := parseRepoTree(strings.NewReader(`{"tree":[],"truncated":true}`), "", nil,
		func(string) RepoEntry { return RepoEntry{} })
	if err != nil || !truncated {
		t.Fatalf("truncated = %v, err = %v; want true, nil", truncated, err)
	}
}

func TestParseRepoTreeRejectsBadJSON(t *testing.T) {
	if _, _, err := parseRepoTree(strings.NewReader("<html>"), "", nil, nil); err == nil {
		t.Fatal("expected an error for a non-JSON response")
	}
}
