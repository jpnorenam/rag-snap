package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
)

// When the automatic checks run: the first pass a little after start, so
// startup and the backend probes settle, then one pass every autoCheckEvery.
// Variables so tests can shorten them.
var (
	autoCheckFirst = 2 * time.Minute
	autoCheckEvery = 10 * time.Minute
)

// checkHours is the configured automatic check interval in hours (0: off),
// read on every pass so a `rag set knowledge.check.hours=…` applies without
// restarting ragd.
func (s *Server) checkHours() int {
	if s.ctx == nil || s.ctx.Config == nil {
		return knowledge.DefaultCheckHours
	}
	return knowledge.CheckHours(s.ctx.Config)
}

// autoCheckLoop runs automatic check passes until ctx ends.
func (s *Server) autoCheckLoop(ctx context.Context) {
	timer := time.NewTimer(autoCheckFirst)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		s.autoCheckPass(ctx, time.Now())
		timer.Reset(autoCheckEvery)
	}
}

// autoCheckPass checks, one at a time, the writable custom bases with web
// pages or repositories not read from their origin within the interval, then
// the Drive subscriptions not checked within it. It only checks: nothing is
// re-ingested and no subscription is synced. A base whose lock is held is
// left for a later pass.
func (s *Server) autoCheckPass(ctx context.Context, now time.Time) {
	hours := s.checkHours()
	if hours == 0 {
		return
	}
	interval := time.Duration(hours) * time.Hour
	client, err := s.clients.openSearchClient()
	if err != nil {
		return // OpenSearch is not configured or reachable; the next pass retries
	}
	indexes, err := client.ListIndexes(ctx)
	if err != nil {
		return
	}
	for _, idx := range indexes {
		if ctx.Err() != nil {
			return
		}
		if idx.Legacy || idx.ReadOnly || idx.Subscription != nil {
			continue
		}
		name, err := knowledge.KnowledgeBaseNameFromIndex(idx.Name)
		if err != nil {
			continue
		}
		op := s.autoCheckBase(ctx, client, name, interval, now)
		if op == nil {
			continue
		}
		// One automatic check at a time.
		select {
		case <-op.done:
		case <-ctx.Done():
			return
		}
	}
	s.autoCheckSubscriptions(ctx, client, interval, now)
}

// autoCheckBase starts a check of a base when it is due, returning its
// operation, or nil when it is not due or cannot be checked now.
func (s *Server) autoCheckBase(ctx context.Context, client *knowledge.OpenSearchClient, name string, interval time.Duration, now time.Time) *Operation {
	due, err := client.CheckDue(ctx, knowledge.FullIndexName(name), interval, now)
	if err != nil || !due {
		return nil
	}
	refresher := &knowledge.Refresher{Client: client, TikaURL: s.clients.tikaURL(), Auth: s.repoAuth()}
	pending, err := refresher.Begin(ctx, name, knowledge.RefreshScope{}, knowledge.LockCheck)
	if err != nil {
		// A held lock (a check, refresh, import, sync or publish running) is
		// the normal reason; anything else is worth a line in the journal.
		if !errors.Is(err, knowledge.ErrRebuildInProgress) {
			log.Printf("automatic check of %q not started: %v", name, err)
		}
		return nil
	}
	op, err := s.runRefreshOp(name, fmt.Sprintf("knowledge base %q (automatic)", name), refresher, pending)
	if err != nil {
		log.Printf("automatic check of %q not started: %v", name, err)
		return nil
	}
	return op
}

// autoCheckSubscriptions checks the Drive subscriptions that are due, when
// Drive is connected; without a connection it does nothing.
func (s *Server) autoCheckSubscriptions(ctx context.Context, client *knowledge.OpenSearchClient, interval time.Duration, now time.Time) {
	subs, err := client.ListSubscriptions(ctx)
	if err != nil {
		return
	}
	var due []string
	for _, sub := range subs {
		if knowledge.SubscriptionCheckDue(sub, interval, now) {
			due = append(due, sub.KB)
		}
	}
	if len(due) == 0 {
		return
	}
	drive, err := s.driveSource(ctx)
	if err != nil {
		return
	}
	outcomes, err := client.CheckSubscriptions(ctx, due, drive)
	if err != nil {
		log.Printf("automatic check of Drive subscriptions failed: %v", err)
		return
	}
	for _, o := range outcomes {
		if o.Err != nil {
			log.Printf("automatic check of Drive subscription %q failed: %v", o.KB, o.Err)
		}
	}
}
