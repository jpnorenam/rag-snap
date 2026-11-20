package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

func TestSubscriptionErrorStatus(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{fmt.Errorf("%w: docs", knowledge.ErrSubscriptionNotFound), http.StatusNotFound},
		{fmt.Errorf("%w: no archive named 'x' in f", knowledge.ErrArchiveMissing), http.StatusNotFound},
		{&knowledge.NameTakenError{Name: "docs", By: "a knowledge base"}, http.StatusConflict},
		{&knowledge.SubscribedError{KB: "docs"}, http.StatusConflict},
		{fmt.Errorf("'docs' is already syncing: %w", &knowledge.LockError{KB: "docs"}), http.StatusConflict},
		{errDriveNotConnected, http.StatusPreconditionFailed},
		{errors.New("listing the Drive folder of 'docs': Drive API returned HTTP 404: gone"), http.StatusNotFound},
		{errors.New("listing the Drive folder: Drive API returned HTTP 403: denied"), http.StatusForbidden},
		{errors.New("downloading: Drive returned HTTP 500 for \"x\": oops"), http.StatusBadGateway},
		{errors.New("boom"), http.StatusInternalServerError},
	}
	for _, tc := range cases {
		if got, _ := subscriptionErrorStatus(tc.err); got != tc.want {
			t.Errorf("%v: status %d, want %d", tc.err, got, tc.want)
		}
	}
	// A Drive access error gets resolve's actionable message.
	if _, msg := subscriptionErrorStatus(errors.New("Drive API returned HTTP 404: x")); !strings.Contains(msg, "not found in Google Drive") {
		t.Errorf("message = %q", msg)
	}
}

// TestSubscriptionRequestValidation checks bad requests are refused before
// Drive or OpenSearch is touched, and that a daemon with no Drive connection
// answers 412 as resolve does.
func TestSubscriptionRequestValidation(t *testing.T) {
	sock, _ := startTestServer(t, map[string]string{backendOpenSearch: "http://127.0.0.1:1"})
	client := dialSocket(sock)
	folder := "https://drive.google.com/drive/folders/abc123"

	cases := []struct {
		name, method, path, body string
		want                     int
		wantMsg                  string
	}{
		{"add without archive", http.MethodPost, "/1.0/knowledge-subscriptions", `{"url":"` + folder + `"}`, http.StatusBadRequest, "url and archive are required"},
		{"add with a bad body", http.MethodPost, "/1.0/knowledge-subscriptions", `{`, http.StatusBadRequest, "invalid request body"},
		{"add with a file URL", http.MethodPost, "/1.0/knowledge-subscriptions", `{"url":"https://drive.google.com/file/d/xyz/view","archive":"a-export.tar.gz"}`, http.StatusBadRequest, "must be a Drive folder"},
		{"add with a non-Drive URL", http.MethodPost, "/1.0/knowledge-subscriptions", `{"url":"https://example.com/","archive":"a-export.tar.gz"}`, http.StatusBadRequest, ""},
		{"add without Drive", http.MethodPost, "/1.0/knowledge-subscriptions", `{"url":"` + folder + `","archive":"a-export.tar.gz"}`, http.StatusPreconditionFailed, "not connected to Google Drive"},
		{"check without Drive", http.MethodPost, "/1.0/knowledge-subscriptions/check", ``, http.StatusPreconditionFailed, "not connected to Google Drive"},
		{"sync without Drive", http.MethodPost, "/1.0/knowledge-subscriptions/docs/sync", `{"force":true}`, http.StatusPreconditionFailed, "not connected to Google Drive"},
		{"sync with a bad body", http.MethodPost, "/1.0/knowledge-subscriptions/docs/sync", `{`, http.StatusBadRequest, "invalid request body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, _ := http.NewRequest(tc.method, "http://unix"+tc.path, bytes.NewReader([]byte(tc.body)))
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.want || !strings.Contains(string(body), tc.wantMsg) {
				t.Errorf("status %d, body %s; want %d mentioning %q", resp.StatusCode, body, tc.want, tc.wantMsg)
			}
		})
	}
}
