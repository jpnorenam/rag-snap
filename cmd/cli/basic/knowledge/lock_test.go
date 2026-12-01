package knowledge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDocStore emulates the sources-index document endpoints the lock uses:
// create-only writes, conditional writes and deletes (if_seq_no /
// if_primary_term), and gets.
type fakeDocStore struct {
	mu    sync.Mutex
	docs  map[string]json.RawMessage
	seqs  map[string]int64
	nextS int64

	// bases holds the index names a HEAD request finds, besides the sources
	// index.
	bases map[string]bool
	// mappingPuts holds the bodies of PUT _mapping requests.
	mappingPuts []map[string]any
	// beforeWrite, when set, runs (unlocked) before each conditional _doc
	// write, so a test can slip in a competing write.
	beforeWrite func()
}

func newFakeDocStore() *fakeDocStore {
	return &fakeDocStore{docs: map[string]json.RawMessage{}, seqs: map[string]int64{}, bases: map[string]bool{}}
}

func (f *fakeDocStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if hook := f.beforeWrite; hook != nil && r.Method == http.MethodPut && r.URL.Query().Get("if_seq_no") != "" {
		f.beforeWrite = nil // once
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method == http.MethodHead {
		// The sources index exists, and so do the bases a test adds.
		if r.URL.Path == "/"+sourcesIndexName || f.bases[strings.TrimPrefix(r.URL.Path, "/")] {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
		return
	}
	switch r.URL.Path {
	case "/" + sourcesIndexName + "/_mapping":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mappingPuts = append(f.mappingPuts, body)
		_, _ = io.WriteString(w, `{"acknowledged":true}`)
		return
	case "/" + sourcesIndexName + "/_search":
		f.search(w, r)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/"+sourcesIndexName+"/"), "/", 2)
	if len(parts) != 2 {
		http.Error(w, "unexpected path "+r.URL.Path, http.StatusBadRequest)
		return
	}
	op, id := parts[0], parts[1]
	if unescaped, err := url.PathUnescape(id); err == nil {
		id = unescaped
	}
	q := r.URL.Query()
	_, exists := f.docs[id]

	conditionOK := func() bool {
		if q.Get("if_seq_no") == "" {
			return true
		}
		want, _ := strconv.ParseInt(q.Get("if_seq_no"), 10, 64)
		return exists && f.seqs[id] == want && q.Get("if_primary_term") == "1"
	}
	version := func(status int) {
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"_seq_no":%d,"_primary_term":1}`, f.seqs[id])
	}

	switch {
	case op == "_create" && r.Method == http.MethodPut:
		if exists {
			w.WriteHeader(http.StatusConflict)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.nextS++
		f.docs[id], f.seqs[id] = body, f.nextS
		version(http.StatusCreated)
	case op == "_doc" && r.Method == http.MethodPut:
		if !conditionOK() {
			w.WriteHeader(http.StatusConflict)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.nextS++
		f.docs[id], f.seqs[id] = body, f.nextS
		version(http.StatusOK)
	case op == "_doc" && r.Method == http.MethodGet:
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"found":false}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"found":true,"_seq_no":%d,"_primary_term":1,"_source":%s}`, f.seqs[id], f.docs[id])
	case op == "_doc" && r.Method == http.MethodDelete:
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if !conditionOK() {
			w.WriteHeader(http.StatusConflict)
			return
		}
		delete(f.docs, id)
		w.WriteHeader(http.StatusOK)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusBadRequest)
	}
}

// search answers a bool/filter query of term clauses, the shape
// searchRecords sends.
func (f *fakeDocStore) search(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Query struct {
			Bool struct {
				Filter []map[string]map[string]string `json:"filter"`
			} `json:"bool"`
		} `json:"query"`
	}
	_ = json.NewDecoder(r.Body).Decode(&q)
	hits := []string{}
	for _, doc := range f.docs {
		var fields map[string]any
		_ = json.Unmarshal(doc, &fields)
		match := true
		for _, clause := range q.Query.Bool.Filter {
			for field, want := range clause["term"] {
				if fmt.Sprint(fields[field]) != want {
					match = false
				}
			}
		}
		if match {
			hits = append(hits, `{"_source":`+string(doc)+`}`)
		}
	}
	_, _ = fmt.Fprintf(w, `{"hits":{"hits":[%s]}}`, strings.Join(hits, ","))
}

func newLockTestClient(t *testing.T) (*OpenSearchClient, *fakeDocStore) {
	t.Helper()
	store := newFakeDocStore()
	srv := httptest.NewServer(store)
	t.Cleanup(srv.Close)
	t.Setenv(envOpenSearchUsername, "user")
	t.Setenv(envOpenSearchPassword, "pass")
	c, err := newClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return c, store
}

var lockT0 = time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)

func TestAcquireLockOnFreeBase(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()
	l, err := c.acquireLock(ctx, "docs", "ragd (pid 1 on a)", lockT0)
	if err != nil {
		t.Fatal(err)
	}
	var doc lockRecord
	if err := json.Unmarshal(store.docs[lockID("docs")], &doc); err != nil {
		t.Fatal(err)
	}
	want := lockRecord{RecordType: RecordTypeLock, KB: "docs", LockOwner: "ragd (pid 1 on a)", LockStartedAt: "2026-11-18 10:00:00"}
	if doc != want {
		t.Errorf("lock document = %+v, want %+v", doc, want)
	}
	if err := c.verifyLock(ctx, l); err != nil {
		t.Errorf("verify own lock: %v", err)
	}
	if err := c.releaseLock(ctx, l); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.docs[lockID("docs")]; ok {
		t.Error("lock still present after release")
	}
	// Free again.
	if _, err := c.acquireLock(ctx, "docs", "rag-cli", lockT0); err != nil {
		t.Errorf("re-acquire after release: %v", err)
	}
}

func TestAcquireLockConflict(t *testing.T) {
	c, _ := newLockTestClient(t)
	ctx := context.Background()
	if _, err := c.acquireLock(ctx, "docs", "ragd (pid 1 on a)", lockT0); err != nil {
		t.Fatal(err)
	}
	_, err := c.acquireLock(ctx, "docs", "rag-cli (pid 2 on a)", lockT0.Add(12*time.Minute))
	if !errors.Is(err, ErrRebuildInProgress) {
		t.Fatalf("err = %v, want ErrRebuildInProgress", err)
	}
	want := "knowledge base 'docs' is being rebuilt by ragd (pid 1 on a) (started 12m ago, at 2026-11-18 10:00:00 UTC); " +
		"try again when it finishes, or after 2026-11-18 11:00:00 UTC if that process is no longer running"
	if err.Error() != want {
		t.Errorf("message = %q\nwant      %q", err.Error(), want)
	}

	// Other bases are not affected.
	if _, err := c.acquireLock(ctx, "telco", "rag-cli", lockT0); err != nil {
		t.Errorf("lock on another base: %v", err)
	}
}

func TestAcquireLockTakesOverStaleLock(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()
	crashed, err := c.acquireLock(ctx, "docs", "ragd (crashed)", lockT0)
	if err != nil {
		t.Fatal(err)
	}

	later := lockT0.Add(lockExpiry + time.Minute)
	l, err := c.acquireLock(ctx, "docs", "rag-cli", later)
	if err != nil {
		t.Fatalf("stale lock not taken over: %v", err)
	}
	var doc lockRecord
	_ = json.Unmarshal(store.docs[lockID("docs")], &doc)
	if doc.LockOwner != "rag-cli" || doc.LockStartedAt != later.Format(DateFormat) {
		t.Errorf("lock after takeover = %+v", doc)
	}

	// The crashed holder, if it comes back, has lost the lock and cannot
	// release the new owner's.
	if err := c.verifyLock(ctx, crashed); !errors.Is(err, errLockLost) {
		t.Errorf("verify by previous holder = %v, want errLockLost", err)
	}
	if err := c.releaseLock(ctx, crashed); err != nil {
		t.Fatal(err)
	}
	if err := c.verifyLock(ctx, l); err != nil {
		t.Errorf("new owner's lock removed by the previous holder: %v", err)
	}

	// A second process arriving at the same moment sees a live lock.
	if _, err := c.acquireLock(ctx, "docs", "another", later); !errors.Is(err, ErrRebuildInProgress) {
		t.Errorf("second takeover = %v, want ErrRebuildInProgress", err)
	}
}

func TestAcquireLockJustBeforeExpiryConflicts(t *testing.T) {
	c, _ := newLockTestClient(t)
	ctx := context.Background()
	if _, err := c.acquireLock(ctx, "docs", "ragd", lockT0); err != nil {
		t.Fatal(err)
	}
	if _, err := c.acquireLock(ctx, "docs", "rag-cli", lockT0.Add(lockExpiry-time.Second)); !errors.Is(err, ErrRebuildInProgress) {
		t.Errorf("err = %v, want a conflict before expiry", err)
	}
}

func TestLiveLock(t *testing.T) {
	c, _ := newLockTestClient(t)
	ctx := context.Background()
	if live, err := c.liveLock(ctx, "docs", lockT0); err != nil || live {
		t.Fatalf("no lock: live=%v err=%v", live, err)
	}
	if _, err := c.acquireLock(ctx, "docs", "ragd", lockT0); err != nil {
		t.Fatal(err)
	}
	if live, _ := c.liveLock(ctx, "docs", lockT0.Add(time.Minute)); !live {
		t.Error("fresh lock not live")
	}
	if live, _ := c.liveLock(ctx, "docs", lockT0.Add(lockExpiry)); live {
		t.Error("expired lock still live")
	}
}

func TestKBFromGeneration(t *testing.T) {
	cases := map[string]struct {
		kb string
		ok bool
	}{
		"rag-snap-gen-docs-1763496000000":            {"docs", true},
		"rag-snap-gen-openstack-upstream-1763496000": {"openstack-upstream", true},
		GenerationName("Mixed-Case", lockT0):         {"mixed-case", true},
		"rag-snap-gen-docs":                          {"", false},
		"rag-snap-gen-docs-":                         {"", false},
		"rag-snap-gen--1763496000000":                {"", false},
		"rag-snap-gen-docs-abc":                      {"", false},
		"rag-snap-context-docs":                      {"", false},
	}
	for name, want := range cases {
		kb, ok := kbFromGeneration(name)
		if kb != want.kb || ok != want.ok {
			t.Errorf("kbFromGeneration(%q) = %q, %v; want %q, %v", name, kb, ok, want.kb, want.ok)
		}
	}
}

func TestUnaliasedGenerations(t *testing.T) {
	gens := []string{"rag-snap-gen-a-2", "rag-snap-gen-b-1", "rag-snap-gen-a-1", "rag-snap-gen-c-1"}
	aliases := map[string][]string{
		FullIndexName("a"): {"rag-snap-gen-a-2"},
		FullIndexName("c"): {"rag-snap-gen-c-1"},
	}
	got := unaliasedGenerations(gens, aliases)
	want := []string{"rag-snap-gen-a-1", "rag-snap-gen-b-1"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("unaliased = %v, want %v", got, want)
	}
}

func TestNewGenerationNameDiffersFromPrevious(t *testing.T) {
	prev := GenerationName("docs", time.Now())
	if next := newGenerationName("docs", prev); next == prev {
		t.Fatalf("next generation %q equals the previous one", next)
	}
}

func TestLockActionNamedInConflict(t *testing.T) {
	c, _ := newLockTestClient(t)
	ctx := context.Background()
	if _, err := c.acquireLockFor(ctx, "docs", "ragd (pid 1 on a)", LockRefresh, lockT0); err != nil {
		t.Fatal(err)
	}
	_, err := c.acquireLockFor(ctx, "docs", "rag-cli (pid 2 on a)", LockCheck, lockT0.Add(3*time.Minute))
	if !errors.Is(err, ErrRebuildInProgress) || !strings.Contains(err.Error(), "'docs' is being refreshed by ragd (pid 1 on a)") {
		t.Fatalf("err = %v", err)
	}
}

func TestRenewLock(t *testing.T) {
	c, store := newLockTestClient(t)
	ctx := context.Background()
	l, err := c.acquireLockFor(ctx, "docs", "ragd", LockRefresh, lockT0)
	if err != nil {
		t.Fatal(err)
	}

	// Renewing records the renewal (the start is kept), so the lock holds
	// past the first hour.
	if err := c.renewLock(ctx, l, lockT0.Add(50*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var doc lockRecord
	_ = json.Unmarshal(store.docs[lockID("docs")], &doc)
	if doc.LockStartedAt != "2026-11-18 10:00:00" || doc.LockRenewedAt != "2026-11-18 10:50:00" ||
		doc.LockAction != LockRefresh || doc.LockOwner != "ragd" {
		t.Errorf("renewed lock = %+v", doc)
	}
	_, err = c.acquireLock(ctx, "docs", "other", lockT0.Add(70*time.Minute))
	if !errors.Is(err, ErrRebuildInProgress) {
		t.Errorf("a renewed lock was taken over: %v", err)
	}
	// The conflict names when the run really started, not its last renewal.
	if err != nil && !strings.Contains(err.Error(), "at 2026-11-18 10:00:00 UTC") {
		t.Errorf("conflict after a renewal: %v", err)
	}
	if err := c.verifyLock(ctx, l); err != nil {
		t.Errorf("verify after renewal: %v", err)
	}

	// Taken over after expiry: renewing reports the loss and leaves it.
	other, err := c.acquireLock(ctx, "docs", "other", lockT0.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.renewLock(ctx, l, lockT0.Add(2*time.Hour)); !errors.Is(err, errLockLost) {
		t.Errorf("renewing a lost lock: %v", err)
	}
	if err := c.verifyLock(ctx, other); err != nil {
		t.Errorf("the new holder's lock was disturbed: %v", err)
	}
}
