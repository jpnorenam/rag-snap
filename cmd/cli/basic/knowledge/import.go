package knowledge

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ImportOptions configures a knowledge base import.
type ImportOptions struct {
	InputDir string
	Force    bool
}

// resolveInputDir returns the directory to import from. If input is a .tar.gz
// file it is extracted into a temporary directory; the caller must remove it
// via the returned cleanup function.
func resolveInputDir(input string) (dir string, cleanup func(), err error) {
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

	fmt.Printf("Extracting %s...\n", input)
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
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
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

// importSources reads NDJSON records produced by elasticdump and writes each
// one into the target base's current generation, keeping its recorded fields
// (origin, freshness, verification, description). Records are re-scoped to
// the target base, which allows restoring under a different name. It returns
// the number of source records imported; repository groups are restored too.
func importSources(ctx context.Context, client *OpenSearchClient, sourcesPath, targetIndex string) (int, error) {
	f, err := os.Open(sourcesPath)
	if err != nil {
		return 0, fmt.Errorf("opening sources file: %w", err)
	}
	defer f.Close()

	generation, err := client.currentGeneration(ctx, targetIndex)
	if err != nil {
		return 0, err
	}
	kb, err := KnowledgeBaseNameFromIndex(targetIndex)
	if err != nil {
		return 0, err
	}

	count := 0
	scanner := bufio.NewScanner(f)
	// elasticdump NDJSON lines can be large due to nested JSON; expand buffer.
	scanner.Buffer(make([]byte, 10*1024*1024), 10*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}

		// elasticdump wraps each document as {"_index":...,"_source":{...}}.
		var raw struct {
			Source json.RawMessage `json:"_source"`
		}
		if err := json.Unmarshal(line, &raw); err != nil {
			return count, fmt.Errorf("parsing source line: %w", err)
		}
		var kind struct {
			RecordType string `json:"record_type"`
		}
		if err := json.Unmarshal(raw.Source, &kind); err != nil {
			return count, fmt.Errorf("decoding source record: %w", err)
		}

		if kind.RecordType == RecordTypeGroup {
			var group RepoGroup
			if err := json.Unmarshal(raw.Source, &group); err != nil {
				return count, fmt.Errorf("decoding repository group: %w", err)
			}
			group.KB, group.Generation, group.IndexName = kb, generation, targetIndex
			if err := client.IndexRepoGroup(ctx, group); err != nil {
				return count, fmt.Errorf("indexing repository group %q: %w", group.GroupID, err)
			}
			continue
		}

		var meta SourceMetadata
		if err := json.Unmarshal(raw.Source, &meta); err != nil {
			return count, fmt.Errorf("decoding source metadata: %w", err)
		}
		meta.KB, meta.Generation, meta.IndexName = kb, generation, targetIndex
		if err := client.IndexSourceMetadata(ctx, meta); err != nil {
			return count, fmt.Errorf("indexing source %q: %w", meta.SourceID, err)
		}
		count++
	}
	if err := scanner.Err(); err != nil {
		return count, fmt.Errorf("reading sources file: %w", err)
	}

	return count, nil
}

// synthesizeSourcesFromIndex reconstructs SourceMetadata records by running a
// terms aggregation on the source_id keyword field of the target index. This
// is used as a fallback when sources.json is empty (e.g. archives exported
// before the metadata index was populated). Each bucket becomes one source
// record with ChunkCount equal to the number of chunks found in the index.
func synthesizeSourcesFromIndex(ctx context.Context, client *OpenSearchClient, targetIndex string) (int, error) {
	body, err := json.Marshal(map[string]any{
		"size": 0,
		"aggs": map[string]any{
			"sources": map[string]any{
				"terms": map[string]any{
					"field": "source_id",
					"size":  10000,
				},
			},
		},
	})
	if err != nil {
		return 0, fmt.Errorf("building aggregation query: %w", err)
	}

	path := fmt.Sprintf("/%s/_search", targetIndex)
	req, err := client.newAuthenticatedRequest(http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("building aggregation request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.client.Client.Perform(req.WithContext(ctx))
	if err != nil {
		return 0, fmt.Errorf("running aggregation: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		return 0, fmt.Errorf("aggregation returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var result struct {
		Aggregations struct {
			Sources struct {
				Buckets []struct {
					Key      string `json:"key"`
					DocCount int    `json:"doc_count"`
				} `json:"buckets"`
			} `json:"sources"`
		} `json:"aggregations"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return 0, fmt.Errorf("decoding aggregation response: %w", err)
	}

	generation, err := client.currentGeneration(ctx, targetIndex)
	if err != nil {
		return 0, err
	}
	kb, err := KnowledgeBaseNameFromIndex(targetIndex)
	if err != nil {
		return 0, err
	}
	ts := now()
	for _, bucket := range result.Aggregations.Sources.Buckets {
		meta := SourceMetadata{
			KB:            kb,
			Generation:    generation,
			SourceID:      bucket.Key,
			IndexName:     targetIndex,
			ChunkCount:    bucket.DocCount,
			Status:        StatusCompleted,
			IngestedAt:    ts,
			UpdatedAt:     ts,
			LastCheckedAt: ts,
			LastChangedAt: ts,
		}
		if err := client.IndexSourceMetadata(ctx, meta); err != nil {
			return 0, fmt.Errorf("indexing synthesized source %q: %w", bucket.Key, err)
		}
	}
	return len(result.Aggregations.Sources.Buckets), nil
}

// ImportKnowledgeBase restores a knowledge base from an export directory or
// a .tar.gz archive produced by ExportKnowledgeBase.
func ImportKnowledgeBase(ctx context.Context, client *OpenSearchClient, kbName string, opts ImportOptions) error {
	inputDir, cleanup, err := resolveInputDir(opts.InputDir)
	if err != nil {
		return err
	}
	defer cleanup()

	// Read and validate the manifest.
	manifestPath := filepath.Join(inputDir, "manifest.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return fmt.Errorf("reading manifest: %w", err)
	}
	var manifest ExportManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return fmt.Errorf("parsing manifest: %w", err)
	}
	if manifest.Version != "1" {
		return fmt.Errorf("unsupported manifest version %q", manifest.Version)
	}

	// If no kb-name was provided, use the one recorded in the manifest.
	if kbName == "" {
		if manifest.KBName == "" {
			return fmt.Errorf("kb-name not provided and manifest does not contain a knowledge base name")
		}
		kbName = manifest.KBName
		fmt.Printf("Using knowledge base name from manifest: %q\n", kbName)
	}

	// Verify all required files are present.
	for _, name := range []string{"data.json", "mapping.json", "sources.json"} {
		path := filepath.Join(inputDir, name)
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("required file %q not found in %s", name, opts.InputDir)
		}
	}

	targetIndex := FullIndexName(kbName)

	// A read-only base is replaced only by the feature that owns it.
	if err := client.CheckWritable(ctx, targetIndex); err != nil {
		return err
	}

	// Block import into a non-empty index unless --force is set.
	count, err := client.CountDocuments(ctx, targetIndex)
	if err == nil && count > 0 && !opts.Force {
		return fmt.Errorf("index %q already contains %d documents; use --force to overwrite", targetIndex, count)
	}

	// Ensure required infrastructure exists.
	if err := client.getOrCreateIndexTemplate(ctx); err != nil {
		return fmt.Errorf("setting up index template: %w", err)
	}
	if err := client.CreateSourcesIndex(ctx); err != nil {
		return fmt.Errorf("setting up sources index: %w", err)
	}
	if err := client.getOrCreateIndex(ctx, targetIndex); err != nil {
		return fmt.Errorf("setting up target index: %w", err)
	}

	bin, nodeDir, err := findElasticdump()
	if err != nil {
		return fmt.Errorf("elasticdump not found: %w", err)
	}

	outputURL := client.AuthenticatedURL("/" + targetIndex)

	// Import mapping (best-effort; template already provides it).
	mappingPath := filepath.Join(inputDir, "mapping.json")
	fmt.Println("Importing mapping...")
	_ = runElasticdump(ctx, bin, nodeDir, []string{
		"--input=" + mappingPath,
		"--output=" + outputURL,
		"--type=mapping",
		"--tlsVerification=false",
	}, os.Stdout, os.Stderr)

	// Import data. --noRefresh speeds up bulk import and pre-computed embeddings
	// are preserved as-is, so the ingest pipeline must not be applied.
	dataPath := filepath.Join(inputDir, "data.json")
	fmt.Println("Importing document data...")
	if err := runElasticdump(ctx, bin, nodeDir, []string{
		"--input=" + dataPath,
		"--output=" + outputURL,
		"--type=data",
		"--limit=100",
		"--tlsVerification=false",
		"--noRefresh",
	}, os.Stdout, os.Stderr); err != nil {
		return fmt.Errorf("importing data: %w", err)
	}

	// Import sources via Go (handles index_name rewrite for rename).
	sourcesPath := filepath.Join(inputDir, "sources.json")
	fmt.Println("Importing source metadata...")
	sourcesImported, err := importSources(ctx, client, sourcesPath, targetIndex)
	if err != nil {
		return fmt.Errorf("importing sources: %w", err)
	}

	// When sources.json is empty (e.g. older exports), synthesize metadata from
	// the chunk index so the sources index is always populated after import.
	if sourcesImported == 0 {
		fmt.Println("No source metadata in archive; synthesizing from imported chunks...")
		sourcesImported, err = synthesizeSourcesFromIndex(ctx, client, targetIndex)
		if err != nil {
			fmt.Printf("  warning: could not synthesize source metadata: %v\n", err)
		}
	}

	// Report the actual chunk count from OpenSearch rather than the (possibly
	// stale) value recorded in the manifest at export time.
	chunkCount, countErr := client.CountDocuments(ctx, targetIndex)
	if countErr != nil {
		chunkCount = manifest.ChunkCount
	}

	fmt.Printf("\nImport complete.\n")
	fmt.Printf("  Sources imported: %d\n", sourcesImported)
	fmt.Printf("  Chunks imported:  %d\n", chunkCount)
	return nil
}
