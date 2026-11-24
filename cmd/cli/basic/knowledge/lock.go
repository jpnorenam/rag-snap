package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RecordTypeLock marks a per-base rebuild lock in the sources index.
const RecordTypeLock = "lock"

// lockExpiry is how long a lock holds before another process may take it
// over: a process that crashed mid-rebuild must not block the base forever.
const lockExpiry = time.Hour

// ErrRebuildInProgress is matched (errors.Is) when a base is locked by
// another rebuild. The concrete error is a *LockError.
var ErrRebuildInProgress = errors.New("knowledge base is being rebuilt")

// errLockLost reports that a lock this process held was taken over (it was
// held past its expiry).
var errLockLost = errors.New("rebuild lock was taken over by another process")

// Actions a lock is taken for; the empty action is a rebuild (imports, Drive
// syncs and subscribes), so locks written before actions existed read as one.
const (
	LockRebuild = ""
	LockCheck   = "check"
	LockRefresh = "refresh"
)

// lockActionWords is how a conflict names what the lock's holder is doing.
var lockActionWords = map[string]string{LockRebuild: "rebuilt", LockCheck: "checked", LockRefresh: "refreshed"}

// LockError reports that a base is locked by another rebuild, check or
// refresh.
type LockError struct {
	KB     string
	Owner  string
	Action string
	Since  time.Time
	// now is when the conflict was seen; it fixes the age in the message.
	now time.Time
}

func (e *LockError) Error() string {
	age := e.now.Sub(e.Since).Round(time.Minute)
	if age < time.Minute {
		age = time.Minute
	}
	doing, ok := lockActionWords[e.Action]
	if !ok {
		doing = "changed"
	}
	return fmt.Sprintf("knowledge base '%s' is being %s by %s (started %s ago, at %s UTC); "+
		"try again when it finishes, or after %s UTC if that process is no longer running",
		e.KB, doing, e.Owner, formatAge(age), e.Since.UTC().Format(DateFormat),
		e.Since.Add(lockExpiry).UTC().Format(DateFormat))
}

// Is makes errors.Is(err, ErrRebuildInProgress) match.
func (e *LockError) Is(target error) bool { return target == ErrRebuildInProgress }

// formatAge renders a rounded duration as "1h 5m" or "12m".
func formatAge(d time.Duration) string {
	h, m := int(d.Hours()), int(d.Minutes())%60
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}

// lockRecord is the lock document stored in the sources index.
type lockRecord struct {
	RecordType    string `json:"record_type"`
	KB            string `json:"kb"`
	LockOwner     string `json:"lock_owner"`
	LockAction    string `json:"lock_action,omitempty"`
	LockStartedAt string `json:"lock_started_at"`
}

// baseLock is a lock this process holds. seqNo and primaryTerm identify the
// exact version written, so release and verification only touch our own lock.
type baseLock struct {
	kb          string
	id          string
	owner       string
	action      string
	seqNo       int64
	primaryTerm int64
}

// lockID is the sources-index document id of kb's lock.
func lockID(kb string) string {
	return recordID("", RecordTypeLock, strings.ToLower(kb))
}

// processOwner names this process in a lock: program, pid and host.
func processOwner() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown host"
	}
	return fmt.Sprintf("%s (pid %d on %s)", filepath.Base(os.Args[0]), os.Getpid(), host)
}

// docVersion is the part of an index/get response that identifies a version.
type docVersion struct {
	Found       bool            `json:"found"`
	SeqNo       int64           `json:"_seq_no"`
	PrimaryTerm int64           `json:"_primary_term"`
	Source      json.RawMessage `json:"_source"`
}

// acquireLock takes kb's rebuild lock for owner. It fails with a *LockError
// when another live lock holds the base. A lock older than lockExpiry is
// taken over; two processes racing for the same stale lock cannot both win,
// because the takeover is conditional on the version they read.
func (c *OpenSearchClient) acquireLock(ctx context.Context, kb, owner string, at time.Time) (*baseLock, error) {
	return c.acquireLockFor(ctx, kb, owner, LockRebuild, at)
}

// acquireLockFor is acquireLock for a named action (LockCheck, LockRefresh),
// which a conflicting caller's error names.
func (c *OpenSearchClient) acquireLockFor(ctx context.Context, kb, owner, action string, at time.Time) (*baseLock, error) {
	if err := c.getOrCreateSourcesIndex(ctx); err != nil {
		return nil, fmt.Errorf("ensuring sources index: %w", err)
	}
	id := lockID(kb)
	doc := lockRecord{RecordType: RecordTypeLock, KB: kb, LockOwner: owner, LockAction: action, LockStartedAt: at.UTC().Format(DateFormat)}
	mine := func(v docVersion) *baseLock {
		return &baseLock{kb: kb, id: id, owner: owner, action: action, seqNo: v.SeqNo, primaryTerm: v.PrimaryTerm}
	}

	// A few rounds cover the lock being released or taken over between our
	// requests; each round makes progress or returns.
	for range 3 {
		status, v, err := c.writeLockDoc(ctx, http.MethodPut, "/_create/"+url.PathEscape(id), doc)
		if err != nil {
			return nil, err
		}
		if status == http.StatusCreated {
			return mine(v), nil
		}
		if status != http.StatusConflict {
			return nil, fmt.Errorf("creating rebuild lock failed with status %d", status)
		}

		current, err := c.readLock(ctx, id)
		if err != nil {
			return nil, err
		}
		if !current.Found {
			continue // released meanwhile; try to create again
		}
		held, since, readable := parseLock(current.Source)
		if readable && at.Sub(since) < lockExpiry {
			return nil, &LockError{KB: kb, Owner: held.LockOwner, Action: held.LockAction, Since: since, now: at}
		}

		// Stale (or unreadable): take it over only if it is still the version we read.
		path := fmt.Sprintf("/_doc/%s?if_seq_no=%d&if_primary_term=%d", url.PathEscape(id), current.SeqNo, current.PrimaryTerm)
		status, v, err = c.writeLockDoc(ctx, http.MethodPut, path, doc)
		if err != nil {
			return nil, err
		}
		if status == http.StatusOK || status == http.StatusCreated {
			return mine(v), nil
		}
		if status != http.StatusConflict {
			return nil, fmt.Errorf("taking over stale rebuild lock failed with status %d", status)
		}
		// Someone else changed it first; the next round reads their lock.
	}
	return nil, fmt.Errorf("could not acquire the rebuild lock of '%s': it kept changing", kb)
}

// writeLockDoc sends doc to the sources index at path (relative to the index)
// with refresh, and returns the status and, on success, the written version.
func (c *OpenSearchClient) writeLockDoc(ctx context.Context, method, path string, doc lockRecord) (int, docVersion, error) {
	body, err := json.Marshal(doc)
	if err != nil {
		return 0, docVersion{}, err
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	req, err := c.newAuthenticatedRequest(method, "/"+sourcesIndexName+path+sep+"refresh=true", bytes.NewReader(body))
	if err != nil {
		return 0, docVersion{}, fmt.Errorf("creating lock request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return 0, docVersion{}, fmt.Errorf("writing rebuild lock: %w", err)
	}
	defer resp.Body.Close()
	var v docVersion
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
			return 0, docVersion{}, fmt.Errorf("decoding lock response: %w", err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	return resp.StatusCode, v, nil
}

// readLock returns the current lock document and its version.
func (c *OpenSearchClient) readLock(ctx context.Context, id string) (docVersion, error) {
	req, err := c.newAuthenticatedRequest(http.MethodGet, "/"+sourcesIndexName+"/_doc/"+url.PathEscape(id), nil)
	if err != nil {
		return docVersion{}, fmt.Errorf("creating lock request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return docVersion{}, fmt.Errorf("reading rebuild lock: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return docVersion{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return docVersion{}, fmt.Errorf("reading rebuild lock failed with status %d: %s", resp.StatusCode, string(b))
	}
	var v docVersion
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return docVersion{}, fmt.Errorf("decoding rebuild lock: %w", err)
	}
	return v, nil
}

// verifyLock returns errLockLost unless l is still the current lock.
func (c *OpenSearchClient) verifyLock(ctx context.Context, l *baseLock) error {
	v, err := c.readLock(ctx, l.id)
	if err != nil {
		return err
	}
	if !v.Found || v.SeqNo != l.seqNo || v.PrimaryTerm != l.primaryTerm {
		return errLockLost
	}
	return nil
}

// renewLock restarts l's expiry clock at time at, so a long run keeps its
// lock. It is conditional on l still being the current version: a lock taken
// over by another process (held past its expiry) returns errLockLost and is
// left alone.
func (c *OpenSearchClient) renewLock(ctx context.Context, l *baseLock, at time.Time) error {
	doc := lockRecord{RecordType: RecordTypeLock, KB: l.kb, LockOwner: l.owner, LockAction: l.action, LockStartedAt: at.UTC().Format(DateFormat)}
	path := fmt.Sprintf("/_doc/%s?if_seq_no=%d&if_primary_term=%d", url.PathEscape(l.id), l.seqNo, l.primaryTerm)
	status, v, err := c.writeLockDoc(ctx, http.MethodPut, path, doc)
	if err != nil {
		return err
	}
	switch status {
	case http.StatusOK, http.StatusCreated:
		l.seqNo, l.primaryTerm = v.SeqNo, v.PrimaryTerm
		return nil
	case http.StatusConflict, http.StatusNotFound:
		return errLockLost
	default:
		return fmt.Errorf("renewing the lock of '%s' failed with status %d", l.kb, status)
	}
}

// releaseLock deletes l if it is still ours. A lock taken over by another
// process is left alone.
func (c *OpenSearchClient) releaseLock(ctx context.Context, l *baseLock) error {
	path := fmt.Sprintf("/%s/_doc/%s?if_seq_no=%d&if_primary_term=%d&refresh=true",
		sourcesIndexName, url.PathEscape(l.id), l.seqNo, l.primaryTerm)
	req, err := c.newAuthenticatedRequest(http.MethodDelete, path, nil)
	if err != nil {
		return fmt.Errorf("creating unlock request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("releasing rebuild lock: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNotFound, http.StatusConflict:
		return nil
	default:
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("releasing rebuild lock failed with status %d: %s", resp.StatusCode, string(b))
	}
}

// liveLock reports whether kb holds a lock younger than lockExpiry at time at.
func (c *OpenSearchClient) liveLock(ctx context.Context, kb string, at time.Time) (bool, error) {
	v, err := c.readLock(ctx, lockID(kb))
	if err != nil {
		return false, err
	}
	if !v.Found {
		return false, nil
	}
	_, since, ok := parseLock(v.Source)
	return ok && at.Sub(since) < lockExpiry, nil
}

// parseLock decodes a lock document and its start time. ok is false when the
// document or its time cannot be read; such a lock counts as abandoned.
func parseLock(src json.RawMessage) (held lockRecord, since time.Time, ok bool) {
	if json.Unmarshal(src, &held) != nil {
		return held, since, false
	}
	since, err := time.ParseInLocation(DateFormat, held.LockStartedAt, time.UTC)
	return held, since, err == nil
}
