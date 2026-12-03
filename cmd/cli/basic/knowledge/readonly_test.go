package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	roBase       = "docs"
	roGeneration = "rag-snap-gen-docs-1763496000000"
)

// fakeOpenSearch serves one v1 base whose generation carries meta in its
// mapping _meta. Reads (GET/HEAD) are answered; any other request is recorded
// as a write and answered with an error, so a test can assert nothing was
// written.
type fakeOpenSearch struct {
	mu     sync.Mutex
	meta   map[string]any
	writes []string
	// allowMappingPut accepts PUT /<index>/_mapping and stores its _meta.
	allowMappingPut bool
}

func (f *fakeOpenSearch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	alias := FullIndexName(roBase)
	switch {
	case r.Method == http.MethodHead && (r.URL.Path == "/"+alias || r.URL.Path == "/"+roGeneration):
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodHead:
		w.WriteHeader(http.StatusNotFound)
	case r.Method == http.MethodGet && (r.URL.Path == "/_alias/"+alias || r.URL.Path == "/_alias/"+aliasPattern):
		_, _ = io.WriteString(w, `{"`+roGeneration+`":{"aliases":{"`+alias+`":{}}}}`)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/_alias/"):
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{}`)
	case r.Method == http.MethodGet && (r.URL.Path == "/"+alias+"/_mapping" || r.URL.Path == "/"+roGeneration+"/_mapping"):
		b, _ := json.Marshal(map[string]any{roGeneration: map[string]any{"mappings": map[string]any{"_meta": f.meta}}})
		_, _ = w.Write(b)
	case r.Method == http.MethodGet:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{}`)
	case f.allowMappingPut && r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/_mapping"):
		var body struct {
			Meta map[string]any `json:"_meta"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.meta = body.Meta
		_, _ = io.WriteString(w, `{"acknowledged":true}`)
	default:
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"unexpected write in test"}`)
	}
}

func newFakeClient(t *testing.T, f *fakeOpenSearch) *OpenSearchClient {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	t.Setenv(envOpenSearchUsername, "user")
	t.Setenv(envOpenSearchPassword, "pass")
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// writeImportArchive writes a minimal valid v2 export directory for roBase.
func writeImportArchive(t *testing.T) string {
	t.Helper()
	return writeArchive(t, validManifest(), `{"content":"c","source_id":"s"}`+"\n", `{"record_type":"source","source_id":"s"}`+"\n")
}

func TestReadOnlyBaseRefusesEveryChange(t *testing.T) {
	index := FullIndexName(roBase)
	batch := filepath.Join(t.TempDir(), "batch.yaml")
	if err := os.WriteFile(batch, []byte("version: \"1\"\njobs:\n  - type: file\n    source: README.md\n    target_kb: "+roBase+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := filepath.Join(t.TempDir(), "README.md")
	if err := os.WriteFile(doc, []byte("# hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := map[string]func(context.Context, *OpenSearchClient) error{
		"ingest": func(ctx context.Context, c *OpenSearchClient) error {
			_, err := c.IngestSource(ctx, "http://tika.invalid", IngestOptions{FilePath: doc, SourceID: "README.md", TargetIndex: index})
			return err
		},
		"batch ingest": func(ctx context.Context, c *OpenSearchClient) error {
			return ProcessBatch(ctx, c, "http://tika.invalid", batch, true, RepoAuth{})
		},
		"forget": func(ctx context.Context, c *OpenSearchClient) error {
			_, err := c.ForgetSource(ctx, index, "README.md")
			return err
		},
		"set label": func(ctx context.Context, c *OpenSearchClient) error {
			return c.SetDefaultLabel(ctx, index, LabelCanonical)
		},
		"backfill label": func(ctx context.Context, c *OpenSearchClient) error {
			_, err := c.BackfillLabel(ctx, index, LabelCanonical)
			return err
		},
		"delete": func(ctx context.Context, c *OpenSearchClient) error {
			_, err := c.DeleteKnowledgeBase(ctx, index)
			return err
		},
		"import": func(ctx context.Context, c *OpenSearchClient) error {
			return ImportKnowledgeBase(ctx, c, roBase, ImportOptions{InputDir: writeImportArchive(t), Force: true})
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeOpenSearch{meta: map[string]any{metaReadOnly: true, metaDefaultLabel: LabelCanonical}}
			c := newFakeClient(t, f)

			err := run(context.Background(), c)
			if !errors.Is(err, ErrReadOnly) {
				t.Fatalf("err = %v, want ErrReadOnly", err)
			}
			var roErr *ReadOnlyError
			if !errors.As(err, &roErr) || roErr.KB != roBase {
				t.Errorf("error does not name the base %q: %v", roBase, err)
			}
			if len(f.writes) > 0 {
				t.Errorf("wrote to OpenSearch before refusing: %v", f.writes)
			}
		})
	}
}

func TestCheckWritable(t *testing.T) {
	ctx := context.Background()

	writable := newFakeClient(t, &fakeOpenSearch{meta: map[string]any{metaDefaultLabel: LabelCanonical}})
	if err := writable.CheckWritable(ctx, FullIndexName(roBase)); err != nil {
		t.Errorf("writable base refused: %v", err)
	}
	// A missing base is left to the operation to report.
	if err := writable.CheckWritable(ctx, FullIndexName("missing")); err != nil {
		t.Errorf("missing base: %v, want nil", err)
	}

	// Only a boolean true marks a base read-only.
	notBool := newFakeClient(t, &fakeOpenSearch{meta: map[string]any{metaReadOnly: "true"}})
	if err := notBool.CheckWritable(ctx, FullIndexName(roBase)); err != nil {
		t.Errorf("string \"true\" treated as read-only: %v", err)
	}
}

func TestReadOnlyErrorMessage(t *testing.T) {
	err := error(&ReadOnlyError{KB: "docs"})
	want := "knowledge base 'docs' is read-only: it can be searched, used in chat and exported, " +
		"but its sources, labels and the base itself cannot be changed or deleted"
	if err.Error() != want {
		t.Errorf("message = %q", err.Error())
	}
	if !errors.Is(err, ErrReadOnly) {
		t.Error("errors.Is(ReadOnlyError, ErrReadOnly) = false")
	}
}

func TestUpdateMetaMergesKeys(t *testing.T) {
	// OpenSearch replaces _meta on every mapping update; setting one key must
	// keep the others.
	f := &fakeOpenSearch{meta: map[string]any{metaDefaultLabel: LabelCanonical}, allowMappingPut: true}
	c := newFakeClient(t, f)
	ctx := context.Background()
	index := FullIndexName(roBase)

	if err := c.updateMeta(ctx, index, map[string]any{metaReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if f.meta[metaDefaultLabel] != LabelCanonical || f.meta[metaReadOnly] != true {
		t.Fatalf("meta after setting read_only = %v", f.meta)
	}
	if err := c.updateMeta(ctx, index, map[string]any{metaReadOnly: nil}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.meta[metaReadOnly]; ok || f.meta[metaDefaultLabel] != LabelCanonical {
		t.Fatalf("meta after clearing read_only = %v", f.meta)
	}
}

func TestSetDefaultLabelKeepsOtherMeta(t *testing.T) {
	f := &fakeOpenSearch{meta: map[string]any{"embedding_model": "m"}, allowMappingPut: true}
	c := newFakeClient(t, f)
	if err := c.SetDefaultLabel(context.Background(), FullIndexName(roBase), LabelUpstream); err != nil {
		t.Fatal(err)
	}
	if f.meta[metaDefaultLabel] != LabelUpstream || f.meta["embedding_model"] != "m" {
		t.Fatalf("meta = %v", f.meta)
	}
}

// TestReadOnlyErrorIsDocumented pins the read-only section of docs/usage.md to
// the message the CLI prints.
func TestReadOnlyErrorIsDocumented(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "usage.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := "Error: " + (&ReadOnlyError{KB: "docs"}).Error()
	if !strings.Contains(string(doc), want) {
		t.Errorf("docs/usage.md does not show the read-only error as printed:\n%s", want)
	}
}

// TestDropLegacyMetadataIndex checks the v0 records index is deleted only
// once no legacy base remains.
func TestDropLegacyMetadataIndex(t *testing.T) {
	for _, tc := range []struct {
		name       string
		catIndices string
		wantDrop   bool
	}{
		{"legacy base left", `[{"index":"rag-snap-context-old"},{"index":"rag-snap-gen-new-1"}]`, false},
		{"only v1 bases", `[{"index":"rag-snap-gen-new-1"}]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deleted := false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodHead && r.URL.Path == "/"+legacyMetadataIndex:
					w.WriteHeader(http.StatusOK)
				case strings.HasPrefix(r.URL.Path, "/_cat/indices"):
					_, _ = io.WriteString(w, tc.catIndices)
				case r.URL.Path == "/"+generationPattern+"/_mapping":
					_, _ = io.WriteString(w, `{}`)
				case strings.HasPrefix(r.URL.Path, "/_alias/"):
					_, _ = io.WriteString(w, `{"rag-snap-gen-new-1":{"aliases":{"rag-snap-context-new":{}}}}`)
				case r.Method == http.MethodDelete && r.URL.Path == "/"+legacyMetadataIndex:
					deleted = true
					_, _ = io.WriteString(w, `{"acknowledged":true}`)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
				}
			}))
			t.Cleanup(srv.Close)
			t.Setenv(envOpenSearchUsername, "user")
			t.Setenv(envOpenSearchPassword, "pass")
			c, err := newClient(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			dropped, err := c.dropLegacyMetadataIndex(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if dropped != tc.wantDrop || deleted != tc.wantDrop {
				t.Errorf("dropped=%v deleted=%v, want %v", dropped, deleted, tc.wantDrop)
			}
		})
	}
}

func TestParseGenerationMetas(t *testing.T) {
	body := `{"rag-snap-gen-a-1":{"mappings":{"_meta":{"read_only":true,"default_label":"upstream"}}},
		"rag-snap-gen-b-1":{"mappings":{"_meta":{"default_label":"canonical"}}},
		"rag-snap-gen-c-1":{"mappings":{}}}`
	got, err := parseGenerationMetas(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !isReadOnlyMeta(got["rag-snap-gen-a-1"]) || isReadOnlyMeta(got["rag-snap-gen-b-1"]) {
		t.Errorf("generation settings = %v", got)
	}
	if got["rag-snap-gen-c-1"] == nil {
		t.Error("a generation without _meta should map to an empty object")
	}
	if empty, err := parseGenerationMetas(strings.NewReader(`{}`)); err != nil || len(empty) != 0 {
		t.Errorf("no generations: %v, %v", empty, err)
	}
}
