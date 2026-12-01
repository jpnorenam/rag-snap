package config

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/common"
)

// TestPrepareScriptCommandShape pins the command path: prepare-script is the
// parent of the aws and local subcommands, in that order.
func TestPrepareScriptCommandShape(t *testing.T) {
	cmd := PrepareScriptCommand(&common.Context{})
	var names []string
	for _, c := range cmd.Commands() {
		if c.Name() != "help" && c.Name() != "completion" {
			names = append(names, c.Name())
		}
	}
	if strings.Join(names, ",") != "aws,local" {
		t.Fatalf("prepare-script subcommands = %v, want [aws local]", names)
	}
	if cmd.Name() != "prepare-script" {
		t.Errorf("parent command name = %q", cmd.Name())
	}
}

// TestPrepareScriptHelp documents --output on each subcommand.
func TestPrepareScriptHelp(t *testing.T) {
	for _, sub := range []string{"aws", "local"} {
		cmd := PrepareScriptCommand(&common.Context{})
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{sub, "--help"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("%s --help failed: %v", sub, err)
		}
		if !strings.Contains(out.String(), "--output") {
			t.Errorf("%s --help does not document --output:\n%s", sub, out.String())
		}
	}
}

// TestPrepareScriptRequiresOutput rejects a missing --output before any export.
func TestPrepareScriptRequiresOutput(t *testing.T) {
	for _, sub := range []string{"aws", "local"} {
		cmd := PrepareScriptCommand(&common.Context{})
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		cmd.SetArgs([]string{sub})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "output") {
			t.Fatalf("%s: missing --output was not rejected: %v", sub, err)
		}
	}
}

// TestPrepareScriptOldSyntaxIsGone rejects the previous command path.
func TestPrepareScriptOldSyntaxIsGone(t *testing.T) {
	cmd := PrepareScriptCommand(&common.Context{})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"aws", "prepare-script"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("the old 'aws prepare-script' path is still accepted")
	}
}

func TestCheckNotSnapTmp(t *testing.T) {
	for dir, bad := range map[string]bool{"/tmp": true, "/tmp/rag-aws": true, "/var/tmp/x": true, "/home/alice/rag-aws": false, "/tmpfoo": false} {
		if err := checkNotSnapTmp(dir); (err != nil) != bad {
			t.Errorf("%s: %v", dir, err)
		}
	}
}
