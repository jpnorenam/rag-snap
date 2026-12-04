package basic

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// refreshBackend runs checks and refreshes and lists repository ingests,
// through OpenSearch directly or through the daemon, so both modes share the
// command code and printers.
type refreshBackend interface {
	run(ctx context.Context, base string, scope knowledge.RefreshScope, action string) (*knowledge.RefreshReport, error)
	ingests(ctx context.Context, base string) ([]repoIngestRow, error)
}

// repoIngestRow is one repository ingest as `knowledge list --groups` prints it.
type repoIngestRow struct {
	ID, Repository, Branch, PathFilter string
	// Token is the chosen token label: a label, "none", or "" for the
	// forge's default.
	Token string
	// TokenInUse is the label its checks send ("" for none) and
	// TokenDefault whether that is the forge's default.
	TokenInUse    string
	TokenDefault  bool
	Extensions    []string
	Files         int
	CheckedAt     string
	AddedUpstream int
	CheckError    string
}

type directRefresh struct {
	client  *knowledge.OpenSearchClient
	tikaURL string
	auth    knowledge.RepoAuth
}

func (d directRefresh) run(ctx context.Context, base string, scope knowledge.RefreshScope, action string) (*knowledge.RefreshReport, error) {
	label := actionLabel(action, base)
	update, stop := common.StartUpdatableSpinner(label)
	defer stop()
	r := &knowledge.Refresher{Client: d.client, TikaURL: d.tikaURL, Auth: d.auth, Progress: func(done, total int) {
		if total > 0 {
			update(fmt.Sprintf("%s (%d/%d)", label, done, total))
		}
	}}
	p, err := r.Begin(ctx, base, scope, action)
	if err != nil {
		return nil, err
	}
	return p.Run(ctx)
}

func (d directRefresh) ingests(ctx context.Context, base string) ([]repoIngestRow, error) {
	index := knowledge.FullIndexName(base)
	if exists, err := d.client.IndexExists(ctx, index); err != nil {
		return nil, err
	} else if !exists {
		return nil, fmt.Errorf("%w: %s", knowledge.ErrKnowledgeBaseNotFound, base)
	}
	groups, err := d.client.ListRepoGroups(ctx, index)
	if err != nil {
		return nil, err
	}
	sources, err := d.client.ListSourceMetadata(ctx, index)
	if err != nil {
		return nil, err
	}
	files := map[string]int{}
	for _, s := range sources {
		files[s.Origin.GroupID]++
	}
	rows := make([]repoIngestRow, 0, len(groups))
	for _, g := range groups {
		row := repoIngestRow{
			ID: g.GroupID, Repository: g.Origin.Location, Branch: g.Branch, PathFilter: g.PathFilter, Token: g.TokenLabel,
			Extensions: g.Extensions, Files: files[g.GroupID], CheckedAt: g.CheckAt,
			AddedUpstream: g.AddedUpstream, CheckError: g.CheckError,
		}
		row.TokenInUse, row.TokenDefault = d.auth.TokenInUse(knowledge.SpecForGroup(g))
		rows = append(rows, row)
	}
	return rows, nil
}

type daemonRefresh struct{ dc *apiclient.Client }

func (d daemonRefresh) run(ctx context.Context, base string, scope knowledge.RefreshScope, action string) (*knowledge.RefreshReport, error) {
	start := d.dc.CheckKnowledge
	if action == knowledge.LockRefresh {
		start = d.dc.RefreshKnowledge
	}
	opURL, err := start(ctx, base, scope.SourceID, scope.GroupID)
	if err != nil {
		return nil, err
	}
	op, err := waitWithProgress(d.dc, opURL, actionLabel(action, base), "sources_done", "sources_total")
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(op.Metadata)
	var rep knowledge.RefreshReport
	if err := json.Unmarshal(b, &rep); err != nil {
		return nil, fmt.Errorf("reading the %s report: %w", action, err)
	}
	return &rep, nil
}

func (d daemonRefresh) ingests(ctx context.Context, base string) ([]repoIngestRow, error) {
	list, err := d.dc.ListRepoIngests(ctx, base)
	if err != nil {
		return nil, err
	}
	rows := make([]repoIngestRow, 0, len(list))
	for _, g := range list {
		row := repoIngestRow{ID: g.GroupID, Repository: g.Origin.Location, Branch: g.Branch, PathFilter: g.PathFilter,
			Token: g.TokenLabel, TokenInUse: g.TokenInUse, TokenDefault: g.TokenDefault, Extensions: g.Extensions, Files: g.Files}
		if g.Check != nil {
			row.CheckedAt, row.AddedUpstream, row.CheckError = g.Check.CheckedAt, g.Check.AddedUpstream, g.Check.Error
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// refreshBackendFor picks the daemon when one runs, else OpenSearch.
func (cmd *knowledgeCommand) refreshBackendFor() (refreshBackend, error) {
	if dc := daemonClient(cmd.Context); dc != nil {
		return daemonRefresh{dc}, nil
	}
	client, err := cmd.opensearchClient()
	if err != nil {
		return nil, err
	}
	apiURLs, err := serverAPIURLs(cmd.Context)
	if err != nil {
		return nil, err
	}
	auth, err := knowledge.LocalRepoAuth()
	if err != nil {
		return nil, err
	}
	return directRefresh{client: client, tikaURL: apiURLs[tika], auth: auth}, nil
}

func actionLabel(action, base string) string {
	if action == knowledge.LockRefresh {
		return fmt.Sprintf("Refreshing '%s'", base)
	}
	return fmt.Sprintf("Checking '%s'", base)
}

func (cmd *knowledgeCommand) checkCommand() *cobra.Command {
	return cmd.refreshLikeCommand(knowledge.LockCheck)
}

func (cmd *knowledgeCommand) refreshCommand() *cobra.Command {
	return cmd.refreshLikeCommand(knowledge.LockRefresh)
}

// refreshLikeCommand builds `knowledge check` or `knowledge refresh`.
func (cmd *knowledgeCommand) refreshLikeCommand(action string) *cobra.Command {
	var source, group string
	c := &cobra.Command{
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			backend, err := cmd.refreshBackendFor()
			if err != nil {
				return err
			}
			rep, err := backend.run(context.Background(), args[0], knowledge.RefreshScope{SourceID: source, GroupID: group}, action)
			if rep != nil {
				printRefreshReport(rep)
			}
			if err != nil {
				return err
			}
			return reportError(rep)
		},
	}
	if action == knowledge.LockRefresh {
		c.Use = "refresh <knowledge_base_name> [--source <id> | --group <id>]"
		c.Short = "Update URL and repository sources that changed at their origin"
		c.Long = "Re-ingest the sources of a knowledge base that changed at their origin. A web page is\n" +
			"fetched again and a repository ingest listed again; only what changed is re-embedded.\n" +
			"Files new to a repository ingest's selection are added and files gone from it are\n" +
			"removed. A source that cannot be fetched keeps its content and records the error.\n" +
			"Unchanged sources are marked as checked, restarting their review clock. Uploaded files\n" +
			"are skipped: re-ingest them, or mark them with 'knowledge verify'.\n" +
			"Use --source for one source, --group for one repository ingest ('knowledge list <base> --groups')."
	} else {
		c.Use = "check <knowledge_base_name> [--source <id> | --group <id>]"
		c.Short = "Check URL and repository sources for changes at their origin"
		c.Long = "Compare the sources of a knowledge base with their origin, without re-embedding anything:\n" +
			"a web page is fetched and its text compared; a repository ingest is listed again and each\n" +
			"file's hash compared. Changed sources become 'update available' until refreshed; unchanged\n" +
			"ones are marked as checked, restarting their review clock. Uploaded files are skipped.\n" +
			"Use --source for one source, --group for one repository ingest ('knowledge list <base> --groups')."
	}
	c.Flags().StringVar(&source, "source", "", "only this source")
	c.Flags().StringVar(&group, "group", "", "only this repository ingest (its ID from 'knowledge list <base> --groups')")
	c.MarkFlagsMutuallyExclusive("source", "group")
	return c
}

// printRefreshReport prints what a check or refresh did, in both modes.
func printRefreshReport(rep *knowledge.RefreshReport) {
	var parts []string
	add := func(n int, what string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, what))
		}
	}
	verb := "Checked"
	if rep.Action == knowledge.LockRefresh {
		verb = "Refreshed"
		add(rep.Updated, "updated")
		add(rep.Added, "added")
		add(rep.Removed, "removed")
		add(rep.Unchanged, "unchanged")
	} else {
		add(rep.UpToDate, "up to date")
		add(rep.UpdateAvailable, "update available")
		add(rep.RemovedUpstream, "removed upstream")
		if rep.AddedUpstream > 0 {
			parts = append(parts, plural(rep.AddedUpstream, "new file")+" upstream")
		}
	}
	add(rep.Skipped, "skipped (uploaded files)")
	add(rep.Failed, "failed")
	summary := "nothing to do"
	if len(parts) > 0 {
		summary = strings.Join(parts, ", ")
	}
	fmt.Printf("%s '%s': %s.\n", verb, rep.Base, summary)
	for _, f := range rep.Failures {
		what := f.Source
		if what == "" {
			what = "repository ingest " + f.Group
		}
		fmt.Printf("  failed %s: %s\n", what, f.Error)
	}
	if rep.Action == knowledge.LockCheck && rep.UpdateAvailable+rep.RemovedUpstream+rep.AddedUpstream > 0 {
		fmt.Printf("Run 'knowledge refresh %s' to update.\n", rep.Base)
	}
}

// reportError fails the command when any source or ingest failed.
func reportError(rep *knowledge.RefreshReport) error {
	if rep.Failed == 0 {
		return nil
	}
	return fmt.Errorf("%d source(s) or repository ingest(s) could not be %s", rep.Failed, map[string]string{
		knowledge.LockCheck: "checked", knowledge.LockRefresh: "refreshed"}[rep.Action])
}
