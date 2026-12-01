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
	"path/filepath"
	"strings"
	"time"
)

// ImportOptions configures a knowledge base import.
type ImportOptions struct {
	InputDir string
	Force    bool
}

// resolveInputDir returns the directory to import from. If input is a .tar.gz
// file it is extracted into a temporary directory; the caller must remove it
// via the returned cleanup function. Progress is written to out.
func resolveInputDir(input string, out io.Writer) (dir string, cleanup func(), err error) {
	info, err := os.Stat(input)
	if err != nil {
		return "", nil, fmt.Errorf("accessing input path: %w", err)
	}

	if info.IsDir() {
		return input, func() {}, nil
	}

	if !strings.HasSuffix(input, ".tar.gz") {
		return "", nil, fmt.Errorf("input %q is not a directory or a .tar.gz archive", input)
	}

	tmp, err := os.MkdirTemp("", "rag-import-*")
	if err != nil {
		return "", nil, fmt.Errorf("creating temporary directory: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }

	_, _ = fmt.Fprintf(out, "Extracting %s...\n", input)
	if err := extractTarGz(input, tmp); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("extracting archive: %w", err)
	}

	// The archive was created with the export directory as the top-level entry
	// (e.g. mybase-export/data.json). Find the single subdirectory inside tmp.
	entries, err := os.ReadDir(tmp)
	if err != nil {
		cleanup()
		return "", nil, fmt.Errorf("reading extracted archive: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			return filepath.Join(tmp, e.Name()), cleanup, nil
		}
	}

	// Files were extracted flat (no subdirectory).
	return tmp, cleanup, nil
}

// extractTarGz extracts a .tar.gz archive into destDir.
func extractTarGz(src, destDir string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("reading gzip stream: %w", err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("reading tar entry: %w", err)
		}

		// Guard against path traversal.
		target := filepath.Join(destDir, filepath.Clean("/"+hdr.Name))
		if !strings.HasPrefix(target, filepath.Clean(destDir)+string(os.PathSeparator)) {
			return fmt.Errorf("archive entry %q would escape destination directory", hdr.Name)
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.Create(target)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		}
	}
	return nil
}

// ErrIncompatibleArchive is matched (errors.Is) by every refusal of an archive
// this release cannot import.
var ErrIncompatibleArchive = errors.New("incompatible archive")

// validateManifest checks an archive's manifest before anything is written:
// only version 2 archives built with the local embedding model are accepted.
func validateManifest(m ExportManifest) error {
	if m.Version != ArchiveVersion {
		found := "no version"
		if m.Version != "" {
			found = "version " + m.Version
		}
		return fmt.Errorf("%w: the archive has manifest %s, and this release imports only version %s archives; "+
			"re-export the knowledge base with the current release of rag-cli", ErrIncompatibleArchive, found, ArchiveVersion)
	}
	local := LocalEmbeddingModel()
	if m.EmbeddingModel == nil || m.EmbeddingModel.Name == "" {
		return fmt.Errorf("%w: the archive does not record its embedding model (this engine uses %s); "+
			"re-export the knowledge base with the current release of rag-cli", ErrIncompatibleArchive, local)
	}
	if *m.EmbeddingModel != local {
		return fmt.Errorf("%w: the archive was built with embedding model %s, but this engine uses %s; "+
			"its vectors cannot be searched here — re-export it from an engine using %s",
			ErrIncompatibleArchive, m.EmbeddingModel, local, local)
	}
	if m.Settings.DefaultLabel != "" {
		if err := ValidateLabel(m.Settings.DefaultLabel); err != nil {
			return fmt.Errorf("%w: default label: %v", ErrIncompatibleArchive, err)
		}
	}
	return nil
}

// readArchive reads and validates the manifest in dir and checks the archive
// is complete: both data files are present and hold the counts the manifest
// records.
func readArchive(dir string) (ExportManifest, error) {
	var m ExportManifest
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return m, fmt.Errorf("%w: no manifest.json (an incomplete or interrupted export)", ErrIncompatibleArchive)
		}
		return m, fmt.Errorf("reading manifest: %w", err)
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("%w: parsing manifest: %v", ErrIncompatibleArchive, err)
	}
	if err := validateManifest(m); err != nil {
		return m, err
	}

	chunks, err := countLines(filepath.Join(dir, "data.json"))
	if err != nil {
		return m, fmt.Errorf("%w: reading data.json: %v", ErrIncompatibleArchive, err)
	}
	if chunks != m.ChunkCount {
		return m, fmt.Errorf("%w: data.json holds %d chunks but the manifest records %d; the archive is incomplete",
			ErrIncompatibleArchive, chunks, m.ChunkCount)
	}
	sources, err := countArchiveSources(filepath.Join(dir, "sources.json"))
	if err != nil {
		return m, fmt.Errorf("%w: reading sources.json: %v", ErrIncompatibleArchive, err)
	}
	if sources != m.SourceCount {
		return m, fmt.Errorf("%w: sources.json holds %d sources but the manifest records %d; the archive is incomplete",
			ErrIncompatibleArchive, sources, m.SourceCount)
	}
	return m, nil
}

// archiveRecord is one line of sources.json.
type archiveRecord struct {
	RecordType string `json:"record_type"`
}

// eachArchiveRecord calls fn for every record in a sources.json file.
func eachArchiveRecord(path string, fn func(recordType string, raw []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 10*1024*1024), 10*1024*1024)
	for line := 1; scanner.Scan(); line++ {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var rec archiveRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
		if rec.RecordType != RecordTypeSource && rec.RecordType != RecordTypeGroup {
			return fmt.Errorf("line %d: unknown record type %q", line, rec.RecordType)
		}
		if err := fn(rec.RecordType, raw); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
	}
	return scanner.Err()
}

// countArchiveSources counts the source records in a sources.json file.
func countArchiveSources(path string) (int, error) {
	n := 0
	err := eachArchiveRecord(path, func(recordType string, _ []byte) error {
		if recordType == RecordTypeSource {
			n++
		}
		return nil
	})
	return n, err
}

// importRecords writes the archive's source and group records into
// generation of the base targetIndex, keeping every recorded field (origin,
// freshness, verification, description) and scoping them to the target base.
func importRecords(ctx context.Context, client *OpenSearchClient, sourcesPath, targetIndex, generation string) (int, error) {
	kb, err := KnowledgeBaseNameFromIndex(targetIndex)
	if err != nil {
		return 0, err
	}
	sources := 0
	err = eachArchiveRecord(sourcesPath, func(recordType string, raw []byte) error {
		if recordType == RecordTypeGroup {
			var group RepoGroup
			if err := json.Unmarshal(raw, &group); err != nil {
				return fmt.Errorf("decoding repository group: %w", err)
			}
			group.KB, group.Generation, group.IndexName = kb, generation, targetIndex
			return client.IndexRepoGroup(ctx, group)
		}
		var meta SourceMetadata
		if err := json.Unmarshal(raw, &meta); err != nil {
			return fmt.Errorf("decoding source record: %w", err)
		}
		meta.KB, meta.Generation, meta.IndexName = kb, generation, targetIndex
		if err := client.IndexSourceMetadata(ctx, meta); err != nil {
			return fmt.Errorf("writing source %q: %w", meta.SourceID, err)
		}
		sources++
		return nil
	})
	return sources, err
}

// ImportKnowledgeBase restores a knowledge base from an export directory or a
// .tar.gz archive produced by ExportKnowledgeBase. The archive is checked
// before anything is written. A new base is built as its first generation; an
// existing base is replaced only with opts.Force (or when it is empty), through
// a rebuild: until the import completes the base keeps serving its previous
// content, a failed import leaves it unchanged, and afterwards it holds
// exactly the archive's sources and chunks. A read-only base is refused.
func ImportKnowledgeBase(ctx context.Context, client *OpenSearchClient, kbName string, opts ImportOptions) error {
	inputDir, cleanup, err := resolveInputDir(opts.InputDir, os.Stdout)
	if err != nil {
		return err
	}
	defer cleanup()

	manifest, err := readArchive(inputDir)
	if err != nil {
		return err
	}

	// If no kb-name was provided, use the one recorded in the manifest.
	if kbName == "" {
		if manifest.KBName == "" {
			return fmt.Errorf("kb-name not provided and manifest does not contain a knowledge base name")
		}
		kbName = manifest.KBName
		fmt.Printf("Using knowledge base name from manifest: %q\n", kbName)
	}
	if err := ValidateBaseName(kbName); err != nil {
		return err
	}
	targetIndex := FullIndexName(kbName)

	// The checks run before taking the lock, to refuse early, and again once
	// it is held: a subscribe, create or ingest finishing in between would
	// otherwise be replaced without being checked.
	check := func() (previous string, err error) {
		// A subscribed name is replaced only by its sync, and is taken even
		// before its first sync creates the base.
		if err := client.refuseSubscribedName(ctx, kbName); err != nil {
			return "", err
		}
		// A read-only base is replaced only by the feature that owns it.
		if err := client.CheckWritable(ctx, targetIndex); err != nil {
			return "", err
		}
		previous, err = client.currentGeneration(ctx, targetIndex)
		switch {
		case errors.Is(err, ErrKnowledgeBaseNotFound):
			previous = ""
		case err != nil:
			return "", err // legacy base
		}
		if previous != "" && !opts.Force {
			count, err := client.CountDocuments(ctx, targetIndex)
			if err != nil {
				return "", fmt.Errorf("counting the existing base: %w", err)
			}
			if count > 0 {
				return "", fmt.Errorf("knowledge base '%s' already exists with %d chunks; use --force to replace it with the archive's content", kbName, count)
			}
		}
		return previous, nil
	}
	previous, err := check()
	if err != nil {
		return err
	}

	res, sourcesImported, err := func() (RebuildResult, int, error) {
		lock, err := client.acquireLock(ctx, kbName, processOwner(), time.Now())
		if err != nil {
			return RebuildResult{}, 0, err
		}
		defer func() { _ = client.releaseLock(context.WithoutCancel(ctx), lock) }()
		if previous, err = check(); err != nil {
			return RebuildResult{}, 0, err
		}
		return client.replaceFromArchive(ctx, lock, targetIndex, inputDir, manifest, nil, os.Stdout)
	}()
	if err != nil {
		if previous != "" {
			return fmt.Errorf("import failed; knowledge base '%s' still serves its previous content: %w", kbName, err)
		}
		return fmt.Errorf("import failed: %w", err)
	}

	fmt.Printf("\nImport complete.\n")
	if res.Previous != "" {
		fmt.Printf("  Replaced the previous content of '%s'.\n", kbName)
	}
	fmt.Printf("  Sources imported: %d\n", sourcesImported)
	fmt.Printf("  Chunks imported:  %d\n", manifest.ChunkCount)
	if res.CleanupErr != nil {
		fmt.Printf("  warning: %v (run 'knowledge init' to remove it)\n", res.CleanupErr)
	}
	return nil
}

// replaceFromArchive replaces the content of the base targetIndex with an
// unpacked, validated archive (see readArchive) through a generation rebuild
// under lock, which the caller holds. The rebuild checks the loaded chunk and
// source counts against the manifest. readOnly sets the new generation's
// read-only flag (nil carries the previous one over). It returns the rebuild
// result and the number of source records imported.
func (c *OpenSearchClient) replaceFromArchive(ctx context.Context, lock *baseLock, targetIndex, inputDir string, manifest ExportManifest, readOnly *bool, out io.Writer) (RebuildResult, int, error) {
	if err := c.getOrCreateIndexTemplate(ctx); err != nil {
		return RebuildResult{}, 0, fmt.Errorf("setting up index template: %w", err)
	}
	if err := c.CreateSourcesIndex(ctx); err != nil {
		return RebuildResult{}, 0, fmt.Errorf("setting up sources index: %w", err)
	}
	bin, nodeDir, err := findElasticdump()
	if err != nil {
		return RebuildResult{}, 0, fmt.Errorf("elasticdump not found: %w", err)
	}

	sourcesImported := 0
	load := func(ctx context.Context, generation string) error {
		// Embeddings are kept as exported: the generation has no ingest pipeline.
		_, _ = fmt.Fprintln(out, "Importing document data...")
		// Quiet (io.Discard): elasticdump's log is dropped, and its stderr is
		// kept for the error instead.
		var dumpErr bytes.Buffer
		stdout, stderr := out, io.Writer(os.Stderr)
		if out == io.Discard {
			stderr = &dumpErr
		}
		if err := runElasticdump(ctx, bin, nodeDir, []string{
			"--input=" + filepath.Join(inputDir, "data.json"),
			"--output=" + c.AuthenticatedURL("/"+generation),
			"--type=data",
			"--limit=100",
			"--tlsVerification=false",
			"--noRefresh",
		}, stdout, stderr); err != nil {
			if tail := lastLines(dumpErr.String(), 5); tail != "" {
				return fmt.Errorf("importing data: %w\n%s", err, tail)
			}
			return fmt.Errorf("importing data: %w", err)
		}
		_, _ = fmt.Fprintln(out, "Importing source metadata...")
		n, err := importRecords(ctx, c, filepath.Join(inputDir, "sources.json"), targetIndex, generation)
		if err != nil {
			return fmt.Errorf("importing sources: %w", err)
		}
		sourcesImported = n
		if label := manifest.Settings.DefaultLabel; label != "" {
			if err := c.updateMeta(ctx, generation, map[string]any{metaDefaultLabel: label}); err != nil {
				return fmt.Errorf("applying the default label: %w", err)
			}
		}
		return nil
	}

	res, err := c.rebuildLocked(ctx, targetIndex, lock, RebuildOptions{
		Load:            load,
		ExpectedChunks:  &manifest.ChunkCount,
		ExpectedSources: &manifest.SourceCount,
		ReadOnly:        readOnly,
	})
	return res, sourcesImported, err
}

// lastLines returns the last n non-empty lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
