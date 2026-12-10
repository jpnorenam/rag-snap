package api

import (
	"context"
	"testing"
	"time"
)

// No test server runs an automatic pass on its own: a pass would check every
// base in the OpenSearch the integration suites point at.
func init() { autoCheckFirst = 24 * time.Hour }

func TestAutoCheckOffStartsNothing(t *testing.T) {
	_, srv := startTestServerWithConfig(t, testBackends(), []string{"knowledge.check.hours=0"})
	if got := srv.checkHours(); got != 0 {
		t.Fatalf("checkHours() = %d, want 0", got)
	}
	srv.autoCheckPass(context.Background(), time.Now())
	if ops := srv.ops.list(); len(ops) != 0 {
		t.Errorf("a pass with checks off started %d operations", len(ops))
	}
}
