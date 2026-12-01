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
	"strconv"
	"strings"
	"time"
)

// Uploading archives to Drive with the resumable upload protocol: open a
// session, send the file in chunks, and after a failed chunk ask the session
// how much it holds and continue from there, so a large archive survives a
// dropped connection without starting over.

// driveUploadBase is the Drive upload endpoint; a variable so tests can point
// it at a fake server.
var driveUploadBase = "https://www.googleapis.com/upload/drive/v3/files"

// driveUploadChunk is the size of each uploaded chunk. Drive requires a
// multiple of 256 KiB for every chunk but the last; a variable for tests.
var driveUploadChunk int64 = 8 << 20

// driveUploadRetries is how many failures in a row an upload survives.
const driveUploadRetries = 5

// driveUploadBackoff is the wait before retry n (1-based); a variable so tests
// do not sleep.
var driveUploadBackoff = func(n int) time.Duration { return time.Duration(1<<(n-1)) * time.Second }

// DriveUpload is a file an upload created.
type DriveUpload struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	WebLink string `json:"web_link"`
}

// ErrDriveFolderNotFound is returned when Drive cannot see the target folder
// with the publish connection: it does not exist, or the drive.file scope has
// no access to it.
var ErrDriveFolderNotFound = errors.New("the Drive folder was not found or this connection cannot write to it")

// driveFileResponse is the JSON Drive returns for a created file; size is a
// string in the Drive API.
type driveFileResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Size        string `json:"size"`
	WebViewLink string `json:"webViewLink"`
}

func (r driveFileResponse) upload() DriveUpload {
	size, _ := strconv.ParseInt(r.Size, 10, 64)
	return DriveUpload{ID: r.ID, Name: r.Name, Size: size, WebLink: r.WebViewLink}
}

// TokenSource returns a valid access token; it is asked before every request,
// so an upload that outlives a token (an hour) carries on with a fresh one.
type TokenSource func(ctx context.Context) (string, error)

// StaticToken is a TokenSource that always returns token.
func StaticToken(token string) TokenSource {
	return func(context.Context) (string, error) { return token, nil }
}

// UploadDriveArchive uploads the file at path into the Drive folder as name,
// reporting progress (bytes sent, total) after each chunk. The token must
// carry the drive.file scope.
func UploadDriveArchive(ctx context.Context, folderID, name, path string, token TokenSource, progress func(done, total int64)) (*DriveUpload, error) {
	f, err := os.Open(path) //nolint:gosec // path is the archive this process just wrote
	if err != nil {
		return nil, fmt.Errorf("opening archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("reading archive size: %w", err)
	}
	total := fi.Size()
	if total == 0 {
		return nil, fmt.Errorf("archive %s is empty", filepath.Base(path))
	}
	client := &http.Client{Timeout: 5 * time.Minute}

	accessToken, err := token(ctx)
	if err != nil {
		return nil, fmt.Errorf("publish connection: %w", err)
	}
	session, err := openUploadSession(ctx, client, folderID, name, total, accessToken)
	if err != nil {
		return nil, err
	}

	var offset int64
	failures := 0
	for {
		if accessToken, err = token(ctx); err != nil {
			return nil, fmt.Errorf("publish connection: %w", err)
		}
		done, next, err := sendChunk(ctx, client, f, session, offset, total, accessToken)
		if done != nil {
			if progress != nil {
				progress(total, total)
			}
			up := done.upload()
			return &up, nil
		}
		if err == nil && next > offset {
			offset = next
			failures = 0
			if progress != nil {
				progress(offset, total)
			}
			continue
		}
		if err == nil {
			// Drive answered but holds no more than before: retry like a
			// failure, so a session that never advances cannot loop forever.
			err = fmt.Errorf("uploading %s: Drive accepted nothing past byte %d", name, offset)
		}
		var perm *permanentUploadError
		if errors.As(err, &perm) || ctx.Err() != nil {
			return nil, err
		}
		failures++
		if failures > driveUploadRetries {
			return nil, fmt.Errorf("uploading %s: giving up after %d failed attempts: %w", name, failures, err)
		}
		select {
		case <-time.After(driveUploadBackoff(failures)):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		// Ask the session how much it holds before resending.
		if accessToken, err = token(ctx); err != nil {
			return nil, fmt.Errorf("publish connection: %w", err)
		}
		done, next, qerr := queryUploadSession(ctx, client, session, total, accessToken)
		if done != nil {
			up := done.upload()
			return &up, nil
		}
		if qerr == nil {
			offset = next
		}
	}
}

// permanentUploadError is a failure that retrying cannot fix (a 4xx).
type permanentUploadError struct{ err error }

func (e *permanentUploadError) Error() string { return e.err.Error() }
func (e *permanentUploadError) Unwrap() error { return e.err }

// openUploadSession starts a resumable upload and returns its session URL.
func openUploadSession(ctx context.Context, client *http.Client, folderID, name string, total int64, accessToken string) (string, error) {
	meta, err := json.Marshal(map[string]any{"name": name, "parents": []string{folderID}, "mimeType": "application/gzip"})
	if err != nil {
		return "", err
	}
	q := url.Values{"uploadType": {"resumable"}, "fields": {"id,name,size,webViewLink"}}
	setAllDrives(q, false)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, driveUploadBase+"?"+q.Encode(), bytes.NewReader(meta)) //nolint:gosec // fixed Drive API base
	if err != nil {
		return "", fmt.Errorf("building upload request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	req.Header.Set("X-Upload-Content-Type", "application/gzip")
	req.Header.Set("X-Upload-Content-Length", strconv.FormatInt(total, 10))
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("starting upload: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", fmt.Errorf("%w (Drive said: %s)", ErrDriveFolderNotFound, driveErrorMessage(body))
	case resp.StatusCode != http.StatusOK:
		return "", fmt.Errorf("starting upload: HTTP %d: %s", resp.StatusCode, driveErrorMessage(body))
	}
	session := resp.Header.Get("Location")
	if session == "" {
		return "", fmt.Errorf("starting upload: Drive returned no session URL")
	}
	return session, nil
}

// sendChunk sends the chunk starting at offset. It returns the created file
// when the upload is complete, else the next offset the session expects.
func sendChunk(ctx context.Context, client *http.Client, f *os.File, session string, offset, total int64, accessToken string) (done *driveFileResponse, next int64, err error) {
	end := offset + driveUploadChunk
	if end > total {
		end = total
	}
	section := io.NewSectionReader(f, offset, end-offset)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, section)
	if err != nil {
		return nil, 0, &permanentUploadError{fmt.Errorf("building chunk request: %w", err)}
	}
	req.ContentLength = end - offset
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, end-1, total))
	return uploadResponse(client, req, offset)
}

// queryUploadSession asks the session how many bytes it holds.
func queryUploadSession(ctx context.Context, client *http.Client, session string, total int64, accessToken string) (done *driveFileResponse, next int64, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, session, http.NoBody)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Range", fmt.Sprintf("bytes */%d", total))
	return uploadResponse(client, req, 0)
}

// uploadResponse sends a session request and reads Drive's answer: 200/201
// with the file when complete, 308 with the received range when not.
func uploadResponse(client *http.Client, req *http.Request, offset int64) (done *driveFileResponse, next int64, err error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, offset, fmt.Errorf("uploading: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	switch {
	case resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated:
		var file driveFileResponse
		if err := json.Unmarshal(body, &file); err != nil {
			return nil, offset, &permanentUploadError{fmt.Errorf("parsing upload result: %w", err)}
		}
		return &file, 0, nil
	case resp.StatusCode == http.StatusPermanentRedirect: // 308 Resume Incomplete
		return nil, receivedUpTo(resp.Header.Get("Range")), nil
	// 401: the token expired mid-upload; the retry asks the source for a
	// fresh one.
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusUnauthorized:
		return nil, offset, fmt.Errorf("uploading: HTTP %d: %s", resp.StatusCode, driveErrorMessage(body))
	default:
		return nil, offset, &permanentUploadError{fmt.Errorf("uploading: HTTP %d: %s", resp.StatusCode, driveErrorMessage(body))}
	}
}

// receivedUpTo reads a "bytes=0-N" Range header as the next offset, N+1; no
// header means nothing was received.
func receivedUpTo(rangeHeader string) int64 {
	_, last, ok := strings.Cut(strings.TrimPrefix(rangeHeader, "bytes="), "-")
	if !ok {
		return 0
	}
	n, err := strconv.ParseInt(last, 10, 64)
	if err != nil {
		return 0
	}
	return n + 1
}

// driveErrorMessage extracts error.message from a Drive error body, or the
// trimmed body.
func driveErrorMessage(body []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return strings.TrimSpace(string(body))
}

// keepUploads is how many of this account's uploads of an archive a publish
// keeps: the new one, and the previous one as a fallback.
const keepUploads = 2

// ownUpload is one file this app uploaded with the publish connection.
type ownUpload struct {
	ID      string `json:"id"`
	Created string `json:"createdTime"`
}

// listOwnUploads lists this connection's files named name in folderID, newest
// first. With the drive.file scope Drive returns only files this app created
// with this account, so uploads by others or by hand never appear.
func listOwnUploads(ctx context.Context, folderID, name, accessToken string) ([]ownUpload, error) {
	q := url.Values{
		"q": {fmt.Sprintf("'%s' in parents and name = '%s' and trashed = false",
			driveQueryEscape(folderID), driveQueryEscape(name))},
		"orderBy":  {"createdTime desc"},
		"fields":   {"files(id,createdTime)"},
		"pageSize": {"100"},
	}
	setAllDrives(q, true)
	resp, err := driveGET(ctx, &http.Client{Timeout: 30 * time.Second}, driveAPIBase+"?"+q.Encode(), accessToken)
	if err != nil {
		return nil, fmt.Errorf("listing uploads: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("listing uploads: HTTP %d: %s", resp.StatusCode, driveErrorMessage(body))
	}
	var page struct {
		Files []ownUpload `json:"files"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		return nil, fmt.Errorf("parsing upload listing: %w", err)
	}
	return page.Files, nil
}

// trashDriveFile moves a file to the Drive trash, where it can be restored
// for 30 days.
func trashDriveFile(ctx context.Context, fileID, accessToken string) error {
	q := url.Values{}
	setAllDrives(q, false)
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, driveAPIBase+"/"+url.PathEscape(fileID)+"?"+q.Encode(), //nolint:gosec // fixed Drive API base
		strings.NewReader(`{"trashed":true}`))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, driveErrorMessage(body))
	}
	return nil
}

// trimOwnUploads keeps this account's newest keepUploads uploads of name in
// folderID and trashes the rest. It returns how many it trashed and a warning
// per failure; a failure never undoes the publish.
func trimOwnUploads(ctx context.Context, folderID, name, accessToken string) (removed int, warnings []string) {
	uploads, err := listOwnUploads(ctx, folderID, name, accessToken)
	if err != nil {
		return 0, []string{fmt.Sprintf("older uploads of %s were not cleaned up: %v", name, err)}
	}
	if len(uploads) <= keepUploads {
		return 0, nil
	}
	for _, u := range uploads[keepUploads:] {
		if err := trashDriveFile(ctx, u.ID, accessToken); err != nil {
			warnings = append(warnings, fmt.Sprintf("could not move the upload of %s from %s to the trash: %v", name, u.Created, err))
			continue
		}
		removed++
	}
	return removed, warnings
}

// driveQueryEscape escapes a value for a Drive query string literal.
func driveQueryEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s)
}
