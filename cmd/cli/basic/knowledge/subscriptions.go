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
	"sort"
	"strings"
	"time"
)

// RecordTypeSubscription marks a Drive subscription record in the sources
// index. Subscription records have no generation, so generation cleanup never
// touches them, and export only carries source and group records.
const RecordTypeSubscription = "subscription"

// Subscription states.
const (
	SubscriptionSynced  = "synced"
	SubscriptionSyncing = "syncing"
	SubscriptionFailed  = "failed"
)

var (
	// ErrSubscriptionNotFound reports a name with no subscription.
	ErrSubscriptionNotFound = errors.New("subscription not found")
	// ErrNameTaken reports a knowledge base name already used by a base or a
	// subscription.
	ErrNameTaken = errors.New("knowledge base name is taken")
)

// ErrSubscribed is matched (errors.Is) when a change is refused because the
// base is subscribed to a Drive archive. The concrete error is a
// *SubscribedError.
var ErrSubscribed = errors.New("knowledge base is subscribed to a Drive archive")

// SubscribedError reports a base that only its subscription may change or
// remove.
type SubscribedError struct {
	KB string
}

func (e *SubscribedError) Error() string {
	return fmt.Sprintf("knowledge base '%s' is subscribed to a Drive archive; "+
		"remove the subscription with `knowledge subscription remove %s`, which also deletes the base", e.KB, e.KB)
}

// Is makes errors.Is(err, ErrSubscribed) match a SubscribedError.
func (e *SubscribedError) Is(target error) bool { return target == ErrSubscribed }

// refuseSubscribed returns a SubscribedError when kb has a subscription.
func (c *OpenSearchClient) refuseSubscribed(ctx context.Context, kb string) error {
	_, _, err := c.readSubscription(ctx, kb)
	switch {
	case err == nil:
		return &SubscribedError{KB: kb}
	case errors.Is(err, ErrSubscriptionNotFound):
		return nil
	default:
		return err
	}
}

// NameTakenError names the base or subscription that already uses a name. It
// matches ErrNameTaken.
type NameTakenError struct {
	Name string
	// By says what holds the name: "a knowledge base" or "a subscription".
	By string
}

func (e *NameTakenError) Error() string {
	return fmt.Sprintf("the name '%s' is already used by %s; choose another name or remove the existing '%s' first", e.Name, e.By, e.Name)
}

// Is makes errors.Is(err, ErrNameTaken) match a NameTakenError.
func (e *NameTakenError) Is(target error) bool { return target == ErrNameTaken }

// Subscription is a knowledge base kept in step with an archive in a Drive
// folder, matched by folder and archive name. Times are in DateFormat (UTC).
type Subscription struct {
	RecordType string `json:"record_type"`
	KB         string `json:"kb"`
	FolderID   string `json:"folder_id"`
	FolderURL  string `json:"folder_url"`
	// FolderName is the folder's name in Drive, for showing where a base
	// comes from. It is recorded when subscribing and refreshed by each
	// check; empty when Drive could not name it.
	FolderName  string `json:"folder_name,omitempty"`
	ArchiveName string `json:"archive_name"`

	// The archive last synced; empty until the first sync succeeds.
	SyncedFileID     string `json:"synced_file_id,omitempty"`
	SyncedMD5        string `json:"synced_md5,omitempty"`
	SyncedExportedAt string `json:"synced_exported_at,omitempty"`
	SyncedModifiedAt string `json:"synced_modified_at,omitempty"`
	SyncedAt         string `json:"synced_at,omitempty"`

	State         string `json:"state"`
	SyncStartedAt string `json:"sync_started_at,omitempty"`
	LastError     string `json:"last_error,omitempty"`

	LastCheckResult string `json:"last_check_result,omitempty"`
	LastCheckedAt   string `json:"last_checked_at,omitempty"`

	CreatedAt string `json:"created_at"`
}

// subscriptionID is the sources-index document id of kb's subscription.
// Names are matched case-insensitively, like the rebuild lock.
func subscriptionID(kb string) string {
	return recordID("", RecordTypeSubscription, strings.ToLower(kb))
}

// subscriptionMappingProperties are the sources-index fields subscription
// records add. kb, record_type and last_checked_at are shared with other
// record types and already mapped.
func subscriptionMappingProperties() map[string]any {
	keyword := map[string]any{"type": "keyword"}
	date := map[string]any{"type": "date", "format": dateMapping}
	return map[string]any{
		"folder_id":          keyword,
		"folder_url":         keyword,
		"folder_name":        keyword,
		"archive_name":       keyword,
		"synced_file_id":     keyword,
		"synced_md5":         keyword,
		"synced_exported_at": date,
		"synced_modified_at": date,
		"synced_at":          date,
		"state":              keyword,
		"sync_started_at":    date,
		"last_error":         map[string]any{"type": "text"},
		"last_check_result":  keyword,
		"created_at":         date,
	}
}

// EnsureSubscriptionMapping adds the subscription fields to the sources
// index, creating the index if needed. The mapping update is additive, so a
// sources index created before subscriptions gains the fields in place. It
// runs at most once per client after succeeding.
func (c *OpenSearchClient) EnsureSubscriptionMapping(ctx context.Context) error {
	if c.subscriptionMappingReady.Load() {
		return nil
	}
	if err := c.getOrCreateSourcesIndex(ctx); err != nil {
		return fmt.Errorf("ensuring sources index: %w", err)
	}
	if err := c.putMapping(ctx, sourcesIndexName, map[string]any{"properties": subscriptionMappingProperties()}); err != nil {
		return fmt.Errorf("adding subscription fields to the sources index: %w", err)
	}
	c.subscriptionMappingReady.Store(true)
	return nil
}

// CreateSubscription records sub. It is create-only, so of two subscribes
// racing for one name, the second gets a NameTakenError.
func (c *OpenSearchClient) CreateSubscription(ctx context.Context, sub Subscription) error {
	if err := c.EnsureSubscriptionMapping(ctx); err != nil {
		return err
	}
	sub.RecordType = RecordTypeSubscription
	status, _, err := c.writeSubscription(ctx, http.MethodPut, "/_create/"+url.PathEscape(subscriptionID(sub.KB)), sub)
	if err != nil {
		return err
	}
	switch status {
	case http.StatusCreated, http.StatusOK:
		return nil
	case http.StatusConflict:
		return &NameTakenError{Name: sub.KB, By: "a subscription"}
	default:
		return fmt.Errorf("creating subscription failed with status %d", status)
	}
}

// GetSubscription returns kb's subscription, or ErrSubscriptionNotFound. A
// sync that died is reported as failed (see reportInterrupted).
func (c *OpenSearchClient) GetSubscription(ctx context.Context, kb string) (*Subscription, error) {
	sub, _, err := c.readSubscription(ctx, kb)
	if err != nil {
		return nil, err
	}
	if err := c.reportInterrupted(ctx, sub); err != nil {
		return nil, err
	}
	return sub, nil
}

// SyncInterruptedError is the last error reported for a sync that stopped
// without recording its outcome.
const SyncInterruptedError = "the last sync was interrupted"

// reportInterrupted reports a syncing subscription whose rebuild lock is no
// longer live as failed: a sync holds the lock until it has recorded its
// outcome, so the process running it died (or held the lock past its
// expiry). Only the returned value changes; the record is rewritten by the
// next sync or check.
func (c *OpenSearchClient) reportInterrupted(ctx context.Context, sub *Subscription) error {
	if sub.State != SubscriptionSyncing {
		return nil
	}
	live, err := c.liveLock(ctx, sub.KB, time.Now())
	if err != nil {
		return fmt.Errorf("checking whether '%s' is syncing: %w", sub.KB, err)
	}
	if !live {
		sub.State = SubscriptionFailed
		sub.LastError = SyncInterruptedError
	}
	return nil
}

// readSubscription returns kb's subscription and the version it was read at.
func (c *OpenSearchClient) readSubscription(ctx context.Context, kb string) (*Subscription, docVersion, error) {
	req, err := c.newAuthenticatedRequest(http.MethodGet, "/"+sourcesIndexName+"/_doc/"+url.PathEscape(subscriptionID(kb)), nil)
	if err != nil {
		return nil, docVersion{}, fmt.Errorf("creating subscription request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return nil, docVersion{}, fmt.Errorf("reading subscription: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, docVersion{}, fmt.Errorf("%w: %s", ErrSubscriptionNotFound, kb)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, docVersion{}, fmt.Errorf("reading subscription failed with status %d: %s", resp.StatusCode, string(body))
	}
	var v docVersion
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return nil, docVersion{}, fmt.Errorf("decoding subscription: %w", err)
	}
	if !v.Found {
		return nil, docVersion{}, fmt.Errorf("%w: %s", ErrSubscriptionNotFound, kb)
	}
	var sub Subscription
	if err := json.Unmarshal(v.Source, &sub); err != nil {
		return nil, docVersion{}, fmt.Errorf("decoding subscription: %w", err)
	}
	return &sub, v, nil
}

// ListSubscriptions returns every subscription, sorted by name, with syncs
// that died reported as failed (see reportInterrupted).
func (c *OpenSearchClient) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	hits, err := c.searchRecords(ctx, []map[string]any{termFilter("record_type", RecordTypeSubscription)})
	if err != nil {
		return nil, err
	}
	subs := make([]Subscription, 0, len(hits))
	for _, h := range hits {
		var s Subscription
		if err := json.Unmarshal(h, &s); err != nil {
			return nil, fmt.Errorf("decoding subscription: %w", err)
		}
		if err := c.reportInterrupted(ctx, &s); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].KB < subs[j].KB })
	return subs, nil
}

// UpdateSubscription applies change to kb's subscription and writes it back
// only if nobody wrote it in between, retrying a few times, so a check and a
// sync writing the same record never lose each other's fields.
func (c *OpenSearchClient) UpdateSubscription(ctx context.Context, kb string, change func(*Subscription)) (*Subscription, error) {
	for range 5 {
		sub, v, err := c.readSubscription(ctx, kb)
		if err != nil {
			return nil, err
		}
		change(sub)
		sub.RecordType = RecordTypeSubscription
		path := fmt.Sprintf("/_doc/%s?if_seq_no=%d&if_primary_term=%d", url.PathEscape(subscriptionID(kb)), v.SeqNo, v.PrimaryTerm)
		status, _, err := c.writeSubscription(ctx, http.MethodPut, path, *sub)
		if err != nil {
			return nil, err
		}
		switch status {
		case http.StatusOK, http.StatusCreated:
			return sub, nil
		case http.StatusConflict:
			continue
		default:
			return nil, fmt.Errorf("updating subscription failed with status %d", status)
		}
	}
	return nil, fmt.Errorf("could not update the subscription '%s': it kept changing", kb)
}

// DeleteSubscription removes kb's subscription record, or returns
// ErrSubscriptionNotFound.
func (c *OpenSearchClient) DeleteSubscription(ctx context.Context, kb string) error {
	req, err := c.newAuthenticatedRequest(http.MethodDelete, "/"+sourcesIndexName+"/_doc/"+url.PathEscape(subscriptionID(kb))+"?refresh=true", nil)
	if err != nil {
		return fmt.Errorf("creating subscription request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("deleting subscription: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrSubscriptionNotFound, kb)
	default:
		return fmt.Errorf("deleting subscription failed with status %d", resp.StatusCode)
	}
}

// writeSubscription sends sub to the sources index at path (relative to the
// index) with refresh, so a list right after sees it.
func (c *OpenSearchClient) writeSubscription(ctx context.Context, method, path string, sub Subscription) (int, docVersion, error) {
	body, err := json.Marshal(sub)
	if err != nil {
		return 0, docVersion{}, err
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	req, err := c.newAuthenticatedRequest(method, "/"+sourcesIndexName+path+sep+"refresh=true", bytes.NewReader(body))
	if err != nil {
		return 0, docVersion{}, fmt.Errorf("creating subscription request: %w", err)
	}
	resp, err := c.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return 0, docVersion{}, fmt.Errorf("writing subscription: %w", err)
	}
	defer resp.Body.Close()
	var v docVersion
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
			return 0, docVersion{}, fmt.Errorf("decoding subscription response: %w", err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	return resp.StatusCode, v, nil
}
