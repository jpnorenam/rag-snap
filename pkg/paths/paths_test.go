package paths

import (
	"os"
	"testing"
)

func TestStateDirPrecedence(t *testing.T) {
	tests := []struct {
		name, stateDir, snapCommon, want string
	}{
		{"override wins", "/var/lib/rag-cli", "/var/snap/rag-cli/common", "/var/lib/rag-cli"},
		{"snap common", "", "/var/snap/rag-cli/common", "/var/snap/rag-cli/common"},
		{"temp dir fallback", "", "", os.TempDir()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvStateDir, tc.stateDir)
			t.Setenv("SNAP_COMMON", tc.snapCommon)
			if got := StateDir(); got != tc.want {
				t.Errorf("StateDir() = %q, want %q", got, tc.want)
			}
		})
	}
}
