package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/pkg/storage"
)

// On a read-only store, `set` fails with the store's reason at both layers, and
// does so before the root check: retrying with sudo would not help.
func TestSetRefusedOnReadOnlyStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"config": {"package": {"chat": {"http": {"port": "8324"}}}}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	t.Setenv(storage.EnvConfigFile, path)

	for _, pkg := range []bool{false, true} {
		cmd := setCommand{Context: &common.Context{Config: storage.NewConfig()}, packageConfig: pkg}
		err := cmd.run(nil, []string{"chat.http.port=9000"})
		if err == nil || !strings.Contains(err.Error(), "managed externally") {
			t.Errorf("package=%v: error = %v, want the read-only error", pkg, err)
		}
		if errors.Is(err, common.ErrPermissionDenied) {
			t.Errorf("package=%v: got the root check instead of the read-only reason", pkg)
		}
	}
}
