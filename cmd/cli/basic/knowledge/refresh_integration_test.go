//go:build integration

package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// fakeUpstream stands in for a GitHub repository and a web page: files are
// listed with their hashes, fetched with content derived from the hash, and
// the page's text can change or fail.
type fakeUpstream struct {
	t       *testing.T
	dir     string
	files   map[string]string // path -> blob hash
	page    string
	pageErr error
}

func (f *fakeUpstream) install(t *testing.T) {
	origList, origFetch, origCrawl := listGitHubRepo, fetchRepoFile, crawlPage
	t.Cleanup(func() { listGitHubRepo, fetchRepoFile, crawlPage = origList, origFetch, origCrawl })
	listGitHubRepo = func(owner, repo, _, _ string, _ []string, _ string) (processing.RepoListing, error) {
		listing := processing.RepoListing{Branch: "main"}
		for p, sha := range f.files {
			listing.Entries = append(listing.Entries, processing.RepoEntry{
				Path: p, RawURL: "fake://" + p + "@" + sha, SourceID: processing.RepoSourceID(owner+"/"+repo, p), SHA: sha,
			})
		}
		return listing, nil
	}
	fetchRepoFile = func(rawURL, filePath, _ string) (string, func(), error) {
		path := filepath.Join(f.dir, strings.ReplaceAll(filePath, "/", "_"))
		body := fmt.Sprintf("# %s\n\nThe content of %s at %s.\n", filePath, filePath, rawURL)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			return "", nil, err
		}
		return path, func() { _ = os.Remove(path) }, nil
	}
	crawlPage = func(_ context.Context, _ string) (string, *processing.WebMetadata, func(), error) {
		if f.pageErr != nil {
			return "", nil, nil, f.pageErr
		}
		path := filepath.Join(f.dir, "page.md")
		if err := os.WriteFile(path, []byte(f.page), 0o600); err != nil {
			return "", nil, nil, err
		}
		return path, &processing.WebMetadata{Title: "Pricing"}, func() {}, nil
	}
}

// TestIntegrationRefresh walks a base through a check, an upstream change, a
// check, and a refresh where the page cannot be fetched.
func TestIntegrationRefresh(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-refresh-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.DeleteKnowledgeBase(ctx, alias) })

	up := &fakeUpstream{t: t, dir: t.TempDir(),
		files: map[string]string{"docs/a.md": "1", "docs/b.md": "1", "docs/c.md": "1"},
		page:  "# Pricing\n\nThe basic plan costs ten units.\n"}
	up.install(t)

	// Ingest: a repository ingest, a URL source and an uploaded file.
	group, listing, token, err := ListRepo(RepoSpec{Kind: OriginGitHub, Source: "acme/docs", Path: "docs/", Extensions: []string{".md"}}, RepoAuth{})
	if err != nil {
		t.Fatal(err)
	}
	group, err = c.RecordRepoGroup(ctx, alias, group)
	if err != nil {
		t.Fatal(err)
	}
	// Recording the same ingest again (a re-ingest) keeps when the
	// repository was first added.
	firstAdded := "2026-01-02 03:04:05"
	if err := c.updateRecordFields(ctx, recordID(group.Generation, RecordTypeGroup, group.GroupID), map[string]any{"ingested_at": firstAdded}); err != nil {
		t.Fatal(err)
	}
	if again, err := c.RecordRepoGroup(ctx, alias, group); err != nil || again.IngestedAt != firstAdded {
		t.Fatalf("re-recorded group: ingested_at %q (err %v), want %q kept", again.IngestedAt, err, firstAdded)
	}
	for _, e := range listing.Entries {
		if _, err := c.IngestRepoFile(ctx, tika, alias, group, e, token, ""); err != nil {
			t.Fatal(err)
		}
	}
	page, _, _, _ := crawlPage(ctx, "https://example.com/pricing")
	if _, err := c.IngestSource(ctx, tika, IngestOptions{FilePath: page, SourceID: "pricing",
		TargetIndex: alias, Origin: Origin{Kind: OriginURL, Location: "https://example.com/pricing"}}); err != nil {
		t.Fatal(err)
	}
	upload := filepath.Join(up.dir, "notes.md")
	_ = os.WriteFile(upload, []byte("# Notes\n\nUploaded by hand.\n"), 0o600)
	if _, err := c.IngestSource(ctx, tika, IngestOptions{FilePath: upload, SourceID: "notes", TargetIndex: alias}); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	r := &Refresher{Client: c, TikaURL: tika, Owner: "itest"}

	// 1. Nothing changed: everything up to date and verified, the upload skipped.
	rep, err := r.Check(ctx, kb, RefreshScope{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.UpToDate != 4 || rep.Skipped != 1 || rep.Failed != 0 || rep.UpdateAvailable != 0 {
		t.Fatalf("first check: %+v", rep)
	}
	refreshSources(t, c)
	pricing, _ := c.GetSourceMetadata(ctx, alias, "pricing")
	if pricing.CheckResult != CheckUpToDate || pricing.LastVerifiedAt == nil {
		t.Errorf("pricing after an unchanged check: %+v", pricing)
	}

	// 2. Upstream changes: a.md changed, b.md deleted, d.md added, the page rewritten.
	up.files = map[string]string{"docs/a.md": "2", "docs/c.md": "1", "docs/d.md": "1"}
	up.page = "# Pricing\n\nThe basic plan now costs twelve units.\n"
	rep, err = r.Check(ctx, kb, RefreshScope{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.UpdateAvailable != 2 || rep.RemovedUpstream != 1 || rep.AddedUpstream != 1 || rep.UpToDate != 1 {
		t.Fatalf("second check: %+v", rep)
	}
	refreshSources(t, c)
	bases, _ := c.ListIndexes(ctx)
	health, _ := c.SourceHealthByBase(ctx, bases, 30, time.Now())
	if h := health[alias]; h.Worst != HealthUpdateAvailable || h.Counts.UpdateAvailable != 3 {
		t.Errorf("health after the check: %+v", h)
	}
	groups, _ := c.ListRepoGroups(ctx, alias)
	if len(groups) != 1 || groups[0].AddedUpstream != 1 || groups[0].CheckAt == "" {
		t.Errorf("group after the check: %+v", groups)
	}
	chunksBefore, _ := chunksOf(t, c, alias, "pricing")

	// 3. Refresh while the page cannot be fetched.
	up.pageErr = errors.New("HTTP 503 Service Unavailable")
	rep, err = r.Refresh(ctx, kb, RefreshScope{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Updated != 1 || rep.Removed != 1 || rep.Added != 1 || rep.Unchanged != 1 || rep.Failed != 1 || rep.Skipped != 1 {
		t.Fatalf("refresh: %+v", rep)
	}
	if len(rep.Failures) != 1 || rep.Failures[0].Source != "pricing" || !strings.Contains(rep.Failures[0].Error, "503") {
		t.Errorf("failures: %+v", rep.Failures)
	}
	refreshSources(t, c)
	if chunksAfter, _ := chunksOf(t, c, alias, "pricing"); strings.Join(chunksAfter, ",") != strings.Join(chunksBefore, ",") {
		t.Error("the failed page lost its chunks")
	}
	pricing, _ = c.GetSourceMetadata(ctx, alias, "pricing")
	if pricing.CheckResult != CheckUpdateAvailable || !strings.Contains(pricing.CheckError, "503") || pricing.Status != StatusCompleted {
		t.Errorf("pricing after a failed refresh: %+v", pricing)
	}
	if _, err := c.GetSourceMetadata(ctx, alias, "acme/docs/docs/b.md"); !errors.Is(err, ErrSourceNotFound) {
		t.Errorf("b.md should be gone: %v", err)
	}
	if ids, _ := chunksOf(t, c, alias, "acme/docs/docs/b.md"); len(ids) != 0 {
		t.Errorf("b.md's chunks remain: %v", ids)
	}
	a, err := c.GetSourceMetadata(ctx, alias, "acme/docs/docs/a.md")
	if err != nil || a.Origin.Version != "2" || a.CheckResult != "" {
		t.Errorf("a.md after refresh: %+v, %v", a, err)
	}
	if _, err := c.GetSourceMetadata(ctx, alias, "acme/docs/docs/d.md"); err != nil {
		t.Errorf("d.md was not added: %v", err)
	}
	groups, _ = c.ListRepoGroups(ctx, alias)
	if len(groups) != 1 || groups[0].AddedUpstream != 0 {
		t.Errorf("group after refresh: %+v", groups)
	}

	// A source forgotten moments before a check reads as new upstream, not
	// as a source whose record vanished (the listing must not be stale).
	if _, err := c.ForgetSource(ctx, alias, "acme/docs/docs/c.md"); err != nil {
		t.Fatal(err)
	}
	rep, err = r.Check(ctx, kb, RefreshScope{GroupID: group.GroupID})
	if err != nil || rep.AddedUpstream != 1 || rep.Failed != 0 {
		t.Errorf("check right after a forget: %+v, %v", rep, err)
	}

	// 4. Scopes: one source; an upload is refused; an unknown group is not found.
	up.pageErr = nil
	rep, err = r.Refresh(ctx, kb, RefreshScope{SourceID: "pricing"})
	if err != nil || rep.Updated != 1 {
		t.Errorf("refreshing pricing alone: %+v, %v", rep, err)
	}
	if _, err := r.Check(ctx, kb, RefreshScope{SourceID: "notes"}); !errors.Is(err, ErrNotRefreshable) {
		t.Errorf("checking an upload: %v", err)
	}
	if _, err := r.Check(ctx, kb, RefreshScope{GroupID: "nope"}); !errors.Is(err, ErrGroupNotFound) {
		t.Errorf("checking an unknown group: %v", err)
	}
	// A list of sources: the page and one repository file are checked, the
	// upload is skipped, and the repository's own check is left alone.
	before, _ := c.ListRepoGroups(ctx, alias)
	rep, err = r.Check(ctx, kb, RefreshScope{SourceIDs: []string{"pricing", "acme/docs/docs/a.md", "notes", "pricing"}})
	if err != nil || rep.UpToDate+rep.UpdateAvailable+rep.RemovedUpstream != 2 || rep.Skipped != 1 || rep.AddedUpstream != 0 {
		t.Errorf("checking a list of sources: %+v, %v", rep, err)
	}
	if after, _ := c.ListRepoGroups(ctx, alias); len(before) != 1 || len(after) != 1 || !reflect.DeepEqual(before[0], after[0]) {
		t.Errorf("a partial check changed the repository ingest: %+v -> %+v", before, after)
	}
	if _, err := r.Check(ctx, kb, RefreshScope{SourceIDs: []string{"pricing", "nope"}}); !errors.Is(err, ErrSourceNotFound) {
		t.Errorf("checking a list with an unknown source: %v", err)
	}
	if _, err := r.Check(ctx, kb, RefreshScope{SourceIDs: []string{"pricing"}, GroupID: group.GroupID}); !errors.Is(err, ErrScopeAmbiguous) {
		t.Errorf("checking a list and a group: %v", err)
	}

	// 5. One run per base at a time.
	held, err := c.acquireLockFor(ctx, kb, "someone else", LockRefresh, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Check(ctx, kb, RefreshScope{}); !errors.Is(err, ErrRebuildInProgress) || !strings.Contains(err.Error(), "being refreshed") {
		t.Errorf("check during a refresh: %v", err)
	}
	_ = c.releaseLock(ctx, held)
}

// TestIntegrationRefreshTokenLabel: a repository ingest recorded with a token
// label is checked with that token; after the token is removed, its check
// fails naming the label, before the forge is asked anything, and its content
// stays.
func TestIntegrationRefreshTokenLabel(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-tokens-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.DeleteKnowledgeBase(ctx, alias) })

	up := &fakeUpstream{t: t, dir: t.TempDir(), files: map[string]string{"docs/a.md": "1"}}
	up.install(t)
	var tokens []string
	list := listGitHubRepo
	listGitHubRepo = func(owner, repo, branch, path string, exts []string, token string) (processing.RepoListing, error) {
		tokens = append(tokens, token)
		return list(owner, repo, branch, path, exts, token)
	}

	store := NewTokenStore(filepath.Join(t.TempDir(), RepoTokenFile))
	if _, err := store.Put(RepoToken{Label: "acme", Forge: OriginGitHub, Owner: "acme", Token: "tok-acme"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	auth := RepoAuth{Store: store}

	group, listing, token, err := ListRepo(RepoSpec{Kind: OriginGitHub, Source: "acme/docs", Path: "docs/", Extensions: []string{".md"}, TokenLabel: "acme"}, auth)
	if err != nil {
		t.Fatal(err)
	}
	if group, err = c.RecordRepoGroup(ctx, alias, group); err != nil {
		t.Fatal(err)
	}
	for _, e := range listing.Entries {
		if _, err := c.IngestRepoFile(ctx, tika, alias, group, e, token, ""); err != nil {
			t.Fatal(err)
		}
	}
	// A re-ingest without a label keeps the recorded one.
	unlabeled := group
	unlabeled.TokenLabel = ""
	if again, err := c.RecordRepoGroup(ctx, alias, unlabeled); err != nil || again.TokenLabel != "acme" {
		t.Fatalf("re-recorded group: label %q, %v", again.TokenLabel, err)
	}
	refreshSources(t, c)

	r := &Refresher{Client: c, TikaURL: tika, Owner: "itest", Auth: auth}
	rep, err := r.Check(ctx, kb, RefreshScope{})
	if err != nil || rep.Failed != 0 || rep.UpToDate != 1 {
		t.Fatalf("check with the label: %+v, %v", rep, err)
	}
	if tokens[len(tokens)-1] != "tok-acme" {
		t.Errorf("the check listed with %q, want the labeled token", tokens[len(tokens)-1])
	}

	if err := store.Delete("acme"); err != nil {
		t.Fatal(err)
	}
	calls := len(tokens)
	rep, err = r.Check(ctx, kb, RefreshScope{})
	if err != nil || rep.Failed != 1 || len(rep.Failures) != 1 || !strings.Contains(rep.Failures[0].Error, `"acme"`) {
		t.Fatalf("check without the token: %+v, %v", rep, err)
	}
	if len(tokens) != calls {
		t.Error("the forge was asked with the label's token gone")
	}
	refreshSources(t, c)
	if srcs, _ := c.ListSourceMetadata(ctx, alias); len(srcs) != 1 {
		t.Errorf("a failed check changed the sources: %d", len(srcs))
	}
}

// TestIntegrationForgetGroup forgets a repository ingest: its files and the
// ingest go, the base's other sources stay, and a check no longer reads it.
func TestIntegrationForgetGroup(t *testing.T) {
	c := integrationClient(t)
	tika := tikaURL(t)
	ctx := context.Background()
	kb := fmt.Sprintf("itest-forget-group-%d", time.Now().UnixNano())
	alias := FullIndexName(kb)
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.getOrCreateIndex(ctx, alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = c.DeleteKnowledgeBase(ctx, alias) })

	up := &fakeUpstream{t: t, dir: t.TempDir(), files: map[string]string{"docs/a.md": "1", "docs/b.md": "1"}}
	up.install(t)
	group, listing, token, err := ListRepo(RepoSpec{Kind: OriginGitHub, Source: "acme/docs", Path: "docs/", Extensions: []string{".md"}}, RepoAuth{})
	if err != nil {
		t.Fatal(err)
	}
	if group, err = c.RecordRepoGroup(ctx, alias, group); err != nil {
		t.Fatal(err)
	}
	for _, e := range listing.Entries {
		if _, err := c.IngestRepoFile(ctx, tika, alias, group, e, token, ""); err != nil {
			t.Fatal(err)
		}
	}
	upload := filepath.Join(up.dir, "notes.md")
	_ = os.WriteFile(upload, []byte("# Notes\n\nUploaded by hand.\n"), 0o600)
	if _, err := c.IngestSource(ctx, tika, IngestOptions{FilePath: upload, SourceID: "notes", TargetIndex: alias}); err != nil {
		t.Fatal(err)
	}
	refreshSources(t, c)

	res, err := c.ForgetGroup(ctx, alias, group.GroupID)
	if err != nil || res.SourcesRemoved != 2 || res.ChunksRemoved == 0 || res.Repository != group.Origin.Location {
		t.Fatalf("forget: %+v, %v", res, err)
	}
	refreshSources(t, c)
	sources, err := c.ListSourceMetadata(ctx, alias)
	if err != nil || len(sources) != 1 || sources[0].SourceID != "notes" {
		t.Fatalf("sources after forgetting: %+v, %v", sources, err)
	}
	if groups, err := c.ListRepoGroups(ctx, alias); err != nil || len(groups) != 0 {
		t.Fatalf("groups after forgetting: %+v, %v", groups, err)
	}
	if _, err := c.ForgetGroup(ctx, alias, group.GroupID); !errors.Is(err, ErrGroupNotFound) {
		t.Errorf("forgetting again: %v", err)
	}
	// The lock was released: a check runs.
	r := &Refresher{Client: c, TikaURL: tika, Owner: "itest"}
	if _, err := r.Check(ctx, kb, RefreshScope{}); err != nil {
		t.Errorf("check after forgetting: %v", err)
	}
}
