package knowledge

import "testing"

// Archives modelled on the Drive spike (design.md, "Newest archive").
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
