package basic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
	"github.com/spf13/cobra"
)

// publishBackend publishes and manages the publish connection, through the
// daemon or directly.
type publishBackend interface {
	publish(ctx context.Context, base, folderURL string) (*knowledge.PublishReport, error)
	connect(ctx context.Context) error
	disconnect(ctx context.Context) error
}

func (cmd *knowledgeCommand) publishBackendFor() (publishBackend, error) {
	if dc := daemonClient(cmd.Context); dc != nil {
		return daemonPublish{dc}, nil
	}
	client, err := cmd.opensearchClient()
	if err != nil {
		return nil, err
	}
	return directPublish{cmd: cmd, client: client}, nil
}

func (cmd *knowledgeCommand) publishCommand() *cobra.Command {
	var folder string
	c := &cobra.Command{
		Use:   "publish <knowledge_base> --folder <drive-folder-url>",
		Short: "Publish a knowledge base to a Google Drive folder for subscribers",
		Long: "Export a knowledge base and upload it to a Google Drive folder as <base>-export.tar.gz,\n" +
			"the archive name Drive subscriptions follow. Publishing uses its own Google consent\n" +
			"(the drive.file scope: only files this app creates), separate from the read-only\n" +
			"connection that import and subscriptions use; set it up once with 'knowledge publish connect'.\n" +
			"Subscribed and legacy bases, and bases with no sources, cannot be published. A base with\n" +
			"stale, update-available or failed sources is published with a warning.",
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			if folder == "" {
				return errors.New("--folder is required: the Google Drive folder link to publish to")
			}
			backend, err := cmd.publishBackendFor()
			if err != nil {
				return err
			}
			rep, err := backend.publish(context.Background(), args[0], folder)
			if err != nil {
				return err
			}
			printPublishReport(os.Stdout, rep)
			return nil
		},
	}
	c.Flags().StringVar(&folder, "folder", "", "Google Drive folder link to publish to")
	c.AddCommand(
		&cobra.Command{
			Use:   "connect",
			Short: "Allow publishing to Google Drive (a separate consent with the drive.file scope)",
			Args:  cobra.NoArgs,
			RunE: func(_ *cobra.Command, _ []string) error {
				backend, err := cmd.publishBackendFor()
				if err != nil {
					return err
				}
				return backend.connect(context.Background())
			},
		},
		&cobra.Command{
			Use:   "disconnect",
			Short: "Remove the publish connection (subscriptions and import keep working)",
			Args:  cobra.NoArgs,
			RunE: func(_ *cobra.Command, _ []string) error {
				backend, err := cmd.publishBackendFor()
				if err != nil {
					return err
				}
				if err := backend.disconnect(context.Background()); err != nil {
					return err
				}
				fmt.Println("Disconnected Google Drive publishing.")
				return nil
			},
		},
	)
	return c
}

// printPublishReport prints the result of a publish.
func printPublishReport(w io.Writer, rep *knowledge.PublishReport) {
	for _, line := range rep.Warnings {
		_, _ = fmt.Fprintf(w, "Warning: %s\n", line)
	}
	_, _ = fmt.Fprintf(w, "Published '%s' as %s (%s).\n", rep.Base, rep.File.Name, humanBytes(rep.File.Size))
	if rep.File.WebLink != "" {
		_, _ = fmt.Fprintf(w, "  %s\n", rep.File.WebLink)
	}
	switch rep.Removed {
	case 0:
	case 1:
		_, _ = fmt.Fprintln(w, "Moved 1 older upload to the Drive trash.")
	default:
		_, _ = fmt.Fprintf(w, "Moved %d older uploads to the Drive trash.\n", rep.Removed)
	}
}

type directPublish struct {
	cmd    *knowledgeCommand
	client *knowledge.OpenSearchClient
}

func (d directPublish) publish(ctx context.Context, base, folderURL string) (*knowledge.PublishReport, error) {
	update, stop := common.StartUpdatableSpinner(fmt.Sprintf("Publishing '%s'", base))
	defer stop()
	p := &knowledge.Publisher{
		Client:     d.client,
		ReviewDays: knowledge.ReviewDays(d.cmd.Config),
		AccessToken: func(ctx context.Context) (string, error) {
			if !knowledge.DriveConfigured(d.cmd.Config) {
				return "", knowledge.ErrDriveNotConfigured
			}
			return knowledge.DriveAccessTokenFor(ctx, d.cmd.Config, knowledge.DrivePublish)
		},
		Progress: func(done, total int64) {
			update(fmt.Sprintf("Uploading '%s' (%s of %s)", base, humanBytes(done), humanBytes(total)))
		},
	}
	pending, err := p.Begin(ctx, base, folderURL)
	if err != nil {
		return nil, err
	}
	return pending.Run(ctx)
}

func (d directPublish) connect(ctx context.Context) error {
	if _, err := knowledge.LoadOrAuthenticateDriveFor(ctx, d.cmd.Config, knowledge.DrivePublish); err != nil {
		return err
	}
	fmt.Println("Connected to Google Drive for publishing.")
	return nil
}

func (d directPublish) disconnect(context.Context) error {
	return knowledge.DeleteDriveTokenFor(knowledge.DrivePublish)
}

type daemonPublish struct{ dc *apiclient.Client }

func (d daemonPublish) publish(ctx context.Context, base, folderURL string) (*knowledge.PublishReport, error) {
	opURL, err := d.dc.PublishKnowledge(ctx, base, folderURL)
	if err != nil {
		return nil, err
	}
	update, stop := common.StartUpdatableSpinner(fmt.Sprintf("Publishing '%s'", base))
	defer stop()
	op, err := d.dc.WaitForOperation(ctx, opURL, apiclient.WaitOptions{
		OnProgress: func(op *apiclient.Operation) {
			if total := op.MetadataInt("bytes_total"); total > 0 {
				update(fmt.Sprintf("Uploading '%s' (%s of %s)", base,
					humanBytes(int64(op.MetadataInt("bytes_done"))), humanBytes(int64(total))))
			}
		},
	})
	if err != nil {
		return nil, err
	}
	b, _ := json.Marshal(op.Metadata)
	var rep knowledge.PublishReport
	if err := json.Unmarshal(b, &rep); err != nil {
		return nil, fmt.Errorf("reading the publish report: %w", err)
	}
	return &rep, nil
}

func (d daemonPublish) connect(ctx context.Context) error {
	st, err := d.dc.GdriveStatus(ctx)
	if err != nil {
		return fmt.Errorf("checking the daemon's Google Drive connection: %w", err)
	}
	if !st.Configured {
		return errors.New("Google Drive OAuth2 credentials are not configured for the RAG daemon\n" + //nolint:staticcheck // starts with a proper noun
			"  Run: sudo rag set gdrive.client.id=<client-id>\n" +
			"       sudo rag set gdrive.client.secret=<client-secret>")
	}
	consentURL, err := d.dc.GdrivePublishConnect(ctx)
	if err != nil {
		return fmt.Errorf("starting the publish sign-in: %w", err)
	}
	fmt.Println("Allow the RAG daemon to publish to Google Drive by signing in:")
	fmt.Println()
	fmt.Println("  " + consentURL)
	fmt.Println()
	common.OpenBrowser(consentURL)

	stop := common.StartProgressSpinner("Waiting for Google Drive sign-in")
	defer stop()
	deadline := time.Now().Add(gdriveConnectWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(gdriveConnectPoll):
		}
		st, err := d.dc.GdriveStatus(ctx)
		if err != nil {
			return fmt.Errorf("checking the daemon's Google Drive connection: %w", err)
		}
		if st.Publish.Connected {
			stop()
			if st.Publish.Account != "" {
				fmt.Printf("Connected to Google Drive for publishing as %s.\n", st.Publish.Account)
			} else {
				fmt.Println("Connected to Google Drive for publishing.")
			}
			return nil
		}
		if !st.Publish.Pending {
			if st.Publish.Error != "" {
				return fmt.Errorf("publish sign-in failed: %s", st.Publish.Error)
			}
			return errors.New("publish sign-in did not complete; run 'knowledge publish connect' again")
		}
	}
	return errors.New("timed out waiting for the publish sign-in; run 'knowledge publish connect' again")
}

func (d daemonPublish) disconnect(ctx context.Context) error {
	return d.dc.GdrivePublishDisconnect(ctx)
}
