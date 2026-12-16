// Package paths resolves where rag-cli keeps daemon state, inside and outside a snap.
package paths

import (
	"os"

	"github.com/canonical/go-snapctl/env"
)

// EnvStateDir names the environment variable that overrides the state directory.
// It exists for runtimes without snapd, such as the OCI image, where $SNAP_COMMON
// is not set and the temp-dir fallback is not a persistent volume.
const EnvStateDir = "RAG_STATE_DIR"

// StateDir returns the directory for daemon-owned state (the API socket, the
// localhost token, the prompt and chat stores): $RAG_STATE_DIR when set, else
// $SNAP_COMMON, else the system temp dir (local development and tests). The daemon
// and the CLI's daemon client both resolve through it, so they agree on the socket.
func StateDir() string {
	if dir := os.Getenv(EnvStateDir); dir != "" {
		return dir
	}
	if dir := env.SnapCommon(); dir != "" {
		return dir
	}
	return os.TempDir()
}
