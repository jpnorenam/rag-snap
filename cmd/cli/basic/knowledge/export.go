package knowledge

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// ArchiveVersion is the manifest version this release writes and accepts.
const ArchiveVersion = "2"

// ExportManifest describes the contents of an exported knowledge base.
type ExportManifest struct {
	Version        string          `json:"version"`
	KBName         string          `json:"kb_name"`
	IndexName      string          `json:"index_name,omitempty"`
	ExportedAt     string          `json:"exported_at"`
	SourceCount    int             `json:"source_count"`
	ChunkCount     int             `json:"chunk_count"`
	EmbeddingModel *ArchiveModel   `json:"embedding_model,omitempty"`
	Settings       ArchiveSettings `json:"settings"`
}

// ArchiveModel identifies the embedding model that produced an archive's
// vectors. Vectors from different models are not comparable.
type ArchiveModel struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (m ArchiveModel) String() string { return m.Name + " " + m.Version }

// LocalEmbeddingModel is the embedding model this release deploys.
func LocalEmbeddingModel() ArchiveModel {
	return ArchiveModel{Name: DefaultSentenceTransformerName, Version: defaultSentenceTransformerVersion}
}

// ArchiveSettings are the base settings that travel with an archive.
type ArchiveSettings struct {
	DefaultLabel string `json:"default_label,omitempty"`
}

// ExportOptions configures a knowledge base export.
type ExportOptions struct {
	OutputDir string
	Compress  bool
	// Out receives the progress lines and elasticdump's output; nil is the
	// terminal. When set, elasticdump's error output is kept and added to the
	// error instead of being printed.
	Out io.Writer
}

// findElasticdump locates the elasticdump binary, preferring the snap-bundled copy.
// Also returns the directory that contains the node binary so it can be added to
// the subprocess PATH (elasticdump has a #!/usr/bin/env node shebang).
func findElasticdump() (bin, nodeDir string, err error) {
	snapDir := os.Getenv("SNAP")
	if snapDir != "" {
		candidate := filepath.Join(snapDir, "usr", "bin", "elasticdump")
		if _, statErr := os.Stat(candidate); statErr == nil {
			return candidate, filepath.Join(snapDir, "usr", "bin"), nil
		}
	}
	bin, err = exec.LookPath("elasticdump")
	if err != nil {
		return "", "", err
	}
	if nodePath, lookErr := exec.LookPath("node"); lookErr == nil {
		nodeDir = filepath.Dir(nodePath)
	}
	return bin, nodeDir, nil
}

// runElasticdump executes elasticdump with the given args, streaming stdout/stderr live.
// nodeDir, when non-empty, is prepended to PATH so the elasticdump shebang can resolve node.
// NODE_TLS_REJECT_UNAUTHORIZED=0 disables TLS verification at the Node.js runtime level,
// matching the Go client's InsecureSkipVerify behavior for self-signed OpenSearch certs.
func runElasticdump(ctx context.Context, bin, nodeDir string, args []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	env := append(os.Environ(), "NODE_TLS_REJECT_UNAUTHORIZED=0")
	if nodeDir != "" {
		env = append(env, "PATH="+nodeDir+":"+os.Getenv("PATH"))
	}
	cmd.Env = env
	return cmd.Run()
}

// ExportKnowledgeBase exports a knowledge base to a directory (or a .tar.gz
// archive): data.json (chunks with their embeddings), sources.json (source and
// repository-group records, without the base and generation they came from)
// and manifest.json (version 2: counts, embedding model, settings). Everything
// is read from the generation the base serves when the export starts, so a
// rebuild finishing meanwhile cannot mix two generations into one archive.
func ExportKnowledgeBase(ctx context.Context, client *OpenSearchClient, kbName string, opts ExportOptions) error {
	indexName := FullIndexName(kbName)
	out, dumpErr := io.Writer(os.Stdout), io.Writer(os.Stderr)
	var dumpLog bytes.Buffer
	if opts.Out != nil {
		out, dumpErr = opts.Out, &dumpLog
	}

	outputDir := opts.OutputDir
	if outputDir == "" {
		outputDir = fmt.Sprintf("./%s-export", kbName)
	}

	generation, err := client.currentGeneration(ctx, indexName)
	if err != nil {
		if errors.Is(err, ErrKnowledgeBaseNotFound) {
			return fmt.Errorf("knowledge base '%s' not found — run 'knowledge create %s' first", kbName, kbName)
		}
		return err
	}
	label, _, err := client.GetDefaultLabel(ctx, indexName)
	if err != nil {
		return fmt.Errorf("reading the default label: %w", err)
	}

	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return fmt.Errorf("creating output directory: %w", err)
	}
	// A previous v1 export into the same directory would leave a stale
	// mapping.json behind.
	_ = os.Remove(filepath.Join(outputDir, "mapping.json"))
	// The manifest is written last; a missing manifest marks an incomplete export.
	manifestPath := filepath.Join(outputDir, "manifest.json")
	_ = os.Remove(manifestPath)

	bin, nodeDir, err := findElasticdump()
	if err != nil {
		return fmt.Errorf("elasticdump not found: %w", err)
	}

	dataPath := filepath.Join(outputDir, "data.json")
	_, _ = fmt.Fprintf(out, "Exporting document data to %s...\n", dataPath)
	if err := runElasticdump(ctx, bin, nodeDir, []string{
		"--input=" + client.AuthenticatedURL("/"+generation),
		"--output=" + dataPath,
		"--type=data",
		"--limit=100",
		"--tlsVerification=false",
		"--overwrite",
	}, out, dumpErr); err != nil {
		if tail := lastLines(dumpLog.String(), 5); tail != "" {
			return fmt.Errorf("exporting data: %w: %s", err, tail)
		}
		return fmt.Errorf("exporting data: %w", err)
	}
	chunkCount, err := countLines(dataPath)
	if err != nil {
		return fmt.Errorf("counting exported chunks: %w", err)
	}

	sourcesPath := filepath.Join(outputDir, "sources.json")
	_, _ = fmt.Fprintf(out, "Exporting source metadata to %s...\n", sourcesPath)
	sourceCount, err := client.exportRecords(ctx, generation, sourcesPath)
	if err != nil {
		return fmt.Errorf("exporting source metadata: %w", err)
	}

	model := LocalEmbeddingModel()
	manifest := ExportManifest{
		Version:        ArchiveVersion,
		KBName:         kbName,
		IndexName:      indexName,
		ExportedAt:     time.Now().UTC().Format(DateFormat),
		SourceCount:    sourceCount,
		ChunkCount:     chunkCount,
		EmbeddingModel: &model,
		Settings:       ArchiveSettings{DefaultLabel: label},
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling manifest: %w", err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		return fmt.Errorf("writing manifest: %w", err)
	}

	location := outputDir
	if opts.Compress {
		tarPath := outputDir + ".tar.gz"
		_, _ = fmt.Fprintf(out, "Compressing to %s...\n", tarPath)
		if err := compressDir(outputDir, tarPath); err != nil {
			return fmt.Errorf("compressing export: %w", err)
		}
		if err := os.RemoveAll(outputDir); err != nil {
			return fmt.Errorf("removing temporary export directory: %w", err)
		}
		location = tarPath
	}

	_, _ = fmt.Fprintf(out, "\nExport complete.\n  Sources:  %d\n  Chunks:   %d\n  Location: %s\n", sourceCount, chunkCount, location)
	return nil
}

// archiveRecordScope lists the record fields that tie a record to the base
// and generation it was exported from; they are rewritten on import.
var archiveRecordScope = []string{"kb", "generation", "index_name"}

// archiveRecordPrivate lists the record fields that never leave this
// machine: a repository ingest's token label names a local credential.
var archiveRecordPrivate = []string{"token_label"}

// exportRecords writes the generation's source and repository-group records
// to path, one JSON object per line, without their base and generation. It
// returns the number of source records written.
func (c *OpenSearchClient) exportRecords(ctx context.Context, generation, path string) (int, error) {
	if err := c.refresh(ctx, sourcesIndexName); err != nil {
		return 0, err
	}
	docs, err := c.searchRecords(ctx, []map[string]any{
		termsFilter("record_type", []string{RecordTypeSource, RecordTypeGroup}),
		termFilter("generation", generation),
	})
	if err != nil {
		return 0, err
	}
	if len(docs) >= maxRecords {
		return 0, fmt.Errorf("the base has more than %d source records; export supports at most %d", maxRecords-1, maxRecords-1)
	}

	f, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	sources := 0
	for _, raw := range docs {
		line, recordType, err := stripRecordScope(raw)
		if err != nil {
			return 0, err
		}
		if recordType == RecordTypeSource {
			sources++
		}
		if _, err := w.Write(append(line, '\n')); err != nil {
			return 0, err
		}
	}
	if err := w.Flush(); err != nil {
		return 0, err
	}
	return sources, f.Close()
}

// stripRecordScope removes the base/generation fields and private fields
// (archiveRecordPrivate) from a record and
// returns it with its record type.
func stripRecordScope(raw json.RawMessage) (line []byte, recordType string, err error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, "", fmt.Errorf("decoding record: %w", err)
	}
	for _, k := range archiveRecordScope {
		delete(doc, k)
	}
	for _, k := range archiveRecordPrivate {
		delete(doc, k)
	}
	recordType, _ = doc["record_type"].(string)
	line, err = json.Marshal(doc)
	return line, recordType, err
}

// countLines counts the non-empty lines of an NDJSON file.
func countLines(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 10*1024*1024), 10*1024*1024)
	for scanner.Scan() {
		if len(bytes.TrimSpace(scanner.Bytes())) > 0 {
			n++
		}
	}
	return n, scanner.Err()
}

// compressDir creates a gzip-compressed tar archive of srcDir at destPath.
// Files are stored with paths relative to srcDir's parent so that extracting
// the archive recreates the original directory name.
func compressDir(srcDir, destPath string) error {
	f, err := os.Create(destPath)
	if err != nil {
		return fmt.Errorf("creating archive file: %w", err)
	}
	defer f.Close()

	gw := gzip.NewWriter(f)
	defer gw.Close()

	tw := tar.NewWriter(gw)
	defer tw.Close()

	base := filepath.Dir(srcDir)
	return filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(base, path)
		if err != nil {
			return err
		}

		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = rel

		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}

		if info.IsDir() {
			return nil
		}

		src, err := os.Open(path)
		if err != nil {
			return err
		}
		defer src.Close()

		_, err = io.Copy(tw, src)
		return err
	})
}
