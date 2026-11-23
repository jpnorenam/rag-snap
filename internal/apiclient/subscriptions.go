package apiclient

import (
	"context"
	"net/url"
)

// Subscription is the daemon's view of a Drive subscription.
type Subscription struct {
	Name             string `json:"name"`
	FolderID         string `json:"folder_id"`
	FolderURL        string `json:"folder_url"`
	FolderName       string `json:"folder_name,omitempty"`
	ArchiveName      string `json:"archive_name"`
	State            string `json:"state"`
	SyncedFileID     string `json:"synced_file_id,omitempty"`
	SyncedMD5        string `json:"synced_md5,omitempty"`
	SyncedModifiedAt string `json:"synced_modified_at,omitempty"`
	SyncedExportedAt string `json:"synced_exported_at,omitempty"`
	SyncedAt         string `json:"synced_at,omitempty"`
	SyncStartedAt    string `json:"sync_started_at,omitempty"`
	LastCheckResult  string `json:"last_check_result,omitempty"`
	LastCheckedAt    string `json:"last_checked_at,omitempty"`
	LastError        string `json:"last_error,omitempty"`
	CreatedAt        string `json:"created_at,omitempty"`
}

// SubscriptionSummary is the subscription state attached to a knowledge base
// in the knowledge list and detail views.
type SubscriptionSummary struct {
	State            string `json:"state"`
	SyncedAt         string `json:"synced_at,omitempty"`
	SyncedModifiedAt string `json:"synced_modified_at,omitempty"`
}

// SubscriptionCheck is one subscription's check result. Result is empty when
// Error is set.
type SubscriptionCheck struct {
	Name    string         `json:"name"`
	Result  string         `json:"result,omitempty"`
	Archive *GdriveArchive `json:"archive,omitempty"`
	Error   string         `json:"error,omitempty"`
}

// ListSubscriptions lists the daemon's Drive subscriptions.
func (c *Client) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	var subs []Subscription
	if err := c.Sync(ctx, "GET", "/1.0/knowledge-subscriptions", nil, &subs); err != nil {
		return nil, err
	}
	if subs == nil {
		subs = []Subscription{}
	}
	return subs, nil
}

// GetSubscription returns one Drive subscription.
func (c *Client) GetSubscription(ctx context.Context, name string) (*Subscription, error) {
	var sub Subscription
	if err := c.Sync(ctx, "GET", "/1.0/knowledge-subscriptions/"+url.PathEscape(name), nil, &sub); err != nil {
		return nil, err
	}
	return &sub, nil
}

// AddSubscription subscribes to an archive in a Drive folder and returns the
// URL of the operation running the first sync. An empty name lets the daemon
// derive it from the archive name.
func (c *Client) AddSubscription(ctx context.Context, folderURL, archive, name string) (string, error) {
	body := map[string]any{"url": folderURL, "archive": archive}
	if name != "" {
		body["name"] = name
	}
	return c.Async(ctx, "POST", "/1.0/knowledge-subscriptions", body)
}

// CheckSubscriptions checks the named subscriptions (all when names is empty)
// for updates.
func (c *Client) CheckSubscriptions(ctx context.Context, names []string) ([]SubscriptionCheck, error) {
	body := map[string]any{}
	if len(names) > 0 {
		body["names"] = names
	}
	var out []SubscriptionCheck
	if err := c.Sync(ctx, "POST", "/1.0/knowledge-subscriptions/check", body, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []SubscriptionCheck{}
	}
	return out, nil
}

// SyncSubscription starts a sync and returns its operation URL.
func (c *Client) SyncSubscription(ctx context.Context, name string, force bool) (string, error) {
	return c.Async(ctx, "POST", "/1.0/knowledge-subscriptions/"+url.PathEscape(name)+"/sync", map[string]any{"force": force})
}

// RemoveSubscription deletes a subscription and its base, returning the
// number of source records removed.
func (c *Client) RemoveSubscription(ctx context.Context, name string) (int, error) {
	var out struct {
		SourcesRemoved int `json:"sources_removed"`
	}
	if err := c.Sync(ctx, "DELETE", "/1.0/knowledge-subscriptions/"+url.PathEscape(name), nil, &out); err != nil {
		return 0, err
	}
	return out.SourcesRemoved, nil
}
