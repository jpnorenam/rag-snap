package basic

import (
	"io"
	"os"
	"strings"
	"testing"
)

// captureStdout returns what fn prints.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()
	fn()
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestPrintSourceRecordRepositoryFile(t *testing.T) {
	out := captureStdout(t, func() {
		printSourceRecord("docs", sourceRecordView{
			SourceID:       "canonical/lxd/doc/howto/instances_create.md",
			Status:         "completed",
			FileName:       "instances_create.md",
			ContentType:    "text/markdown; charset=UTF-8",
			ContentLength:  18432,
			Label:          "canonical",
			Checksum:       "3f2a",
			ChunkCount:     14,
			ChunkSize:      1000,
			ChunkOverlap:   200,
			OriginKind:     "github",
			OriginLocation: "canonical/lxd:doc/howto/instances_create.md",
			OriginVersion:  "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391",
			GroupID:        "5d41402abc4b2a76",
			IngestedAt:     "2026-11-02 09:14:03",
			UpdatedAt:      "2026-11-18 10:02:41",
			LastCheckedAt:  "2026-11-18 10:02:40",
			LastChangedAt:  "2026-11-02 09:14:03",
		})
	})
	want := `Source ID:      canonical/lxd/doc/howto/instances_create.md
Knowledge base: docs
Status:         completed
Origin:         github canonical/lxd:doc/howto/instances_create.md
Version:        e69de29bb2d1d6434b8b29ae775ad8c2e48c5391
Group:          5d41402abc4b2a76
File name:      instances_create.md
Content type:   text/markdown; charset=UTF-8
Content length: 18432 bytes
Label:          canonical
Checksum:       3f2a
Chunks:         14 (size=1000, overlap=200)
Ingested at:    2026-11-02 09:14:03
Last checked:   2026-11-18 10:02:40
Last changed:   2026-11-02 09:14:03
Updated at:     2026-11-18 10:02:41
Last verified:  never
Review:         default
Description:    -
`
	if out != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out, want)
	}
}

func TestPrintSourceRecordUploadAndURL(t *testing.T) {
	verified := "2026-11-10 08:00:00"
	days := 14
	upload := captureStdout(t, func() {
		printSourceRecord("sales", sourceRecordView{
			SourceID: "sku-book", OriginKind: "upload", OriginLocation: "sku-book.pdf",
			LastVerifiedAt: &verified, VerifiedBy: "jessi", ReviewIntervalDays: &days,
			Description: "Current SKUs and list prices", DescriptionSource: "manual",
		})
	})
	for _, line := range []string{
		"Origin:         upload sku-book.pdf\n",
		"Last verified:  2026-11-10 08:00:00 by jessi\n",
		"Review:         every 14 days\n",
		"Description:    Current SKUs and list prices (manual)\n",
	} {
		if !strings.Contains(upload, line) {
			t.Errorf("upload output lacks %q:\n%s", line, upload)
		}
	}
	if strings.Contains(upload, "Version:") || strings.Contains(upload, "Group:") {
		t.Errorf("an upload has no version or group:\n%s", upload)
	}

	url := captureStdout(t, func() {
		printSourceRecord("sales", sourceRecordView{SourceID: "pricing", OriginKind: "url", OriginLocation: "https://example.com/pricing"})
	})
	if !strings.Contains(url, "Origin:         url https://example.com/pricing\n") {
		t.Errorf("url output:\n%s", url)
	}
}
