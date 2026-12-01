package knowledge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SubscribeOptions describes a new subscription.
type SubscribeOptions struct {
	// FolderID and FolderURL name the Drive folder.
	FolderID  string
	FolderURL string
	// ArchiveName is the archive file name to follow, matched exactly.
	ArchiveName string
	// Name is the local knowledge base name; it defaults to the archive's
	// stem (ArchiveStem).
	Name string
	// Drive lists the folder and downloads the archive.
	Drive DriveSource
	// Owner names the caller in the rebuild lock.
	Owner string
}

// Subscribe records a subscription to an archive in a Drive folder and runs
// its first sync, which creates the base, read-only. It is refused, with
// nothing recorded, when the name is taken by a base or a subscription
// (NameTakenError) or when no archive in the folder has the name
// (ErrArchiveMissing). The record is created under the rebuild lock that the
// first sync holds, so it is never reported as an interrupted sync. When the
// first sync fails, the subscription stays recorded as failed, keeping its
// name, and the error is returned; sync it again to retry. It is
// BeginSubscribe followed by Run.
func (c *OpenSearchClient) Subscribe(ctx context.Context, opts SubscribeOptions) (SyncResult, error) {
	p, err := c.BeginSubscribe(ctx, opts)
	if err != nil {
		return SyncResult{}, err
	}
	return p.Run(ctx)
}

// BeginSubscribe runs Subscribe's checks, takes the rebuild lock and records
// the subscription as syncing; Run on the result runs the first sync.
func (c *OpenSearchClient) BeginSubscribe(ctx context.Context, opts SubscribeOptions) (*PendingSync, error) {
	if opts.Drive == nil {
		return nil, errors.New("subscribe: no Drive connection")
	}
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		name = ArchiveStem(opts.ArchiveName)
	}
	if name == "" {
		return nil, errors.New("a knowledge base name is required")
	}
	// Before anything is recorded: an unusable name would otherwise stay
	// taken by a subscription whose syncs can never create the base.
	if err := ValidateBaseName(name); err != nil {
		return nil, fmt.Errorf("%w; choose another name for the subscription", err)
	}
	if err := c.checkNameFree(ctx, name); err != nil {
		return nil, err
	}
	archives, err := opts.Drive.ListArchives(ctx, opts.FolderID)
	if err != nil {
		return nil, fmt.Errorf("listing the Drive folder: %w", err)
	}
	newest, ok := NewestArchive(archives, opts.ArchiveName)
	if !ok {
		return nil, fmt.Errorf("%w: no archive named '%s' in %s", ErrArchiveMissing, opts.ArchiveName, opts.FolderURL)
	}

	owner := opts.Owner
	if owner == "" {
		owner = processOwner()
	}
	lock, err := c.acquireLock(ctx, name, owner, time.Now())
	if errors.Is(err, ErrRebuildInProgress) {
		// Another subscribe or import is creating a base of this name.
		return nil, &NameTakenError{Name: name, By: "a knowledge base being created or rebuilt"}
	}
	if err != nil {
		return nil, err
	}
	p := &PendingSync{c: c, kb: name, lock: lock, archives: archives, newest: newest,
		opts: SyncOptions{Drive: opts.Drive, Owner: owner}, first: true}

	// An import may have created the base before we took the lock.
	if err := c.checkNameFree(ctx, name); err != nil {
		p.Release()
		return nil, err
	}
	if err := c.CreateSubscription(ctx, Subscription{
		KB:          name,
		FolderID:    opts.FolderID,
		FolderURL:   opts.FolderURL,
		FolderName:  folderName(ctx, opts.Drive, opts.FolderID),
		ArchiveName: opts.ArchiveName,
		State:       SubscriptionSyncing,
		CreatedAt:   time.Now().UTC().Format(DateFormat),
	}); err != nil {
		p.Release()
		return nil, err
	}
	return p, nil
}

// checkNameFree returns a NameTakenError when a base (v1 or legacy) or a
// subscription already uses name.
func (c *OpenSearchClient) checkNameFree(ctx context.Context, name string) error {
	exists, err := c.IndexExists(ctx, FullIndexName(name))
	if err != nil {
		return err
	}
	if exists {
		return &NameTakenError{Name: name, By: "a knowledge base"}
	}
	return c.refuseSubscribedName(ctx, name)
}

// refuseSubscribedName returns a NameTakenError when a subscription uses
// name, even one whose first sync failed and so has no base yet.
func (c *OpenSearchClient) refuseSubscribedName(ctx context.Context, name string) error {
	_, _, err := c.readSubscription(ctx, name)
	switch {
	case err == nil:
		return &NameTakenError{Name: name, By: "a subscription"}
	case errors.Is(err, ErrSubscriptionNotFound):
		return nil
	default:
		return err
	}
}

// Unsubscribe removes kb's subscription and deletes its base, returning the
// number of source records removed. It runs under the rebuild lock, so it is
// refused with ErrRebuildInProgress while a sync runs, and a sync cannot
// start half-way through. The base is deleted first (it is read-only, which
// does not stop deleting it); if that fails the subscription stays, so the
// unsubscribe can be retried. A subscription whose first sync failed has no
// base, and only its record is removed.
func (c *OpenSearchClient) Unsubscribe(ctx context.Context, kb, owner string) (int, error) {
	if _, err := c.GetSubscription(ctx, kb); err != nil {
		return 0, err
	}
	if owner == "" {
		owner = processOwner()
	}
	lock, err := c.acquireLock(ctx, kb, owner, time.Now())
	if err != nil {
		if errors.Is(err, ErrRebuildInProgress) {
			return 0, fmt.Errorf("'%s' cannot be removed while it syncs: %w", kb, err)
		}
		return 0, err
	}
	// Release must run even when ctx is cancelled.
	defer func() { _ = c.releaseLock(context.WithoutCancel(ctx), lock) }()

	// Read again under the lock: another unsubscribe may have finished.
	sub, err := c.GetSubscription(ctx, kb)
	if err != nil {
		return 0, err
	}
	index := FullIndexName(sub.KB)
	exists, err := c.IndexExists(ctx, index)
	if err != nil {
		return 0, err
	}
	removed := 0
	if exists {
		if removed, err = c.deleteBase(ctx, index); err != nil {
			return removed, fmt.Errorf("deleting the base '%s' failed, so its subscription is kept; try again: %w", sub.KB, err)
		}
	}
	if err := c.DeleteSubscription(ctx, sub.KB); err != nil {
		return removed, fmt.Errorf("the base '%s' was deleted, but removing its subscription failed; try again: %w", sub.KB, err)
	}
	return removed, nil
}

// CheckImportTarget runs the checks an import makes on its target before it
// reads the archive: a name used by a subscription (NameTakenError), then a
// read-only base. Callers that start the import later, such as the daemon,
// use it to refuse the request up front.
func (c *OpenSearchClient) CheckImportTarget(ctx context.Context, kb string) error {
	if err := c.refuseSubscribedName(ctx, kb); err != nil {
		return err
	}
	return c.CheckWritable(ctx, FullIndexName(kb))
}
