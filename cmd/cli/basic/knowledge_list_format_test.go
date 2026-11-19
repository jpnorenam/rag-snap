package basic

import (
	"io"
	"os"
	"strings"
	"testing"
)

// TestPrintBaseListMarksState checks the knowledge base table that both the
// direct and the daemon-mode list print: legacy and read-only bases are marked
// after their name, and the legacy note appears only when there is one.
func TestPrintBaseListMarksState(t *testing.T) {
	capture := func(rows []baseListRow) string {
		r, w, _ := os.Pipe()
		stdout := os.Stdout
		os.Stdout = w
		printBaseList(rows)
		w.Close()
		os.Stdout = stdout
		out, _ := io.ReadAll(r)
		return string(out)
	}

	out := capture([]baseListRow{
		{Name: "lxd", Health: "yellow", Status: "open", Docs: "3559", Size: "41.4mb", Legacy: true},
		{Name: "partner", Health: "green", Status: "open", Docs: "12", Size: "1mb", ReadOnly: true},
		{Name: "docs", Health: "green", Status: "open", Docs: "40", Size: "2mb"},
	})
	for _, want := range []string{"lxd (legacy)", "partner (read-only)", "1 legacy base(s) were created before v1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "docs (") {
		t.Errorf("a writable v1 base is marked:\n%s", out)
	}

	out = capture([]baseListRow{{Name: "docs", Health: "green", Status: "open", Docs: "40", Size: "2mb"}})
	if strings.Contains(out, "legacy") {
		t.Errorf("legacy note printed without legacy bases:\n%s", out)
	}
}
