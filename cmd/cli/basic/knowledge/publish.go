package knowledge

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	// ErrDriveNotConfigured is returned when no Google OAuth client is set, so
	// no connection can be made at all.
	ErrDriveNotConfigured = errors.New("google Drive is not configured: set gdrive.client.id and gdrive.client.secret " +
		"(sudo rag-cli.rag set gdrive.client.id=<id> gdrive.client.secret=<secret>)")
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
	// Base names are case-insensitive; the archive name subscribers match is
	// not, so it always uses the canonical (lowercase) name.
	base, _ = KnowledgeBaseNameFromIndex(index)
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
	return &PendingPublish{p: p, base: base, folderID: folderID, warnings: warnings, lock: lock}, nil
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

	// Keep the lock for the whole publish, export included (a refresh would
	// otherwise be free to change the base mid-export once an hour passed);
	// a renewal that finds the lock taken over stops the run.
	runCtx, cancel := context.WithCancelCause(ctx)
	renewing := make(chan struct{})
	// Stop renewing, and wait for it, before the lock is released (that defer
	// runs after this one): both touch the lock's version.
	defer func() { cancel(nil); <-renewing }()
	go func() {
		defer close(renewing)
		ticker := time.NewTicker(lockRenewEvery)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if err := c.renewLock(runCtx, pp.lock, p.now()); err != nil && runCtx.Err() == nil {
					cancel(err)
					return
				}
			}
		}
	}()
	stopped := func(err error) error {
		if cause := context.Cause(runCtx); cause != nil && !errors.Is(cause, context.Canceled) {
			return cause
		}
		return err
	}

	name := PublishArchiveName(pp.base)
	exportDir := filepath.Join(dir, pp.base+"-export")
	if err := ExportKnowledgeBase(runCtx, c, pp.base, ExportOptions{OutputDir: exportDir, Compress: true, Out: io.Discard}); err != nil {
		return nil, stopped(fmt.Errorf("exporting %s: %w", pp.base, err))
	}

	// The token is asked for again before every request: the export may have
	// outlasted the one checked in Begin, and a long upload outlasts any.
	token := TokenSource(func(ctx context.Context) (string, error) {
		t, err := p.AccessToken(ctx)
		if err == nil && t == "" {
			err = ErrPublishNotConnected
		}
		return t, err
	})
	up, err := UploadDriveArchive(runCtx, pp.folderID, name, exportDir+".tar.gz", token, p.Progress)
	if err != nil {
		return nil, stopped(err)
	}

	// Only after a successful upload: keep it and the previous one, trash the
	// rest of this account's uploads of the archive.
	var removed int
	var trimWarnings []string
	if t, err := token(ctx); err != nil {
		trimWarnings = []string{fmt.Sprintf("older uploads of %s were not cleaned up: %v", name, err)}
	} else {
		removed, trimWarnings = trimOwnUploads(ctx, pp.folderID, name, t)
	}
	return &PublishReport{Base: pp.base, File: *up, Folder: pp.folderID, Removed: removed,
		Warnings: append(append([]string{}, pp.warnings...), trimWarnings...)}, nil
}
