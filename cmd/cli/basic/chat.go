package basic

import (
	"context"
	"fmt"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/chat"
	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
	"github.com/spf13/cobra"
)

type chatCommand struct {
	*common.Context
	temperature float64
	prompt      string
}

// ChatCommand builds the interactive `chat` command.
func ChatCommand(ctx *common.Context) *cobra.Command {
	var cmd chatCommand
	cmd.Context = ctx

	cobraCmd := &cobra.Command{
		Use:               "chat",
		Aliases:           []string{"c"},
		Short:             "Start the chat CLI",
		Long:              "Chat with the server via its OpenAI API.\nThis CLI supports text-based prompting only.",
		GroupID:           groupID,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: cobra.NoFileCompletions,
		RunE:              cmd.run,
	}

	cobraCmd.Flags().Float64Var(&cmd.temperature, "temperature", 0.3, "Sampling temperature (0.0–1.0); lower = more deterministic. Ignored with chat.api=anthropic")
	cobraCmd.Flags().StringVar(&cmd.prompt, "prompt", "", "Name of a chat_system_prompt variant to use for this session (requires the ragd daemon)")
	addDebugFlags(cobraCmd, ctx)

	return cobraCmd
}

func (cmd *chatCommand) run(_ *cobra.Command, args []string) error {
	var llmModelName string
	if len(args) > 0 {
		llmModelName = args[0]
	}
	if llmModelName == "" {
		llmModelName, _ = getConfigString(cmd.Context, confChatModel)
	}

	// Prefer a running daemon: it owns the session, backends, and secrets.
	// The session starts with the default base active, matching the direct REPL,
	// when the daemon has one.
	if dc := daemonClient(cmd.Context); dc != nil {
		return chat.RemoteClient(dc, llmModelName, cmd.initialRemoteBases(dc), cmd.temperature, cmd.prompt)
	}

	// Named prompt variants live in the daemon; a daemonless run cannot resolve
	// one, so fail clearly rather than silently ignoring the flag.
	if cmd.prompt != "" {
		return fmt.Errorf("--prompt selects a stored prompt variant, which requires the ragd daemon; start it and retry")
	}

	apiUrls, err := serverAPIURLs(cmd.Context)
	if err != nil {
		return fmt.Errorf("error getting server api urls: %w", err)
	}

	knowledgeClient, err := knowledge.NewClient(apiUrls[opensearch])

	if err != nil {
		if cmd.Verbose {
			fmt.Printf("Knowledge base not available: %v\n", err)
		}
	}

	embeddingModelID, _ := getConfigString(cmd.Context, knowledge.ConfEmbeddingModelID)

	kapaClient := buildKapaClient(cmd.Context)

	backend, err := chatBackend(cmd.Context, apiUrls)
	if err != nil {
		return err
	}

	return chat.Client(backend, knowledgeClient, kapaClient, embeddingModelID, llmModelName, chat.LoadPrompts(), cmd.temperature, cmd.Verbose)
}

// initialRemoteBases returns the bases a daemon chat session starts with: the
// default base when the daemon has it, otherwise none. A daemon whose default
// base was deleted, or that cannot be listed, starts without one rather than
// requesting a base that does not exist; /use-knowledge selects others.
func (cmd *chatCommand) initialRemoteBases(dc *apiclient.Client) []string {
	defaultBase, err := knowledge.KnowledgeBaseNameFromIndex(knowledge.DefaultIndexName())
	if err != nil {
		if cmd.Verbose {
			fmt.Printf("Default knowledge base not available: %v\n", err)
		}
		return nil
	}
	bases, err := dc.ListKnowledge(context.Background())
	if err != nil {
		if cmd.Verbose {
			fmt.Printf("Listing knowledge bases: %v\n", err)
		}
		return nil
	}
	for _, b := range bases {
		if b.Name == defaultBase {
			return []string{defaultBase}
		}
	}
	return nil
}
