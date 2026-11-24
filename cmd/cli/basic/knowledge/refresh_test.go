package knowledge

import (
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

func TestCompareRepo(t *testing.T) {
	src := func(id, version string) SourceMetadata {
		return SourceMetadata{SourceID: id, Origin: Origin{Kind: OriginGitHub, Version: version}}
	}
	sources := []SourceMetadata{src("r/a.md", "1"), src("r/b.md", "1"), src("r/c.md", "1")}
	entries := []processing.RepoEntry{
		{SourceID: "r/a.md", SHA: "2"}, // changed
		{SourceID: "r/c.md", SHA: "1"}, // unchanged
		{SourceID: "r/d.md", SHA: "1"}, // added; b.md is gone
	}
	cmp := compareRepo(sources, entries, "")
	if len(cmp.changed) != 1 || cmp.changed[0].source.SourceID != "r/a.md" || cmp.changed[0].entry.SHA != "2" {
		t.Errorf("changed: %+v", cmp.changed)
	}
	if len(cmp.unchanged) != 1 || cmp.unchanged[0].SourceID != "r/c.md" {
		t.Errorf("unchanged: %+v", cmp.unchanged)
	}
	if len(cmp.removed) != 1 || cmp.removed[0].SourceID != "r/b.md" {
		t.Errorf("removed: %+v", cmp.removed)
	}
	if len(cmp.added) != 1 || cmp.added[0].SourceID != "r/d.md" {
		t.Errorf("added: %+v", cmp.added)
	}

	// One file only: nothing counts as added.
	one := compareRepo([]SourceMetadata{src("r/b.md", "1")}, entries, "r/b.md")
	if len(one.removed) != 1 || len(one.added) != 0 {
		t.Errorf("single file: %+v", one)
	}
}

func TestGroupLabel(t *testing.T) {
	if groupLabel(nil) != "" || groupLabel([]SourceMetadata{{Label: "upstream"}}) != "upstream" {
		t.Error("groupLabel")
	}
}
