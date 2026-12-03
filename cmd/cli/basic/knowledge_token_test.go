package basic

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/common"
)

// runToken runs `knowledge token <args>` in direct mode against a temp user
// store, with stdin as given, and returns its output.
func runToken(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	kc := &knowledgeCommand{Context: &common.Context{Debug: true}} // Debug: never the daemon
	c := kc.tokenCommand()
	var out bytes.Buffer
	c.SetIn(strings.NewReader(stdin))
	c.SetOut(&out)
	c.SetErr(&out)
	c.SetArgs(args)
	c.SilenceUsage, c.SilenceErrors = true, true
	err := c.Execute()
	return out.String(), err
}

func TestTokenCommandLocal(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("SNAP_USER_COMMON", dir)

	out, err := runToken(t, "ghp_secretWXYZ\n", "add", "canonical", "--github", "--owner", "canonical")
	if err != nil || !strings.Contains(out, "Stored token 'canonical' (…WXYZ)") || !strings.Contains(out, "github.com (owner canonical)") ||
		strings.Contains(out, "secret") {
		t.Fatalf("add: %v\n%s", err, out)
	}
	if _, err := runToken(t, "gt-tok\n", "add", "work", "--gitea", "https://git.example.com/"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "repo-tokens.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("store: %v, %v", fi, err)
	}

	out, err = runToken(t, "", "list")
	if err != nil || strings.Contains(out, "secret") || strings.Contains(out, "gt-tok") ||
		!strings.Contains(out, "…WXYZ") || !strings.Contains(out, "git.example.com") {
		t.Fatalf("list: %v\n%s", err, out)
	}

	for name, args := range map[string][]string{
		"no forge":     {"add", "x"},
		"both forges":  {"add", "x", "--github", "--gitea", "h"},
		"bad label":    {"add", "Bad", "--github"},
		"token as arg": {"add", "x", "y", "--github"},
	} {
		if _, err := runToken(t, "tok\n", args...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := runToken(t, "", "add", "empty", "--github"); err == nil || !strings.Contains(err.Error(), "no token given") {
		t.Errorf("empty stdin: %v", err)
	}

	for name, args := range map[string][]string{
		"label and clear": {"assign", "docs", "g1", "canonical", "--clear"},
		"neither":         {"assign", "docs", "g1"},
	} {
		if _, err := runToken(t, "", args...); err == nil {
			t.Errorf("assign %s: accepted", name)
		}
	}

	if out, err := runToken(t, "", "remove", "work"); err != nil || !strings.Contains(out, "Removed token 'work'") {
		t.Fatalf("remove: %v\n%s", err, out)
	}
	if _, err := runToken(t, "", "remove", "work"); err == nil {
		t.Error("removing twice succeeded")
	}
	if out, _ := runToken(t, "", "list"); strings.Contains(out, "work") || !strings.Contains(out, "canonical") {
		t.Errorf("list after remove:\n%s", out)
	}
}
