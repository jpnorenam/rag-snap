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

// UploadDriveArchive uploads the file at path into the Drive folder as name,
// reporting progress (bytes sent, total) after each chunk. accessToken must
// carry the drive.file scope.
func UploadDriveArchive(ctx context.Context, folderID, name, path, accessToken string, progress func(done, total int64)) (*DriveUpload, error) {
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

	session, err := openUploadSession(ctx, client, folderID, name, total, accessToken)
	if err != nil {
		return nil, err
	}

	var offset int64
	failures := 0
	for {
		done, next, err := sendChunk(ctx, client, f, session, offset, total, accessToken)
		if done != nil {
			if progress != nil {
				progress(total, total)
			}
			up := done.upload()
			return &up, nil
		}
		if err == nil {
			offset = next
			failures = 0
			if progress != nil {
				progress(offset, total)
			}
			continue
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
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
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
