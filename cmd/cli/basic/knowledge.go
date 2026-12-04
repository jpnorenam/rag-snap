package basic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/huh"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/processing"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
	"github.com/spf13/cobra"
)

type knowledgeCommand struct {
	*common.Context
}

func (cmd *knowledgeCommand) opensearchURL() (string, error) {
	apiUrls, err := serverAPIURLs(cmd.Context)
	if err != nil {
		return "", fmt.Errorf("getting server API URLs: %w", err)
	}
	return apiUrls[opensearch], nil
}

// embeddingModelID retrieves the embedding model ID from the config store.
func (cmd *knowledgeCommand) embeddingModelID() (string, error) {
	modelID, err := getConfigString(cmd.Context, knowledge.ConfEmbeddingModelID)
	if err != nil {
		return "", fmt.Errorf("embedding model ID not configured; run 'knowledge init' first")
	}
	return modelID, nil
}

// opensearchClient creates a new OpenSearch client for the configured cluster.
func (cmd *knowledgeCommand) opensearchClient() (*knowledge.OpenSearchClient, error) {
	url, err := cmd.opensearchURL()
	if err != nil {
		return nil, err
	}
	fmt.Printf("Using opensearch cluster at %v\n", url)
	return knowledge.NewClient(url)
}

// KnowledgeCommand builds the `knowledge` (alias `k`) command group for
// managing knowledge bases.
func KnowledgeCommand(ctx *common.Context) *cobra.Command {
	var cmd knowledgeCommand
	cmd.Context = ctx

	cobraCmd := &cobra.Command{
		Use:     "knowledge",
		Aliases: []string{"k"},
		Short:   "Manage knowledge base",
		Long:    "Manage the OpenSearch knowledge base for RAG.\nSupports initializing pipelines, creating indices, ingesting documents, searching, and removing documents.",
		GroupID: groupID,
	}

	addDebugFlags(cobraCmd, ctx)

	cobraCmd.AddCommand(
		cmd.initCommand(),
		cmd.modelsCommand(),
		cmd.listCommand(),
		cmd.createCommand(),
		cmd.labelCommand(),
		cmd.ingestCommand(),
		cmd.searchCommand(),
		cmd.forgetCommand(),
		cmd.metadataCommand(),
		cmd.deleteCommand(),
		cmd.exportCommand(),
		cmd.importCommand(),
		cmd.subscriptionCommand(),
		cmd.verifyCommand(),
		cmd.reviewIntervalCommand(),
		cmd.checkCommand(),
		cmd.refreshCommand(),
		cmd.publishCommand(),
		cmd.tokenCommand(),
	)

	return cobraCmd
}

func (cmd *knowledgeCommand) initCommand() *cobra.Command {
	// The models are fixed (see knowledge.DefaultSentenceTransformerName and
	// DefaultCrossEncoderName). This command used to advertise
	// --sentence-transformer/--cross-encoder flags that were printed and then
	// ignored; selecting a model is only safe once switching one prunes the
	// previous deployment, so the flags are gone rather than misleading.
	cobraCmd := &cobra.Command{
		Use:   "init",
		Short: "Initialize the knowledge base pipelines and index template",
		Long: "Create and initialize an OpenSearch pipelines and index template for storing knowledge base documents.\n" +
			"Re-running is safe: existing models are reused and the pipelines are rewired to them.\n" +
			"Use 'knowledge models' to see what is registered and deployed.",
		Args: cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if dc := daemonClient(cmd.Context); dc != nil {
				opURL, err := dc.EngineInit(context.Background())
				if err != nil {
					return err
				}
				op, waitErr := waitWithProgress(dc, opURL, "Initializing knowledge engine", "", "")
				// Report before returning waitErr: an init that fails late still
				// resolved the model IDs, and they are what the operator needs.
				cmd.printEngineInitResult(op)
				return waitErr
			}

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			// Direct mode has no daemon to write the config, so print the command
			// that does it, as each ID is resolved.
			hooks := knowledge.InitHooks{
				OnEmbeddingModel: func(id string) {
					printModelID("Embedding", knowledge.ConfEmbeddingModelID, id, false)
				},
				OnRerankModel: func(id string) {
					printModelID("Rerank", knowledge.ConfRerankModelID, id, false)
				},
				OnSweptGenerations: func(gens []string) {
					fmt.Printf("Removed %d unused generation index(es) left by an interrupted rebuild: %s\n",
						len(gens), strings.Join(gens, ", "))
				},
			}

			return client.InitPipelines(context.Background(), hooks)
		},
	}

	return cobraCmd
}

// Operation metadata keys the daemon reports a knowledge-engine init under. They
// mirror internal/api's constants, kept here so the CLI does not depend on the
// server package.
const (
	metaEmbeddingModelID = "embedding_model_id"
	metaRerankModelID    = "rerank_model_id"
	metaPersistedSuffix  = "_persisted"
)

// printModelID reports a model ID resolved by init, telling the operator either
// that the configuration is already done or how to do it. Silence here is what
// made a daemon-mode init look like it had produced nothing.
func printModelID(label, confKey, id string, persisted bool) {
	fmt.Printf("%s model ID: %s\n", label, id)
	if persisted {
		fmt.Printf("  Saved to the package configuration (%s).\n", confKey)
		return
	}
	fmt.Printf("  %s\n", common.SuggestSetModelID(confKey, id))
}

// printEngineInitResult reports the model IDs of a daemon-driven init. It prefers
// the operation metadata, falls back to the configuration (the daemon may have
// persisted an ID it then failed to report), and says so plainly when it has
// neither — the operator must never be left guessing whether init produced models.
func (cmd *knowledgeCommand) printEngineInitResult(op *apiclient.Operation) {
	models := []struct {
		label   string
		confKey string
		metaKey string
	}{
		{"Embedding", knowledge.ConfEmbeddingModelID, metaEmbeddingModelID},
		{"Rerank", knowledge.ConfRerankModelID, metaRerankModelID},
	}

	for _, m := range models {
		var id string
		var persisted bool
		if op != nil {
			id = op.MetadataString(m.metaKey)
			persisted = op.MetadataBool(m.metaKey + metaPersistedSuffix)
		}

		if id == "" {
			// Nothing reported: an already-configured value is still the truth
			// about what the engine will use, so show it rather than nothing.
			if configured, err := getConfigString(cmd.Context, m.confKey); err == nil && configured != "" {
				fmt.Printf("%s model ID: %s (from the existing configuration; init reported none)\n", m.label, configured)
				continue
			}
			fmt.Printf("%s model ID: unknown — the daemon reported none.\n", m.label)
			fmt.Printf("  %s\n", common.SuggestServerLogs())
			continue
		}

		printModelID(m.label, m.confKey, id, persisted)
	}
}

func (cmd *knowledgeCommand) listCommand() *cobra.Command {
	var showSources, showGroups bool

	cobraCmd := &cobra.Command{
		Use:   "list [index_name]",
		Short: "List knowledge bases or sources",
		Long: "List all knowledge bases. Bases created before v1 are marked legacy.\nUse --sources to list ingested source documents instead,\n" +
			"or --groups with a base name to list its repository ingests (their IDs scope 'knowledge check' and 'knowledge refresh').",
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			ctx := context.Background()

			if showGroups {
				if len(args) == 0 {
					return fmt.Errorf("--groups needs a knowledge base name: knowledge list <base> --groups")
				}
				backend, err := cmd.refreshBackendFor()
				if err != nil {
					return err
				}
				rows, err := backend.ingests(ctx, args[0])
				if err != nil {
					return err
				}
				printRepoIngests(args[0], rows)
				return nil
			}

			if dc := daemonClient(cmd.Context); dc != nil {
				if showSources {
					return cmd.listSourcesAPI(ctx, dc, args)
				}
				return cmd.listIndexesAPI(ctx, dc)
			}

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			if showSources {
				return cmd.listSources(ctx, client, args)
			}
			return cmd.listIndexes(ctx, client)
		},
	}

	cobraCmd.Flags().BoolVarP(&showSources, "sources", "s", false, "List ingested source documents instead of indexes")
	cobraCmd.Flags().BoolVar(&showGroups, "groups", false, "List a base's repository ingests")
	cobraCmd.MarkFlagsMutuallyExclusive("sources", "groups")

	return cobraCmd
}

func (cmd *knowledgeCommand) createCommand() *cobra.Command {
	var labelFlag string

	cobraCmd := &cobra.Command{
		Use:   "create <knowledge_base_name>",
		Short: "Create a knowledge base",
		Long: "Create a knowledge base for storing documents. The base is reachable by its\n" +
			"name; its content lives in an OpenSearch generation index behind that name.\n" +
			"Use --label to set the base's default knowledge label; sources ingested\n" +
			"without an explicit label inherit it. Without --label, the default follows\n" +
			"the naming convention ('upstream' for names containing \"upstream\", else\n" +
			"'canonical'). Define what labels mean to the LLM in your prompt variants.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			knowledgeBaseName := args[0]

			if labelFlag != "" {
				if err := knowledge.ValidateLabel(labelFlag); err != nil {
					return err
				}
			}

			if dc := daemonClient(cmd.Context); dc != nil {
				if _, err := dc.CreateKnowledge(context.Background(), knowledgeBaseName, labelFlag); err != nil {
					return err
				}
				fmt.Printf("Knowledge base '%s' created successfully.\n", knowledgeBaseName)
				return nil
			}

			indexName := knowledge.FullIndexName(knowledgeBaseName)

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			if err := client.CreateIndex(ctx, indexName); err != nil {
				return fmt.Errorf("creating index: %w", err)
			}
			if labelFlag != "" {
				if err := client.SetDefaultLabel(ctx, indexName, labelFlag); err != nil {
					return fmt.Errorf("setting default label: %w", err)
				}
			}

			fmt.Printf("Knowledge base '%s' created successfully.\n", knowledgeBaseName)
			return nil
		},
	}

	cobraCmd.Flags().StringVarP(&labelFlag, "label", "l", "", "Default knowledge label for sources ingested into this base")

	return cobraCmd
}

func (cmd *knowledgeCommand) labelCommand() *cobra.Command {
	var applyToExisting bool

	cobraCmd := &cobra.Command{
		Use:   "label <knowledge_base_name> [<label>]",
		Short: "Show or set a knowledge base's default label",
		Long: "Show or set the default knowledge label of a knowledge base.\n" +
			"With no <label> argument, the effective default is printed together with\n" +
			"whether it is stored or derived from the naming convention.\n" +
			"Setting a label affects future ingests only, unless --apply-to-existing is\n" +
			"given, which also backfills chunks and sources that have no label yet\n" +
			"(explicit per-source labels are never overwritten).\n" +
			"Labels have no built-in meaning: reference them in your system prompt\n" +
			"variants ('prompt' command) to tell the LLM how to prioritize them.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			knowledgeBaseName := args[0]
			ctx := context.Background()

			// Show mode.
			if len(args) == 1 {
				if applyToExisting {
					return fmt.Errorf("--apply-to-existing requires a <label> argument")
				}
				if dc := daemonClient(cmd.Context); dc != nil {
					kb, err := dc.GetKnowledge(ctx, knowledgeBaseName)
					if err != nil {
						return err
					}
					if kb.Legacy {
						return knowledge.LegacyError(kb.Index)
					}
					fmt.Printf("Default label: %s\n", kb.DefaultLabel)
					return nil
				}
				client, err := cmd.opensearchClient()
				if err != nil {
					return err
				}
				indexName := knowledge.FullIndexName(knowledgeBaseName)
				if err := client.RefuseLegacy(ctx, indexName); err != nil {
					return err
				}
				label, stored, err := client.GetDefaultLabel(ctx, indexName)
				if err != nil {
					return err
				}
				origin := "derived from the base name (not stored)"
				if stored {
					origin = "stored"
				}
				fmt.Printf("Default label: %s (%s)\n", label, origin)
				return nil
			}

			// Set mode.
			label := args[1]
			if err := knowledge.ValidateLabel(label); err != nil {
				return err
			}

			if dc := daemonClient(cmd.Context); dc != nil {
				opURL, err := dc.SetKnowledgeLabel(ctx, knowledgeBaseName, label, applyToExisting)
				if err != nil {
					return err
				}
				if opURL != "" {
					if _, err := waitWithProgress(dc, opURL, "Backfilling labels", "", ""); err != nil {
						return err
					}
				}
				fmt.Printf("Default label of '%s' set to '%s'.\n", knowledgeBaseName, label)
				return nil
			}

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}
			indexName := knowledge.FullIndexName(knowledgeBaseName)
			if err := client.SetDefaultLabel(ctx, indexName, label); err != nil {
				return err
			}
			fmt.Printf("Default label of '%s' set to '%s'.\n", knowledgeBaseName, label)

			if applyToExisting {
				updated, err := client.BackfillLabel(ctx, indexName, label)
				if err != nil {
					return fmt.Errorf("backfilling labels: %w", err)
				}
				fmt.Printf("Labeled %d existing chunk(s) that had no label.\n", updated)
			}
			return nil
		},
	}

	cobraCmd.Flags().BoolVar(&applyToExisting, "apply-to-existing", false, "Also label already-ingested chunks and sources that have no label")

	return cobraCmd
}

func (cmd *knowledgeCommand) ingestCommand() *cobra.Command {
	var fileFlag string
	var urlFlag string
	var batchFlag string
	var formatFlag string
	var labelFlag string
	var forceFlag bool

	cobraCmd := &cobra.Command{
		Use:   "ingest [<knowledge_base_name> <source_id>]",
		Short: "Ingest a document into the knowledge base",
		Long: "Ingest a document into the knowledge base index with the given source ID.\n" +
			"Provide the document via --file (local path) or --url (remote URL).\n" +
			"Use --batch <config.yaml> to ingest multiple documents from a YAML file.\n" +
			"Use --format rfp to ingest a CSV of previous RFP question/answer pairs\n" +
			"(columns: question, answer, source), one chunk per row.",
		Args: cobra.RangeArgs(0, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			if labelFlag != "" {
				if err := knowledge.ValidateLabel(labelFlag); err != nil {
					return err
				}
				if batchFlag != "" {
					return fmt.Errorf("--label is not allowed with --batch; set per-job labels in the YAML file")
				}
			}

			// Batch mode: delegate to ProcessBatch, no positional args needed.
			if batchFlag != "" {
				if len(args) != 0 {
					return fmt.Errorf("positional arguments are not allowed with --batch")
				}
				apiUrls, err := serverAPIURLs(cmd.Context)
				if err != nil {
					return fmt.Errorf("getting server API URLs: %w", err)
				}
				client, err := cmd.opensearchClient()
				if err != nil {
					return err
				}
				// Batch ingests run here, never on ragd, so job token labels
				// come from this user's store.
				auth, err := knowledge.LocalRepoAuth()
				if err != nil {
					return err
				}
				return knowledge.ProcessBatch(context.Background(), client, apiUrls[tika], batchFlag, forceFlag, auth)
			}

			// Single-document mode: require exactly 2 positional args.
			if len(args) != 2 {
				return fmt.Errorf("requires <knowledge_base_name> and <source_id>, or use --batch <config.yaml>")
			}
			knowledgeBaseName := args[0]
			sourceID := args[1]

			// Validate mutual exclusivity
			if fileFlag == "" && urlFlag == "" {
				return fmt.Errorf("either --file or --url must be specified")
			}
			if fileFlag != "" && urlFlag != "" {
				return fmt.Errorf("--file and --url are mutually exclusive")
			}

			// Daemon mode: hand the source to ragd, which crawls/extracts and
			// indexes server-side as an async operation. The file upload is
			// streamed over the socket; URL crawling happens on the daemon.
			if dc := daemonClient(cmd.Context); dc != nil {
				var opURL string
				var err error
				if urlFlag != "" {
					opURL, err = dc.IngestURL(context.Background(), knowledgeBaseName, sourceID, urlFlag, labelFlag)
				} else {
					opURL, err = dc.IngestFile(context.Background(), knowledgeBaseName, sourceID, fileFlag, labelFlag)
				}
				if err != nil {
					return err
				}
				if _, err := waitWithProgress(dc, opURL, "Ingesting source", "sources_done", "sources_total"); err != nil {
					return err
				}
				fmt.Printf("Ingested source '%s' into knowledge base '%s'\n", sourceID, knowledgeBaseName)
				return nil
			}

			if formatFlag != "" && formatFlag != "rfp" {
				return fmt.Errorf("unsupported format %q (supported: rfp)", formatFlag)
			}
			if formatFlag == "rfp" && urlFlag != "" {
				return fmt.Errorf("--format rfp requires --file, not --url")
			}

			indexName := knowledge.FullIndexName(knowledgeBaseName)
			apiUrls, err := serverAPIURLs(cmd.Context)
			if err != nil {
				return fmt.Errorf("getting server API URLs: %w", err)
			}
			client, err := knowledge.NewClient(apiUrls[opensearch])
			if err != nil {
				return err
			}
			ctx := context.Background()
			// Refuse a read-only base before crawling or reporting a duplicate.
			if err := client.CheckWritable(ctx, indexName); err != nil {
				return err
			}
			if !forceFlag && client.SourceCompleted(ctx, indexName, sourceID) {
				return fmt.Errorf("source '%s' is already in knowledge base '%s'; use --force to replace it", sourceID, knowledgeBaseName)
			}

			opts := knowledge.IngestOptions{
				SourceID:    sourceID,
				TargetIndex: indexName,
				Label:       labelFlag,
				RFP:         formatFlag == "rfp",
			}
			if urlFlag != "" {
				crawled, webMeta, cleanup, err := processing.CrawlURL(context.Background(), urlFlag)
				if err != nil {
					return fmt.Errorf("crawling URL: %w", err)
				}
				defer cleanup()
				opts.FilePath = crawled
				opts.WebMeta = webMeta
				opts.Origin = knowledge.Origin{Kind: knowledge.OriginURL, Location: urlFlag}
			} else {
				opts.FilePath = fileFlag
				opts.Origin = knowledge.Origin{Kind: knowledge.OriginUpload, Location: filepath.Base(fileFlag)}
			}

			if _, err := client.IngestSource(ctx, apiUrls[tika], opts); err != nil {
				return fmt.Errorf("ingesting document: %w", err)
			}

			fmt.Printf("Ingested source '%s' into knowledge base '%s'\n", sourceID, knowledgeBaseName)
			return nil
		},
	}

	cobraCmd.Flags().StringVarP(&fileFlag, "file", "f", "", "Local file path to ingest")
	cobraCmd.Flags().StringVarP(&urlFlag, "url", "u", "", "URL to download and ingest")
	cobraCmd.Flags().StringVarP(&batchFlag, "batch", "B", "", "YAML batch config file — ingest multiple documents at once")
	cobraCmd.Flags().StringVar(&formatFlag, "format", "", "Input format: 'rfp' for a CSV of question,answer,source rows (default: auto-detect via Tika)")
	cobraCmd.Flags().StringVarP(&labelFlag, "label", "l", "", "Knowledge label for this source (default: the base's default label)")
	cobraCmd.Flags().BoolVar(&forceFlag, "force", false, "Re-ingest sources even if already present in the knowledge base")

	return cobraCmd
}

func (cmd *knowledgeCommand) searchCommand() *cobra.Command {
	var (
		bases       []string
		k           int
		kapaGroups  []string
		showSimilar bool
	)

	cobraCmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search the knowledge base",
		Long: "Search for documents across knowledge bases.\n" +
			"If no bases are specified with --bases, the default base is searched.\n" +
			"Results from all bases are merged and sorted by relevance score; --top caps the total.\n" +
			"Only results that match the query (relevance score above 0) are shown. The rest are\n" +
			"similar results, summarized but hidden unless " + knowledge.ShowSimilarFlag + " is given.\n" +
			"With --kapa-groups, the given kapa.ai source groups are searched too; their results follow\n" +
			"the local ones and always count as matches. List the group ids with /use-kapa in `chat`.\n" +
			"A warning is printed to stderr for each searched base with stale, update-available or failed\n" +
			"sources, or whose Drive sync is running or failed.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			query := args[0]

			if dc := daemonClient(cmd.Context); dc != nil {
				searchBases := bases
				if len(searchBases) == 0 {
					defaultBase, _ := knowledge.KnowledgeBaseNameFromIndex(knowledge.DefaultIndexName())
					searchBases = []string{defaultBase}
				}
				hits, warnings, err := dc.Search(context.Background(), query, searchBases, k, kapaGroups)
				if err != nil {
					return err
				}
				for _, w := range warnings {
					fmt.Fprintf(os.Stderr, "Warning: %s\n", w)
				}
				views := make([]searchHitView, len(hits))
				for i, h := range hits {
					views[i] = searchHitView{
						Score: h.Score, Where: "base: " + h.Base, Label: h.Label,
						SourceID: h.SourceID, CreatedAt: h.CreatedAt, Content: h.Content,
						Matched: h.IsMatched(),
					}
				}
				knowledge.WarnAboutBases(context.Background(), os.Stderr, knowledge.DaemonStatuses(dc), searchBases, cmd.Debug)
				fmt.Print(formatSearchHitViews(query, views, showSimilar))
				return nil
			}

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			// Retrieve the embedding model ID stored by 'knowledge init'.
			modelID, err := cmd.embeddingModelID()
			if err != nil {
				return err
			}

			// Resolve index names: use provided suffixes or default index.
			var fullIndexNames []string
			if len(bases) > 0 {
				for _, suffix := range bases {
					fullIndexNames = append(fullIndexNames, knowledge.FullIndexName(suffix))
				}
			} else {
				fullIndexNames = []string{knowledge.DefaultIndexName()}
			}

			var kapaClient *knowledge.KapaClient
			if len(kapaGroups) > 0 {
				if kapaClient = buildKapaClient(cmd.Context); kapaClient == nil {
					fmt.Fprintln(os.Stderr, "Warning: kapa.ai is not configured (set kapa.project.id and export KAPA_API_KEY); showing local results only")
				}
			}
			res := knowledge.SearchWithKapa(context.Background(), client, fullIndexNames,
				query, query, modelID, k, kapaClient, kapaGroups)
			if err := res.Err(); err != nil {
				return fmt.Errorf("searching: %w", err)
			}
			if res.LocalErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: local knowledge search failed, showing kapa.ai results only: %v\n", res.LocalErr)
			}
			if res.KapaErr != nil {
				fmt.Fprintf(os.Stderr, "Warning: kapa.ai search failed, showing local results only: %v\n", res.KapaErr)
			}
			results := res.Hits

			views := make([]searchHitView, len(results))
			for i, h := range results {
				views[i] = searchHitView{
					Score: h.Score, Where: "index: " + h.Index, Label: h.Label,
					SourceID: h.SourceID, CreatedAt: h.CreatedAt, Content: h.Content,
					Matched: h.Matched,
				}
			}
			knowledge.WarnAboutBases(context.Background(), os.Stderr,
				knowledge.DirectStatuses(client, knowledge.ReviewDays(cmd.Config)), fullIndexNames, cmd.Debug)
			fmt.Print(formatSearchHitViews(query, views, showSimilar))
			return nil
		},
	}

	cobraCmd.Flags().StringSliceVarP(&bases, "bases", "b", nil, "Knowledge base name(s) to search (comma-separated string list, defaults to 'default')")
	cobraCmd.Flags().IntVarP(&k, "top", "k", 10, "Maximum number of results, in total across all bases (kapa.ai adds up to as many again)")
	cobraCmd.Flags().StringSliceVar(&kapaGroups, "kapa-groups", nil, "kapa.ai source group id(s) to search as well (comma-separated)")
	cobraCmd.Flags().BoolVar(&showSimilar, strings.TrimPrefix(knowledge.ShowSimilarFlag, "--"), false, "Also show similar results that don't match the query")

	return cobraCmd
}

// searchHitView is a search hit as k search prints it, from either the direct
// OpenSearch path or the daemon. Where is "index: <name>" or "base: <name>".
type searchHitView struct {
	Score     float64
	Where     string
	Label     string
	SourceID  string
	CreatedAt string
	Content   string
	Matched   bool
}

// formatSearchHitViews renders k search output: the matched hits, then the
// similar results hidden behind a notice, or shown under a separator with
// showSimilar. Numbering continues from the matched hits into the similar ones.
func formatSearchHitViews(query string, hits []searchHitView, showSimilar bool) string {
	matched, similar := knowledge.SplitByMatch(hits, func(h searchHitView) bool { return h.Matched })

	render := func(group []searchHitView, start int) string {
		var b strings.Builder
		for i, hit := range group {
			fmt.Fprintf(&b, "\n--- Result %d (score: %.4f, %s) %s ---\n", start+i+1, hit.Score, hit.Where, knowledge.LabelTag(hit.Label))
			fmt.Fprintf(&b, "  Source: %s\n", hit.SourceID)
			fmt.Fprintf(&b, "  Date:   %s\n", hit.CreatedAt)
			content := hit.Content
			if len(content) > 200 {
				content = content[:200] + "..."
			}
			fmt.Fprintf(&b, "  %s\n", content)
		}
		return b.String()
	}

	// The total counts what is listed. With similar results shown it follows them
	// and says how it splits, so it never contradicts the numbering.
	listsSimilar := showSimilar && len(similar) > 0
	matchedOut := ""
	if len(matched) > 0 {
		matchedOut = render(matched, 0)
		if !listsSimilar {
			matchedOut += fmt.Sprintf("\nTotal: %d results\n", len(matched))
		}
	}
	out := knowledge.FormatSplit(query, matchedOut, render(similar, len(matched)), len(matched), len(similar), showSimilar)
	if listsSimilar {
		out += fmt.Sprintf("\nTotal: %d results (%d matching, %d similar)\n", len(matched)+len(similar), len(matched), len(similar))
	}
	return out
}

func (cmd *knowledgeCommand) forgetCommand() *cobra.Command {
	var group bool
	c := &cobra.Command{
		Use:   "forget <knowledge_base_name> (<source_id> | --group <group-id>)",
		Short: "Remove a source, or a whole repository ingest, and its chunks from the knowledge base",
		Long: "Remove all chunks with the specified source ID from the OpenSearch index and delete the source metadata record.\n" +
			"With --group, remove a repository ingest (its ID from 'knowledge list <base> --groups'): every file\n" +
			"ingested from it and the ingest itself, so checks and refreshes no longer read the repository.",
		Args: cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			knowledgeBaseName := args[0]
			sourceID := args[1]
			if group {
				return cmd.forgetGroup(knowledgeBaseName, sourceID)
			}

			if dc := daemonClient(cmd.Context); dc != nil {
				if err := dc.DeleteSource(context.Background(), knowledgeBaseName, sourceID); err != nil {
					return err
				}
				fmt.Printf("Forgot source '%s' from knowledge base '%s'\n", sourceID, knowledgeBaseName)
				return nil
			}

			indexName := knowledge.FullIndexName(knowledgeBaseName)

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			ctx := context.Background()

			// Other bases holding the same source ID are untouched.
			deleted, err := client.ForgetSource(ctx, indexName, sourceID)
			if err != nil {
				return err
			}

			fmt.Printf("Deleted %d chunks and metadata for source '%s' from knowledge base '%s'\n",
				deleted, sourceID, knowledgeBaseName)

			return nil
		},
	}
	c.Flags().BoolVar(&group, "group", false, "forget the repository ingest with this ID and all its files")
	return c
}

// forgetGroup forgets a repository ingest and its files, through the daemon
// when it runs.
func (cmd *knowledgeCommand) forgetGroup(base, groupID string) error {
	ctx := context.Background()
	var res *knowledge.ForgetGroupResult
	if dc := daemonClient(cmd.Context); dc != nil {
		r, err := dc.ForgetRepoIngest(ctx, base, groupID)
		if err != nil {
			return err
		}
		res = &knowledge.ForgetGroupResult{GroupID: r.GroupID, Repository: r.Repository, SourcesRemoved: r.SourcesRemoved, ChunksRemoved: r.ChunksRemoved}
	} else {
		client, err := cmd.opensearchClient()
		if err != nil {
			return err
		}
		if res, err = client.ForgetGroup(ctx, knowledge.FullIndexName(base), groupID); err != nil {
			return err
		}
	}
	fmt.Printf("Forgot repository %s from knowledge base '%s': %s, %d chunks.\n",
		res.Repository, base, plural(res.SourcesRemoved, "file"), res.ChunksRemoved)
	return nil
}

func (cmd *knowledgeCommand) metadataCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "metadata <knowledge_base_name> <source_id>",
		Short: "Show metadata for an ingested source",
		Long:  "Display the stored metadata for a source document ingested into the knowledge base.",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			knowledgeBaseName := args[0]
			sourceID := args[1]

			if dc := daemonClient(cmd.Context); dc != nil {
				src, err := dc.GetSource(context.Background(), knowledgeBaseName, sourceID)
				if err != nil {
					return err
				}
				kb, err := dc.GetKnowledge(context.Background(), knowledgeBaseName)
				if err != nil {
					return err
				}
				printSourceMetadata(knowledgeBaseName, src, kb.SourceHealth)
				return nil
			}

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			ctx := context.Background()
			index := knowledge.FullIndexName(knowledgeBaseName)
			meta, err := client.GetSourceMetadata(ctx, index, sourceID)
			if err != nil {
				return err
			}
			days, overridden, tracked, err := client.HealthInterval(ctx, index, knowledge.ReviewDays(cmd.Config))
			if err != nil {
				return err
			}
			var health *knowledge.SourceHealth
			if tracked {
				health = knowledge.ComputeSourceHealth(*meta, days, time.Now())
			} else {
				days = 0
			}
			printSourceRecord(knowledgeBaseName, sourceRecordView{
				CheckResult:        meta.CheckResult,
				CheckError:         meta.CheckError,
				CheckAt:            meta.CheckAt,
				Health:             health,
				BaseIntervalDays:   days,
				BaseIntervalOwn:    overridden,
				SourceID:           meta.SourceID,
				Status:             meta.Status,
				FileName:           meta.FileName,
				ContentType:        meta.ContentType,
				ContentLength:      meta.ContentLength,
				Label:              knowledge.ResolveLabel(meta.IndexName, meta.Label),
				Checksum:           meta.Checksum,
				ChunkCount:         meta.ChunkCount,
				ChunkSize:          meta.ChunkSize,
				ChunkOverlap:       meta.ChunkOverlap,
				Title:              meta.Title,
				Author:             meta.Author,
				Language:           meta.Language,
				OriginKind:         meta.Origin.Kind,
				OriginLocation:     meta.Origin.Location,
				OriginVersion:      meta.Origin.Version,
				GroupID:            meta.Origin.GroupID,
				IngestedAt:         meta.IngestedAt,
				UpdatedAt:          meta.UpdatedAt,
				LastCheckedAt:      meta.LastCheckedAt,
				LastChangedAt:      meta.LastChangedAt,
				LastVerifiedAt:     meta.LastVerifiedAt,
				VerifiedBy:         meta.VerifiedBy,
				ReviewIntervalDays: meta.ReviewIntervalDays,
				Description:        meta.Description,
				DescriptionSource:  meta.DescriptionSource,
			})
			return nil
		},
	}
}

func (cmd *knowledgeCommand) deleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <knowledge_base_name>",
		Short: "Delete a knowledge base and all its sources",
		Long:  "Delete a knowledge base, its OpenSearch generation index, and all associated source metadata records.\nRequires typing the knowledge base name to confirm.",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			knowledgeBaseName := args[0]
			indexName := knowledge.FullIndexName(knowledgeBaseName)

			// Daemon mode: list sources and delete server-side. The confirmation
			// prompt stays client-side (the API has no interactive confirm).
			if dc := daemonClient(cmd.Context); dc != nil {
				ctx := context.Background()
				// Refuse a subscribed or read-only base before asking for
				// confirmation; the daemon would refuse the delete itself.
				kb, err := dc.GetKnowledge(ctx, knowledgeBaseName)
				if err != nil {
					return err
				}
				if kb.Subscription != nil {
					return &knowledge.SubscribedError{KB: knowledgeBaseName}
				}
				if kb.ReadOnly {
					return &knowledge.ReadOnlyError{KB: knowledgeBaseName}
				}
				sources, err := dc.ListSources(ctx, knowledgeBaseName)
				if err != nil {
					return err
				}
				printDeletePreview(knowledgeBaseName, indexName, len(sources))
				for _, s := range sources {
					fmt.Printf("  %-50s %-12s %-8d %-20s\n", s.SourceID, s.Status, s.ChunkCount, s.IngestedAt)
				}
				if err := confirmDeletion(knowledgeBaseName, indexName); err != nil {
					return err
				}
				if err := dc.DeleteKnowledge(ctx, knowledgeBaseName); err != nil {
					return err
				}
				fmt.Printf("Deleted knowledge base '%s'.\n", knowledgeBaseName)
				return nil
			}

			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			ctx := context.Background()

			// Refuse a subscribed or read-only base before asking for
			// confirmation.
			if err := client.CheckDeletable(ctx, indexName); err != nil {
				return err
			}

			// Show the sources that will be deleted.
			sources, err := client.ListSourceMetadata(ctx, indexName)
			if err != nil {
				return fmt.Errorf("listing sources: %w", err)
			}

			if len(sources) == 0 {
				fmt.Printf("Knowledge base '%s' has no ingested sources.\n", knowledgeBaseName)
			} else {
				fmt.Printf("The following %d source(s) will be permanently deleted:\n\n", len(sources))
				fmt.Printf("  %-50s %-12s %-8s %-20s\n", "SOURCE ID", "STATUS", "CHUNKS", "INGESTED AT")
				for _, s := range sources {
					fmt.Printf("  %-50s %-12s %-8d %-20s\n", s.SourceID, s.Status, s.ChunkCount, s.IngestedAt)
				}
				fmt.Println()
			}

			// Confirmation prompt.
			if err := confirmDeletion(knowledgeBaseName, indexName); err != nil {
				return err
			}

			// Delete the base's records, generation and alias.
			deleted, err := client.DeleteKnowledgeBase(ctx, indexName)
			if err != nil {
				return err
			}

			fmt.Printf("Deleted knowledge base '%s' and %d source metadata record(s).\n", knowledgeBaseName, deleted)
			return nil
		},
	}
}

// listIndexes lists all knowledge base indexes.
func (cmd *knowledgeCommand) listIndexes(ctx context.Context, client *knowledge.OpenSearchClient) error {
	indexes, err := client.ListIndexes(ctx)
	if err != nil {
		return fmt.Errorf("listing indexes: %w", err)
	}

	if len(indexes) == 0 {
		fmt.Println("No knowledge base indexes found.")
		return nil
	}

	// Source health is a summary: without it the list is still printed.
	health, err := client.SourceHealthByBase(ctx, indexes, knowledge.ReviewDays(cmd.Config), time.Now())
	if err != nil {
		health = map[string]knowledge.BaseHealth{}
	}

	rows := make([]baseListRow, 0, len(indexes))
	for _, idx := range indexes {
		name, _ := knowledge.KnowledgeBaseNameFromIndex(idx.Name)
		rows = append(rows, baseListRow{
			Name: name, Health: idx.Health, Status: idx.Status, Docs: idx.DocsCount, Size: idx.StoreSize,
			Legacy: idx.Legacy, ReadOnly: idx.ReadOnly,
		})
		if h, ok := health[idx.Name]; ok {
			rows[len(rows)-1].SourceHealth = &h
		}
		if idx.Subscription != nil {
			rows[len(rows)-1].Subscription = idx.Subscription.State
		}
	}
	printBaseList(rows)
	return nil
}

// baseListRow is one row of the knowledge base table, in either mode.
type baseListRow struct {
	Name, Health, Status, Docs, Size string
	Legacy, ReadOnly                 bool
	// Subscription is the subscription state ("synced", "syncing",
	// "failed") of a subscribed base, and empty otherwise.
	Subscription string
	// SourceHealth is a custom base's source health; nil for subscribed and
	// legacy bases.
	SourceHealth *knowledge.BaseHealth
}

// printBaseList prints the knowledge base table shared by direct and daemon
// mode: legacy and read-only bases are marked after their name, and a closing
// note says what to do with legacy bases.
func printBaseList(rows []baseListRow) {
	fmt.Printf("%-30s %-10s %-10s %-12s %-10s %s\n", "KNOWLEDGE BASE", "HEALTH", "STATUS", "DOCS", "SIZE", "SOURCES")
	legacy := 0
	for _, r := range rows {
		name := r.Name
		switch {
		case r.Legacy:
			name += " (legacy)"
			legacy++
		case r.Subscription != "":
			name += subscribedMarker(r.Subscription)
		case r.ReadOnly:
			name += " (read-only)"
		}
		fmt.Printf("%-30s %-10s %-10s %-12s %-10s %s\n", name, r.Health, r.Status, r.Docs, r.Size, baseHealthText(r.SourceHealth))
	}
	if legacy > 0 {
		fmt.Printf("\n%d legacy base(s) were created before v1. Delete them with 'knowledge delete <name>' and re-create or re-import them.\n", legacy)
	}
}

// listSources lists all ingested source documents, optionally filtered by index name.
func (cmd *knowledgeCommand) listSources(ctx context.Context, client *knowledge.OpenSearchClient, args []string) error {
	var indexFilter string
	if len(args) > 0 {
		indexFilter = args[0]
	}

	if indexFilter != "" {
		indexFilter = knowledge.FullIndexName(indexFilter)
	}

	sources, err := client.ListSourceMetadata(ctx, indexFilter)
	if err != nil {
		return fmt.Errorf("listing sources: %w", err)
	}

	if len(sources) == 0 {
		fmt.Println("No ingested sources found.")
		return nil
	}

	// Each base's interval comes with its health summary; bases without one
	// (subscribed, legacy) show no source health.
	intervals := map[string]int{}
	if indexes, err := client.ListIndexes(ctx); err == nil {
		if health, err := client.SourceHealthByBase(ctx, indexes, knowledge.ReviewDays(cmd.Config), time.Now()); err == nil {
			for index, h := range health {
				intervals[index] = h.ReviewIntervalDays
			}
		}
	}

	now := time.Now()
	sourceListHeader()
	for _, s := range sources {
		knowledgeBaseName, _ := knowledge.KnowledgeBaseNameFromIndex(s.IndexName)
		var health *knowledge.SourceHealth
		if days, ok := intervals[s.IndexName]; ok {
			health = knowledge.ComputeSourceHealth(s, days, now)
		}
		sourceListRow(s.SourceID, knowledgeBaseName, knowledge.ResolveLabel(s.IndexName, s.Label), s.Origin.Kind,
			s.Status, s.ChunkCount, s.LastCheckedAt, s.LastChangedAt, health, checkText(s.CheckResult, s.CheckError))
	}

	return nil
}

func (cmd *knowledgeCommand) exportCommand() *cobra.Command {
	var outputDir string
	var compress bool

	cobraCmd := &cobra.Command{
		Use:   "export <kb-name>",
		Short: "Export a knowledge base to a directory",
		Long:  "Export all chunks (with their embeddings), source records and settings of a knowledge base.\nThe output directory contains data.json, sources.json and manifest.json (archive format version 2).\nUse --compress to produce a .tar.gz archive instead.",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			kbName := args[0]

			// Export runs client-side even when the daemon is enabled: it writes
			// to the user's filesystem (default: ./<kb>-export), which the
			// strictly-confined daemon cannot reach (no home plug, and its own
			// working directory differs from the user's shell). Routing it to the
			// daemon would silently write the archive into an inaccessible
			// directory. The CLI has the home plug and OpenSearch access.
			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			return knowledge.ExportKnowledgeBase(context.Background(), client, kbName, knowledge.ExportOptions{
				OutputDir: outputDir,
				Compress:  compress,
			})
		},
	}

	cobraCmd.Flags().StringVarP(&outputDir, "output", "o", "", "Output directory (default: ./<kb-name>-export)")
	cobraCmd.Flags().BoolVarP(&compress, "compress", "c", false, "Compress the export into a .tar.gz archive")

	return cobraCmd
}

func (cmd *knowledgeCommand) importCommand() *cobra.Command {
	var (
		inputDir string
		driveURL string
		kbName   string
		all      bool
		force    bool
	)

	cobraCmd := &cobra.Command{
		Use:   "import [kb-name]",
		Short: "Import a knowledge base from an export directory, archive, or Google Drive",
		Long: "Restore a knowledge base from a directory or .tar.gz archive produced by 'knowledge export'.\n\n" +
			"Local import:\n" +
			"  --input <path>   directory or .tar.gz archive\n\n" +
			"Google Drive import:\n" +
			"  --url <gdrive-url>   Canonical-shared Drive folder or .tar.gz file link\n" +
			"  --all                import all archives without interactive selection\n\n" +
			"With the RAG daemon running, --url uses the daemon's Google Drive connection\n" +
			"(the one the browser UI uses); if it is not connected yet, you are asked to\n" +
			"sign in once. Without a daemon, the first --url import asks you to sign in\n" +
			"for the CLI itself, and that login is cached for later runs.\n\n" +
			"If [kb-name] is omitted, the name stored in the export manifest is used.\n" +
			"Provide [kb-name] to restore under a different name.\n\n" +
			"Import replaces rather than merges: an existing base with content is refused\n" +
			"unless --force is given, and is then switched to the archive's content in one\n" +
			"step once it is loaded. Archives from releases before v1, or built with a\n" +
			"different embedding model, are refused before anything is written.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			// Exactly one source must be provided.
			if inputDir == "" && driveURL == "" {
				return fmt.Errorf("provide either --input <path> or --url <google-drive-url>")
			}
			if inputDir != "" && driveURL != "" {
				return fmt.Errorf("--input and --url are mutually exclusive")
			}

			// Positional kb-name (optional override).
			if len(args) > 0 {
				kbName = args[0]
			}

			ctx := context.Background()

			// ── Google Drive import through the daemon ──────────────────────
			// With a daemon running, Drive import goes through it like other
			// knowledge commands, so the CLI and the UI share the daemon's Drive
			// connection. The daemon downloads the archive itself.
			if driveURL != "" {
				if dc := daemonClient(cmd.Context); dc != nil {
					return importFromDriveViaDaemon(ctx, dc, driveURL, kbName, all, force)
				}
			}

			// ── Local import ────────────────────────────────────────────────
			// Local import runs client-side even when the daemon is enabled: it
			// reads the export directory/archive from the user's filesystem,
			// which the strictly-confined daemon cannot reach (no home plug).
			// Without a daemon, Drive import below also runs here, with the
			// CLI's own Drive login.
			client, err := cmd.opensearchClient()
			if err != nil {
				return err
			}

			if inputDir != "" {
				return knowledge.ImportKnowledgeBase(ctx, client, kbName, knowledge.ImportOptions{
					InputDir: inputDir,
					Force:    force,
				})
			}

			// ── Google Drive import ──────────────────────────────────────────
			kind, resourceID, err := knowledge.ParseDriveURL(driveURL)
			if err != nil {
				return err
			}

			accessToken, err := knowledge.LoadOrAuthenticateDrive(ctx, cmd.Config)
			if err != nil {
				return fmt.Errorf("drive authentication: %w", err)
			}

			var archives []knowledge.DriveArchive

			switch kind {
			case knowledge.DriveKindFolder:
				stop := common.StartProgressSpinner("Listing archives in Google Drive folder")
				archives, err = knowledge.ListDriveArchives(ctx, resourceID, accessToken)
				stop()
				if err != nil {
					return fmt.Errorf("listing Drive archives: %w", err)
				}
				if len(archives) == 0 {
					fmt.Println("No .tar.gz archives found in the specified folder.")
					return nil
				}

				if !all {
					archives, err = selectDriveArchives(archives)
					if err != nil {
						return err
					}
					if len(archives) == 0 {
						fmt.Println("No archives selected.")
						return nil
					}
				}

			case knowledge.DriveKindFile:
				// Fetch the actual filename so KB naming works correctly.
				stop := common.StartProgressSpinner("Fetching file metadata")
				fileName, metaErr := knowledge.GetDriveFileName(ctx, resourceID, accessToken)
				stop()
				if metaErr != nil || fileName == "" {
					fileName = resourceID + ".tar.gz"
				}
				archives = []knowledge.DriveArchive{{ID: resourceID, Name: fileName}}
			}

			for i, archive := range archives {
				fmt.Printf("[%d/%d] Downloading %s...\n", i+1, len(archives), archive.Name)
				tmpPath, cleanup, dlErr := knowledge.DownloadDriveArchive(ctx, archive, accessToken)
				if dlErr != nil {
					fmt.Printf("  skip: %v\n", dlErr)
					continue
				}

				// Derive a KB name from the archive filename when none is provided.
				target := kbName
				if target == "" {
					target = archiveStem(archive.Name)
				}

				fmt.Printf("  Importing as knowledge base %q...\n", target)
				importErr := knowledge.ImportKnowledgeBase(ctx, client, target, knowledge.ImportOptions{
					InputDir: tmpPath,
					Force:    force,
				})
				cleanup()
				if importErr != nil {
					fmt.Printf("  error: %v\n", importErr)
				}
			}
			return nil
		},
	}

	cobraCmd.Flags().StringVarP(&inputDir, "input", "i", "", "Local directory or .tar.gz archive to import")
	cobraCmd.Flags().StringVarP(&driveURL, "url", "u", "", "Google Drive folder or file URL to import from")
	cobraCmd.Flags().BoolVar(&all, "all", false, "Import all archives from a Drive folder without prompting")
	cobraCmd.Flags().BoolVar(&force, "force", false, "Replace an existing knowledge base's content with the archive's")

	return cobraCmd
}

// selectDriveArchives presents an interactive multi-select for a list of Drive archives.
func selectDriveArchives(archives []knowledge.DriveArchive) ([]knowledge.DriveArchive, error) {
	options := make([]huh.Option[int], len(archives))
	for i, a := range archives {
		label := a.Name
		if a.Size >= 0 {
			label = fmt.Sprintf("%s (%s)", a.Name, humanBytes(a.Size))
		}
		options[i] = huh.NewOption(label, i)
	}

	var chosen []int
	form := huh.NewForm(
		huh.NewGroup(
			huh.NewMultiSelect[int]().
				Title("Select archives to import").
				Options(options...).
				Value(&chosen),
		),
	)
	if err := form.Run(); err != nil {
		return nil, fmt.Errorf("selection cancelled: %w", err)
	}

	selected := make([]knowledge.DriveArchive, len(chosen))
	for i, idx := range chosen {
		selected[i] = archives[idx]
	}
	return selected, nil
}

// archiveStem strips the archive extension and the trailing "-export" suffix
// from a filename to derive a clean KB name (e.g. "mybase-export.tar.gz" → "mybase").
func archiveStem(name string) string {
	name = strings.TrimSuffix(name, ".tar.gz")
	name = strings.TrimSuffix(name, ".tgz")
	name = strings.TrimSuffix(name, "-export")
	return name
}

// humanBytes formats a byte count as a human-readable string (e.g. "12.4 MB").
func humanBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
