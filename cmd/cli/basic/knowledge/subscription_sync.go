package knowledge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// ErrArchiveMissing reports that no archive in a subscription's folder has its
// archive name.
var ErrArchiveMissing = errors.New("archive not found in the Drive folder")

// DriveSource lists and downloads archives through one Drive connection: the
// daemon's, or the CLI's own login when no daemon runs.
type DriveSource interface {
	// ListArchives returns the archives in a folder.
	ListArchives(ctx context.Context, folderID string) ([]DriveArchive, error)
	// Download fetches an archive to a local .tar.gz file (or export
	// directory). cleanup removes it and is never nil.
	Download(ctx context.Context, archive DriveArchive) (path string, cleanup func(), err error)
}

// FolderNamer is implemented by a DriveSource that can name a Drive folder.
// It is optional: without it, subscriptions are recorded without a folder
// name.
type FolderNamer interface {
	FolderName(ctx context.Context, folderID string) (string, error)
}

// folderName names a folder through drive when it can, and returns "" when
// it cannot: the name only helps people find where a base comes from, so
// failing to read it never fails a subscribe or a check.
func folderName(ctx context.Context, drive DriveSource, folderID string) string {
	n, ok := drive.(FolderNamer)
	if !ok {
		return ""
	}
	name, err := n.FolderName(ctx, folderID)
	if err != nil {
		return ""
	}
	return name
}

// TokenDrive is a DriveSource calling the Drive API with an access token.
type TokenDrive struct {
	AccessToken string
}

// ListArchives implements DriveSource.
func (d TokenDrive) ListArchives(ctx context.Context, folderID string) ([]DriveArchive, error) {
	return ListDriveArchives(ctx, folderID, d.AccessToken)
}

// FolderName implements FolderNamer.
func (d TokenDrive) FolderName(ctx context.Context, folderID string) (string, error) {
	return GetDriveFileName(ctx, folderID, d.AccessToken)
}

// Download implements DriveSource.
func (d TokenDrive) Download(ctx context.Context, archive DriveArchive) (path string, cleanup func(), err error) {
	return DownloadDriveArchive(ctx, archive, d.AccessToken)
}

// SyncOptions configures one sync of a subscription.
type SyncOptions struct {
	// Drive lists the folder and downloads the archive.
	Drive DriveSource
	// Force syncs even when the newest archive is the one already synced.
	Force bool
	// Owner names the caller in the rebuild lock. Defaults to this program,
	// pid and host.
	Owner string
}

// SyncResult reports a sync.
type SyncResult struct {
	// UpToDate is set when nothing was synced: the newest archive was already
	// synced and the sync was not forced.
	UpToDate bool
	// Archive is the newest matching archive in the folder.
	Archive DriveArchive
	// Subscription is the record as written by the sync.
	Subscription *Subscription
	// Rebuild, Sources and Chunks describe the replacement (unset when
	// UpToDate).
	Rebuild RebuildResult
	Sources int
	Chunks  int
}

// replaceArchive is the archive-replacement step of a sync; tests swap it to
// run a sync without a cluster or elasticdump.
var replaceArchive = (*OpenSearchClient).replaceFromArchive

// SyncSubscription brings kb's base in step with the newest matching archive
// in its Drive folder:
//
//	list → check (up to date: stop unless forced) → lock → record syncing
//	→ download → validate → rebuild read-only → record synced or failed
//	→ unlock → remove the download
//
// The rebuild lock is held from before the download to after the final
// record write, so a second sync (or an unsubscribe) is refused with
// ErrRebuildInProgress for the whole sync, and the record says syncing only
// while a live lock exists. A failed sync leaves the base serving its
// previous content and keeps the previously synced fields; the error is
// recorded in last_error. Errors before the lock is taken (listing the
// folder, a missing archive, a sync already running) do not change the
// record's state. It is BeginSync followed by Run.
func (c *OpenSearchClient) SyncSubscription(ctx context.Context, kb string, opts SyncOptions) (SyncResult, error) {
	p, err := c.BeginSync(ctx, kb, opts)
	if err != nil {
		return SyncResult{}, err
	}
	return p.Run(ctx)
}

// PendingSync is a sync that has passed its checks and holds kb's rebuild
// lock (unless there is nothing to sync), so a caller such as the daemon can
// refuse a request synchronously and run the sync as an operation. Exactly
// one of Run or Release must be called.
type PendingSync struct {
	c        *OpenSearchClient
	kb       string
	lock     *baseLock
	archives []DriveArchive
	newest   DriveArchive
	opts     SyncOptions
	// upToDate is the result when nothing is to be synced (no lock held).
	upToDate *SyncResult
	// first marks the first sync of a new subscription.
	first bool
}

// KB is the subscription's name, as recorded.
func (p *PendingSync) KB() string { return p.kb }

// UpToDate reports that the sync has nothing to do.
func (p *PendingSync) UpToDate() bool { return p.upToDate != nil }

// Archive is the newest matching archive the sync is about.
func (p *PendingSync) Archive() DriveArchive { return p.newest }

// Run runs the sync and releases the lock.
func (p *PendingSync) Run(ctx context.Context) (SyncResult, error) {
	if p.upToDate != nil {
		return *p.upToDate, nil
	}
	defer p.Release()
	// A large archive's download and load can outlast the lock's hour.
	held, stop := p.c.keepLock(ctx, p.lock)
	res, err := p.c.syncHeld(held, p.lock, p.kb, p.archives, p.opts)
	stop()
	err = lockCause(held, err)
	if err != nil && p.first {
		return res, fmt.Errorf("subscribed as '%s', but the first sync failed: %w", p.kb, err)
	}
	return res, err
}

// Release gives up the lock without syncing. A new subscription released
// this way stays recorded and reads as an interrupted sync.
func (p *PendingSync) Release() {
	if p.lock != nil {
		_ = p.c.releaseLock(context.Background(), p.lock)
		p.lock = nil
	}
}

// BeginSync checks kb's subscription against its folder and, when there is
// something to sync (or opts.Force), takes the rebuild lock. A sync already
// running is refused with an error saying so (matching
// ErrRebuildInProgress); a missing archive with ErrArchiveMissing. An
// up-to-date check is recorded and returned as a PendingSync with nothing to
// do.
func (c *OpenSearchClient) BeginSync(ctx context.Context, kb string, opts SyncOptions) (*PendingSync, error) {
	if opts.Drive == nil {
		return nil, errors.New("sync: no Drive connection")
	}
	sub, err := c.GetSubscription(ctx, kb)
	if err != nil {
		return nil, err
	}
	kb = sub.KB // the recorded spelling
	archives, err := opts.Drive.ListArchives(ctx, sub.FolderID)
	if err != nil {
		return nil, fmt.Errorf("listing the Drive folder of '%s': %w", kb, err)
	}
	check, newest := CheckSubscription(*sub, archives)
	switch {
	case check == CheckArchiveMissing:
		_, _ = c.RecordCheck(ctx, kb, check)
		return nil, fmt.Errorf("%w: no archive named '%s' in %s", ErrArchiveMissing, sub.ArchiveName, sub.FolderURL)
	case check == CheckUpToDate && !opts.Force:
		recorded, err := c.RecordCheck(ctx, kb, check)
		if err != nil {
			return nil, err
		}
		return &PendingSync{c: c, kb: kb, newest: newest, upToDate: &SyncResult{UpToDate: true, Archive: newest, Subscription: recorded}}, nil
	}

	owner := opts.Owner
	if owner == "" {
		owner = processOwner()
	}
	lock, err := c.acquireLock(ctx, kb, owner, time.Now())
	if err != nil {
		if errors.Is(err, ErrRebuildInProgress) {
			return nil, fmt.Errorf("'%s' is already syncing: %w", kb, err)
		}
		return nil, err
	}
	return &PendingSync{c: c, kb: kb, lock: lock, archives: archives, newest: newest, opts: opts}, nil
}

// syncHeld runs a sync of kb under its rebuild lock, which the caller holds
// and releases: it reads the record again (it may have been removed, or
// synced to the newest archive by a sync that finished before ours took the
// lock), records syncing, replaces the base and records the outcome.
func (c *OpenSearchClient) syncHeld(ctx context.Context, lock *baseLock, kb string, archives []DriveArchive, opts SyncOptions) (SyncResult, error) {
	sub, err := c.GetSubscription(ctx, kb)
	if err != nil {
		return SyncResult{}, err
	}
	check, newest := CheckSubscription(*sub, archives)
	result := SyncResult{Archive: newest}
	switch {
	case check == CheckArchiveMissing:
		return result, fmt.Errorf("%w: no archive named '%s' in %s", ErrArchiveMissing, sub.ArchiveName, sub.FolderURL)
	case check == CheckUpToDate && !opts.Force:
		result.UpToDate = true
		result.Subscription = sub
		return result, nil
	}
	if _, err := c.UpdateSubscription(ctx, kb, func(s *Subscription) {
		s.State = SubscriptionSyncing
		s.SyncStartedAt = time.Now().UTC().Format(DateFormat)
	}); err != nil {
		return result, err
	}

	manifest, err := c.syncLocked(ctx, lock, kb, newest, opts.Drive, &result)
	// The outcome is recorded even when ctx was cancelled.
	recordCtx := context.WithoutCancel(ctx)
	if err != nil {
		syncErr := fmt.Errorf("syncing '%s' failed; it still serves its previous content: %w", kb, err)
		if _, uerr := c.UpdateSubscription(recordCtx, kb, func(s *Subscription) {
			s.State = SubscriptionFailed
			s.SyncStartedAt = ""
			s.LastError = err.Error()
		}); uerr != nil {
			return result, errors.Join(syncErr, fmt.Errorf("recording the failure: %w", uerr))
		}
		return result, syncErr
	}

	now := time.Now().UTC().Format(DateFormat)
	result.Subscription, err = c.UpdateSubscription(recordCtx, kb, func(s *Subscription) {
		s.SyncedFileID = newest.ID
		s.SyncedMD5 = newest.MD5
		s.SyncedModifiedAt = DriveTimeToDateFormat(newest.Modified)
		s.SyncedExportedAt = exportedAt(manifest)
		s.SyncedAt = now
		s.State = SubscriptionSynced
		s.SyncStartedAt = ""
		s.LastError = ""
		s.LastCheckResult = CheckUpToDate
		s.LastCheckedAt = now
	})
	if err != nil {
		return result, fmt.Errorf("'%s' was synced, but recording it failed: %w", kb, err)
	}
	return result, nil
}

// syncLocked downloads archive, validates it and replaces kb's base with it,
// read-only, under lock. The download is always removed.
func (c *OpenSearchClient) syncLocked(ctx context.Context, lock *baseLock, kb string, archive DriveArchive, drive DriveSource, result *SyncResult) (ExportManifest, error) {
	path, removeDownload, err := drive.Download(ctx, archive)
	if removeDownload != nil {
		defer removeDownload()
	}
	if err != nil {
		return ExportManifest{}, err
	}
	dir, removeDir, err := resolveInputDir(path, io.Discard)
	if err != nil {
		return ExportManifest{}, err
	}
	defer removeDir()
	manifest, err := readArchive(dir)
	if err != nil {
		return manifest, err
	}
	readOnly := true
	// Quiet: the caller shows its own progress, and errors carry the
	// elasticdump output that explains them.
	res, sources, err := replaceArchive(c, ctx, lock, FullIndexName(kb), dir, manifest, &readOnly, io.Discard)
	if err != nil {
		return manifest, err
	}
	result.Rebuild, result.Sources, result.Chunks = res, sources, manifest.ChunkCount
	return manifest, nil
}

// exportedAt returns the manifest's export time when it is in DateFormat
// (the sources index maps it as a date), and "" otherwise.
func exportedAt(m ExportManifest) string {
	if _, err := time.Parse(DateFormat, m.ExportedAt); err != nil {
		return ""
	}
	return m.ExportedAt
}

// RecordCheck records a check result on kb's subscription. A failed
// subscription found up to date is marked synced again: its base serves the
// newest archive, since a failed sync keeps the previous content.
func (c *OpenSearchClient) RecordCheck(ctx context.Context, kb, result string) (*Subscription, error) {
	return c.recordCheck(ctx, kb, result, "")
}

// recordCheck is RecordCheck that also records the folder's current name
// when folder is not empty.
func (c *OpenSearchClient) recordCheck(ctx context.Context, kb, result, folder string) (*Subscription, error) {
	return c.UpdateSubscription(ctx, kb, func(s *Subscription) {
		if folder != "" {
			s.FolderName = folder
		}
		s.LastCheckResult = result
		s.LastCheckedAt = time.Now().UTC().Format(DateFormat)
		if result == CheckUpToDate && s.State == SubscriptionFailed {
			s.State = SubscriptionSynced
			s.LastError = ""
		}
	})
}
