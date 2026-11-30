package chat

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

func fakeStatuses(calls *int) knowledge.StatusFetcher {
	return func(context.Context) ([]knowledge.BaseStatus, error) {
		*calls++
		return []knowledge.BaseStatus{
			{Name: "docs", Health: &knowledge.BaseHealth{Counts: knowledge.HealthCounts{Fresh: 12, Stale: 2}}},
			{Name: "fine", Health: &knowledge.BaseHealth{Counts: knowledge.HealthCounts{Fresh: 3, Aging: 1}}},
		}, nil
	}
}

// The direct session holds index names; the warning names the base.
func TestSessionWarnsAboutActiveBases(t *testing.T) {
	calls := 0
	var out bytes.Buffer
	s := &Session{
		ActiveIndexes: []string{knowledge.FullIndexName("fine"), knowledge.FullIndexName("docs")},
		Statuses:      fakeStatuses(&calls),
		WarnOut:       &out,
	}
	s.warnAboutBases()
	want := "Warning: knowledge base 'docs': 2 of 14 sources stale; review them with 'knowledge list docs --sources'\n"
	if out.String() != want {
		t.Errorf("printed %q, want %q", out.String(), want)
	}

	// Resuming a chat restores its bases and warns about them.
	out.Reset()
	setActiveBaseNames(s, []string{"docs"})
	s.warnAboutBases()
	if !strings.Contains(out.String(), "'docs'") || calls != 2 {
		t.Errorf("after resume: %d listings, printed %q", calls, out.String())
	}
}

// A /search over kapa.ai groups only reads no base listing.
func TestSearchKapaOnlyReadsNoListing(t *testing.T) {
	calls := 0
	var out bytes.Buffer
	kapa := knowledge.NewKapaClientAt(stubKapa(t, "never"), "proj", "key")
	session := &Session{KapaClient: kapa, ActiveKapaGroups: []string{"g-maas"}, Statuses: fakeStatuses(&calls), WarnOut: &out}
	captureStdout(t, func() { handleSearch("commission servers", session) })
	if calls != 0 || out.Len() != 0 {
		t.Errorf("%d listings, printed %q", calls, out.String())
	}
}

// fakeDaemon serves body as the knowledge listing on a unix socket, or fails
// every request when body is empty.
func fakeDaemon(t *testing.T, body string) *apiclient.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "rw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body == "" || r.URL.Path != "/1.0/knowledge" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"type":"error","error_code":500,"error":"down"}`))
			return
		}
		_, _ = w.Write([]byte(`{"type":"sync","status_code":200,"status":"Success","metadata":` + body + `}`))
	}))
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return apiclient.New(sock)
}

func TestRemoteWarn(t *testing.T) {
	dc := fakeDaemon(t, `[
		{"name":"docs","source_health":{"review_interval_days":30,"interval_overridden":false,"counts":{"fresh":3,"aging":0,"stale":0,"update_available":1,"error":0}}},
		{"name":"commercial","subscription":{"state":"failed","synced_at":"2026-11-20 09:00:00"}},
		{"name":"fine","source_health":{"review_interval_days":30,"interval_overridden":false,"counts":{"fresh":3,"aging":1,"stale":0,"update_available":0,"error":0}}}
	]`)
	var out bytes.Buffer
	remoteWarn(context.Background(), &out, dc, []string{"fine", "commercial", "docs"})
	want := "Warning: the last sync of knowledge base 'commercial' failed; results come from the version synced on 20 Nov 2026\n" +
		"Warning: knowledge base 'docs': 1 of 4 sources with an update available; review them with 'knowledge list docs --sources'\n"
	if out.String() != want {
		t.Errorf("printed\n%q\nwant\n%q", out.String(), want)
	}

	out.Reset()
	remoteWarn(context.Background(), &out, fakeDaemon(t, ""), []string{"docs"})
	if out.Len() != 0 {
		t.Errorf("an unreadable listing printed %q", out.String())
	}
}
