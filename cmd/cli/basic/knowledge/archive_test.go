package knowledge

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validManifest() ExportManifest {
	model := LocalEmbeddingModel()
	return ExportManifest{
		Version: ArchiveVersion, KBName: roBase, ExportedAt: "2026-11-18 10:00:00",
		SourceCount: 1, ChunkCount: 1, EmbeddingModel: &model,
		Settings: ArchiveSettings{DefaultLabel: LabelUpstream},
	}
}

// writeArchive writes an export directory with the given manifest and files.
func writeArchive(t *testing.T, m ExportManifest, data, sources string) string {
	t.Helper()
	dir := t.TempDir()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"manifest.json": string(b), "data.json": data, "sources.json": sources} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const (
	oneChunk  = `{"_index":"rag-snap-gen-docs-1","_id":"a","_source":{"content":"c","source_id":"s"}}` + "\n"
	oneSource = `{"record_type":"source","source_id":"s","checksum":"x"}` + "\n" +
		`{"record_type":"group","group_id":"g"}` + "\n"
)

func TestReadArchiveAcceptsValidArchive(t *testing.T) {
	m, err := readArchive(writeArchive(t, validManifest(), oneChunk, oneSource))
	if err != nil {
		t.Fatal(err)
	}
	if m.Settings.DefaultLabel != LabelUpstream || m.KBName != roBase {
		t.Errorf("manifest = %+v", m)
	}
}

func TestReadArchiveRefusals(t *testing.T) {
	local := LocalEmbeddingModel().String()
	cases := []struct {
		name    string
		edit    func(*ExportManifest)
		data    string
		sources string
		want    []string // substrings of the error
	}{
		{"v0 archive", func(m *ExportManifest) { m.Version = "1" }, oneChunk, oneSource,
			[]string{"manifest version 1", "re-export the knowledge base with the current release"}},
		{"no version", func(m *ExportManifest) { m.Version = "" }, oneChunk, oneSource,
			[]string{"manifest no version", "re-export"}},
		{"future version", func(m *ExportManifest) { m.Version = "3" }, oneChunk, oneSource,
			[]string{"manifest version 3"}},
		{"no embedding model", func(m *ExportManifest) { m.EmbeddingModel = nil }, oneChunk, oneSource,
			[]string{"does not record its embedding model", local}},
		{"other model", func(m *ExportManifest) {
			m.EmbeddingModel = &ArchiveModel{Name: "huggingface/sentence-transformers/all-MiniLM-L6-v2", Version: "1.0.2"}
		}, oneChunk, oneSource,
			[]string{"huggingface/sentence-transformers/all-MiniLM-L6-v2 1.0.2", "this engine uses " + local}},
		{"other model version", func(m *ExportManifest) {
			m.EmbeddingModel = &ArchiveModel{Name: DefaultSentenceTransformerName, Version: "1.0.1"}
		}, oneChunk, oneSource,
			[]string{DefaultSentenceTransformerName + " 1.0.1", "this engine uses " + local}},
		{"bad label", func(m *ExportManifest) { m.Settings.DefaultLabel = "Not A Label" }, oneChunk, oneSource,
			[]string{"default label"}},
		{"chunks missing", nil, "", oneSource, []string{"data.json holds 0 chunks but the manifest records 1"}},
		{"sources missing", nil, oneChunk, `{"record_type":"group","group_id":"g"}` + "\n",
			[]string{"sources.json holds 0 sources but the manifest records 1"}},
		{"unknown record", nil, oneChunk, `{"record_type":"lock","kb":"docs"}` + "\n", []string{`unknown record type "lock"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := validManifest()
			if tc.edit != nil {
				tc.edit(&m)
			}
			_, err := readArchive(writeArchive(t, m, tc.data, tc.sources))
			if !errors.Is(err, ErrIncompatibleArchive) {
				t.Fatalf("err = %v, want ErrIncompatibleArchive", err)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %q", err.Error(), w)
				}
			}
		})
	}
}

func TestReadArchiveWithoutManifest(t *testing.T) {
	dir := writeArchive(t, validManifest(), oneChunk, oneSource)
	if err := os.Remove(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := readArchive(dir); !errors.Is(err, ErrIncompatibleArchive) || !strings.Contains(err.Error(), "incomplete") {
		t.Fatalf("err = %v", err)
	}
}

func TestStripRecordScope(t *testing.T) {
	raw := json.RawMessage(`{"record_type":"source","kb":"docs","generation":"rag-snap-gen-docs-1","index_name":"rag-snap-context-docs","source_id":"s","origin":{"kind":"url"}}`)
	line, typ, err := stripRecordScope(raw)
	if err != nil {
		t.Fatal(err)
	}
	if typ != RecordTypeSource {
		t.Errorf("type = %q", typ)
	}
	var doc map[string]any
	_ = json.Unmarshal(line, &doc)
	for _, k := range archiveRecordScope {
		if _, ok := doc[k]; ok {
			t.Errorf("%s kept in the archive record", k)
		}
	}
	if doc["source_id"] != "s" || doc["origin"] == nil {
		t.Errorf("record fields lost: %s", line)
	}
}
