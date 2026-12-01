package knowledge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeSourcesServer stands in for the OpenSearch calls a source metadata
// import makes: the sources-index existence check, _bulk writes, and the
// aggregation synthesizeSourcesFromIndex runs.
type fakeSourcesServer struct {
	mu          sync.Mutex
	existsCalls int
	bulkCalls   int
	bulkQueries []string
	// docs is the sources index as written: _id → document.
	docs map[string]SourceMetadata
	// actions records each bulk action line, in order.
	actions []map[string]map[string]string
	// reject makes the bulk item for these ids fail with a 400.
	reject map[string]bool
	// bulkStatus, when non-zero, fails every bulk request with this status.
	bulkStatus int
	// buckets is the aggregation result for the chunk index.
	buckets map[string]int
}

func newFakeSourcesServer(t *testing.T) (*fakeSourcesServer, *OpenSearchClient) {
	t.Helper()
	f := &fakeSourcesServer{docs: map[string]SourceMetadata{}, reject: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	osc, err := newOpenSearchClient(srv.URL, "admin", "secret")
	if err != nil {
		t.Fatalf("newOpenSearchClient: %v", err)
	}
	return f, &OpenSearchClient{client: osc, url: srv.URL, username: "admin", password: "secret"}
}

func (f *fakeSourcesServer) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodHead && r.URL.Path == "/"+sourcesIndexName:
		f.existsCalls++
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPost && r.URL.Path == "/_bulk":
		f.bulkCalls++
		f.bulkQueries = append(f.bulkQueries, r.URL.RawQuery)
		if f.bulkStatus != 0 {
			http.Error(w, `{"error":"boom"}`, f.bulkStatus)
			return
		}
		f.bulk(w, r)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/_search"):
		var buckets []map[string]any
		for k, n := range f.buckets {
			buckets = append(buckets, map[string]any{"key": k, "doc_count": n})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"aggregations": map[string]any{"sources": map[string]any{"buckets": buckets}}})
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func (f *fakeSourcesServer) bulk(w http.ResponseWriter, r *http.Request) {
	type item struct {
		ID     string         `json:"_id"`
		Status int            `json:"status"`
		Error  map[string]any `json:"error,omitempty"`
	}
	var items []map[string]item
	errs := false
	sc := bufio.NewScanner(r.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var action map[string]map[string]string
		if err := json.Unmarshal(sc.Bytes(), &action); err != nil {
			http.Error(w, "bad action: "+err.Error(), http.StatusBadRequest)
			return
		}
		if !sc.Scan() {
			http.Error(w, "action without document", http.StatusBadRequest)
			return
		}
		var doc SourceMetadata
		if err := json.Unmarshal(sc.Bytes(), &doc); err != nil {
			http.Error(w, "bad document: "+err.Error(), http.StatusBadRequest)
			return
		}
		f.actions = append(f.actions, action)
		id := action["index"]["_id"]
		if f.reject[id] {
			errs = true
			items = append(items, map[string]item{"index": {ID: id, Status: 400, Error: map[string]any{"type": "mapper_parsing_exception", "reason": "failed to parse field [ingested_at]"}}})
			continue
		}
		status := http.StatusCreated
		if _, ok := f.docs[id]; ok {
			status = http.StatusOK
		}
		f.docs[id] = doc
		items = append(items, map[string]item{"index": {ID: id, Status: status}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": errs, "items": items})
}

// writeSourcesDump writes n source records in elasticdump's NDJSON format,
// with ids src-0 … src-(n-1) and index_name set to the exporting base.
func writeSourcesDump(t *testing.T, n int) string {
	t.Helper()
	var b strings.Builder
	for i := range n {
		line, _ := json.Marshal(map[string]any{
			"_index": sourcesIndexName,
			"_id":    fmt.Sprintf("src-%d", i),
			"_source": SourceMetadata{
				SourceID: fmt.Sprintf("src-%d", i), FileName: fmt.Sprintf("f%d.md", i),
				IndexName: "rag-snap-exported", Status: StatusCompleted, ChunkCount: i,
				IngestedAt: "2026-11-30 10:00:00", UpdatedAt: "2026-11-30 10:00:00",
			},
		})
		b.Write(line)
		b.WriteString("\n\n") // blank lines are skipped
	}
	p := filepath.Join(t.TempDir(), "sources.json")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImportSourcesWritesInBatches(t *testing.T) {
	fake, client := newFakeSourcesServer(t)
	n, err := importSources(context.Background(), client, writeSourcesDump(t, 250), "rag-snap-restored")
	if err != nil {
		t.Fatalf("importSources: %v", err)
	}
	if n != 250 {
		t.Errorf("written = %d, want 250", n)
	}
	if fake.existsCalls != 1 {
		t.Errorf("sources-index existence checks = %d, want 1 (once per import, not per record)", fake.existsCalls)
	}
	if fake.bulkCalls != 3 {
		t.Errorf("bulk requests = %d, want 3 (100 + 100 + 50)", fake.bulkCalls)
	}
	for _, q := range fake.bulkQueries {
		if strings.Contains(q, "pipeline") {
			t.Errorf("bulk query %q applies a pipeline; metadata must not be embedded", q)
		}
	}
	for i, a := range fake.actions {
		idx, ok := a["index"]
		if !ok || idx["_index"] != sourcesIndexName || idx["_id"] != fmt.Sprintf("src-%d", i) {
			t.Fatalf("action %d = %v, want index into %s with _id src-%d", i, a, sourcesIndexName, i)
		}
	}
	if d := fake.docs["src-7"]; d.IndexName != "rag-snap-restored" || d.FileName != "f7.md" || d.ChunkCount != 7 {
		t.Errorf("src-7 = %+v, want index_name rewritten and the other fields kept", d)
	}
}

func TestImportSourcesOverwritesExistingRecords(t *testing.T) {
	fake, client := newFakeSourcesServer(t)
	fake.docs["src-1"] = SourceMetadata{SourceID: "src-1", FileName: "stale.md", IndexName: "rag-snap-restored"}
	if _, err := importSources(context.Background(), client, writeSourcesDump(t, 3), "rag-snap-restored"); err != nil {
		t.Fatalf("importSources: %v", err)
	}
	if len(fake.docs) != 3 {
		t.Errorf("docs = %d, want 3 (the existing id replaced, not duplicated)", len(fake.docs))
	}
	if got := fake.docs["src-1"].FileName; got != "f1.md" {
		t.Errorf("src-1 file_name = %q, want the imported record to replace the existing one", got)
	}
}

func TestImportSourcesReportsRejectedRecords(t *testing.T) {
	fake, client := newFakeSourcesServer(t)
	fake.reject["src-3"] = true
	fake.reject["src-42"] = true

	n, err := importSources(context.Background(), client, writeSourcesDump(t, 150), "rag-snap-restored")
	var bulkErr *SourceBulkError
	if !errors.As(err, &bulkErr) {
		t.Fatalf("err = %v, want a *SourceBulkError", err)
	}
	if len(bulkErr.Failures) != 2 || bulkErr.Failures[0].SourceID != "src-3" || bulkErr.Failures[1].SourceID != "src-42" {
		t.Errorf("failures = %+v, want src-3 and src-42", bulkErr.Failures)
	}
	for _, want := range []string{`"src-3"`, `"src-42"`, "HTTP 400", "mapper_parsing_exception"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
	// The first batch's other 98 records were written; the import stops there.
	if n != 98 {
		t.Errorf("written = %d, want 98", n)
	}
	if fake.bulkCalls != 1 {
		t.Errorf("bulk requests = %d, want 1: a failed batch stops the import", fake.bulkCalls)
	}
}

func TestImportSourcesFailsOnBulkRequestError(t *testing.T) {
	fake, client := newFakeSourcesServer(t)
	fake.bulkStatus = http.StatusTooManyRequests
	n, err := importSources(context.Background(), client, writeSourcesDump(t, 5), "rag-snap-restored")
	if err == nil || !strings.Contains(err.Error(), "HTTP 429") {
		t.Fatalf("err = %v, want the bulk request's HTTP 429", err)
	}
	if n != 0 {
		t.Errorf("written = %d, want 0", n)
	}
}

func TestImportSourcesEmptyDumpWritesNothing(t *testing.T) {
	fake, client := newFakeSourcesServer(t)
	n, err := importSources(context.Background(), client, writeSourcesDump(t, 0), "rag-snap-restored")
	if err != nil || n != 0 {
		t.Fatalf("importSources = %d, %v; want 0, nil", n, err)
	}
	if fake.bulkCalls != 0 {
		t.Errorf("bulk requests = %d, want none for an empty dump", fake.bulkCalls)
	}
}

func TestSynthesizeSourcesWritesInBatches(t *testing.T) {
	fake, client := newFakeSourcesServer(t)
	fake.buckets = map[string]int{}
	for i := range 120 {
		fake.buckets[fmt.Sprintf("doc-%d", i)] = i + 1
	}
	n, err := synthesizeSourcesFromIndex(context.Background(), client, "rag-snap-restored")
	if err != nil {
		t.Fatalf("synthesizeSourcesFromIndex: %v", err)
	}
	if n != 120 || len(fake.docs) != 120 {
		t.Errorf("written = %d, docs = %d; want 120", n, len(fake.docs))
	}
	if fake.bulkCalls != 2 || fake.existsCalls != 1 {
		t.Errorf("bulk requests = %d, existence checks = %d; want 2 and 1", fake.bulkCalls, fake.existsCalls)
	}
	if d := fake.docs["doc-9"]; d.ChunkCount != 10 || d.IndexName != "rag-snap-restored" || d.Status != StatusCompleted {
		t.Errorf("doc-9 = %+v, want chunk_count 10 in the restored index, completed", d)
	}
}

func TestSourceBulkErrorCapsListedFailures(t *testing.T) {
	e := &SourceBulkError{}
	for i := range 13 {
		e.Failures = append(e.Failures, SourceWriteFailure{SourceID: fmt.Sprintf("s%d", i), Status: 400, Reason: "bad"})
	}
	msg := e.Error()
	if !strings.HasPrefix(msg, "13 source metadata record(s) failed") || !strings.Contains(msg, "… and 3 more") || strings.Contains(msg, `"s10"`) {
		t.Errorf("message = %q, want 10 listed and the remaining 3 counted", msg)
	}
}
