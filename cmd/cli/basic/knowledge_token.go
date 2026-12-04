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
	setDefault(ctx context.Context, forge, label string) error
	clearDefault(ctx context.Context, forge string) error
}

// tokenBackendFor uses ragd's store when the daemon runs and local is not
// set, this user's store otherwise.
func (cmd *knowledgeCommand) tokenBackendFor(local bool) (tokenBackend, error) {
	if !local {
		if dc := daemonClient(cmd.Context); dc != nil {
			return daemonTokens{dc}, nil
		}
	}
	auth, err := knowledge.LocalRepoAuth()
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
		out = append(out, knowledge.RepoTokenInfo{Label: t.Label, Forge: t.Forge, Host: t.Host, Owner: t.Owner, Last4: t.Last4, AddedAt: t.AddedAt, Default: t.Default})
	}
	return out, nil
}

func (d daemonTokens) put(ctx context.Context, t knowledge.RepoToken) (knowledge.RepoTokenInfo, error) {
	info, err := d.dc.PutRepoToken(ctx, t.Label, t.Forge, t.Host, t.Owner, t.Token)
	if err != nil {
		return knowledge.RepoTokenInfo{}, err
	}
	return knowledge.RepoTokenInfo{Label: info.Label, Forge: info.Forge, Host: info.Host, Owner: info.Owner, Last4: info.Last4, AddedAt: info.AddedAt, Default: info.Default}, nil
}

func (d daemonTokens) remove(ctx context.Context, label string) error {
	return d.dc.DeleteRepoToken(ctx, label)
}

func (d daemonTokens) assign(ctx context.Context, base, groupID, label string) error {
	return d.dc.SetRepoIngestToken(ctx, base, groupID, label)
}

func (d daemonTokens) setDefault(ctx context.Context, forge, label string) error {
	return d.dc.SetRepoTokenDefault(ctx, forge, label)
}

func (d daemonTokens) clearDefault(ctx context.Context, forge string) error {
	return d.dc.ClearRepoTokenDefault(ctx, forge)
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

func (l *localTokens) setDefault(_ context.Context, forge, label string) error {
	t, err := l.auth.Store.Get(label)
	if err != nil {
		return err
	}
	if t.Forge != forge {
		return fmt.Errorf("%w: token %q is for %s, not %s", knowledge.ErrTokenBinding, label, t.Forge, forge)
	}
	_, err = l.auth.Store.SetDefault(label)
	return err
}

func (l *localTokens) clearDefault(_ context.Context, forge string) error {
	return l.auth.Store.ClearDefault(forge)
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
	_, _ = fmt.Fprintln(tw, "LABEL\tFORGE\tHOST\tOWNER\tTOKEN\tADDED\tDEFAULT")
	for _, t := range list {
		owner := t.Owner
		if owner == "" {
			owner = "-"
		}
		def := "-"
		if t.Default {
			def = "yes"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t…%s\t%s\t%s\n", t.Label, t.Forge, t.Host, owner, t.Last4, t.AddedAt, def)
	}
	_ = tw.Flush()
}

func (cmd *knowledgeCommand) tokenCommand() *cobra.Command {
	var local bool
	c := &cobra.Command{
		Use:   "token",
		Short: "Manage labeled repository tokens and which one each repository ingest uses",
		Long: "Repository tokens are kept under labels, each bound to a forge, host and optional owner:\n" +
			"a token is only ever sent there. One GitHub and one Gitea token can be the default\n" +
			"('knowledge token default'): a repository ingest with no token chosen is read with its\n" +
			"forge's default where the default's binding fits, and without a token otherwise. A\n" +
			"repository ingest can instead name a label (batch YAML 'token:', the UI, or 'knowledge\n" +
			"token assign'), or 'none' to always be read without a token, which is all a public\n" +
			"repository needs.\n\n" +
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
			if args[0] == knowledge.TokenLabelNone {
				return fmt.Errorf("%q is reserved for reading a repository without a token: choose another label", args[0])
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
		Long: "Remove a token. Repository ingests that name it fail their next check until another is\n" +
			"assigned; if it was its forge's default, ingests with no token chosen are read without one.",
		Args: cobra.ExactArgs(1),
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

	var useDefault bool
	assign := &cobra.Command{
		Use:   "assign <knowledge_base> <group-id> (<label> | none | --default)",
		Short: "Set the token a repository ingest is checked and refreshed with",
		Long: "Set which stored token a repository ingest uses (its ID from 'knowledge list <base> --groups'),\n" +
			"without re-ingesting it: a label, 'none' to always read it without a token, or --default to\n" +
			"use its forge's default token again. The label must be in the store that will read the\n" +
			"repository: ragd's for the UI and daemon mode, yours with --local.",
		Args: cobra.RangeArgs(2, 3),
		RunE: func(c *cobra.Command, args []string) error {
			label := ""
			switch {
			case useDefault && len(args) == 3:
				return errors.New("give a label, 'none' or --default, not more than one")
			case !useDefault && len(args) != 3:
				return errors.New("give a token label, 'none' to read it without a token, or --default")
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
			switch label {
			case "":
				_, _ = fmt.Fprintf(c.OutOrStdout(), "Repository ingest %s of '%s' now uses its forge's default token.\n", args[1], args[0])
			case knowledge.TokenLabelNone:
				_, _ = fmt.Fprintf(c.OutOrStdout(), "Repository ingest %s of '%s' is now read without a token.\n", args[1], args[0])
			default:
				_, _ = fmt.Fprintf(c.OutOrStdout(), "Repository ingest %s of '%s' now uses token '%s'.\n", args[1], args[0], label)
			}
			return nil
		},
	}
	assign.Flags().BoolVar(&useDefault, "default", false, "use its forge's default token again")

	var clearDefault, defGitHub, defGitea bool
	def := &cobra.Command{
		Use:   "default (<label> | --clear --github|--gitea)",
		Short: "Set or clear the default GitHub or Gitea token",
		Long: "Make a stored token the default of its forge: repository ingests on that forge with no\n" +
			"token chosen are then read with it, where its host and owner binding fits (it is never sent\n" +
			"elsewhere). There is one default for GitHub and one for Gitea. --clear removes a forge's\n" +
			"default, so those ingests are read without a token.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			backend, err := cmd.tokenBackendFor(local)
			if err != nil {
				return err
			}
			if clearDefault {
				if len(args) != 0 || defGitHub == defGitea {
					return errors.New("give --clear with exactly one of --github or --gitea, and no label")
				}
				forge := knowledge.OriginGitHub
				if defGitea {
					forge = knowledge.OriginGitea
				}
				if err := backend.clearDefault(context.Background(), forge); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(c.OutOrStdout(), "Cleared the default %s token in %s.\n", forge, backend.where())
				return nil
			}
			if len(args) != 1 {
				return errors.New("give a token label, or --clear --github|--gitea")
			}
			tokens, err := backend.list(context.Background())
			if err != nil {
				return err
			}
			for _, t := range tokens {
				if t.Label != args[0] {
					continue
				}
				if err := backend.setDefault(context.Background(), t.Forge, t.Label); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(c.OutOrStdout(), "Token '%s' is now the default %s token in %s.\n", t.Label, t.Forge, backend.where())
				return nil
			}
			return fmt.Errorf("%w: %q in %s", knowledge.ErrTokenNotFound, args[0], backend.where())
		},
	}
	def.Flags().BoolVar(&clearDefault, "clear", false, "remove a forge's default token")
	def.Flags().BoolVar(&defGitHub, "github", false, "with --clear: the GitHub default")
	def.Flags().BoolVar(&defGitea, "gitea", false, "with --clear: the Gitea default")

	c.AddCommand(add, list, remove, assign, def)
	return c
}
