package api

import (
	"encoding/json"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// Resolve reports each archive's modified time and checksum, so a client can
// tell two files with one name apart and see whether content changed.
func TestToArchiveViewsCarriesModifiedAndChecksum(t *testing.T) {
	views := toArchiveViews([]knowledge.DriveArchive{
		{ID: "a1", Name: "kb-export.tar.gz", Size: 10, Modified: "2026-11-19T18:27:18.763Z", MD5: "aaa", Created: "2026-11-19T18:27:20.000Z"},
		{ID: "b2", Name: "kb-export.tar.gz", Size: 10, Modified: "2026-11-20T16:34:18.768Z"},
	})
	b, err := json.Marshal(views)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"a1","name":"kb-export.tar.gz","size":10,"modified":"2026-11-19T18:27:18.763Z","md5":"aaa","created":"2026-11-19T18:27:20.000Z"},` +
		`{"id":"b2","name":"kb-export.tar.gz","size":10,"modified":"2026-11-20T16:34:18.768Z"}]`
	if string(b) != want {
		t.Errorf("views =\n%s\nwant\n%s", b, want)
	}
}
