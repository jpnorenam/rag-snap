package apiclient

import (
	"context"
)

// GdriveStatus is the daemon's Google Drive connection state. It never carries
// a token.
type GdriveStatus struct {
	Configured bool   `json:"configured"`
	Connected  bool   `json:"connected"`
	Pending    bool   `json:"pending"`
	Account    string `json:"account,omitempty"`
	Error      string `json:"error,omitempty"`
	// Publish is the separate publish connection (absent on older daemons).
	Publish GdriveConnection `json:"publish"`
}

// GdriveConnection is one Drive connection's state.
type GdriveConnection struct {
	Connected bool   `json:"connected"`
	Pending   bool   `json:"pending"`
	Account   string `json:"account,omitempty"`
	Error     string `json:"error,omitempty"`
}

// GdrivePublishConnect starts the daemon's publish sign-in (drive.file) and
// returns the Google consent URL.
func (c *Client) GdrivePublishConnect(ctx context.Context) (string, error) {
	var out struct {
		ConsentURL string `json:"consent_url"`
	}
	if err := c.Sync(ctx, "POST", "/1.0/knowledge/gdrive/publish/connect", nil, &out); err != nil {
		return "", err
	}
	return out.ConsentURL, nil
}

// GdrivePublishDisconnect deletes the daemon's publish token.
func (c *Client) GdrivePublishDisconnect(ctx context.Context) error {
	return c.Sync(ctx, "POST", "/1.0/knowledge/gdrive/publish/disconnect", nil, nil)
}

// GdriveArchive is one .tar.gz archive found in Drive.
type GdriveArchive struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Size     int64  `json:"size"`
	Modified string `json:"modified,omitempty"`
	MD5      string `json:"md5,omitempty"`
	Created  string `json:"created,omitempty"`
}

// GdriveResolution is a Drive URL resolved by the daemon: "folder" or "file",
// and the archives it holds.
type GdriveResolution struct {
	Kind     string          `json:"kind"`
	Archives []GdriveArchive `json:"archives"`
}

// GdriveStatus reports whether the daemon has Drive configured and connected.
func (c *Client) GdriveStatus(ctx context.Context) (*GdriveStatus, error) {
	var st GdriveStatus
	if err := c.Sync(ctx, "GET", "/1.0/knowledge/gdrive/status", nil, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// GdriveConnect starts the daemon's Drive sign-in and returns the Google
// consent URL to open. The daemon finishes the flow itself; poll GdriveStatus
// until it is no longer pending.
func (c *Client) GdriveConnect(ctx context.Context) (string, error) {
	var out struct {
		ConsentURL string `json:"consent_url"`
	}
	if err := c.Sync(ctx, "POST", "/1.0/knowledge/gdrive/connect", nil, &out); err != nil {
		return "", err
	}
	return out.ConsentURL, nil
}

// GdriveResolve resolves a Drive folder or file URL into its archives, using
// the daemon's Drive connection.
func (c *Client) GdriveResolve(ctx context.Context, driveURL string) (*GdriveResolution, error) {
	var res GdriveResolution
	if err := c.Sync(ctx, "POST", "/1.0/knowledge/gdrive/resolve", map[string]any{"url": driveURL}, &res); err != nil {
		return nil, err
	}
	if res.Archives == nil {
		res.Archives = []GdriveArchive{}
	}
	return &res, nil
}

// GdriveImport starts importing one Drive archive and returns the operation
// URL. An empty target lets the daemon derive the name from the archive name.
func (c *Client) GdriveImport(ctx context.Context, archive GdriveArchive, target string, force bool) (string, error) {
	body := map[string]any{"id": archive.ID, "name": archive.Name, "force": force}
	if target != "" {
		body["target"] = target
	}
	return c.Async(ctx, "POST", "/1.0/knowledge/gdrive/import", body)
}
