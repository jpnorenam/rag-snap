package basic

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// tokenBackend manages repository tokens and ingests' token labels, in ragd
// or in this user's store.
type tokenBackend interface {
	// where names the store, for messages.
	where() string
	list(ctx context.Context) ([]knowledge.RepoTokenInfo, error)
	put(ctx context.Context, t knowledge.RepoToken) (knowledge.RepoTokenInfo, error)
	remove(ctx context.Context, label string) error
	assign(ctx context.Context, base, groupID, label string) error
}

// tokenBackendFor uses ragd's store when the daemon runs and local is not
// set, this user's store otherwise.
func (cmd *knowledgeCommand) tokenBackendFor(local bool) (tokenBackend, error) {
	if !local {
		if dc := daemonClient(cmd.Context); dc != nil {
			return daemonTokens{dc}, nil
		}
	}
	auth, err := knowledge.LocalRepoAuth(cmd.Config)
	if err != nil {
		return nil, err
	}
	return &localTokens{cmd: cmd, auth: auth}, nil
}

type daemonTokens struct{ dc *apiclient.Client }

func (d daemonTokens) where() string { return "ragd" }

func (d daemonTokens) list(ctx context.Context) ([]knowledge.RepoTokenInfo, error) {
	list, err := d.dc.ListRepoTokens(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]knowledge.RepoTokenInfo, 0, len(list))
	for _, t := range list {
		out = append(out, knowledge.RepoTokenInfo{Label: t.Label, Forge: t.Forge, Host: t.Host, Owner: t.Owner, Last4: t.Last4, AddedAt: t.AddedAt})
	}
	return out, nil
}

func (d daemonTokens) put(ctx context.Context, t knowledge.RepoToken) (knowledge.RepoTokenInfo, error) {
	info, err := d.dc.PutRepoToken(ctx, t.Label, t.Forge, t.Host, t.Owner, t.Token)
	if err != nil {
		return knowledge.RepoTokenInfo{}, err
	}
	return knowledge.RepoTokenInfo{Label: info.Label, Forge: info.Forge, Host: info.Host, Owner: info.Owner, Last4: info.Last4, AddedAt: info.AddedAt}, nil
}

func (d daemonTokens) remove(ctx context.Context, label string) error {
	return d.dc.DeleteRepoToken(ctx, label)
}

func (d daemonTokens) assign(ctx context.Context, base, groupID, label string) error {
	return d.dc.SetRepoIngestToken(ctx, base, groupID, label)
}

type localTokens struct {
	cmd  *knowledgeCommand
	auth knowledge.RepoAuth
}

func (l *localTokens) where() string { return l.auth.Store.Path }

func (l *localTokens) list(context.Context) ([]knowledge.RepoTokenInfo, error) {
	return l.auth.Store.List()
}

func (l *localTokens) put(_ context.Context, t knowledge.RepoToken) (knowledge.RepoTokenInfo, error) {
	return l.auth.Store.Put(t, time.Now())
}

func (l *localTokens) remove(_ context.Context, label string) error {
	return l.auth.Store.Delete(label)
}

func (l *localTokens) assign(ctx context.Context, base, groupID, label string) error {
	client, err := l.cmd.opensearchClient()
	if err != nil {
		return err
	}
	index := knowledge.FullIndexName(base)
	if exists, err := client.IndexExists(ctx, index); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("%w: %s", knowledge.ErrKnowledgeBaseNotFound, base)
	}
	_, err = client.SetGroupTokenLabel(ctx, index, groupID, label, l.auth)
	return err
}

// readToken reads a token from in: a hidden prompt on a terminal, else the
// first line. It is never taken from an argument, so it stays out of shell
// history and the process list.
func readToken(in io.Reader, prompt io.Writer) (string, error) {
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		_, _ = fmt.Fprint(prompt, "Token: ")
		b, err := term.ReadPassword(int(f.Fd()))
		_, _ = fmt.Fprintln(prompt)
		if err != nil {
			return "", fmt.Errorf("reading the token: %w", err)
		}
		return strings.TrimSpace(string(b)), nil
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("reading the token: %w", err)
	}
	if strings.TrimSpace(line) == "" {
		return "", errors.New("no token given: type it at the prompt, or pipe it on stdin")
	}
	return strings.TrimSpace(line), nil
}

// tokenBinding describes where a token may be sent: "github.com (owner canonical)".
func tokenBinding(t knowledge.RepoTokenInfo) string {
	if t.Owner == "" {
		return t.Host
	}
	return fmt.Sprintf("%s (owner %s)", t.Host, t.Owner)
}

func printRepoTokens(w io.Writer, where string, list []knowledge.RepoTokenInfo) {
	if len(list) == 0 {
		_, _ = fmt.Fprintf(w, "No repository tokens in %s. Add one with 'knowledge token add <label> --github|--gitea <host>'.\n", where)
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "LABEL\tFORGE\tHOST\tOWNER\tTOKEN\tADDED")
	for _, t := range list {
		owner := t.Owner
		if owner == "" {
			owner = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t…%s\t%s\n", t.Label, t.Forge, t.Host, owner, t.Last4, t.AddedAt)
	}
	_ = tw.Flush()
}

func (cmd *knowledgeCommand) tokenCommand() *cobra.Command {
	var local bool
	c := &cobra.Command{
		Use:   "token",
		Short: "Manage labeled repository tokens and which one each repository ingest uses",
		Long: "Repository tokens are kept under labels, each bound to a forge, host and optional owner:\n" +
			"a token is only ever sent there. A repository ingest names a label (batch YAML 'token:',\n" +
			"the UI, or 'knowledge token assign'); without one, GITHUB_TOKEN is used for GitHub, and\n" +
			"GITEA_TOKEN only for the host set in repo.gitea.host.\n\n" +
			"Tokens are stored in ragd when it is running (for the UI, the API and daemon-mode checks\n" +
			"and refreshes), and in your own store otherwise or with --local (for direct mode and\n" +
			"'knowledge ingest --batch', which always runs in the CLI).",
	}
	c.PersistentFlags().BoolVar(&local, "local", false, "use your own token store instead of ragd's")

	var github bool
	var gitea, owner string
	add := &cobra.Command{
		Use:   "add <label> (--github | --gitea <host>) [--owner <owner>]",
		Short: "Add a token, or replace the one under a label (read from a prompt or stdin)",
		Long: "Add a repository token under a label. The token is read from a hidden prompt, or from\n" +
			"stdin when piped (e.g. 'gh auth token | rag-cli.rag k token add mine --github');\n" +
			"it is never taken as an argument. Labels are 1 to 40 lowercase letters, digits and hyphens.",
		Args: cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			if github == (gitea != "") {
				return errors.New("give exactly one of --github or --gitea <host>")
			}
			if err := knowledge.ValidateTokenLabel(args[0]); err != nil {
				return err
			}
			t := knowledge.RepoToken{Label: args[0], Forge: knowledge.OriginGitHub, Owner: owner}
			if gitea != "" {
				t.Forge, t.Host = knowledge.OriginGitea, gitea
			}
			backend, err := cmd.tokenBackendFor(local)
			if err != nil {
				return err
			}
			if t.Token, err = readToken(c.InOrStdin(), c.ErrOrStderr()); err != nil {
				return err
			}
			info, err := backend.put(context.Background(), t)
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(c.OutOrStdout(), "Stored token '%s' (…%s) in %s, for %s.\n", info.Label, info.Last4, backend.where(), tokenBinding(info))
			return nil
		},
	}
	add.Flags().BoolVar(&github, "github", false, "a GitHub token (sent only to GitHub)")
	add.Flags().StringVar(&gitea, "gitea", "", "a Gitea token for this server (host[:port] or URL); sent only there, over https")
	add.Flags().StringVar(&owner, "owner", "", "only use the token for this owner's repositories")

	list := &cobra.Command{
		Use:   "list",
		Short: "List tokens (labels and bindings; never the tokens)",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			backend, err := cmd.tokenBackendFor(local)
			if err != nil {
				return err
			}
			tokens, err := backend.list(context.Background())
			if err != nil {
				return err
			}
			printRepoTokens(c.OutOrStdout(), backend.where(), tokens)
			return nil
		},
	}

	remove := &cobra.Command{
		Use:   "remove <label>",
		Short: "Remove a token; ingests that name it fail their next check until another is assigned",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			backend, err := cmd.tokenBackendFor(local)
			if err != nil {
				return err
			}
			if err := backend.remove(context.Background(), args[0]); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(c.OutOrStdout(), "Removed token '%s' from %s.\n", args[0], backend.where())
			return nil
		},
	}

	var clearLabel bool
	assign := &cobra.Command{
		Use:   "assign <knowledge_base> <group-id> (<label> | --clear)",
		Short: "Set the token a repository ingest is checked and refreshed with",
		Long: "Set which stored token a repository ingest uses (its ID from 'knowledge list <base> --groups'),\n" +
			"without re-ingesting it; --clear returns it to the default token. The label must be in the\n" +
			"store that will read the repository: ragd's for the UI and daemon mode, yours with --local.",
		Args: cobra.RangeArgs(2, 3),
		RunE: func(c *cobra.Command, args []string) error {
			label := ""
			switch {
			case clearLabel && len(args) == 3:
				return errors.New("give a label or --clear, not both")
			case !clearLabel && len(args) != 3:
				return errors.New("give a token label, or --clear for the default token")
			case len(args) == 3:
				label = args[2]
			}
			backend, err := cmd.tokenBackendFor(local)
			if err != nil {
				return err
			}
			if err := backend.assign(context.Background(), args[0], args[1], label); err != nil {
				return err
			}
			if label == "" {
				_, _ = fmt.Fprintf(c.OutOrStdout(), "Repository ingest %s of '%s' now uses the default token.\n", args[1], args[0])
			} else {
				_, _ = fmt.Fprintf(c.OutOrStdout(), "Repository ingest %s of '%s' now uses token '%s'.\n", args[1], args[0], label)
			}
			return nil
		},
	}
	assign.Flags().BoolVar(&clearLabel, "clear", false, "use the default token again")

	c.AddCommand(add, list, remove, assign)
	return c
}
