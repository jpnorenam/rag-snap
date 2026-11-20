package basic

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
	"github.com/spf13/cobra"
)

// subscriptionRow is a subscription as the CLI prints it, in either mode.
type subscriptionRow struct {
	Name, FolderURL, Archive, State                      string
	SyncedModifiedAt, SyncedExportedAt, SyncedAt         string
	LastCheckResult, LastCheckedAt, LastError, CreatedAt string
}

// subscriptionCheckRow is one check result as the CLI prints it.
type subscriptionCheckRow struct {
	Name, Result, NewestModified, Error string
}

// subscriptionSyncRow is the outcome of a sync (or a first sync).
type subscriptionSyncRow struct {
	Name            string
	UpToDate        bool
	Sources, Chunks int
}

// subscriptionBackend runs the subscription commands either in-process
// against OpenSearch with the CLI's Drive login, or through a running daemon
// with the daemon's. Both return the same rows, so both modes print the same.
type subscriptionBackend interface {
	list(ctx context.Context) ([]subscriptionRow, error)
	get(ctx context.Context, name string) (subscriptionRow, error)
	add(ctx context.Context, folderURL, archive, name string) (subscriptionSyncRow, error)
	check(ctx context.Context, names []string) ([]subscriptionCheckRow, error)
	sync(ctx context.Context, name string, force bool) (subscriptionSyncRow, error)
	remove(ctx context.Context, name string) (int, error)
}

func (cmd *knowledgeCommand) subscriptionBackend() subscriptionBackend {
	if dc := daemonClient(cmd.Context); dc != nil {
		return &daemonSubscriptions{dc: dc}
	}
	return &directSubscriptions{cmd: cmd}
}

func (cmd *knowledgeCommand) subscriptionCommand() *cobra.Command {
	cobraCmd := &cobra.Command{
		Use:     "subscription",
		Aliases: []string{"sub"},
		Short:   "Keep knowledge bases in step with archives in a Google Drive folder",
		Long: "Subscribe to an archive in a shared Google Drive folder to keep a read-only knowledge base\n" +
			"in step with it. A subscription follows an archive name in a folder: when a newer archive\n" +
			"with that name is uploaded, 'sync' replaces the base with it. The latest upload wins.\n\n" +
			"Subscribed bases are read-only. Removing a subscription deletes its knowledge base.\n\n" +
			"With the RAG daemon running, these commands use the daemon's Google Drive connection;\n" +
			"without it, the CLI's own Drive login.",
	}
	cobraCmd.AddCommand(
		cmd.subscriptionListCommand(),
		cmd.subscriptionAddCommand(),
		cmd.subscriptionCheckCommand(),
		cmd.subscriptionSyncCommand(),
		cmd.subscriptionRemoveCommand(),
	)
	return cobraCmd
}

func (cmd *knowledgeCommand) subscriptionListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List Drive subscriptions",
		Long:  "List every subscription with its archive, state, last sync and last check.",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			rows, err := cmd.subscriptionBackend().list(context.Background())
			if err != nil {
				return subscriptionError(err)
			}
			printSubscriptions(rows)
			return nil
		},
	}
}

func (cmd *knowledgeCommand) subscriptionAddCommand() *cobra.Command {
	var name string
	cobraCmd := &cobra.Command{
		Use:   "add <folder-url> <archive-name>",
		Short: "Subscribe to an archive in a Drive folder",
		Long: "Subscribe to the archive named <archive-name> in the Drive folder <folder-url>, and sync it\n" +
			"into a new read-only knowledge base. The base is named after the archive without its\n" +
			"-export.tar.gz suffix unless --name is given; the name must not be in use.\n\n" +
			"When the folder holds several archives with that name, the latest upload is used.",
		Example: "  rag-cli.rag knowledge subscription add https://drive.google.com/drive/folders/<id> lxd-export.tar.gz",
		Args:    cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			res, err := cmd.subscriptionBackend().add(context.Background(), args[0], args[1], name)
			if err != nil {
				return subscriptionError(err)
			}
			fmt.Printf("Subscribed to %s as knowledge base '%s' (%d source(s), %d chunk(s)).\n", args[1], res.Name, res.Sources, res.Chunks)
			return nil
		},
	}
	cobraCmd.Flags().StringVarP(&name, "name", "n", "", "Knowledge base name (default: the archive name without -export.tar.gz)")
	return cobraCmd
}

func (cmd *knowledgeCommand) subscriptionCheckCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "check [name]",
		Short: "Check subscriptions for newer archives",
		Long:  "Check one subscription, or all of them, for a newer archive in its Drive folder. Nothing is downloaded.",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			rows, err := cmd.subscriptionBackend().check(context.Background(), args)
			if err != nil {
				return subscriptionError(err)
			}
			return printSubscriptionChecks(rows)
		},
	}
}

func (cmd *knowledgeCommand) subscriptionSyncCommand() *cobra.Command {
	var force bool
	cobraCmd := &cobra.Command{
		Use:   "sync <name>",
		Short: "Replace a subscribed base with the newest archive",
		Long: "Replace the subscribed knowledge base with the newest matching archive in its Drive folder.\n" +
			"The base keeps serving its previous content until the switch, and keeps it if the sync fails.\n" +
			"Nothing is downloaded when the newest archive is already synced, unless --force is given.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			ctx := context.Background()
			be := cmd.subscriptionBackend()
			res, err := be.sync(ctx, args[0], force)
			if err != nil {
				return subscriptionError(err)
			}
			row, err := be.get(ctx, res.Name)
			if err != nil {
				return subscriptionError(err)
			}
			if res.UpToDate {
				fmt.Printf("'%s' is up to date with %s%s.\n", res.Name, row.Archive, archiveDates(row))
				return nil
			}
			fmt.Printf("Synced '%s' from %s%s: %d source(s), %d chunk(s).\n", res.Name, row.Archive, archiveDates(row), res.Sources, res.Chunks)
			return nil
		},
	}
	cobraCmd.Flags().BoolVarP(&force, "force", "f", false, "Sync even when the newest archive is already synced")
	return cobraCmd
}

func (cmd *knowledgeCommand) subscriptionRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a subscription and delete its knowledge base",
		Long: "Remove a Drive subscription and delete its knowledge base and all its data.\n" +
			"Requires typing the knowledge base name to confirm.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			ctx := context.Background()
			be := cmd.subscriptionBackend()
			row, err := be.get(ctx, args[0])
			if err != nil {
				return subscriptionError(err)
			}
			// Refuse before asking for confirmation; remove would refuse too.
			if row.State == knowledge.SubscriptionSyncing {
				return subscriptionError(fmt.Errorf("'%s' cannot be removed while it syncs: %w", row.Name, knowledge.ErrRebuildInProgress))
			}
			fmt.Printf("'%s' follows %s in %s.\n", row.Name, row.Archive, row.FolderURL)
			fmt.Println("Removing the subscription also deletes the knowledge base. It can be subscribed to again later.")
			if err := confirmDeletion(row.Name, knowledge.FullIndexName(row.Name)); err != nil {
				return err
			}
			removed, err := be.remove(ctx, row.Name)
			if err != nil {
				return subscriptionError(err)
			}
			fmt.Printf("Removed the subscription '%s' and deleted its knowledge base (%d source record(s)).\n", row.Name, removed)
			return nil
		},
	}
}

// --- output ---------------------------------------------------------------

// subscribedMarker is the note after a subscribed base's name in
// 'knowledge list'.
func subscribedMarker(state string) string {
	switch state {
	case knowledge.SubscriptionSyncing:
		return " (subscribed, syncing)"
	case knowledge.SubscriptionFailed:
		return " (subscribed, sync failed)"
	default:
		return " (subscribed)"
	}
}

// checkWords names a check result.
func checkWords(result string) string {
	switch result {
	case knowledge.CheckUpToDate:
		return "up to date"
	case knowledge.CheckUpdateAvailable:
		return "update available"
	case knowledge.CheckArchiveMissing:
		return "archive missing"
	default:
		return result
	}
}

// stateWords names a subscription state.
func stateWords(state string) string {
	if state == knowledge.SubscriptionFailed {
		return "sync failed"
	}
	return state
}

// archiveDates describes the synced archive's dates, for a sync message.
func archiveDates(r subscriptionRow) string {
	var parts []string
	if r.SyncedModifiedAt != "" {
		parts = append(parts, "modified "+r.SyncedModifiedAt)
	}
	if r.SyncedExportedAt != "" {
		parts = append(parts, "exported "+r.SyncedExportedAt)
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func printSubscriptions(rows []subscriptionRow) {
	if len(rows) == 0 {
		fmt.Println("No Drive subscriptions. Subscribe with 'knowledge subscription add <folder-url> <archive-name>'.")
		return
	}
	fmt.Printf("%-28s %-12s %-36s %-20s %s\n", "SUBSCRIPTION", "STATE", "ARCHIVE", "SYNCED AT", "LAST CHECK")
	var failed []subscriptionRow
	for _, r := range rows {
		check := "-"
		if r.LastCheckResult != "" {
			check = checkWords(r.LastCheckResult) + " (" + r.LastCheckedAt + ")"
		}
		fmt.Printf("%-28s %-12s %-36s %-20s %s\n", r.Name, stateWords(r.State), r.Archive, orDash(r.SyncedAt), check)
		if r.State == knowledge.SubscriptionFailed {
			failed = append(failed, r)
		}
	}
	for i, r := range failed {
		if i == 0 {
			fmt.Println()
		}
		msg := r.LastError
		if msg == "" {
			msg = "unknown error"
		}
		if r.SyncedAt != "" {
			fmt.Printf("'%s': the last sync failed (%s); it still serves the archive synced at %s. Retry with 'knowledge subscription sync %s'.\n", r.Name, msg, r.SyncedAt, r.Name)
		} else {
			fmt.Printf("'%s': the first sync failed (%s). Retry with 'knowledge subscription sync %s'.\n", r.Name, msg, r.Name)
		}
	}
}

// printSubscriptionChecks prints check results and returns an error when a
// subscription could not be checked.
func printSubscriptionChecks(rows []subscriptionCheckRow) error {
	if len(rows) == 0 {
		fmt.Println("No Drive subscriptions. Subscribe with 'knowledge subscription add <folder-url> <archive-name>'.")
		return nil
	}
	fmt.Printf("%-28s %-18s %s\n", "SUBSCRIPTION", "RESULT", "NEWEST ARCHIVE MODIFIED")
	var updates []string
	failed := 0
	for _, r := range rows {
		if r.Error != "" {
			fmt.Printf("%-28s %-18s %s\n", r.Name, "error", r.Error)
			failed++
			continue
		}
		fmt.Printf("%-28s %-18s %s\n", r.Name, checkWords(r.Result), orDash(r.NewestModified))
		if r.Result == knowledge.CheckUpdateAvailable {
			updates = append(updates, r.Name)
		}
	}
	if len(updates) > 0 {
		fmt.Printf("\nSync with 'knowledge subscription sync <name>': %s\n", strings.Join(updates, ", "))
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d subscription(s) could not be checked", failed, len(rows))
	}
	return nil
}

// subscriptionError adds what to do next to errors the subscription commands
// share with the daemon. Daemon errors arrive as text, so they are matched by
// their message as well as by errors.Is.
func subscriptionError(err error) error {
	switch {
	case errMatches(err, knowledge.ErrRebuildInProgress):
		return fmt.Errorf("%w\nWait for it to finish; 'knowledge subscription list' shows its state", err)
	case errMatches(err, knowledge.ErrSubscriptionNotFound):
		return fmt.Errorf("%w\nList subscriptions with 'knowledge subscription list'", err)
	// A NameTakenError's message does not carry ErrNameTaken's text.
	case errMatches(err, knowledge.ErrNameTaken), strings.Contains(err.Error(), "is already used by"):
		return fmt.Errorf("%w\nPass --name to subscribe under another name", err)
	case errMatches(err, knowledge.ErrArchiveMissing):
		return fmt.Errorf("%w\nArchive names are matched exactly; list the folder's archives with 'knowledge import --url <folder-url>'", err)
	}
	if msg := err.Error(); strings.Contains(msg, "returned HTTP 404") || strings.Contains(msg, "returned HTTP 403") || strings.Contains(msg, "returned HTTP 401") {
		return fmt.Errorf("%w\nCheck the URL, and that the Google account the CLI signed in with can open the folder", err)
	}
	return err
}

// errMatches reports whether err is target, or a daemon error carrying its
// message.
func errMatches(err, target error) bool {
	return errors.Is(err, target) || strings.Contains(err.Error(), target.Error())
}

// --- direct mode ----------------------------------------------------------

// directSubscriptions runs the commands in-process, with the CLI's own Drive
// login.
type directSubscriptions struct {
	cmd    *knowledgeCommand
	client *knowledge.OpenSearchClient
}

func (d *directSubscriptions) opensearch() (*knowledge.OpenSearchClient, error) {
	if d.client == nil {
		c, err := d.cmd.opensearchClient()
		if err != nil {
			return nil, err
		}
		d.client = c
	}
	return d.client, nil
}

func (d *directSubscriptions) drive(ctx context.Context) (knowledge.DriveSource, error) {
	token, err := knowledge.LoadOrAuthenticateDrive(ctx, d.cmd.Config)
	if err != nil {
		return nil, fmt.Errorf("drive authentication: %w", err)
	}
	return knowledge.TokenDrive{AccessToken: token}, nil
}

func toSubscriptionRow(s knowledge.Subscription) subscriptionRow {
	return subscriptionRow{
		Name: s.KB, FolderURL: s.FolderURL, Archive: s.ArchiveName, State: s.State,
		SyncedModifiedAt: s.SyncedModifiedAt, SyncedExportedAt: s.SyncedExportedAt, SyncedAt: s.SyncedAt,
		LastCheckResult: s.LastCheckResult, LastCheckedAt: s.LastCheckedAt, LastError: s.LastError,
		CreatedAt: s.CreatedAt,
	}
}

func (d *directSubscriptions) list(ctx context.Context) ([]subscriptionRow, error) {
	c, err := d.opensearch()
	if err != nil {
		return nil, err
	}
	subs, err := c.ListSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]subscriptionRow, 0, len(subs))
	for _, s := range subs {
		rows = append(rows, toSubscriptionRow(s))
	}
	return rows, nil
}

func (d *directSubscriptions) get(ctx context.Context, name string) (subscriptionRow, error) {
	c, err := d.opensearch()
	if err != nil {
		return subscriptionRow{}, err
	}
	s, err := c.GetSubscription(ctx, name)
	if err != nil {
		return subscriptionRow{}, err
	}
	return toSubscriptionRow(*s), nil
}

func (d *directSubscriptions) add(ctx context.Context, folderURL, archive, name string) (subscriptionSyncRow, error) {
	folderURL, archive = strings.TrimSpace(folderURL), strings.TrimSpace(archive)
	kind, folderID, err := knowledge.ParseDriveURL(folderURL)
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	if kind != knowledge.DriveKindFolder {
		return subscriptionSyncRow{}, errors.New("the URL must be a Drive folder: a subscription follows an archive name in a folder")
	}
	c, err := d.opensearch()
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	drive, err := d.drive(ctx)
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	stop := common.StartProgressSpinner("Listing archives in Google Drive")
	p, err := c.BeginSubscribe(ctx, knowledge.SubscribeOptions{
		FolderID: folderID, FolderURL: folderURL, ArchiveName: archive, Name: name, Drive: drive,
	})
	stop()
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	return runPendingSync(ctx, p, fmt.Sprintf("Downloading %s and creating '%s'", archive, p.KB()))
}

func (d *directSubscriptions) check(ctx context.Context, names []string) ([]subscriptionCheckRow, error) {
	c, err := d.opensearch()
	if err != nil {
		return nil, err
	}
	drive, err := d.drive(ctx)
	if err != nil {
		return nil, err
	}
	stop := common.StartProgressSpinner("Checking Google Drive")
	outcomes, err := c.CheckSubscriptions(ctx, names, drive)
	stop()
	if err != nil {
		return nil, err
	}
	rows := make([]subscriptionCheckRow, 0, len(outcomes))
	for _, o := range outcomes {
		r := subscriptionCheckRow{Name: o.KB, Result: o.Result}
		if o.Err != nil {
			r.Result, r.Error = "", o.Err.Error()
		}
		if o.Archive.ID != "" {
			r.NewestModified = knowledge.DriveTimeToDateFormat(o.Archive.Modified)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func (d *directSubscriptions) sync(ctx context.Context, name string, force bool) (subscriptionSyncRow, error) {
	c, err := d.opensearch()
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	drive, err := d.drive(ctx)
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	stop := common.StartProgressSpinner("Checking Google Drive")
	p, err := c.BeginSync(ctx, name, knowledge.SyncOptions{Drive: drive, Force: force})
	stop()
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	return runPendingSync(ctx, p, fmt.Sprintf("Downloading %s and replacing '%s'", p.Archive().Name, p.KB()))
}

// runPendingSync runs a pending sync behind a spinner (none when there is
// nothing to sync).
func runPendingSync(ctx context.Context, p *knowledge.PendingSync, label string) (subscriptionSyncRow, error) {
	if !p.UpToDate() {
		stop := common.StartProgressSpinner(label)
		defer stop()
	}
	res, err := p.Run(ctx)
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	return subscriptionSyncRow{Name: p.KB(), UpToDate: res.UpToDate, Sources: res.Sources, Chunks: res.Chunks}, nil
}

func (d *directSubscriptions) remove(ctx context.Context, name string) (int, error) {
	c, err := d.opensearch()
	if err != nil {
		return 0, err
	}
	return c.Unsubscribe(ctx, name, "")
}

// --- daemon mode ----------------------------------------------------------

// daemonSubscriptions runs the commands through the daemon, with its Drive
// connection.
type daemonSubscriptions struct {
	dc *apiclient.Client
}

func fromAPISubscription(s apiclient.Subscription) subscriptionRow {
	return subscriptionRow{
		Name: s.Name, FolderURL: s.FolderURL, Archive: s.ArchiveName, State: s.State,
		SyncedModifiedAt: s.SyncedModifiedAt, SyncedExportedAt: s.SyncedExportedAt, SyncedAt: s.SyncedAt,
		LastCheckResult: s.LastCheckResult, LastCheckedAt: s.LastCheckedAt, LastError: s.LastError,
		CreatedAt: s.CreatedAt,
	}
}

func (d *daemonSubscriptions) list(ctx context.Context) ([]subscriptionRow, error) {
	subs, err := d.dc.ListSubscriptions(ctx)
	if err != nil {
		return nil, err
	}
	rows := make([]subscriptionRow, 0, len(subs))
	for _, s := range subs {
		rows = append(rows, fromAPISubscription(s))
	}
	return rows, nil
}

func (d *daemonSubscriptions) get(ctx context.Context, name string) (subscriptionRow, error) {
	s, err := d.dc.GetSubscription(ctx, name)
	if err != nil {
		return subscriptionRow{}, err
	}
	return fromAPISubscription(*s), nil
}

func (d *daemonSubscriptions) add(ctx context.Context, folderURL, archive, name string) (subscriptionSyncRow, error) {
	if err := ensureDaemonDriveConnected(ctx, d.dc); err != nil {
		return subscriptionSyncRow{}, err
	}
	folderURL, archive = strings.TrimSpace(folderURL), strings.TrimSpace(archive)
	stop := common.StartProgressSpinner("Listing archives in Google Drive")
	opURL, err := d.dc.AddSubscription(ctx, folderURL, archive, name)
	stop()
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	kb := name
	if kb == "" {
		kb = knowledge.ArchiveStem(archive)
	}
	return d.wait(opURL, fmt.Sprintf("Downloading %s and creating '%s'", archive, kb))
}

func (d *daemonSubscriptions) check(ctx context.Context, names []string) ([]subscriptionCheckRow, error) {
	if err := ensureDaemonDriveConnected(ctx, d.dc); err != nil {
		return nil, err
	}
	stop := common.StartProgressSpinner("Checking Google Drive")
	checks, err := d.dc.CheckSubscriptions(ctx, names)
	stop()
	if err != nil {
		return nil, err
	}
	rows := make([]subscriptionCheckRow, 0, len(checks))
	for _, c := range checks {
		r := subscriptionCheckRow{Name: c.Name, Result: c.Result, Error: c.Error}
		if c.Archive != nil {
			r.NewestModified = knowledge.DriveTimeToDateFormat(c.Archive.Modified)
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func (d *daemonSubscriptions) sync(ctx context.Context, name string, force bool) (subscriptionSyncRow, error) {
	if err := ensureDaemonDriveConnected(ctx, d.dc); err != nil {
		return subscriptionSyncRow{}, err
	}
	stop := common.StartProgressSpinner("Checking Google Drive")
	opURL, err := d.dc.SyncSubscription(ctx, name, force)
	stop()
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	return d.wait(opURL, fmt.Sprintf("Syncing '%s' from Google Drive", name))
}

// wait waits on a subscribe or sync operation and reads its outcome.
func (d *daemonSubscriptions) wait(opURL, label string) (subscriptionSyncRow, error) {
	op, err := waitWithProgress(d.dc, opURL, label, "", "")
	if err != nil {
		return subscriptionSyncRow{}, err
	}
	return subscriptionSyncRow{
		Name:     op.MetadataString("name"),
		UpToDate: op.MetadataBool("up_to_date"),
		Sources:  op.MetadataInt("sources"),
		Chunks:   op.MetadataInt("chunks"),
	}, nil
}

func (d *daemonSubscriptions) remove(ctx context.Context, name string) (int, error) {
	return d.dc.RemoveSubscription(ctx, name)
}
