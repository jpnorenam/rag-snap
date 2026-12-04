package knowledge

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// Errors a check or refresh is refused with before anything runs.
var (
	// ErrNotRefreshable: the source was uploaded, so there is no origin to
	// read again.
	ErrNotRefreshable = errors.New("uploaded files cannot be refreshed: re-ingest the file, or mark it as still right with 'knowledge verify'")
	// ErrGroupNotFound: no repository ingest with that ID in the base.
	ErrGroupNotFound = errors.New("repository ingest not found")
	// ErrScopeAmbiguous: a scope named more than one of a source, a list of
	// sources and an ingest.
	ErrScopeAmbiguous = errors.New("give a source, a list of sources or a repository ingest, not more than one")
)

// crawlPage fetches and extracts a page as URL ingest does; replaceable in
// tests.
var crawlPage = processing.CrawlURL

// lockRenewEvery is how often a long check, refresh or publish renews its
// base lock; a variable so tests can shorten it.
var lockRenewEvery = 5 * time.Minute

// RefreshScope selects what a check or refresh covers: one source, a list of
// sources (SourceIDs: the refreshable ones among them; uploaded files are
// skipped), one repository ingest (GroupID), or, when all are empty, every
// refreshable source of the base.
type RefreshScope struct {
	SourceID  string   `json:"source,omitempty"`
	SourceIDs []string `json:"sources,omitempty"`
	GroupID   string   `json:"group,omitempty"`
}

// RefreshFailure is one source or repository ingest that could not be
// checked or refreshed. The source or ingest kept its content.
type RefreshFailure struct {
	Source string `json:"source,omitempty"`
	Group  string `json:"group,omitempty"`
	Error  string `json:"error"`
}

// RefreshReport is what a check or refresh did. A check fills UpToDate,
// UpdateAvailable, RemovedUpstream and AddedUpstream; a refresh fills
// Updated, Added, Removed and Unchanged. Both count Skipped (uploaded files)
// and Failed (listed in Failures).
type RefreshReport struct {
	Action string `json:"action"` // "check" or "refresh"
	Base   string `json:"base"`

	UpToDate        int `json:"up_to_date,omitempty"`
	UpdateAvailable int `json:"update_available,omitempty"`
	RemovedUpstream int `json:"removed_upstream,omitempty"`
	AddedUpstream   int `json:"added_upstream,omitempty"`

	Updated   int `json:"updated,omitempty"`
	Added     int `json:"added,omitempty"`
	Removed   int `json:"removed,omitempty"`
	Unchanged int `json:"unchanged,omitempty"`

	Skipped  int              `json:"skipped"`
	Failed   int              `json:"failed"`
	Failures []RefreshFailure `json:"failures,omitempty"`
}

func (r *RefreshReport) fail(source, group string, err error) {
	r.Failed++
	r.Failures = append(r.Failures, RefreshFailure{Source: source, Group: group, Error: err.Error()})
}

// Refresher checks and refreshes URL sources and repository ingests against
// their origin. The CLI's direct mode and ragd both use it.
type Refresher struct {
	Client  *OpenSearchClient
	TikaURL string
	// Owner names this process in the base lock (see processOwner).
	Owner string
	// Progress, when set, is called as sources are done; total can grow as
	// repository listings reveal new files.
	Progress func(done, total int)
	// Now returns the current time; time.Now when nil.
	Now func() time.Time
	// Auth chooses each repository ingest's token from its label (see
	// RepoAuth); the zero value reads every repository without a token.
	Auth RepoAuth

	refresh   bool
	lock      *baseLock
	lastRenew time.Time
	done      int
	total     int
}

func (r *Refresher) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Check compares the scope's sources with their origin and records the
// results, changing no content.
func (r *Refresher) Check(ctx context.Context, base string, scope RefreshScope) (*RefreshReport, error) {
	p, err := r.Begin(ctx, base, scope, LockCheck)
	if err != nil {
		return nil, err
	}
	return p.Run(ctx)
}

// Refresh re-ingests what changed in the scope, adds files new to a
// repository selection and forgets files gone from it.
func (r *Refresher) Refresh(ctx context.Context, base string, scope RefreshScope) (*RefreshReport, error) {
	p, err := r.Begin(ctx, base, scope, LockRefresh)
	if err != nil {
		return nil, err
	}
	return p.Run(ctx)
}

// PendingRefresh is a check or refresh that passed its checks and holds the
// base lock: Run it, or Release it if it will not run.
type PendingRefresh struct {
	r      *Refresher
	base   string
	index  string
	action string
	plan   *plan
	lock   *baseLock
}

// Begin checks that the scope can be checked or refreshed (action LockCheck
// or LockRefresh), resolves it and takes the base lock, so every refusal
// (unknown base, source or ingest; uploaded source; read-only or legacy
// base; a run already going) is returned before any work starts.
func (r *Refresher) Begin(ctx context.Context, base string, scope RefreshScope, action string) (*PendingRefresh, error) {
	if action != LockCheck && action != LockRefresh {
		return nil, fmt.Errorf("unknown action %q", action)
	}
	set := 0
	for _, given := range []bool{scope.SourceID != "", len(scope.SourceIDs) > 0, scope.GroupID != ""} {
		if given {
			set++
		}
	}
	if set > 1 {
		return nil, ErrScopeAmbiguous
	}
	index := FullIndexName(base)
	c := r.Client
	if exists, err := c.IndexExists(ctx, index); err != nil {
		return nil, err
	} else if !exists {
		return nil, fmt.Errorf("%w: %s", ErrKnowledgeBaseNotFound, base)
	}
	if err := c.RefuseLegacy(ctx, index); err != nil {
		return nil, err
	}
	if err := c.CheckWritable(ctx, index); err != nil {
		return nil, err
	}
	if err := c.EnsureCheckMapping(ctx); err != nil {
		return nil, err
	}
	owner := r.Owner
	if owner == "" {
		owner = processOwner()
	}
	lock, err := c.acquireLockFor(ctx, base, owner, action, r.now())
	if err != nil {
		return nil, err
	}
	// Planned under the lock: an import or sync finishing before it would
	// otherwise leave the plan naming a generation that is gone.
	p, err := r.plan(ctx, index, scope)
	if err != nil {
		_ = c.releaseLock(context.WithoutCancel(ctx), lock)
		return nil, err
	}
	return &PendingRefresh{r: r, base: base, index: index, action: action, plan: p, lock: lock}, nil
}

// Base is the knowledge base the run covers.
func (p *PendingRefresh) Base() string { return p.base }

// Action is LockCheck or LockRefresh.
func (p *PendingRefresh) Action() string { return p.action }

// Release gives up the lock of a run that will not start.
func (p *PendingRefresh) Release() {
	_ = p.r.Client.releaseLock(context.Background(), p.lock)
}

// Run checks or refreshes, then releases the lock. On cancellation or a lost
// lock it stops and returns what it did so far with the error.
func (p *PendingRefresh) Run(ctx context.Context) (*RefreshReport, error) {
	r, c := p.r, p.r.Client
	defer func() { _ = c.releaseLock(context.WithoutCancel(ctx), p.lock) }()
	r.refresh = p.action == LockRefresh
	r.lock, r.lastRenew = p.lock, r.now()

	report := &RefreshReport{Action: p.action, Base: p.base, Skipped: p.plan.skipped}
	r.done, r.total = 0, len(p.plan.urls)
	for _, g := range p.plan.groups {
		r.total += len(g.sources)
	}
	r.progress(0)

	for _, src := range p.plan.urls {
		if err := r.between(ctx); err != nil {
			return report, err
		}
		r.urlSource(ctx, p.index, src, report)
		r.progress(1)
	}
	for _, g := range p.plan.groups {
		if err := r.between(ctx); err != nil {
			return report, err
		}
		if err := r.repoGroup(ctx, p.index, g, report); err != nil {
			return report, err
		}
	}
	return report, nil
}

// plan is what a run covers: URL sources, and repository groups each with
// its existing sources (all of them, or one for a single-source scope).
type plan struct {
	urls    []SourceMetadata
	groups  []groupPlan
	skipped int
}

type groupPlan struct {
	group   RepoGroup
	sources []SourceMetadata
	// partial is set when the scope names some of the group's files: just
	// those files are compared (nothing counts as added), and the group's
	// own check fields are left alone.
	partial bool
}

// plan resolves the scope into the sources to compare.
func (r *Refresher) plan(ctx context.Context, index string, scope RefreshScope) (*plan, error) {
	c := r.Client
	// Records are listed by search, which lags writes: a source forgotten or
	// ingested moments ago would be planned from a stale listing.
	if err := c.refresh(ctx, sourcesIndexName); err != nil {
		return nil, fmt.Errorf("refreshing the sources index: %w", err)
	}
	sources, err := c.ListSourceMetadata(ctx, index)
	if err != nil {
		return nil, fmt.Errorf("listing sources: %w", err)
	}
	groups, err := c.ListRepoGroups(ctx, index)
	if err != nil {
		return nil, fmt.Errorf("listing repository ingests: %w", err)
	}
	groupByID := map[string]RepoGroup{}
	for _, g := range groups {
		groupByID[g.GroupID] = g
	}

	p := &plan{}
	switch {
	case scope.SourceID != "":
		var src *SourceMetadata
		for i := range sources {
			if sources[i].SourceID == scope.SourceID {
				src = &sources[i]
			}
		}
		if src == nil {
			return nil, fmt.Errorf("%w: '%s'", ErrSourceNotFound, scope.SourceID)
		}
		switch src.Origin.Kind {
		case OriginURL:
			p.urls = append(p.urls, *src)
		case OriginGitHub, OriginGitea:
			g, ok := groupByID[src.Origin.GroupID]
			if !ok {
				return nil, fmt.Errorf("%w: the repository ingest of '%s' (%s) is not recorded", ErrGroupNotFound, src.SourceID, src.Origin.GroupID)
			}
			p.groups = append(p.groups, groupPlan{group: g, sources: []SourceMetadata{*src}, partial: true})
		default:
			return nil, ErrNotRefreshable
		}

	case len(scope.SourceIDs) > 0:
		byID := map[string]SourceMetadata{}
		for _, s := range sources {
			byID[s.SourceID] = s
		}
		// The named files of each repository ingest, in the order first named.
		partOf := map[string]int{}
		seen := map[string]bool{}
		for _, id := range scope.SourceIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			src, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("%w: '%s'", ErrSourceNotFound, id)
			}
			switch src.Origin.Kind {
			case OriginURL:
				p.urls = append(p.urls, src)
			case OriginGitHub, OriginGitea:
				g, ok := groupByID[src.Origin.GroupID]
				if !ok {
					p.skipped++ // its ingest's selection is not recorded
					continue
				}
				if i, ok := partOf[g.GroupID]; ok {
					p.groups[i].sources = append(p.groups[i].sources, src)
				} else {
					partOf[g.GroupID] = len(p.groups)
					p.groups = append(p.groups, groupPlan{group: g, sources: []SourceMetadata{src}, partial: true})
				}
			default:
				p.skipped++
			}
		}

	case scope.GroupID != "":
		g, ok := groupByID[scope.GroupID]
		if !ok {
			return nil, fmt.Errorf("%w: '%s'", ErrGroupNotFound, scope.GroupID)
		}
		p.groups = append(p.groups, groupPlan{group: g, sources: sourcesOfGroup(sources, g.GroupID)})

	default:
		for _, src := range sources {
			switch src.Origin.Kind {
			case OriginURL:
				p.urls = append(p.urls, src)
			case OriginGitHub, OriginGitea:
				if _, ok := groupByID[src.Origin.GroupID]; !ok {
					p.skipped++ // its ingest's selection is not recorded
				}
			default:
				p.skipped++
			}
		}
		for _, g := range groups {
			p.groups = append(p.groups, groupPlan{group: g, sources: sourcesOfGroup(sources, g.GroupID)})
		}
	}
	return p, nil
}

func sourcesOfGroup(sources []SourceMetadata, groupID string) []SourceMetadata {
	var out []SourceMetadata
	for _, s := range sources {
		if s.Origin.GroupID == groupID {
			out = append(out, s)
		}
	}
	return out
}

// between runs between sources: it stops on cancellation and renews the base
// lock every lockRenewEvery.
func (r *Refresher) between(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.now().Sub(r.lastRenew) < lockRenewEvery {
		return nil
	}
	if err := r.Client.renewLock(ctx, r.lock, r.now()); err != nil {
		if errors.Is(err, errLockLost) {
			return fmt.Errorf("stopped: the lock of '%s' was taken over by another process", r.lock.kb)
		}
		// A failed renewal (a timeout, a 503) does not mean the lock is lost:
		// carry on and renew again after the next source.
		return nil
	}
	r.lastRenew = r.now()
	return nil
}

func (r *Refresher) progress(n int) {
	r.done += n
	if r.Progress != nil {
		r.Progress(r.done, r.total)
	}
}

func (r *Refresher) stamp() string { return r.now().UTC().Format(DateFormat) }

// markChecked records a successful comparison on a source. An unchanged
// source is verified: its review clock restarts.
func (r *Refresher) markChecked(ctx context.Context, src SourceMetadata, result string) error {
	ts := r.stamp()
	fields := map[string]any{
		"check_result":    result,
		"check_error":     nil,
		"check_at":        ts,
		"last_checked_at": ts,
	}
	if result == CheckUpToDate {
		fields["last_verified_at"] = ts
		fields["verified_by"] = ""
	}
	return r.Client.updateSourceFields(ctx, src.Generation, src.SourceID, fields)
}

// markFailed records a failed check or refresh on a source, keeping its
// previous result and content.
func (r *Refresher) markFailed(ctx context.Context, src SourceMetadata, err error) {
	_ = r.Client.updateSourceFields(ctx, src.Generation, src.SourceID, map[string]any{
		"check_error": err.Error(),
		"check_at":    r.stamp(),
	})
}

// urlSource checks or refreshes one URL source.
func (r *Refresher) urlSource(ctx context.Context, index string, src SourceMetadata, report *RefreshReport) {
	page, webMeta, cleanup, err := crawlPage(ctx, src.Origin.Location)
	if err != nil {
		r.markFailed(ctx, src, err)
		report.fail(src.SourceID, "", err)
		return
	}
	defer cleanup()
	sum, err := processing.FileChecksum(page)
	if err != nil {
		r.markFailed(ctx, src, err)
		report.fail(src.SourceID, "", err)
		return
	}

	if sum == src.Checksum {
		if err := r.markChecked(ctx, src, CheckUpToDate); err != nil {
			report.fail(src.SourceID, "", err)
			return
		}
		if r.refresh {
			report.Unchanged++
		} else {
			report.UpToDate++
		}
		return
	}

	if !r.refresh {
		if err := r.markChecked(ctx, src, CheckUpdateAvailable); err != nil {
			report.fail(src.SourceID, "", err)
			return
		}
		report.UpdateAvailable++
		return
	}
	if _, err := r.Client.IngestSource(ctx, r.TikaURL, IngestOptions{
		FilePath:    page,
		SourceID:    src.SourceID,
		TargetIndex: index,
		Label:       src.Label,
		Origin:      Origin{Kind: OriginURL, Location: src.Origin.Location},
		WebMeta:     webMeta,
	}); err != nil {
		r.markFailed(ctx, src, err)
		report.fail(src.SourceID, "", err)
		return
	}
	report.Updated++
}

// repoComparison is how a repository listing compares with the sources of
// its ingest.
type repoComparison struct {
	unchanged []SourceMetadata
	changed   []changedFile
	removed   []SourceMetadata
	added     []processing.RepoEntry
}

type changedFile struct {
	source SourceMetadata
	entry  processing.RepoEntry
}

// compareRepo compares a listing with an ingest's sources by blob hash. A
// source whose file is not listed is removed upstream; a listed file without
// a source is added upstream. With partial set, just the given sources' files
// are compared (nothing counts as added).
func compareRepo(sources []SourceMetadata, entries []processing.RepoEntry, partial bool) repoComparison {
	bySource := map[string]processing.RepoEntry{}
	for _, e := range entries {
		bySource[e.SourceID] = e
	}
	var out repoComparison
	have := map[string]bool{}
	for _, src := range sources {
		have[src.SourceID] = true
		e, listed := bySource[src.SourceID]
		switch {
		case !listed:
			out.removed = append(out.removed, src)
		case e.SHA == src.Origin.Version:
			out.unchanged = append(out.unchanged, src)
		default:
			out.changed = append(out.changed, changedFile{source: src, entry: e})
		}
	}
	if !partial {
		for _, e := range entries {
			if !have[e.SourceID] {
				out.added = append(out.added, e)
			}
		}
	}
	return out
}

// groupLabel is the label a repository ingest's new files get: the label its
// existing files carry, or the base default when it has none.
func groupLabel(sources []SourceMetadata) string {
	if len(sources) > 0 {
		return sources[0].Label
	}
	return ""
}

// repoGroup checks or refreshes one repository ingest (or some of its files).
// It returns an error only when the run must stop.
func (r *Refresher) repoGroup(ctx context.Context, index string, gp groupPlan, report *RefreshReport) error {
	c := r.Client
	g := gp.group
	spec := SpecForGroup(g)
	_, listing, token, err := ListRepo(spec, r.Auth)
	if err != nil {
		if !gp.partial {
			_ = c.updateGroupFields(ctx, g, map[string]any{"check_error": err.Error(), "check_at": r.stamp()})
		}
		for _, src := range gp.sources {
			r.markFailed(ctx, src, err)
		}
		report.fail("", g.GroupID, err)
		r.progress(len(gp.sources))
		return nil
	}

	cmp := compareRepo(gp.sources, listing.Entries, gp.partial)
	// A truncated listing may just not show a file: never remove on it.
	if listing.Truncated && len(cmp.removed) > 0 {
		for _, src := range cmp.removed {
			report.fail(src.SourceID, g.GroupID, errors.New("not in the repository listing, which was truncated; left in place"))
		}
		cmp.removed = nil
	}
	r.total += len(cmp.added)
	label := groupLabel(gp.sources)

	for _, src := range cmp.unchanged {
		if err := r.between(ctx); err != nil {
			return err
		}
		if err := r.markChecked(ctx, src, CheckUpToDate); err != nil {
			report.fail(src.SourceID, g.GroupID, err)
		} else if r.refresh {
			report.Unchanged++
		} else {
			report.UpToDate++
		}
		r.progress(1)
	}

	for _, ch := range cmp.changed {
		if err := r.between(ctx); err != nil {
			return err
		}
		if !r.refresh {
			if err := r.markChecked(ctx, ch.source, CheckUpdateAvailable); err != nil {
				report.fail(ch.source.SourceID, g.GroupID, err)
			} else {
				report.UpdateAvailable++
			}
		} else if _, err := c.IngestRepoFile(ctx, r.TikaURL, index, g, ch.entry, token, ch.source.Label); err != nil {
			r.markFailed(ctx, ch.source, err)
			report.fail(ch.source.SourceID, g.GroupID, err)
		} else {
			report.Updated++
		}
		r.progress(1)
	}

	for _, src := range cmp.removed {
		if err := r.between(ctx); err != nil {
			return err
		}
		if !r.refresh {
			if err := r.markChecked(ctx, src, CheckRemovedUpstream); err != nil {
				report.fail(src.SourceID, g.GroupID, err)
			} else {
				report.RemovedUpstream++
			}
		} else if _, err := c.ForgetSource(ctx, index, src.SourceID); err != nil {
			r.markFailed(ctx, src, err)
			report.fail(src.SourceID, g.GroupID, err)
		} else {
			report.Removed++
		}
		r.progress(1)
	}

	// Files still to add: all of them after a check, the ones that failed
	// after a refresh.
	pending := len(cmp.added)
	if !r.refresh {
		report.AddedUpstream += len(cmp.added)
		r.progress(len(cmp.added))
	} else {
		for _, e := range cmp.added {
			if err := r.between(ctx); err != nil {
				return err
			}
			if _, err := c.IngestRepoFile(ctx, r.TikaURL, index, g, e, token, label); err != nil {
				report.fail(e.SourceID, g.GroupID, err)
			} else {
				report.Added++
				pending--
			}
			r.progress(1)
		}
	}

	if gp.partial {
		return nil
	}
	fields := map[string]any{"last_checked_at": r.stamp(), "check_at": r.stamp(), "check_error": nil, "added_upstream": pending}
	if err := c.updateGroupFields(ctx, g, fields); err != nil {
		report.fail("", g.GroupID, err)
	}
	return nil
}

// updateGroupFields merges fields into a repository group's record.
func (c *OpenSearchClient) updateGroupFields(ctx context.Context, g RepoGroup, fields map[string]any) error {
	return c.updateRecordFields(ctx, recordID(g.Generation, RecordTypeGroup, g.GroupID), fields)
}
