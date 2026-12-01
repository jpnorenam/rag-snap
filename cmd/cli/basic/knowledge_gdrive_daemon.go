package basic

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/cmd/cli/common"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// gdriveConnectPoll is how often the CLI asks the daemon whether the user has
// finished signing in; gdriveConnectWait bounds the wait a little beyond the
// daemon's own five-minute flow timeout, in case the daemon never reports.
const (
	gdriveConnectPoll = 2 * time.Second
	gdriveConnectWait = 6 * time.Minute
)

// importFromDriveViaDaemon imports Drive archives through a running daemon, so
// the CLI uses the daemon's Drive connection, the same one the UI uses. It
// connects the daemon first when needed, lists the URL through the daemon,
// lets the user pick archives from a folder (unless all), and imports each one
// as a daemon operation.
func importFromDriveViaDaemon(ctx context.Context, dc *apiclient.Client, driveURL, kbName string, all, force bool) error {
	if err := ensureDaemonDriveConnected(ctx, dc); err != nil {
		return err
	}

	stop := common.StartProgressSpinner("Listing archives in Google Drive")
	res, err := dc.GdriveResolve(ctx, driveURL)
	stop()
	if err != nil {
		return fmt.Errorf("listing Drive archives: %w", err)
	}
	if len(res.Archives) == 0 {
		fmt.Println("No .tar.gz archives found in the specified folder.")
		return nil
	}

	archives := res.Archives
	if res.Kind == "folder" && !all {
		picked, err := selectDriveArchives(toDriveArchives(archives))
		if err != nil {
			return err
		}
		if len(picked) == 0 {
			fmt.Println("No archives selected.")
			return nil
		}
		archives = fromDriveArchives(picked)
	}

	failed := 0
	for i, archive := range archives {
		target := kbName
		if target == "" {
			target = archiveStem(archive.Name)
		}
		fmt.Printf("[%d/%d] Importing %s as knowledge base %q...\n", i+1, len(archives), archive.Name, target)
		opURL, err := dc.GdriveImport(ctx, archive, kbName, force)
		if err == nil {
			_, err = waitWithProgress(dc, opURL, "  Downloading and importing", "", "")
		}
		if err != nil {
			fmt.Printf("  error: %v\n", err)
			failed++
			continue
		}
		fmt.Printf("  Imported %q.\n", target)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d archive(s) failed to import", failed, len(archives))
	}
	return nil
}

// ensureDaemonDriveConnected returns once the daemon has a Drive connection. If
// it has none, it starts the daemon's sign-in, shows the consent URL, and waits
// for the daemon to report the result.
func ensureDaemonDriveConnected(ctx context.Context, dc *apiclient.Client) error {
	st, err := dc.GdriveStatus(ctx)
	if err != nil {
		return fmt.Errorf("checking the daemon's Google Drive connection: %w", err)
	}
	if !st.Configured {
		return errors.New("Google Drive OAuth2 credentials are not configured for the RAG daemon\n" + //nolint:staticcheck // starts with a proper noun
			"  Run: sudo rag set gdrive.client.id=<client-id>\n" +
			"       sudo rag set gdrive.client.secret=<client-secret>")
	}
	if st.Connected {
		return nil
	}

	consentURL, err := dc.GdriveConnect(ctx)
	if err != nil {
		return fmt.Errorf("starting Google Drive sign-in: %w", err)
	}
	fmt.Println("The RAG daemon is not connected to Google Drive. Sign in with your Google account:")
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
		st, err := dc.GdriveStatus(ctx)
		if err != nil {
			return fmt.Errorf("checking the daemon's Google Drive connection: %w", err)
		}
		if st.Connected {
			stop()
			if st.Account != "" {
				fmt.Printf("Connected to Google Drive as %s.\n", st.Account)
			}
			return nil
		}
		if !st.Pending {
			if st.Error != "" {
				return fmt.Errorf("drive sign-in failed: %s", st.Error)
			}
			return errors.New("drive sign-in did not complete; run the import again to retry")
		}
	}
	return errors.New("timed out waiting for Google Drive sign-in; run the import again to retry")
}

// toDriveArchives and fromDriveArchives convert between the daemon's archive
// view and the type the archive picker shows.
func toDriveArchives(in []apiclient.GdriveArchive) []knowledge.DriveArchive {
	out := make([]knowledge.DriveArchive, len(in))
	for i, a := range in {
		out[i] = knowledge.DriveArchive{ID: a.ID, Name: a.Name, Size: a.Size, Modified: a.Modified, MD5: a.MD5, Created: a.Created}
	}
	return out
}

func fromDriveArchives(in []knowledge.DriveArchive) []apiclient.GdriveArchive {
	out := make([]apiclient.GdriveArchive, len(in))
	for i, a := range in {
		out[i] = apiclient.GdriveArchive{ID: a.ID, Name: a.Name, Size: a.Size, Modified: a.Modified, MD5: a.MD5, Created: a.Created}
	}
	return out
}
