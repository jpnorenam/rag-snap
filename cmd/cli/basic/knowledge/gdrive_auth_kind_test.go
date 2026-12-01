package knowledge

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Each connection kind has its own scope and token file, so the publish
// consent never touches the read-only one.
func TestDriveTokenKinds(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SNAP_USER_DATA", dir)

	if DriveReadOnly.scope() == DrivePublish.scope() || DriveReadOnly.tokenFile() == DrivePublish.tokenFile() {
		t.Fatal("the two kinds share a scope or a token file")
	}
	read := &DriveToken{AccessToken: "r", RefreshToken: "rr", ExpiresAt: time.Now().Add(time.Hour)}
	pub := &DriveToken{AccessToken: "p", RefreshToken: "pr", ExpiresAt: time.Now().Add(time.Hour)}
	if err := SaveDriveTokenFor(DriveReadOnly, read); err != nil {
		t.Fatal(err)
	}
	if err := SaveDriveTokenFor(DrivePublish, pub); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gdrive-token.json", "gdrive-publish-token.json"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", name, fi.Mode().Perm())
		}
	}
	if got, _ := loadCachedDriveToken(DrivePublish); got == nil || got.AccessToken != "p" {
		t.Errorf("publish token = %+v", got)
	}

	// Disconnecting publishing leaves the read-only connection.
	if err := DeleteDriveTokenFor(DrivePublish); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadCachedDriveToken(DrivePublish); got != nil {
		t.Errorf("publish token still loads after delete: %+v", got)
	}
	if got, _ := loadCachedDriveToken(DriveReadOnly); got == nil || got.AccessToken != "r" {
		t.Errorf("read-only token after deleting the publish one = %+v", got)
	}
}

// The consent URL asks for the kind's scope only.
func TestDriveFlowScope(t *testing.T) {
	for kind, want := range map[DriveTokenKind]string{DriveReadOnly: driveScope, DrivePublish: drivePublishScope} {
		flow, err := startDriveOAuthFlow("id", "secret", kind)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(flow.ConsentURL())
		flow.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got := u.Query().Get("scope"); got != want {
			t.Errorf("kind %d asks for scope %q, want %q", kind, got, want)
		}
		if u.Query().Get("client_secret") != "" {
			t.Error("the consent URL carries the client secret")
		}
	}
}
