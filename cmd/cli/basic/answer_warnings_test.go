package basic

import (
	"reflect"
	"testing"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/chat"
)

// A batch warns about the bases it answers from: the manifest's, or the
// default base when it names none.
func TestManifestBases(t *testing.T) {
	if got := manifestBases(&chat.BatchManifest{KnowledgeBases: []string{"docs", "pricing"}}); !reflect.DeepEqual(got, []string{"docs", "pricing"}) {
		t.Errorf("named bases = %v", got)
	}
	if got := manifestBases(&chat.BatchManifest{}); !reflect.DeepEqual(got, []string{"default"}) {
		t.Errorf("no bases = %v, want the default base", got)
	}
}
