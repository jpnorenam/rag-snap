package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Publishing a knowledge base to a Google Drive folder: export it, upload the
// archive under the name subscriptions match, and (see trimOwnUploads) keep
// one earlier upload as a fallback. Publishing uses the publish connection
// (drive.file), never the read-only one.

var (
	// ErrNotFolderURL is returned when the publish target is not a Drive
	// folder link.
	ErrNotFolderURL = errors.New("publishing needs a Google Drive folder link (https://drive.google.com/drive/folders/…)")
	// ErrPublishNotConnected is returned when no publish token is stored.
	ErrPublishNotConnected = errors.New("not connected to Google Drive for publishing; run 'knowledge publish connect' first")
	// ErrPublishEmpty is returned for a base with no sources.
	ErrPublishEmpty = errors.New("the knowledge base has no sources to publish")
)

// PublishArchiveName is the archive a base is published as: the name
// `knowledge export` produces and ArchiveStem maps back to the base.
func PublishArchiveName(base string) string { return base + "-export.tar.gz" }

// Publisher publishes knowledge bases to Drive. AccessToken returns a valid
// publish (drive.file) token, or "" when there is none.
type Publisher struct {
	Client      *OpenSearchClient
	AccessToken func(ctx context.Context) (string, error)
	// Owner names the lock holder; empty uses the process.
	Owner string
	// ReviewDays is the default review interval, for the health warning.
	ReviewDays int
	// Progress, when set, receives upload progress in bytes.
	Progress func(done, total int64)
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// PublishReport is what a publish did.
type PublishReport struct {
	Base   string      `json:"base"`
	File   DriveUpload `json:"file"`
	Folder string      `json:"folder_id"`
	// Removed counts this account's older uploads moved to the trash.
	Removed int `json:"removed"`
	// Warnings are the base's health warning and any trim failures.
	Warnings []string `json:"warnings,omitempty"`
}

// PendingPublish is a checked publish holding the base's lock.
type PendingPublish struct {
	p        *Publisher
	base     string
	folderID string
	token    string
	warnings []string
	lock     *baseLock
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Begin checks that base can be published to folderURL and takes its lock.
// Everything that can be refused is refused here, before any export.
func (p *Publisher) Begin(ctx context.Context, base, folderURL string) (*PendingPublish, error) {
	kind, folderID, err := ParseDriveURL(folderURL)
	if err != nil || kind != DriveKindFolder {
		return nil, ErrNotFolderURL
	}
	c := p.Client
	index := FullIndexName(base)
	if exists, err := c.IndexExists(ctx, index); err != nil {
		return nil, err
	} else if !exists {
		return nil, fmt.Errorf("%w: %s", ErrKnowledgeBaseNotFound, base)
	}
	if err := c.RefuseLegacy(ctx, index); err != nil {
		return nil, err
	}
	if err := c.refuseSubscribed(ctx, base); err != nil {
		return nil, err
	}
	sources, err := c.ListSourceMetadata(ctx, index)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrPublishEmpty, base)
	}
	token, err := p.AccessToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("publish connection: %w", err)
	}
	if token == "" {
		return nil, ErrPublishNotConnected
	}

	// Subscribers inherit the base's content, so its health warning travels
	// with the report. Best-effort: a failed listing only loses the warning.
	var warnings []string
	if statuses, err := c.BaseStatuses(ctx, p.ReviewDays, p.now()); err == nil {
		for _, w := range BaseWarnings([]string{base}, statuses) {
			warnings = append(warnings, WarningLine(w))
		}
	}

	owner := p.Owner
	if owner == "" {
		owner = processOwner()
	}
	lock, err := c.acquireLockFor(ctx, base, owner, LockPublish, p.now())
	if err != nil {
		return nil, err
	}
	return &PendingPublish{p: p, base: base, folderID: folderID, token: token, warnings: warnings, lock: lock}, nil
}

// Warnings are the base's health warning lines, known before the upload.
func (pp *PendingPublish) Warnings() []string { return pp.warnings }

// Release gives up the lock of a publish that will not run.
func (pp *PendingPublish) Release() {
	_ = pp.p.Client.releaseLock(context.Background(), pp.lock)
}

// Run exports the base, uploads the archive and releases the lock. The local
// archive is removed on every path.
func (pp *PendingPublish) Run(ctx context.Context) (*PublishReport, error) {
	p, c := pp.p, pp.p.Client
	defer func() { _ = c.releaseLock(context.WithoutCancel(ctx), pp.lock) }()

	dir, err := os.MkdirTemp("", "rag-publish-")
	if err != nil {
		return nil, fmt.Errorf("creating a temporary directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	name := PublishArchiveName(pp.base)
	exportDir := filepath.Join(dir, pp.base+"-export")
	if err := ExportKnowledgeBase(ctx, c, pp.base, ExportOptions{OutputDir: exportDir, Compress: true}); err != nil {
		return nil, fmt.Errorf("exporting %s: %w", pp.base, err)
	}

	// Renew the lock during a long upload; a renewal that finds the lock
	// taken over stops the upload.
	uploadCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	lastRenew := p.now()
	progress := func(done, total int64) {
		if p.Progress != nil {
			p.Progress(done, total)
		}
		if now := p.now(); now.Sub(lastRenew) >= lockRenewEvery {
			if err := c.renewLock(ctx, pp.lock, now); err != nil {
				cancel(err)
			}
			lastRenew = now
		}
	}
	up, err := UploadDriveArchive(uploadCtx, pp.folderID, name, exportDir+".tar.gz", pp.token, progress)
	if err != nil {
		if cause := context.Cause(uploadCtx); cause != nil && !errors.Is(cause, context.Canceled) {
			return nil, cause
		}
		return nil, err
	}
	// Only after a successful upload: keep it and the previous one, trash the
	// rest of this account's uploads of the archive.
	removed, trimWarnings := trimOwnUploads(ctx, pp.folderID, name, pp.token)
	return &PublishReport{Base: pp.base, File: *up, Folder: pp.folderID, Removed: removed,
		Warnings: append(append([]string{}, pp.warnings...), trimWarnings...)}, nil
}
