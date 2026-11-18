package knowledge

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

func TestRecordIDIsScopedToGenerationAndType(t *testing.T) {
	a := recordID("rag-snap-gen-docs-1", RecordTypeSource, "README.md")
	if a != recordID("rag-snap-gen-docs-1", RecordTypeSource, "README.md") {
		t.Fatal("recordID is not deterministic")
	}
	others := map[string]string{
		"another base":       recordID("rag-snap-gen-telco-1", RecordTypeSource, "README.md"),
		"next generation":    recordID("rag-snap-gen-docs-2", RecordTypeSource, "README.md"),
		"a group of that id": recordID("rag-snap-gen-docs-1", RecordTypeGroup, "README.md"),
		"another source":     recordID("rag-snap-gen-docs-1", RecordTypeSource, "INSTALL.md"),
	}
	for name, id := range others {
		if id == a {
			t.Errorf("%s collides with the source record id", name)
		}
	}
	// Concatenation must not be ambiguous: ("ab","c") vs ("a","bc").
	if recordID("gen-a", RecordTypeSource, "bc") == recordID("gen-ab", RecordTypeSource, "c") {
		t.Error("record ids collide across a shifted generation/key boundary")
	}
}

func TestNewRepoGroupID(t *testing.T) {
	g := NewRepoGroup(OriginGitHub, "owner/repo", "main", "docs/", []string{".rst", ".md"})
	if len(g.GroupID) != 16 {
		t.Fatalf("group id %q, want 16 hex characters", g.GroupID)
	}
	if !reflect.DeepEqual(g.Extensions, []string{".md", ".rst"}) {
		t.Errorf("extensions = %v, want sorted", g.Extensions)
	}
	if g.Origin != (Origin{Kind: OriginGitHub, Location: "owner/repo"}) || g.Branch != "main" || g.PathFilter != "docs/" {
		t.Errorf("group = %+v", g)
	}

	// Extension order does not matter; every selecting field does.
	if same := NewRepoGroup(OriginGitHub, "owner/repo", "main", "docs/", []string{".md", ".rst"}); same.GroupID != g.GroupID {
		t.Error("the same selection with reordered extensions got a different group id")
	}
	for name, other := range map[string]RepoGroup{
		"forge":      NewRepoGroup(OriginGitea, "owner/repo", "main", "docs/", []string{".md", ".rst"}),
		"repository": NewRepoGroup(OriginGitHub, "owner/other", "main", "docs/", []string{".md", ".rst"}),
		"branch":     NewRepoGroup(OriginGitHub, "owner/repo", "stable", "docs/", []string{".md", ".rst"}),
		"path":       NewRepoGroup(OriginGitHub, "owner/repo", "main", "", []string{".md", ".rst"}),
		"extensions": NewRepoGroup(OriginGitHub, "owner/repo", "main", "docs/", []string{".md"}),
	} {
		if other.GroupID == g.GroupID {
			t.Errorf("changing the %s kept the same group id", name)
		}
	}
}

func TestNewRepoGroupDoesNotAliasCallerExtensions(t *testing.T) {
	exts := []string{".rst", ".md"}
	NewRepoGroup(OriginGitHub, "o/r", "main", "", exts)
	if exts[0] != ".rst" {
		t.Fatal("NewRepoGroup sorted the caller's slice in place")
	}
}

func TestRepoFileOrigin(t *testing.T) {
	g := NewRepoGroup(OriginGitea, "opendev.org/openstack/nova", "master", "doc/", []string{".rst"})
	got := RepoFileOrigin(g, processing.RepoEntry{Path: "doc/source/index.rst", SHA: "e4f5a6"})
	want := Origin{
		Kind:     OriginGitea,
		Location: "opendev.org/openstack/nova:doc/source/index.rst",
		Version:  "e4f5a6",
		GroupID:  g.GroupID,
	}
	if got != want {
		t.Fatalf("origin = %+v, want %+v", got, want)
	}
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

func TestCarryForwardFirstIngest(t *testing.T) {
	next := SourceMetadata{SourceID: "s", Checksum: "c1", IngestedAt: "T2", LastCheckedAt: "T2", LastChangedAt: "T2"}
	if got := carryForward(nil, next); !reflect.DeepEqual(got, next) {
		t.Fatalf("first ingest changed the record: %+v", got)
	}
}

func previousRecord() *SourceMetadata {
	return &SourceMetadata{
		SourceID:           "s",
		Checksum:           "c1",
		IngestedAt:         "T0",
		LastCheckedAt:      "T1",
		LastChangedAt:      "T1",
		LastVerifiedAt:     strPtr("T1"),
		VerifiedBy:         "jessi",
		ReviewIntervalDays: intPtr(30),
		Description:        "Pricing for 2026",
		DescriptionSource:  DescriptionManual,
		Title:              "old title",
	}
}

func TestCarryForwardUnchangedContent(t *testing.T) {
	next := SourceMetadata{SourceID: "s", Checksum: "c1", IngestedAt: "T2", LastCheckedAt: "T2", LastChangedAt: "T2", Title: "new title"}
	got := carryForward(previousRecord(), next)

	if got.LastCheckedAt != "T2" {
		t.Errorf("last checked = %q, want T2 (always moves)", got.LastCheckedAt)
	}
	if got.LastChangedAt != "T1" {
		t.Errorf("last changed = %q, want T1 (checksum unchanged)", got.LastChangedAt)
	}
	if got.IngestedAt != "T0" {
		t.Errorf("ingested at = %q, want the first ingest T0", got.IngestedAt)
	}
	if got.Title != "new title" {
		t.Errorf("title = %q; extracted fields must come from the new ingest", got.Title)
	}
	assertKeptReviewFields(t, got)
}

func TestCarryForwardChangedContent(t *testing.T) {
	next := SourceMetadata{SourceID: "s", Checksum: "c2", IngestedAt: "T2", LastCheckedAt: "T2", LastChangedAt: "T2"}
	got := carryForward(previousRecord(), next)

	if got.LastCheckedAt != "T2" || got.LastChangedAt != "T2" {
		t.Errorf("last checked/changed = %q/%q, want T2/T2", got.LastCheckedAt, got.LastChangedAt)
	}
	if got.IngestedAt != "T0" {
		t.Errorf("ingested at = %q, want T0", got.IngestedAt)
	}
	assertKeptReviewFields(t, got)
}

func TestCarryForwardRecordWithoutFreshness(t *testing.T) {
	// A record restored from an archive or synthesized may lack timestamps;
	// the new ingest's times then stand.
	prev := &SourceMetadata{SourceID: "s", Checksum: "c1"}
	next := SourceMetadata{SourceID: "s", Checksum: "c1", IngestedAt: "T2", LastCheckedAt: "T2", LastChangedAt: "T2"}
	got := carryForward(prev, next)
	if got.IngestedAt != "T2" || got.LastChangedAt != "T2" {
		t.Errorf("got ingested %q, changed %q; want T2, T2", got.IngestedAt, got.LastChangedAt)
	}
}

func assertKeptReviewFields(t *testing.T, got SourceMetadata) {
	t.Helper()
	if got.LastVerifiedAt == nil || *got.LastVerifiedAt != "T1" || got.VerifiedBy != "jessi" {
		t.Errorf("verification not preserved: %v by %q", got.LastVerifiedAt, got.VerifiedBy)
	}
	if got.ReviewIntervalDays == nil || *got.ReviewIntervalDays != 30 {
		t.Errorf("review interval not preserved: %v", got.ReviewIntervalDays)
	}
	if got.Description != "Pricing for 2026" || got.DescriptionSource != DescriptionManual {
		t.Errorf("description not preserved: %q (%q)", got.Description, got.DescriptionSource)
	}
}

func TestNewSourceRecordHasEmptyReviewFields(t *testing.T) {
	// The spec requires the fields to be present (null) after ingest, not absent.
	b, err := json.Marshal(SourceMetadata{SourceID: "s"})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"last_verified_at", "verified_by", "review_interval_days", "description", "description_source", "origin"} {
		if _, ok := doc[field]; !ok {
			t.Errorf("field %q missing from a new record", field)
		}
	}
	if _, ok := doc["file_path"]; ok {
		t.Error("file_path is still written; origin replaces it")
	}
}

func TestSourcesIndexMapping(t *testing.T) {
	props := buildSourcesIndexBody()["mappings"].(map[string]any)["properties"].(map[string]any)
	typeOf := func(field string) string {
		p, ok := props[field].(map[string]any)
		if !ok {
			return ""
		}
		s, _ := p["type"].(string)
		return s
	}
	want := map[string]string{
		"record_type":          "keyword",
		"kb":                   "keyword",
		"generation":           "keyword",
		"source_id":            "keyword",
		"ingested_at":          "date",
		"last_checked_at":      "date",
		"last_changed_at":      "date",
		"last_verified_at":     "date",
		"verified_by":          "keyword",
		"review_interval_days": "integer",
		"description":          "text",
		"description_source":   "keyword",
		"group_id":             "keyword",
		"branch":               "keyword",
		"path_filter":          "keyword",
		"extensions":           "keyword",
	}
	for field, typ := range want {
		if got := typeOf(field); got != typ {
			t.Errorf("%s: type %q, want %q", field, got, typ)
		}
	}
	origin, _ := props["origin"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"kind", "location", "version", "group_id"} {
		if p, _ := origin[field].(map[string]any); p["type"] != "keyword" {
			t.Errorf("origin.%s is not a keyword", field)
		}
	}
	if _, ok := props["file_path"]; ok {
		t.Error("file_path is still mapped")
	}
}
