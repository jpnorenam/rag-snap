package api

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// recordingMux records the patterns registered on it.
type recordingMux struct{ patterns []string }

func (m *recordingMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
}

// TestEveryRouteHasARule fails when a /1.0 route is registered without an
// authorization rule: every pattern registerAPI registers must have gone
// through apiRoutes.handle.
func TestEveryRouteHasARule(t *testing.T) {
	mux := &recordingMux{}
	rules := (&Server{}).registerAPI(mux)
	if len(mux.patterns) == 0 {
		t.Fatal("registerAPI registered nothing")
	}
	for _, p := range mux.patterns {
		if _, ok := rules[p]; !ok {
			t.Errorf("route %q is registered without an authorization rule", p)
		}
	}
}

// TestNoRouteBypassesTheRuleTable fails when a /1.0 route is registered on a
// mux directly (outside registerAPI's apiRoutes.handle), in any file of the
// package.
func TestNoRouteBypassesTheRuleTable(t *testing.T) {
	direct := regexp.MustCompile(`\.(HandleFunc|Handle)\("[A-Z]+ /1\.0`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range direct.FindAll(src, -1) {
			t.Errorf("%s registers %s directly; use apiRoutes.handle with a rule", f, m)
		}
	}
}

// TestAdminRoutesStayAdminOnly pins the routes the spec restricts to
// administrators.
func TestAdminRoutesStayAdminOnly(t *testing.T) {
	rules := (&Server{}).registerAPI(&recordingMux{})
	for p, rl := range rules {
		adminOnly := strings.Contains(p, "/1.0/knowledge-engine") ||
			strings.Contains(p, "/1.0/config") ||
			strings.Contains(p, "/1.0/knowledge/gdrive/") ||
			strings.HasPrefix(p, "GET /1.0/grants") || strings.Contains(p, " /1.0/grants") ||
			strings.HasSuffix(p, "/1.0/knowledge/{name}/team")
		if adminOnly && rl.kind != ruleAdmin {
			t.Errorf("%s must be admin-only", p)
		}
	}
}
