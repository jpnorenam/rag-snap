//go:build integration

// Integration tests run against a real OpenSearch. They are excluded from
// `make test`; run them explicitly:
//
//	OPENSEARCH_URL=https://127.0.0.1:9200 OPENSEARCH_USERNAME=admin OPENSEARCH_PASSWORD=... \
//	  go test -tags integration ./cmd/cli/basic/knowledge/ -run Integration -v
//
// They create and delete their own bases named "itest-*", and install the
// current index template, exactly as `knowledge init` does.
package knowledge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	opensearchapi "github.com/opensearch-project/opensearch-go/v4/opensearchapi"
)

func integrationClient(t *testing.T) *OpenSearchClient {
	t.Helper()
	url := os.Getenv("OPENSEARCH_URL")
	if url == "" {
		t.Skip("OPENSEARCH_URL not set")
	}
	c, err := newClient(url)
	if err != nil {
		t.Fatalf("connecting to OpenSearch: %v", err)
	}
	return c
}

// rawRequest sends a request and returns the HTTP status.
func rawRequest(t *testing.T, c *OpenSearchClient, method, path, body string) int {
	t.Helper()
	var reader *bytes.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	}
	var req *http.Request
	var err error
	if reader != nil {
		req, err = c.newAuthenticatedRequest(method, path, reader)
	} else {
		req, err = c.newAuthenticatedRequest(method, path, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func TestIntegrationGenerationLayout(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	orphan := GenerationName(kb+"-orphan", time.Now())
	t.Cleanup(func() {
		_ = c.DeleteIndex(ctx, alias)
		_ = c.DeleteIndex(ctx, orphan)
	})

	// Template targets generations only.
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatalf("installing template: %v", err)
	}
	tmpl, err := c.getIndexTemplate(ctx)
	if err != nil || tmpl == nil || len(tmpl.IndexTemplates) == 0 {
		t.Fatalf("reading template: %v", err)
	}
	if got := tmpl.IndexTemplates[0].IndexTemplate.IndexPatterns; len(got) != 1 || got[0] != generationPattern {
		t.Fatalf("template patterns = %v, want [%s]", got, generationPattern)
	}

	// Creating a base makes an alias over one generation; creating it again is a no-op.
	for i := 0; i < 2; i++ {
		if err := c.getOrCreateIndex(ctx, alias); err != nil {
			t.Fatalf("create #%d: %v", i+1, err)
		}
	}
	aliases, err := c.resolveAliases(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	gens := aliases[alias]
	if len(gens) != 1 || !strings.HasPrefix(gens[0], generationPrefix) {
		t.Fatalf("alias %s points at %v, want one generation", alias, gens)
	}

	// The template applied to the generation (knn enabled).
	if code := rawRequest(t, c, http.MethodGet, "/"+gens[0]+"/_settings/index.knn", ""); code != http.StatusOK {
		t.Fatalf("reading generation settings: HTTP %d", code)
	}

	// Writes and label reads/writes go through the alias.
	if code := rawRequest(t, c, http.MethodPut, "/"+alias+"/_doc/1?refresh=true",
		`{"content":"hello","source_id":"s1","created_at":"2026-11-18 12:00:00"}`); code != http.StatusCreated {
		t.Fatalf("writing through alias: HTTP %d", code)
	}
	if n, err := c.CountDocuments(ctx, alias); err != nil || n != 1 {
		t.Fatalf("count through alias = %d, %v; want 1", n, err)
	}
	if err := c.SetDefaultLabel(ctx, alias, "upstream"); err != nil {
		t.Fatalf("set label: %v", err)
	}
	if label, stored, err := c.GetDefaultLabel(ctx, alias); err != nil || !stored || label != "upstream" {
		t.Fatalf("get label = %q, %v, %v; want upstream, true", label, stored, err)
	}

	// A generation with no alias (being built, or orphaned) is not listed.
	resp, err := c.client.Client.Do(ctx, opensearchapi.IndicesCreateReq{Index: orphan}, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	list, err := c.ListIndexes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, row := range list {
		if row.Name == alias {
			found++
			if row.Generation != gens[0] || row.Legacy {
				t.Fatalf("listing row for %s = %+v", alias, row)
			}
		}
		if row.Name == orphan || row.Generation == orphan {
			t.Fatalf("unaliased generation %s was listed", orphan)
		}
	}
	if found != 1 {
		t.Fatalf("base %s listed %d times, want 1", alias, found)
	}

	// Deleting the base removes its generation and alias.
	if err := c.DeleteIndex(ctx, alias); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if code := rawRequest(t, c, http.MethodHead, "/"+gens[0], ""); code != http.StatusNotFound {
		t.Fatalf("generation still exists after delete: HTTP %d", code)
	}
	if code := rawRequest(t, c, http.MethodHead, "/_alias/"+alias, ""); code != http.StatusNotFound {
		t.Fatalf("alias still exists after delete: HTTP %d", code)
	}
}

func tikaURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv("TIKA_URL")
	if u == "" {
		u = "http://127.0.0.1:9998"
	}
	resp, err := http.Get(u + "/version")
	if err != nil {
		t.Skipf("Tika not reachable at %s: %v", u, err)
	}
	resp.Body.Close()
	return u
}

func refreshSources(t *testing.T, c *OpenSearchClient) {
	t.Helper()
	if code := rawRequest(t, c, http.MethodPost, "/"+sourcesIndexName+"/_refresh", ""); code != http.StatusOK {
		t.Fatalf("refreshing sources index: HTTP %d", code)
	}
}

func TestIntegrationSourceRecords(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	ctx := context.Background()
	stamp := time.Now().UnixNano()
	a := FullIndexName(fmt.Sprintf("itest-a-%d", stamp))
	b := FullIndexName(fmt.Sprintf("itest-b-%d", stamp))
	t.Cleanup(func() {
		_, _ = c.DeleteKnowledgeBase(ctx, a)
		_, _ = c.DeleteKnowledgeBase(ctx, b)
	})
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{a, b} {
		if err := c.getOrCreateIndex(ctx, base); err != nil {
			t.Fatal(err)
		}
	}

	file := t.TempDir() + "/pricing.md"
	write := func(content string) {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ingest := func(base string) *SourceMetadata {
		t.Helper()
		meta, err := c.IngestSource(ctx, tika, IngestOptions{
			FilePath:    file,
			SourceID:    "pricing",
			TargetIndex: base,
			Origin:      Origin{Kind: OriginUpload, Location: "pricing.md"},
		})
		if err != nil {
			t.Fatalf("ingesting into %s: %v", base, err)
		}
		return meta
	}

	// The same source id ingests into two bases, each with its own record.
	write("# Pricing\n\nThe basic plan costs ten units per month.\n")
	first := ingest(a)
	ingest(b)
	refreshSources(t, c)

	got, err := c.GetSourceMetadata(ctx, a, "pricing")
	if err != nil {
		t.Fatal(err)
	}
	if got.Origin != (Origin{Kind: OriginUpload, Location: "pricing.md"}) || got.Status != StatusCompleted {
		t.Fatalf("record = %+v", got)
	}
	if got.IngestedAt != got.LastCheckedAt || got.LastCheckedAt != got.LastChangedAt {
		t.Fatalf("first ingest times differ: ingested %s checked %s changed %s", got.IngestedAt, got.LastCheckedAt, got.LastChangedAt)
	}
	if got.LastVerifiedAt != nil || got.ReviewIntervalDays != nil || got.Description != "" {
		t.Fatalf("review fields not empty after ingest: %+v", got)
	}
	if gb, err := c.GetSourceMetadata(ctx, b, "pricing"); err != nil || gb.KB == got.KB || gb.Generation == got.Generation {
		t.Fatalf("base b record = %+v, %v; want its own record", gb, err)
	}

	// Give the record a description, as a later feature would.
	got.Description, got.DescriptionSource = "Plan prices", DescriptionManual
	if err := c.IndexSourceMetadata(ctx, *got); err != nil {
		t.Fatal(err)
	}

	// Unchanged re-ingest: last-checked moves, last-changed and ingested stay.
	time.Sleep(1100 * time.Millisecond) // timestamps have one-second precision
	again := ingest(a)
	if again.LastCheckedAt == first.LastCheckedAt {
		t.Error("last checked did not move on re-ingest")
	}
	if again.LastChangedAt != first.LastChangedAt || again.IngestedAt != first.IngestedAt {
		t.Errorf("unchanged re-ingest moved changed/ingested: %s/%s, was %s/%s",
			again.LastChangedAt, again.IngestedAt, first.LastChangedAt, first.IngestedAt)
	}
	if again.Description != "Plan prices" {
		t.Errorf("description lost on re-ingest: %q", again.Description)
	}

	// Changed re-ingest: last-changed moves too; no duplicate chunks.
	time.Sleep(1100 * time.Millisecond)
	write("# Pricing\n\nThe basic plan now costs twelve units per month.\n")
	changed := ingest(a)
	if changed.LastChangedAt == first.LastChangedAt || changed.Checksum == first.Checksum {
		t.Error("changed content did not move last changed")
	}
	if changed.Description != "Plan prices" {
		t.Errorf("description lost on changed re-ingest: %q", changed.Description)
	}
	rawRequest(t, c, http.MethodPost, "/"+a+"/_refresh", "")
	if n, err := c.CountDocuments(ctx, a); err != nil || n != changed.ChunkCount {
		t.Errorf("base a holds %d chunks, %v; want %d (no duplicates)", n, err, changed.ChunkCount)
	}

	// A repository group is recorded once per selection and keeps its first time.
	group := NewRepoGroup(OriginGitHub, "owner/repo", "main", "docs/", []string{".md"})
	g1, err := c.RecordRepoGroup(ctx, a, group)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := c.RecordRepoGroup(ctx, a, group); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)
	groups, err := c.ListRepoGroups(ctx, a)
	if err != nil || len(groups) != 1 || groups[0].IngestedAt != g1.IngestedAt || groups[0].Branch != "main" {
		t.Fatalf("groups = %+v, %v; want one group keeping its first ingest time", groups, err)
	}
	if listed, err := c.ListSourceMetadata(ctx, a); err != nil || len(listed) != 1 {
		t.Fatalf("listing base a = %d sources, %v; groups must not be listed as sources", len(listed), err)
	}

	// Counts are per base.
	counts, err := c.SourceCountsByIndex(ctx)
	if err != nil || counts[a] != 1 || counts[b] != 1 {
		t.Fatalf("counts = %v, %v; want 1 for each base", counts, err)
	}

	// Forget in base a leaves base b untouched.
	if _, err := c.DeleteChunksBySourceID(ctx, a, "pricing"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteSourceMetadata(ctx, a, "pricing"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetSourceMetadata(ctx, a, "pricing"); !errors.Is(err, ErrSourceNotFound) {
		t.Fatalf("after forget, base a lookup = %v; want ErrSourceNotFound", err)
	}
	if _, err := c.GetSourceMetadata(ctx, b, "pricing"); err != nil {
		t.Fatalf("forget in base a removed base b's source: %v", err)
	}

	// Deleting a base removes its records (sources and groups).
	genB, _ := c.ResolveGeneration(ctx, b)
	removed, err := c.DeleteKnowledgeBase(ctx, b)
	if err != nil || removed != 1 {
		t.Fatalf("delete base b removed %d sources, %v; want 1", removed, err)
	}
	if left, _ := c.searchRecords(ctx, []map[string]any{termFilter("generation", genB)}); len(left) != 0 {
		t.Fatalf("%d records of the deleted base remain", len(left))
	}
	if _, err := c.GetSourceMetadata(ctx, b, "pricing"); !errors.Is(err, ErrKnowledgeBaseNotFound) {
		t.Fatalf("lookup in deleted base = %v; want ErrKnowledgeBaseNotFound", err)
	}
}

// TestIntegrationRepoGroup ingests a small public GitHub repository through a
// batch job and checks the group and the files' origins. It needs network
// access to GitHub (GITHUB_TOKEN is optional for a public repository).
func TestIntegrationRepoGroup(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	if resp, err := http.Get("https://api.github.com"); err != nil {
		t.Skipf("GitHub not reachable: %v", err)
	} else {
		resp.Body.Close()
	}
	ctx := context.Background()
	kb := fmt.Sprintf("itest-repo-%d", time.Now().UnixNano())
	index := FullIndexName(kb)
	t.Cleanup(func() { _, _ = c.DeleteKnowledgeBase(ctx, index) })
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, index); err != nil {
		t.Fatal(err)
	}

	manifest := t.TempDir() + "/batch.yaml"
	yaml := "version: \"1.0\"\njobs:\n  - type: github-repo\n    source: octocat/Spoon-Knife\n    target_kb: " + kb +
		"\n    extensions: [.md, .css]\n"
	if err := os.WriteFile(manifest, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ProcessBatch(ctx, c, tika, manifest, false); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	groups, err := c.ListRepoGroups(ctx, index)
	if err != nil || len(groups) != 1 {
		t.Fatalf("groups = %+v, %v; want one", groups, err)
	}
	g := groups[0]
	if g.Origin.Kind != OriginGitHub || g.Origin.Location != "octocat/Spoon-Knife" || g.Branch == "" {
		t.Fatalf("group = %+v; want the repository with its resolved branch", g)
	}
	sources, err := c.ListSourceMetadata(ctx, index)
	if err != nil || len(sources) < 2 {
		t.Fatalf("sources = %d, %v; want README.md and styles.css", len(sources), err)
	}
	for _, s := range sources {
		if s.Origin.GroupID != g.GroupID || s.Origin.Kind != OriginGitHub || len(s.Origin.Version) != 40 ||
			!strings.HasPrefix(s.Origin.Location, "octocat/Spoon-Knife:") {
			t.Errorf("source %s origin = %+v; want a github file of group %s with its blob hash", s.SourceID, s.Origin, g.GroupID)
		}
	}
}

// TestIntegrationReadOnly checks a read-only base on a real cluster: the
// package refuses changes, OpenSearch rejects direct writes to the generation,
// searches still work, and the alias can still move off the generation and the
// generation be deleted without lifting the block (design.md Decision 7).
func TestIntegrationReadOnly(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-ro-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, alias); err != nil {
		t.Fatal(err)
	}
	g1, err := c.ResolveGeneration(ctx, alias)
	if err != nil || g1 == "" {
		t.Fatalf("resolving generation: %q, %v", g1, err)
	}
	g2 := GenerationName(kb, time.Now().Add(time.Second))
	t.Cleanup(func() {
		_, _ = c.deleteGenerationRecords(ctx, []string{g1, g2})
		rawRequest(t, c, http.MethodDelete, "/"+g1, "")
		rawRequest(t, c, http.MethodDelete, "/"+g2, "")
	})

	file := t.TempDir() + "/guide.md"
	if err := os.WriteFile(file, []byte("# Guide\n\nRead-only bases can still be searched."), 0o600); err != nil {
		t.Fatal(err)
	}
	src, err := c.IngestSource(ctx, tika, IngestOptions{FilePath: file, SourceID: "guide", TargetIndex: alias})
	if err != nil {
		t.Fatalf("ingest into writable base: %v", err)
	}
	if err := c.SetDefaultLabel(ctx, alias, LabelUpstream); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)
	if code := rawRequest(t, c, http.MethodPost, "/"+g1+"/_refresh", ""); code != http.StatusOK {
		t.Fatalf("refreshing the generation: HTTP %d", code)
	}

	if err := c.SetReadOnly(ctx, alias, true); err != nil {
		t.Fatalf("marking read-only: %v", err)
	}
	if ro, err := c.IsReadOnly(ctx, alias); err != nil || !ro {
		t.Fatalf("IsReadOnly = %v, %v", ro, err)
	}
	if label, stored, err := c.GetDefaultLabel(ctx, alias); err != nil || !stored || label != LabelUpstream {
		t.Errorf("default label after marking read-only = %q (stored %v), %v; want it kept", label, stored, err)
	}

	// The package refuses changes.
	if _, err := c.IngestSource(ctx, tika, IngestOptions{FilePath: file, SourceID: "other", TargetIndex: alias}); !errors.Is(err, ErrReadOnly) {
		t.Errorf("ingest: %v, want ErrReadOnly", err)
	}
	if _, err := c.ForgetSource(ctx, alias, "guide"); !errors.Is(err, ErrReadOnly) {
		t.Errorf("forget: %v, want ErrReadOnly", err)
	}
	if _, err := c.DeleteKnowledgeBase(ctx, alias); !errors.Is(err, ErrReadOnly) {
		t.Errorf("delete: %v, want ErrReadOnly", err)
	}

	// OpenSearch rejects direct document writes, through the alias or not.
	doc := `{"content":"injected","source_id":"x","created_at":"2026-11-18 12:00:00"}`
	if code := rawRequest(t, c, http.MethodPut, "/"+g1+"/_doc/injected", doc); code != http.StatusForbidden {
		t.Errorf("direct write to the generation: HTTP %d, want 403", code)
	}
	if code := rawRequest(t, c, http.MethodPost, "/"+alias+"/_delete_by_query", `{"query":{"match_all":{}}}`); code != http.StatusForbidden {
		t.Errorf("delete-by-query through the alias: HTTP %d, want 403", code)
	}

	// Reads still work and the content is intact.
	if n, err := c.CountDocuments(ctx, alias); err != nil || n != src.ChunkCount {
		t.Errorf("chunks after refusals = %d, %v; want %d", n, err, src.ChunkCount)
	}
	if _, err := c.GetSourceMetadata(ctx, alias, "guide"); err != nil {
		t.Errorf("source record after refusals: %v", err)
	}

	// Clearing the flag lifts the block.
	if err := c.SetReadOnly(ctx, alias, false); err != nil {
		t.Fatal(err)
	}
	if code := rawRequest(t, c, http.MethodPut, "/"+g1+"/_doc/probe?refresh=true", doc); code != http.StatusCreated {
		t.Errorf("write after clearing read-only: HTTP %d, want 201", code)
	}
	rawRequest(t, c, http.MethodDelete, "/"+g1+"/_doc/probe?refresh=true", "")
	if err := c.SetReadOnly(ctx, alias, true); err != nil {
		t.Fatal(err)
	}

	// The alias moves off the blocked generation, and the blocked generation
	// is deleted, without lifting the block.
	if code := rawRequest(t, c, http.MethodPut, "/"+g2, ""); code != http.StatusOK {
		t.Fatalf("creating the next generation: HTTP %d", code)
	}
	swap := fmt.Sprintf(`{"actions":[{"remove":{"index":%q,"alias":%q}},{"add":{"index":%q,"alias":%q}}]}`, g1, alias, g2, alias)
	if code := rawRequest(t, c, http.MethodPost, "/_aliases", swap); code != http.StatusOK {
		t.Fatalf("switching the alias off a read-only generation: HTTP %d", code)
	}
	if gen, err := c.ResolveGeneration(ctx, alias); err != nil || gen != g2 {
		t.Fatalf("alias points at %q, %v; want %s", gen, err, g2)
	}
	if code := rawRequest(t, c, http.MethodDelete, "/"+g1, ""); code != http.StatusOK {
		t.Fatalf("deleting the read-only generation: HTTP %d", code)
	}
	if exists, _ := c.IndexExists(ctx, g1); exists {
		t.Error("read-only generation still exists after delete")
	}
}

// loadDocs returns a rebuild loader writing n chunks of source sourceID, and
// its record, into the new generation.
func loadDocs(t *testing.T, c *OpenSearchClient, kb, sourceID string, n int) func(context.Context, string) error {
	return func(ctx context.Context, gen string) error {
		for i := 0; i < n; i++ {
			doc := fmt.Sprintf(`{"content":"%s chunk %d","source_id":%q,"created_at":"2026-11-18 12:00:00"}`, sourceID, i, sourceID)
			if code := rawRequest(t, c, http.MethodPut, fmt.Sprintf("/%s/_doc/%s-%d", gen, sourceID, i), doc); code != http.StatusCreated {
				return fmt.Errorf("writing chunk: HTTP %d", code)
			}
		}
		return c.IndexSourceMetadata(ctx, SourceMetadata{
			KB: kb, Generation: gen, IndexName: FullIndexName(kb), SourceID: sourceID,
			ChunkCount: n, Status: StatusCompleted, Origin: Origin{Kind: OriginUpload, Location: sourceID},
			IngestedAt: now(), UpdatedAt: now(), LastCheckedAt: now(), LastChangedAt: now(),
		})
	}
}

func intPtrI(i int) *int { return &i }

// baseState is what a reader of the base sees.
func baseState(t *testing.T, c *OpenSearchClient, alias string) (gen string, chunks int, sources []string) {
	t.Helper()
	ctx := context.Background()
	gen, err := c.ResolveGeneration(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)
	rawRequest(t, c, http.MethodPost, "/"+alias+"/_refresh", "")
	if chunks, err = c.CountDocuments(ctx, alias); err != nil {
		t.Fatal(err)
	}
	metas, err := c.ListSourceMetadata(ctx, alias)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metas {
		sources = append(sources, m.SourceID)
	}
	return gen, chunks, sources
}

func TestIntegrationRebuild(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	swapGrace = 200 * time.Millisecond
	t.Cleanup(func() { swapGrace = 5 * time.Second })
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}

	kb := fmt.Sprintf("itest-rb-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	t.Cleanup(func() {
		_ = c.SetReadOnly(ctx, alias, false)
		_, _ = c.DeleteKnowledgeBase(ctx, alias)
		_, _ = c.SweepGenerations(ctx)
	})

	// A new base is built as its first generation, then named.
	res, err := c.Rebuild(ctx, alias, RebuildOptions{Load: loadDocs(t, c, kb, "v1", 2), ExpectedChunks: intPtrI(2), ExpectedSources: intPtrI(1)})
	if err != nil {
		t.Fatalf("building a new base: %v", err)
	}
	g1, chunks, sources := baseState(t, c, alias)
	if g1 != res.Generation || res.Previous != "" || chunks != 2 || strings.Join(sources, ",") != "v1" {
		t.Fatalf("new base: gen %s (result %+v), %d chunks, sources %v", g1, res, chunks, sources)
	}

	unchanged := func(step string) {
		t.Helper()
		gen, chunks, sources := baseState(t, c, alias)
		if gen != g1 || chunks != 2 || strings.Join(sources, ",") != "v1" {
			t.Errorf("%s changed the base: gen %s, %d chunks, sources %v", step, gen, chunks, sources)
		}
		gens, _ := c.listGenerations(ctx)
		for _, g := range gens {
			if g != g1 && strings.HasPrefix(g, generationPrefix+kb+"-") {
				t.Errorf("%s left generation %s behind", step, g)
			}
		}
		if n, _ := c.countRecords(ctx, []map[string]any{termFilter("kb", kb)}); n != 1 {
			t.Errorf("%s: %d records for the base, want 1", step, n)
		}
		if live, _ := c.liveLock(ctx, kb, time.Now()); live {
			t.Errorf("%s left the lock held", step)
		}
	}

	// A failed load leaves the base serving its old content.
	_, err = c.Rebuild(ctx, alias, RebuildOptions{Load: func(ctx context.Context, gen string) error {
		if err := loadDocs(t, c, kb, "v2", 3)(ctx, gen); err != nil {
			return err
		}
		return errors.New("source went away")
	}})
	if err == nil || !strings.Contains(err.Error(), "source went away") {
		t.Fatalf("failed load: err = %v", err)
	}
	unchanged("a failed load")

	// So does a count mismatch.
	_, err = c.Rebuild(ctx, alias, RebuildOptions{Load: loadDocs(t, c, kb, "v2", 3), ExpectedChunks: intPtrI(4)})
	if err == nil || !strings.Contains(err.Error(), "loaded 3 chunks, expected 4") {
		t.Fatalf("count mismatch: err = %v", err)
	}
	unchanged("a count mismatch")

	// And a cancellation during the load.
	cctx, cancel := context.WithCancel(ctx)
	_, err = c.Rebuild(cctx, alias, RebuildOptions{Load: func(ctx context.Context, gen string) error {
		err := loadDocs(t, c, kb, "v2", 1)(ctx, gen)
		cancel()
		return err
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled rebuild: err = %v, want context.Canceled", err)
	}
	unchanged("a cancelled rebuild")

	// A rebuild in progress elsewhere is refused before anything is built.
	held, err := c.acquireLock(ctx, kb, "another process", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	loaded := false
	_, err = c.Rebuild(ctx, alias, RebuildOptions{Load: func(context.Context, string) error { loaded = true; return nil }})
	if !errors.Is(err, ErrRebuildInProgress) || loaded {
		t.Fatalf("locked base: err = %v, loaded = %v", err, loaded)
	}
	if err := c.releaseLock(ctx, held); err != nil {
		t.Fatal(err)
	}
	unchanged("a locked rebuild")

	// A successful rebuild of a read-only base switches the name, keeps the
	// base read-only and removes the previous generation and its records.
	if err := c.SetReadOnly(ctx, alias, true); err != nil {
		t.Fatal(err)
	}
	res, err = c.Rebuild(ctx, alias, RebuildOptions{Load: loadDocs(t, c, kb, "v2", 3), ExpectedChunks: intPtrI(3), ExpectedSources: intPtrI(1)})
	if err != nil || res.CleanupErr != nil {
		t.Fatalf("rebuild: %v (cleanup %v)", err, res.CleanupErr)
	}
	g2, chunks, sources := baseState(t, c, alias)
	if g2 != res.Generation || res.Previous != g1 || chunks != 3 || strings.Join(sources, ",") != "v2" {
		t.Fatalf("after rebuild: gen %s (result %+v), %d chunks, sources %v", g2, res, chunks, sources)
	}
	if exists, _ := c.IndexExists(ctx, g1); exists {
		t.Error("previous generation still exists")
	}
	if n, _ := c.countRecords(ctx, []map[string]any{termFilter("generation", g1)}); n != 0 {
		t.Errorf("%d records of the previous generation remain", n)
	}
	if ro, _ := c.IsReadOnly(ctx, alias); !ro {
		t.Error("the rebuilt base is no longer read-only")
	}
	if code := rawRequest(t, c, http.MethodPut, "/"+g2+"/_doc/x", `{"content":"x","source_id":"x","created_at":"2026-11-18 12:00:00"}`); code != http.StatusForbidden {
		t.Errorf("write to the rebuilt read-only generation: HTTP %d, want 403", code)
	}
}

func TestIntegrationSweep(t *testing.T) {
	c := integrationClient(t)
	ctx := context.Background()
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UnixNano()
	served := FullIndexName(fmt.Sprintf("itest-sw-served-%d", stamp))
	orphanKB := fmt.Sprintf("itest-sw-orphan-%d", stamp)
	lockedKB := fmt.Sprintf("itest-sw-locked-%d", stamp)
	orphan := GenerationName(orphanKB, time.Now())
	locked := GenerationName(lockedKB, time.Now())
	t.Cleanup(func() {
		_, _ = c.DeleteKnowledgeBase(ctx, served)
		_, _ = c.deleteGenerationRecords(ctx, []string{orphan, locked})
		_ = c.deleteConcreteIndex(ctx, orphan)
		_ = c.deleteConcreteIndex(ctx, locked)
	})

	if err := c.getOrCreateIndex(ctx, served); err != nil {
		t.Fatal(err)
	}
	servedGen, _ := c.ResolveGeneration(ctx, served)
	for _, gen := range []string{orphan, locked} {
		// Created by hand, as an interrupted rebuild leaves them.
		if code := rawRequest(t, c, http.MethodPut, "/"+gen, ""); code != http.StatusOK {
			t.Fatalf("creating %s: HTTP %d", gen, code)
		}
	}
	if err := loadDocs(t, c, orphanKB, "s", 1)(ctx, orphan); err != nil {
		t.Fatal(err)
	}
	held, err := c.acquireLock(ctx, lockedKB, "a rebuild in progress", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.releaseLock(ctx, held) })
	refreshSources(t, c)

	removed, err := c.SweepGenerations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !contains(removed, orphan) {
		t.Errorf("orphan %s not removed (removed %v)", orphan, removed)
	}
	if contains(removed, locked) || contains(removed, servedGen) {
		t.Errorf("removed a locked or served generation: %v", removed)
	}
	if exists, _ := c.IndexExists(ctx, orphan); exists {
		t.Error("orphan generation still exists")
	}
	refreshSources(t, c)
	if n, _ := c.countRecords(ctx, []map[string]any{termFilter("generation", orphan)}); n != 0 {
		t.Errorf("%d records of the orphan remain", n)
	}
	for _, gen := range []string{locked, servedGen} {
		if exists, _ := c.IndexExists(ctx, gen); !exists {
			t.Errorf("%s was removed", gen)
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
