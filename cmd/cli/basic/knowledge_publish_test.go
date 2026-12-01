package basic

import (
	"bytes"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

func TestPrintPublishReport(t *testing.T) {
	var buf bytes.Buffer
	printPublishReport(&buf, &knowledge.PublishReport{
		Base:     "docs",
		File:     knowledge.DriveUpload{Name: "docs-export.tar.gz", Size: 12_400_000, WebLink: "https://drive.google.com/file/d/x/view"},
		Removed:  1,
		Warnings: []string{"knowledge base 'docs': 2 of 14 sources stale; review them with 'knowledge list docs --sources'"},
	})
	want := "Warning: knowledge base 'docs': 2 of 14 sources stale; review them with 'knowledge list docs --sources'\n" +
		"Published 'docs' as docs-export.tar.gz (11.8 MB).\n" +
		"  https://drive.google.com/file/d/x/view\n" +
		"Moved 1 older upload to the Drive trash.\n"
	if buf.String() != want {
		t.Errorf("printed\n%s\nwant\n%s", buf.String(), want)
	}

	buf.Reset()
	printPublishReport(&buf, &knowledge.PublishReport{Base: "docs", File: knowledge.DriveUpload{Name: "docs-export.tar.gz", Size: 940}, Removed: 3})
	if want := "Published 'docs' as docs-export.tar.gz (940 B).\nMoved 3 older uploads to the Drive trash.\n"; buf.String() != want {
		t.Errorf("printed %q, want %q", buf.String(), want)
	}
}
