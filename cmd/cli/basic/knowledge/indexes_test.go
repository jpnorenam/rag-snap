package knowledge

import (
	"reflect"
	"testing"
	"time"
)

func TestGenerationName(t *testing.T) {
	at := time.UnixMilli(1763496000123)
	got := GenerationName("Telco-Docs", at)
	want := "rag-snap-gen-telco-docs-1763496000123"
	if got != want {
		t.Fatalf("GenerationName = %q, want %q", got, want)
	}
}

func TestGenerationNameIsOutsideAliasPattern(t *testing.T) {
	// A generation must never look like a knowledge-base alias, or a
	// half-built generation would be listed as a base.
	gen := GenerationName("docs", time.Now())
	if _, err := KnowledgeBaseNameFromIndex(gen); err == nil {
		t.Fatalf("generation %q parses as a knowledge-base name", gen)
	}
}

func TestParseAliasResponse(t *testing.T) {
	body := []byte(`{
		"rag-snap-gen-docs-1": {"aliases": {"rag-snap-context-docs": {}}},
		"rag-snap-gen-telco-2": {"aliases": {"rag-snap-context-telco": {}}},
		"rag-snap-context-legacy": {"aliases": {"rag-snap-context": {}}},
		"unrelated": {"aliases": {}}
	}`)
	got, err := parseAliasResponse(body)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"rag-snap-context-docs":  {"rag-snap-gen-docs-1"},
		"rag-snap-context-telco": {"rag-snap-gen-telco-2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseAliasResponse = %v, want %v", got, want)
	}
}

func TestParseAliasResponseRejectsBadJSON(t *testing.T) {
	if _, err := parseAliasResponse([]byte(`not json`)); err == nil {
		t.Fatal("expected an error for malformed JSON")
	}
}

func TestMergeListing(t *testing.T) {
	rows := []IndexInfo{
		{Name: "rag-snap-gen-docs-1", Health: "green", DocsCount: "10"},
		// Being built: no alias points at it yet, so it must not be listed.
		{Name: "rag-snap-gen-docs-2", Health: "green", DocsCount: "3"},
		{Name: "rag-snap-context-old", Health: "yellow", DocsCount: "7"},
		{Name: "rag-snap-sources", Health: "green"},
	}
	aliases := map[string][]string{
		"rag-snap-context-docs": {"rag-snap-gen-docs-1"},
	}

	got := mergeListing(rows, aliases)
	want := []IndexInfo{
		{Name: "rag-snap-context-docs", Health: "green", DocsCount: "10", Generation: "rag-snap-gen-docs-1"},
		{Name: "rag-snap-context-old", Health: "yellow", DocsCount: "7", Legacy: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergeListing =\n%+v\nwant\n%+v", got, want)
	}
}

func TestMergeListingListsEachBaseOnce(t *testing.T) {
	// The cat request names both patterns, and a wildcard can resolve the
	// same generation twice; the base must still appear once.
	rows := []IndexInfo{
		{Name: "rag-snap-gen-docs-1"},
		{Name: "rag-snap-gen-docs-1"},
	}
	aliases := map[string][]string{"rag-snap-context-docs": {"rag-snap-gen-docs-1"}}
	if got := mergeListing(rows, aliases); len(got) != 1 {
		t.Fatalf("got %d rows, want 1: %+v", len(got), got)
	}
}

func TestIndexTemplateTargetsGenerationsOnly(t *testing.T) {
	body := buildIndexTemplateBody()
	patterns, _ := body["index_patterns"].([]string)
	if !reflect.DeepEqual(patterns, []string{"rag-snap-gen-*"}) {
		t.Fatalf("index_patterns = %v, want [rag-snap-gen-*]", patterns)
	}
	tmpl, _ := body["template"].(map[string]any)
	if _, ok := tmpl["aliases"]; ok {
		t.Fatal("template must not attach aliases; each base's alias is added explicitly")
	}
}
