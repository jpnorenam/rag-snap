package api

import (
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
// for a source still being ingested and in a subscribed base.
type sourceView struct {
	knowledge.SourceMetadata
	Health *knowledge.SourceHealth `json:"health,omitempty"`
}

// newSourceView resolves the source's label fallback and, when the base
// reports health (intervalDays > 0), its health state.
func newSourceView(meta knowledge.SourceMetadata, intervalDays int, now time.Time) sourceView {
	meta.Label = knowledge.ResolveLabel(meta.IndexName, meta.Label)
	v := sourceView{SourceMetadata: meta}
	if intervalDays > 0 {
		v.Health = knowledge.ComputeSourceHealth(meta, intervalDays, now)
	}
	return v
}
