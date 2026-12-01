package knowledge

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Archives modeled on the Drive spike (design.md, "Newest archive").
var (
	// Exported 16:29 and uploaded 16:31 as a fresh file: modifiedTime keeps
	// the file's own date, createdTime is the upload.
	freshNew = DriveArchive{ID: "new", Name: "kb-export.tar.gz", Created: "2026-11-20T16:31:00.000Z", Modified: "2026-11-20T16:29:24.688Z", MD5: "bbb"}
	// An older export (modified a week earlier) uploaded later, at 17:00.
	olderUploadedLater = DriveArchive{ID: "old", Name: "kb-export.tar.gz", Created: "2026-11-20T17:00:00.000Z", Modified: "2026-11-13T09:00:00.000Z", MD5: "aaa"}
	// A file created long ago whose new version (Manage versions) was uploaded
	// at 17:30, which sets modifiedTime to the upload time.
	newVersion = DriveArchive{ID: "ver", Name: "kb-export.tar.gz", Created: "2026-11-01T08:00:00.000Z", Modified: "2026-11-20T17:30:00.000Z", MD5: "ccc"}
	otherName  = DriveArchive{ID: "zzz", Name: "other-export.tar.gz", Created: "2026-11-21T00:00:00.000Z", Modified: "2026-11-21T00:00:00.000Z", MD5: "ddd"}
)

func TestNewestArchiveIsLastUpload(t *testing.T) {
	cases := []struct {
		name     string
		archives []DriveArchive
		want     string
	}{
		{"one file", []DriveArchive{freshNew}, "new"},
		{"older export uploaded after a newer one wins", []DriveArchive{freshNew, olderUploadedLater}, "old"},
		{"a new version wins by its modified time", []DriveArchive{freshNew, olderUploadedLater, newVersion}, "ver"},
		{"other names are ignored", []DriveArchive{freshNew, otherName}, "new"},
		{"names match exactly", []DriveArchive{{ID: "x", Name: "KB-export.tar.gz", Created: "2026-12-01T00:00:00Z"}, freshNew}, "new"},
		{"ties go to the larger ID, in any order", []DriveArchive{
			{ID: "b", Name: "kb-export.tar.gz", Created: "2026-11-20T16:00:00Z"},
			{ID: "c", Name: "kb-export.tar.gz", Created: "2026-11-20T16:00:00Z"},
			{ID: "a", Name: "kb-export.tar.gz", Created: "2026-11-20T16:00:00Z"},
		}, "c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := NewestArchive(tc.archives, "kb-export.tar.gz")
			if !ok || got.ID != tc.want {
				t.Errorf("newest = %q (ok %v), want %q", got.ID, ok, tc.want)
			}
		})
	}
	if _, ok := NewestArchive([]DriveArchive{otherName}, "kb-export.tar.gz"); ok {
		t.Error("found an archive with no matching name")
	}
}

func syncedTo(a DriveArchive) Subscription {
	return Subscription{
		ArchiveName:      "kb-export.tar.gz",
		SyncedFileID:     a.ID,
		SyncedMD5:        a.MD5,
		SyncedModifiedAt: DriveTimeToDateFormat(a.Modified),
	}
}

func TestCheckSubscription(t *testing.T) {
	identicalReupload := freshNew
	identicalReupload.ID, identicalReupload.Created = "reup", "2026-11-21T09:00:00.000Z"

	noMD5 := func(a DriveArchive) DriveArchive { a.MD5 = ""; return a }
	touched := noMD5(freshNew)
	touched.Modified = "2026-11-22T10:00:00.000Z"

	cases := []struct {
		name     string
		sub      Subscription
		archives []DriveArchive
		want     string
		wantID   string
	}{
		{"never synced", Subscription{ArchiveName: "kb-export.tar.gz"}, []DriveArchive{freshNew}, CheckUpdateAvailable, "new"},
		{"synced archive is still newest", syncedTo(freshNew), []DriveArchive{freshNew}, CheckUpToDate, "new"},
		{"new content uploaded", syncedTo(freshNew), []DriveArchive{freshNew, olderUploadedLater}, CheckUpdateAvailable, "old"},
		{"new version of the same file", syncedTo(freshNew), []DriveArchive{newVersion}, CheckUpdateAvailable, "ver"},
		{"identical re-upload", syncedTo(freshNew), []DriveArchive{identicalReupload}, CheckUpToDate, "reup"},
		{"archive removed", syncedTo(freshNew), []DriveArchive{otherName}, CheckArchiveMissing, ""},
		{"no checksum, same file and time", syncedTo(noMD5(freshNew)), []DriveArchive{noMD5(freshNew)}, CheckUpToDate, "new"},
		{"no checksum, same file, new time", syncedTo(noMD5(freshNew)), []DriveArchive{touched}, CheckUpdateAvailable, "new"},
		{"no checksum on the new file only", syncedTo(freshNew), []DriveArchive{noMD5(olderUploadedLater)}, CheckUpdateAvailable, "old"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, newest := CheckSubscription(tc.sub, tc.archives)
			if got != tc.want || newest.ID != tc.wantID {
				t.Errorf("check = %s (%q), want %s (%q)", got, newest.ID, tc.want, tc.wantID)
			}
		})
	}
}

func TestDriveTimeToDateFormat(t *testing.T) {
	if got := DriveTimeToDateFormat("2026-11-20T16:29:24.688Z"); got != "2026-11-20 16:29:24" {
		t.Errorf("got %q", got)
	}
	if got := DriveTimeToDateFormat("not a time"); got != "" {
		t.Errorf("got %q for a bad time", got)
	}
}

// folderDrive lists archives per folder, failing for folders in fail, and
// counts listings. It names the folders in names.
type folderDrive struct {
	folders map[string][]DriveArchive
	fail    map[string]error
	lists   map[string]int
	names   map[string]string
}

func (d *folderDrive) FolderName(_ context.Context, folder string) (string, error) {
	if n, ok := d.names[folder]; ok {
		return n, nil
	}
	return "", errors.New("Drive API returned HTTP 404")
}

func (d *folderDrive) ListArchives(_ context.Context, folder string) ([]DriveArchive, error) {
	d.lists[folder]++
	return d.folders[folder], d.fail[folder]
}

func (d *folderDrive) Download(context.Context, DriveArchive) (path string, cleanup func(), err error) {
	return "", func() {}, errors.New("not used")
}

func TestCheckSubscriptions(t *testing.T) {
	c, _ := newLockTestClient(t)
	ctx := context.Background()
	mk := func(kb, folder string, synced DriveArchive) Subscription {
		s := syncedSubscription(synced)
		s.KB, s.FolderID = kb, folder
		return s
	}
	for _, s := range []Subscription{
		mk("a-current", "f1", freshNew),
		mk("b-stale", "f1", freshNew),
		mk("c-unshared", "f2", freshNew),
	} {
		if err := c.CreateSubscription(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// b-stale follows another archive name in the same folder.
	if _, err := c.UpdateSubscription(ctx, "b-stale", func(s *Subscription) { s.ArchiveName = "b-export.tar.gz" }); err != nil {
		t.Fatal(err)
	}
	b := DriveArchive{ID: "b1", Name: "b-export.tar.gz", Created: "2026-11-21T00:00:00Z", MD5: "new"}
	drive := &folderDrive{
		folders: map[string][]DriveArchive{"f1": {freshNew, b}},
		fail:    map[string]error{"f2": errors.New("Drive returned HTTP 404")},
		lists:   map[string]int{},
		names:   map[string]string{"f1": "General archives"},
	}

	outcomes, err := c.CheckSubscriptions(ctx, nil, drive)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]CheckOutcome{}
	for _, o := range outcomes {
		got[o.KB] = o
	}
	if o := got["a-current"]; o.Result != CheckUpToDate || o.Err != nil {
		t.Errorf("a-current: %+v", o)
	}
	if o := got["b-stale"]; o.Result != CheckUpdateAvailable || o.Archive.ID != "b1" || o.Err != nil {
		t.Errorf("b-stale: %+v", o)
	}
	if o := got["c-unshared"]; o.Err == nil || !strings.Contains(o.Err.Error(), "HTTP 404") || o.Result != "" {
		t.Errorf("c-unshared: %+v, want the listing error", o)
	}
	if drive.lists["f1"] != 1 {
		t.Errorf("folder f1 listed %d times, want once", drive.lists["f1"])
	}
	if sub, _ := c.GetSubscription(ctx, "b-stale"); sub.LastCheckResult != CheckUpdateAvailable || sub.LastCheckedAt == "" {
		t.Errorf("b-stale check not recorded: %+v", sub)
	}
	// A check records the folder's current name; a folder Drive cannot name
	// keeps the name it had.
	if sub, _ := c.GetSubscription(ctx, "a-current"); sub.FolderName != "General archives" {
		t.Errorf("a-current folder name = %q, want it recorded by the check", sub.FolderName)
	}
	if sub, _ := c.GetSubscription(ctx, "c-unshared"); sub.FolderName != "" {
		t.Errorf("c-unshared folder name = %q, want none", sub.FolderName)
	}

	// Named checks; an unknown name carries its error.
	outcomes, err = c.CheckSubscriptions(ctx, []string{"a-current", "nope"}, drive)
	if err != nil || len(outcomes) != 2 {
		t.Fatalf("named check: %v, %+v", err, outcomes)
	}
	for _, o := range outcomes {
		if o.KB == "nope" && !errors.Is(o.Err, ErrSubscriptionNotFound) {
			t.Errorf("unknown name: %+v", o)
		}
	}
}
