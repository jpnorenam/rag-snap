package api

import (
	"encoding/json"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// reviewDays is the configured default review interval, read on every call
// so a `rag set knowledge.review.days=…` applies without restarting ragd.
func (s *Server) reviewDays() int {
	if s.ctx == nil || s.ctx.Config == nil {
		return knowledge.DefaultReviewDays
	}
	return knowledge.ReviewDays(s.ctx.Config)
}

// sourceView is a source's metadata with its health state, which is absent
// for a source still being ingested and in a subscribed base, and its last
// check against the origin, absent until it is first checked.
type sourceView struct {
	knowledge.SourceMetadata
	Health *knowledge.SourceHealth `json:"health,omitempty"`
	Check  *sourceCheck            `json:"check,omitempty"`
}

// MarshalJSON writes the source record with "health" and "check" added and
// the stored check fields (check_result, check_error, check_at) left out:
// "check" reports them.
func (v sourceView) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(v.SourceMetadata)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	delete(m, "check_result")
	delete(m, "check_error")
	delete(m, "check_at")
	if v.Health != nil {
		m["health"] = v.Health
	}
	if v.Check != nil {
		m["check"] = v.Check
	}
	return json.Marshal(m)
}

// sourceCheck is a source's last check against its origin.
type sourceCheck struct {
	Result    string `json:"result,omitempty"`
	CheckedAt string `json:"checked_at"`
	Error     string `json:"error,omitempty"`
}

// newSourceView resolves the source's label fallback and, when the base
// reports health (intervalDays > 0), its health state.
func newSourceView(meta knowledge.SourceMetadata, intervalDays int, now time.Time) sourceView {
	meta.Label = knowledge.ResolveLabel(meta.IndexName, meta.Label)
	v := sourceView{SourceMetadata: meta}
	if meta.CheckAt != "" {
		v.Check = &sourceCheck{Result: meta.CheckResult, CheckedAt: meta.CheckAt, Error: meta.CheckError}
	}
	if intervalDays > 0 {
		v.Health = knowledge.ComputeSourceHealth(meta, intervalDays, now)
	}
	return v
}
