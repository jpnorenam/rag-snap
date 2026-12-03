package basic

import (
	"strings"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

func TestPrintRefreshReportCheck(t *testing.T) {
	out := captureStdout(t, func() {
		printRefreshReport(&knowledge.RefreshReport{Action: knowledge.LockCheck, Base: "docs",
			UpToDate: 14, UpdateAvailable: 2, RemovedUpstream: 1, AddedUpstream: 1, Skipped: 3})
	})
	for _, want := range []string{
		"Checked 'docs': 14 up to date, 2 update available, 1 removed upstream, 1 new file upstream, 3 skipped (uploaded files).",
		"Run 'knowledge refresh docs' to update.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	quiet := captureStdout(t, func() {
		printRefreshReport(&knowledge.RefreshReport{Action: knowledge.LockCheck, Base: "docs", UpToDate: 3})
	})
	if strings.Contains(quiet, "Run 'knowledge refresh") {
		t.Errorf("refresh suggested when nothing changed:\n%s", quiet)
	}
}

func TestPrintRefreshReportRefreshWithFailures(t *testing.T) {
	rep := &knowledge.RefreshReport{Action: knowledge.LockRefresh, Base: "docs", Updated: 2, Added: 1, Removed: 1, Unchanged: 14,
		Failed: 2, Failures: []knowledge.RefreshFailure{
			{Source: "pricing-page", Error: "HTTP 503"},
			{Group: "5d41402abc4b2a76", Error: "listing repository files: 404"},
		}}
	out := captureStdout(t, func() { printRefreshReport(rep) })
	for _, want := range []string{
		"Refreshed 'docs': 2 updated, 1 added, 1 removed, 14 unchanged, 2 failed.",
		"  failed pricing-page: HTTP 503",
		"  failed repository ingest 5d41402abc4b2a76: listing repository files: 404",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if err := reportError(rep); err == nil || !strings.Contains(err.Error(), "2 source(s) or repository ingest(s) could not be refreshed") {
		t.Errorf("reportError = %v", err)
	}
	if err := reportError(&knowledge.RefreshReport{Action: knowledge.LockCheck}); err != nil {
		t.Errorf("no failures: %v", err)
	}
	none := captureStdout(t, func() { printRefreshReport(&knowledge.RefreshReport{Action: knowledge.LockRefresh, Base: "docs"}) })
	if !strings.Contains(none, "Refreshed 'docs': nothing to do.") {
		t.Errorf("empty refresh: %s", none)
	}
}

func TestPrintRepoIngestsAndCheckText(t *testing.T) {
	out := captureStdout(t, func() {
		printRepoIngests("docs", []repoIngestRow{
			{ID: "5d41402abc4b2a76", Repository: "canonical/lxd", Branch: "main", PathFilter: "doc/", Extensions: []string{".md", ".rst"},
				Files: 120, CheckedAt: "2026-11-24 09:12:03", AddedUpstream: 3},
			{ID: "aa", Repository: "acme/docs", Branch: "main", Files: 2, Token: "acme"},
		})
	})
	for _, want := range []string{"5d41402abc4b2a76", "canonical/lxd", ".md,.rst", "2026-11-24 09:12:03 (3 new files upstream)", "never", "default", "acme"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	empty := captureStdout(t, func() { printRepoIngests("notes", nil) })
	if !strings.Contains(empty, "'notes' has no repository ingests.") {
		t.Errorf("empty: %s", empty)
	}
	for in, want := range map[[2]string]string{
		{"", ""}:                                     "-",
		{knowledge.CheckUpToDate, ""}:                "up to date",
		{knowledge.CheckUpdateAvailable, ""}:         "update available",
		{knowledge.CheckRemovedUpstream, ""}:         "removed upstream",
		{knowledge.CheckUpdateAvailable, "HTTP 503"}: "check failed",
	} {
		if got := checkText(in[0], in[1]); got != want {
			t.Errorf("checkText(%q, %q) = %q, want %q", in[0], in[1], got, want)
		}
	}
}

func TestPrintSourceRecordLastCheck(t *testing.T) {
	out := captureStdout(t, func() {
		printSourceRecord("docs", sourceRecordView{SourceID: "pricing-page", OriginKind: "url",
			CheckResult: knowledge.CheckUpdateAvailable, CheckAt: "2026-11-24 09:12:03", CheckError: "HTTP 503"})
	})
	if !strings.Contains(out, "Check result:   update available at 2026-11-24 09:12:03 (the last attempt failed: HTTP 503)") {
		t.Errorf("output:\n%s", out)
	}
}

func TestRefreshFlagsAreExclusive(t *testing.T) {
	kc := &knowledgeCommand{}
	for _, action := range []string{knowledge.LockCheck, knowledge.LockRefresh} {
		c := kc.refreshLikeCommand(action)
		c.SetArgs([]string{"docs", "--source", "a", "--group", "b"})
		c.SilenceUsage, c.SilenceErrors = true, true
		if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "none of the others can be") {
			t.Errorf("%s with --source and --group: %v", action, err)
		}
		c = kc.refreshLikeCommand(action)
		c.SetArgs([]string{})
		c.SilenceUsage, c.SilenceErrors = true, true
		if err := c.Execute(); err == nil {
			t.Errorf("%s without a base succeeded", action)
		}
	}
}
