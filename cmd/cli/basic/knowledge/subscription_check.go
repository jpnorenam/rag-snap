package knowledge

import (
	"time"
)

// Check results for a subscription.
const (
	CheckUpToDate        = "up_to_date"
	CheckUpdateAvailable = "update_available"
	CheckArchiveMissing  = "archive_missing"
)

// uploadedAt is when an archive was last uploaded: the later of its created
// time (a fresh upload) and its modified time (a new version through Manage
// versions sets it to the upload time). Modified time alone is not enough: a
// browser upload keeps the file's date from the uploader's disk. The zero time
// is returned when Drive reported neither.
func uploadedAt(a DriveArchive) time.Time {
	var latest time.Time
	for _, s := range []string{a.Created, a.Modified} {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil && t.After(latest) {
			latest = t
		}
	}
	return latest
}

// NewestArchive returns the archive among archives whose name is exactly name
// (case-sensitive, as Drive shows it) that was uploaded last, ties broken by
// file ID so the answer is stable. ok is false when no archive has the name.
func NewestArchive(archives []DriveArchive, name string) (newest DriveArchive, ok bool) {
	var newestAt time.Time
	for _, a := range archives {
		if a.Name != name {
			continue
		}
		at := uploadedAt(a)
		if !ok || at.After(newestAt) || (at.Equal(newestAt) && a.ID > newest.ID) {
			newest, newestAt, ok = a, at, true
		}
	}
	return newest, ok
}

// CheckSubscription compares the newest archive matching sub with the one
// last synced. A different checksum is an update, so a new export uploaded in
// any way counts, and an identical re-upload does not. Without a checksum on
// either side it falls back to comparing file ID and modified time. A
// subscription that never synced has an update available while its archive
// exists. newest is the archive the result is about (unset when missing).
func CheckSubscription(sub Subscription, archives []DriveArchive) (result string, newest DriveArchive) {
	newest, ok := NewestArchive(archives, sub.ArchiveName)
	if !ok {
		return CheckArchiveMissing, DriveArchive{}
	}
	if sub.SyncedFileID == "" {
		return CheckUpdateAvailable, newest
	}
	if newest.MD5 != "" && sub.SyncedMD5 != "" {
		if newest.MD5 == sub.SyncedMD5 {
			return CheckUpToDate, newest
		}
		return CheckUpdateAvailable, newest
	}
	if newest.ID == sub.SyncedFileID && DriveTimeToDateFormat(newest.Modified) == sub.SyncedModifiedAt {
		return CheckUpToDate, newest
	}
	return CheckUpdateAvailable, newest
}

// DriveTimeToDateFormat converts a Drive RFC 3339 time to the sources index's
// DateFormat (UTC, whole seconds); "" when it cannot be parsed.
func DriveTimeToDateFormat(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return ""
	}
	return t.UTC().Format(DateFormat)
}
