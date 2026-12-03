package knowledge

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
)

// ErrSourceAlreadyIngested signals that a source with the same identifier is
// already present and completed, and the caller did not request a forced
// re-ingest. Callers decide whether to skip (batch) or surface a conflict
// (single ingest over the API).
var ErrSourceAlreadyIngested = errors.New("source already ingested")

// IngestOptions carries the resolved inputs for ingesting a single source. It
// is the one place the ingest mechanics live, shared by the CLI and the daemon
// so their re-ingest semantics cannot diverge.
type IngestOptions struct {
	// FilePath is the local path to the file fed to Tika (a downloaded/crawled
	// temp file for URLs and repos, or a staged upload).
	FilePath string
	// FileName is recorded as the source's file name. Defaults to the base
	// name of FilePath; set it when FilePath is a temp file (uploads).
	FileName string
	// SourceID is the stable identifier used by forget and metadata. It is
	// unique within a knowledge base.
	SourceID string
	// TargetIndex is the full index name of the destination knowledge base.
	TargetIndex string
	// Label is the explicit label for this source. When empty, the base's
	// default label applies (stored _meta default, or the naming convention).
	Label string
	// Origin records where the content came from. When Kind is empty the
	// source is recorded as an upload of FileName.
	Origin Origin
	// RFP parses the file as a CSV of question,answer,source rows instead of
	// extracting it with Tika.
	RFP bool
	// WebMeta, from crawling a page, fills the title and author when the
	// extracted document has none.
	WebMeta *processing.WebMetadata
}

// SourceCompleted reports whether the base indexName holds a completed source
// with the given id.
func (c *OpenSearchClient) SourceCompleted(ctx context.Context, indexName, sourceID string) bool {
	existing, err := c.GetSourceMetadata(ctx, indexName, sourceID)
	return err == nil && existing.Status == StatusCompleted
}

// IngestSource runs the extraction + chunking pipeline for one source and
// bulk-indexes the result into the base's current generation. A source that
// already exists is replaced: its old chunks are removed once the new content
// has been extracted, and the fields a re-ingest must keep are carried over
// (see carryForward). A read-only base is refused. It does NOT itself skip already-completed sources —
// that policy belongs to the caller (see ErrSourceAlreadyIngested).
func (c *OpenSearchClient) IngestSource(ctx context.Context, tikaURL string, opts IngestOptions) (*SourceMetadata, error) {
	if opts.FilePath == "" {
		return nil, fmt.Errorf("no file to ingest for source %q", opts.SourceID)
	}
	fileName := opts.FileName
	if fileName == "" {
		fileName = filepath.Base(opts.FilePath)
	}
	origin := opts.Origin
	if origin.Kind == "" {
		origin = Origin{Kind: OriginUpload, Location: fileName}
	}

	generation, err := c.currentGeneration(ctx, opts.TargetIndex)
	if err != nil {
		return nil, err
	}
	if err := c.CheckWritable(ctx, opts.TargetIndex); err != nil {
		return nil, err
	}
	kb, err := KnowledgeBaseNameFromIndex(opts.TargetIndex)
	if err != nil {
		return nil, err
	}

	// Resolve the source's label: explicit > base default > naming convention.
	label := opts.Label
	if label == "" {
		if label, _, err = c.GetDefaultLabel(ctx, opts.TargetIndex); err != nil {
			return nil, fmt.Errorf("resolving base default label: %w", err)
		}
	}
	if err := ValidateLabel(label); err != nil {
		return nil, err
	}
	// Indexes created before labels existed lack the keyword mapping; without
	// it, dynamic mapping would type the field wrong on first write.
	if err := c.EnsureLabelMapping(ctx, opts.TargetIndex); err != nil {
		return nil, fmt.Errorf("ensuring label mapping: %w", err)
	}

	prev, err := c.sourceRecord(ctx, generation, opts.SourceID)
	if err != nil {
		return nil, fmt.Errorf("reading existing source: %w", err)
	}

	var result *processing.IngestResult
	if opts.RFP {
		result, err = processing.IngestRFP(opts.FilePath, opts.SourceID)
	} else {
		result, err = processing.Ingest(ctx, tikaURL, opts.FilePath, opts.SourceID)
	}
	if err != nil {
		return nil, fmt.Errorf("ingest pipeline failed: %w", err)
	}

	chunkOverlap := processing.DefaultChunkOverlap
	if opts.RFP {
		chunkOverlap = 0
	}

	// Re-ingesting unchanged content re-embeds nothing: the chunks would come
	// out the same. Only the times the origin was read move, and any check
	// result is cleared (the source matches its origin).
	if prev != nil && sameContent(prev, result, label, chunkOverlap) {
		ts := now()
		if err := c.updateSourceFields(ctx, generation, opts.SourceID, map[string]any{
			"last_checked_at": ts,
			"updated_at":      ts,
			"origin":          origin,
			"check_result":    nil,
			"check_error":     nil,
		}); err != nil {
			return nil, fmt.Errorf("updating source record: %w", err)
		}
		unchanged := *prev
		unchanged.LastCheckedAt, unchanged.UpdatedAt, unchanged.Origin = ts, ts, origin
		unchanged.CheckResult, unchanged.CheckError = "", ""
		return &unchanged, nil
	}

	ts := now()
	meta := SourceMetadata{
		KB:            kb,
		Generation:    generation,
		SourceID:      opts.SourceID,
		FileName:      fileName,
		Checksum:      result.Checksum,
		IndexName:     opts.TargetIndex,
		ChunkCount:    len(result.Chunks),
		ChunkSize:     processing.DefaultChunkSize,
		ChunkOverlap:  chunkOverlap,
		ContentLength: result.ContentLength,
		Label:         label,
		Status:        StatusProcessing,
		Origin:        origin,
		IngestedAt:    ts,
		UpdatedAt:     ts,
		LastCheckedAt: ts,
		LastChangedAt: ts,
	}
	if opts.RFP {
		meta.ContentType = "text/csv"
	}
	if result.TikaMetadata != nil {
		meta.ContentType = result.TikaMetadata.ContentType
		meta.Title = result.TikaMetadata.Title
		meta.Author = result.TikaMetadata.Author
		meta.Language = result.TikaMetadata.Language
	}
	if opts.WebMeta != nil {
		if meta.Title == "" {
			meta.Title = opts.WebMeta.Title
		}
		if meta.Author == "" {
			meta.Author = opts.WebMeta.Author
		}
	}
	meta = carryForward(prev, meta)

	docs := make([]Document, len(result.Chunks))
	for i, chunk := range result.Chunks {
		docs[i] = Document{Content: chunk.Content, SourceID: chunk.SourceID, Label: label, CreatedAt: chunk.CreatedAt}
	}

	// Replacing an existing source: the new chunks replace the old ones only
	// once all of them are written, and the record is written last, so a
	// failure leaves the source serving its previous content with its
	// previous record.
	if prev != nil {
		if err := c.replaceChunks(ctx, opts.TargetIndex, opts.SourceID, docs); err != nil {
			return nil, err
		}
		meta.Status = StatusCompleted
		if err := c.IndexSourceMetadata(ctx, meta); err != nil {
			return nil, fmt.Errorf("writing source metadata: %w", err)
		}
		return &meta, nil
	}

	// A new source: its record is visible as processing while it is indexed.
	if err := c.IndexSourceMetadata(ctx, meta); err != nil {
		return nil, fmt.Errorf("writing source metadata: %w", err)
	}
	if err := c.replaceChunks(ctx, opts.TargetIndex, opts.SourceID, docs); err != nil {
		_ = c.UpdateSourceStatus(ctx, generation, opts.SourceID, StatusFailed)
		return nil, err
	}
	if err := c.UpdateSourceStatus(ctx, generation, opts.SourceID, StatusCompleted); err != nil {
		return nil, fmt.Errorf("updating source status: %w", err)
	}
	meta.Status = StatusCompleted
	return &meta, nil
}

// sameContent reports whether re-ingesting would reproduce prev's chunks:
// the same content (checksum), label and chunking, and prev completed.
func sameContent(prev *SourceMetadata, result *processing.IngestResult, label string, chunkOverlap int) bool {
	return prev.Status == StatusCompleted &&
		prev.Checksum == result.Checksum &&
		prev.Label == label &&
		prev.ChunkSize == processing.DefaultChunkSize &&
		prev.ChunkOverlap == chunkOverlap &&
		prev.ChunkCount == len(result.Chunks)
}

// carryForward returns next with the fields a re-ingest keeps from the
// source's previous record: the first ingest time, verification, review and
// description fields. Last-checked always moves to next's time; last-changed
// moves only when the content checksum changed. With no previous record, next
// is returned unchanged.
func carryForward(prev *SourceMetadata, next SourceMetadata) SourceMetadata {
	if prev == nil {
		return next
	}
	if prev.IngestedAt != "" {
		next.IngestedAt = prev.IngestedAt
	}
	if prev.Checksum == next.Checksum && prev.LastChangedAt != "" {
		next.LastChangedAt = prev.LastChangedAt
	}
	next.LastVerifiedAt = prev.LastVerifiedAt
	next.VerifiedBy = prev.VerifiedBy
	next.ReviewIntervalDays = prev.ReviewIntervalDays
	next.Description = prev.Description
	next.DescriptionSource = prev.DescriptionSource
	return next
}

// RecordRepoGroup writes a repository ingest's group into the base's current
// generation and returns it with its base fields filled in. Files ingested
// from the repository reference it through RepoFileOrigin.
func (c *OpenSearchClient) RecordRepoGroup(ctx context.Context, indexName string, group RepoGroup) (RepoGroup, error) {
	generation, err := c.currentGeneration(ctx, indexName)
	if err != nil {
		return group, err
	}
	kb, err := KnowledgeBaseNameFromIndex(indexName)
	if err != nil {
		return group, err
	}
	ts := now()
	group.KB = kb
	group.Generation = generation
	group.IndexName = indexName
	group.IngestedAt = ts
	group.LastCheckedAt = ts // the repository was just listed
	// Re-ingesting the same repository, branch, path and extensions rewrites
	// its group record; it keeps the date the repository was first added,
	// and its token label unless the re-ingest names one.
	var existing RepoGroup
	if found, err := c.getRecord(ctx, recordID(generation, RecordTypeGroup, group.GroupID), &existing); err == nil && found {
		if existing.IngestedAt != "" {
			group.IngestedAt = existing.IngestedAt
		}
		if group.TokenLabel == "" {
			group.TokenLabel = existing.TokenLabel
		}
	}
	if err := c.IndexRepoGroup(ctx, group); err != nil {
		return group, fmt.Errorf("recording repository group: %w", err)
	}
	return group, nil
}

// RepoFileOrigin is the origin of one file from a repository group.
func RepoFileOrigin(group RepoGroup, entry processing.RepoEntry) Origin {
	return Origin{
		Kind:     group.Origin.Kind,
		Location: RepoLocation(group.Origin.Location, entry.Path),
		Version:  entry.SHA,
		GroupID:  group.GroupID,
	}
}
