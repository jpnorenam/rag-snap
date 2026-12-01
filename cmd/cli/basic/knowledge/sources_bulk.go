package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// sourceMetadataBatchSize is how many source metadata records one bulk request
// writes. A record is a few hundred bytes, so a batch stays far below any
// request size limit while turning one round trip per record into one per
// batch.
const sourceMetadataBatchSize = 100

// maxReportedSourceFailures caps how many failed records a bulk error lists by
// id; the rest are counted.
const maxReportedSourceFailures = 10

// SourceWriteFailure is one source metadata record a bulk write rejected.
type SourceWriteFailure struct {
	SourceID string
	Status   int
	Reason   string
}

// SourceBulkError reports the records a bulk write rejected while the request
// as a whole succeeded. Records not listed were written.
type SourceBulkError struct {
	Failures []SourceWriteFailure
}

func (e *SourceBulkError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d source metadata record(s) failed to write:", len(e.Failures))
	for i, f := range e.Failures {
		if i == maxReportedSourceFailures {
			fmt.Fprintf(&b, "\n  … and %d more", len(e.Failures)-i)
			break
		}
		fmt.Fprintf(&b, "\n  %q: HTTP %d: %s", f.SourceID, f.Status, f.Reason)
	}
	return b.String()
}

// bulkIndexSourceMetadata writes metas to the sources index in one _bulk
// request. Each record is an "index" action whose _id is its source id, so it
// creates or fully replaces the document exactly as IndexSourceMetadata does,
// and a later record with the same id overwrites an earlier one. No ingest
// pipeline is applied: these are metadata, not chunks to embed.
//
// The caller ensures the sources index exists. written counts the records
// OpenSearch accepted. When some records are rejected the error is a
// *SourceBulkError naming each one; a failed request returns a plain error and
// written is 0.
func (c *OpenSearchClient) bulkIndexSourceMetadata(ctx context.Context, metas []SourceMetadata) (written int, err error) {
	if len(metas) == 0 {
		return 0, nil
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // Encode appends the newline NDJSON needs.
	for i := range metas {
		action := map[string]any{"index": map[string]any{"_index": sourcesIndexName, "_id": metas[i].SourceID}}
		if err := enc.Encode(action); err != nil {
			return 0, fmt.Errorf("encoding bulk action for source %q: %w", metas[i].SourceID, err)
		}
		if err := enc.Encode(metas[i]); err != nil {
			return 0, fmt.Errorf("encoding source metadata %q: %w", metas[i].SourceID, err)
		}
	}

	resp, err := c.performAs(ctx, http.MethodPost, "/_bulk", "application/x-ndjson", &buf)
	if err != nil {
		return 0, fmt.Errorf("bulk writing source metadata: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, fmt.Errorf("reading bulk response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("bulk source metadata request returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Errors bool `json:"errors"`
		Items  []struct {
			Index struct {
				ID     string `json:"_id"`
				Status int    `json:"status"`
				Error  *struct {
					Type   string `json:"type"`
					Reason string `json:"reason"`
				} `json:"error"`
			} `json:"index"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return 0, fmt.Errorf("parsing bulk response: %w", err)
	}
	if len(parsed.Items) != len(metas) {
		return 0, fmt.Errorf("bulk response has %d items for %d source metadata records", len(parsed.Items), len(metas))
	}

	var failures []SourceWriteFailure
	for i, item := range parsed.Items {
		if item.Index.Status >= 200 && item.Index.Status < 300 && item.Index.Error == nil {
			written++
			continue
		}
		f := SourceWriteFailure{SourceID: item.Index.ID, Status: item.Index.Status}
		if f.SourceID == "" {
			f.SourceID = metas[i].SourceID // items come back in request order
		}
		if item.Index.Error != nil {
			f.Reason = item.Index.Error.Type + ": " + item.Index.Error.Reason
		}
		failures = append(failures, f)
	}
	if len(failures) > 0 {
		return written, &SourceBulkError{Failures: failures}
	}
	return written, nil
}

// sourceMetadataWriter buffers source metadata records and writes them in
// batches of sourceMetadataBatchSize (see bulkIndexSourceMetadata). It stops
// at the first batch that fails, like the one-record-at-a-time writes it
// replaces; records already written stay written.
type sourceMetadataWriter struct {
	client  *OpenSearchClient
	pending []SourceMetadata
	written int
}

// newSourceMetadataWriter ensures the sources index exists once, up front,
// instead of once per record.
func newSourceMetadataWriter(ctx context.Context, client *OpenSearchClient) (*sourceMetadataWriter, error) {
	if err := client.getOrCreateSourcesIndex(ctx); err != nil {
		return nil, fmt.Errorf("ensuring sources index: %w", err)
	}
	return &sourceMetadataWriter{client: client, pending: make([]SourceMetadata, 0, sourceMetadataBatchSize)}, nil
}

// Add queues meta, writing the batch when it is full.
func (w *sourceMetadataWriter) Add(ctx context.Context, meta SourceMetadata) error {
	w.pending = append(w.pending, meta)
	if len(w.pending) < sourceMetadataBatchSize {
		return nil
	}
	return w.Flush(ctx)
}

// Flush writes whatever is queued.
func (w *sourceMetadataWriter) Flush(ctx context.Context) error {
	n, err := w.client.bulkIndexSourceMetadata(ctx, w.pending)
	w.written += n
	w.pending = w.pending[:0]
	return err
}

// Written is the number of records OpenSearch has accepted so far.
func (w *sourceMetadataWriter) Written() int {
	return w.written
}
