package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/pkg/storage"
)

// gdriveTestServer is a Server with dummy Drive client credentials and its
// token files in a temp directory.
func gdriveTestServer(t *testing.T) (s *Server, tokenDir string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("SNAP_USER_DATA", dir)
	cfgPath := filepath.Join(dir, "config")
	if err := os.WriteFile(cfgPath, []byte("gdrive.client.id=test-id\ngdrive.client.secret=test-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := storage.NewFileConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return &Server{ctx: &common.Context{Config: cfg}}, dir
}

func consentScope(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env struct {
		Metadata gdriveConnectView `json:"metadata"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body)
	}
	u, err := url.Parse(env.Metadata.ConsentURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("scope")
}

// The publish flow and the read-only flow each have their own slot: starting
// one never supersedes the other, and each asks for its own scope.
func TestGdrivePublishFlowIsSeparate(t *testing.T) {
	s, _ := gdriveTestServer(t)

	rec := httptest.NewRecorder()
	s.handleGdrivePublishConnect(rec, httptest.NewRequest(http.MethodPost, "/", http.NoBody))
	if got := consentScope(t, rec); got != "https://www.googleapis.com/auth/drive.file" {
		t.Errorf("publish connect asks for %q", got)
	}
	s.gdriveMu.Lock()
	publishFlow := s.gdrivePublish.flow
	s.gdriveMu.Unlock()

	rec = httptest.NewRecorder()
	s.handleGdriveConnect(rec, httptest.NewRequest(http.MethodPost, "/", http.NoBody))
	if got := consentScope(t, rec); got != "https://www.googleapis.com/auth/drive.readonly" {
		t.Errorf("read-only connect asks for %q", got)
	}

	s.gdriveMu.Lock()
	if s.gdrivePublish.flow != publishFlow || !s.gdrivePublish.pending || !s.gdrive.pending {
		t.Errorf("starting the read-only flow disturbed the publish one (same flow %v, pending %v/%v)",
			s.gdrivePublish.flow == publishFlow, s.gdrivePublish.pending, s.gdrive.pending)
	}
	readFlow := s.gdrive.flow
	s.gdriveMu.Unlock()

	// Each flow stores its own token when it completes.
	tok := &knowledge.DriveToken{AccessToken: "p", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)}
	s.finishGdriveFlow(publishFlow, knowledge.DrivePublish, tok, nil)
	s.gdriveMu.Lock()
	stillPending := s.gdrive.pending
	s.gdriveMu.Unlock()
	if !stillPending {
		t.Error("finishing the publish flow ended the read-only one")
	}
	publishFlow.Close()
	readFlow.Close()
}

// Disconnecting publishing deletes only the publish token.
func TestGdrivePublishDisconnect(t *testing.T) {
	s, dir := gdriveTestServer(t)
	tok := &knowledge.DriveToken{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)}
	for _, kind := range []knowledge.DriveTokenKind{knowledge.DriveReadOnly, knowledge.DrivePublish} {
		if err := knowledge.SaveDriveTokenFor(kind, tok); err != nil {
			t.Fatal(err)
		}
	}
	rec := httptest.NewRecorder()
	s.handleGdrivePublishDisconnect(rec, httptest.NewRequest(http.MethodPost, "/", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(dir, "gdrive-publish-token.json")); !os.IsNotExist(err) {
		t.Errorf("publish token still there: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "gdrive-token.json")); err != nil {
		t.Errorf("read-only token removed: %v", err)
	}
}

// Without client credentials, publish connect is refused like connect.
func TestGdrivePublishConnectNotConfigured(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SNAP_USER_DATA", dir)
	t.Setenv("GOOGLE_DRIVE_CLIENT_ID", "")
	t.Setenv("GOOGLE_DRIVE_CLIENT_SECRET", "")
	cfgPath := filepath.Join(dir, "config")
	_ = os.WriteFile(cfgPath, nil, 0o600)
	cfg, _ := storage.NewFileConfig(cfgPath)
	s := &Server{ctx: &common.Context{Config: cfg}}
	rec := httptest.NewRecorder()
	s.handleGdrivePublishConnect(rec, httptest.NewRequest(http.MethodPost, "/", http.NoBody))
	if rec.Code != http.StatusPreconditionFailed {
		t.Errorf("unconfigured publish connect: %d", rec.Code)
	}
}
