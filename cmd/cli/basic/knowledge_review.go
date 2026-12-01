package basic

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/jpnorenam/rag-snap/cmd/cli/basic/knowledge"
	"github.com/jpnorenam/rag-snap/internal/apiclient"
)

// reviewBackend is what `knowledge verify` and `knowledge review-interval`
// need, served by OpenSearch directly or by the daemon, so both modes run the
// same command code and print the same output.
type reviewBackend interface {
	// verify verifies a source and returns its health afterwards (nil when
	// the base does not track health).
	verify(ctx context.Context, kb, sourceID string) (*knowledge.SourceHealth, error)
	// interval returns the base's review interval and whether it is the
	// base's own; tracked is false for a subscribed base.
	interval(ctx context.Context, kb string) (days int, own, tracked bool, err error)
	// setInterval sets the base's own interval, or clears it when days is nil.
	setInterval(ctx context.Context, kb string, days *int) error
}

type directReview struct {
	client      *knowledge.OpenSearchClient
	defaultDays int
}

func (d directReview) verify(ctx context.Context, kb, sourceID string) (*knowledge.SourceHealth, error) {
	index := knowledge.FullIndexName(kb)
	now := time.Now()
	meta, err := d.client.VerifySource(ctx, index, sourceID, now)
	if err != nil {
		return nil, err
	}
	days, _, tracked, err := d.client.HealthInterval(ctx, index, d.defaultDays)
	if err != nil || !tracked {
		return nil, err
	}
	return knowledge.ComputeSourceHealth(*meta, days, now), nil
}

func (d directReview) interval(ctx context.Context, kb string) (days int, own, tracked bool, err error) {
	index := knowledge.FullIndexName(kb)
	if exists, err := d.client.IndexExists(ctx, index); err != nil {
		return 0, false, false, err
	} else if !exists {
		return 0, false, false, fmt.Errorf("%w: %s", knowledge.ErrKnowledgeBaseNotFound, kb)
	}
	if err := d.client.RefuseLegacy(ctx, index); err != nil {
		return 0, false, false, err
	}
	return d.client.HealthInterval(ctx, index, d.defaultDays)
}

func (d directReview) setInterval(ctx context.Context, kb string, days *int) error {
	index := knowledge.FullIndexName(kb)
	if exists, err := d.client.IndexExists(ctx, index); err != nil {
		return err
	} else if !exists {
		return fmt.Errorf("%w: %s", knowledge.ErrKnowledgeBaseNotFound, kb)
	}
	return d.client.SetReviewInterval(ctx, index, days)
}

type daemonReview struct{ dc *apiclient.Client }

func (d daemonReview) verify(ctx context.Context, kb, sourceID string) (*knowledge.SourceHealth, error) {
	src, err := d.dc.VerifySource(ctx, kb, sourceID)
	if err != nil {
		return nil, err
	}
	return fromAPISourceHealth(src.Health), nil
}

func (d daemonReview) interval(ctx context.Context, kb string) (days int, own, tracked bool, err error) {
	b, err := d.dc.GetKnowledge(ctx, kb)
	if err != nil {
		return 0, false, false, err
	}
	if b.Legacy {
		return 0, false, false, knowledge.LegacyError(b.Index)
	}
	if b.SourceHealth == nil {
		return 0, false, false, nil
	}
	return b.SourceHealth.ReviewIntervalDays, b.SourceHealth.IntervalOverridden, true, nil
}

func (d daemonReview) setInterval(ctx context.Context, kb string, days *int) error {
	return d.dc.SetReviewInterval(ctx, kb, days)
}

// reviewBackendFor picks the daemon when one runs, else OpenSearch.
func (cmd *knowledgeCommand) reviewBackendFor() (reviewBackend, error) {
	if dc := daemonClient(cmd.Context); dc != nil {
		return daemonReview{dc}, nil
	}
	client, err := cmd.opensearchClient()
	if err != nil {
		return nil, err
	}
	return directReview{client: client, defaultDays: knowledge.ReviewDays(cmd.Config)}, nil
}

func (cmd *knowledgeCommand) verifyCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "verify <knowledge_base_name> <source-id>...",
		Short: "Mark sources as checked and still right",
		Long: "Record that you checked each source and it is still right. Its review clock\n" +
			"restarts, so its health becomes fresh. Only the time is recorded, not who\n" +
			"verified it. Sources in a base subscribed from Google Drive cannot be verified:\n" +
			"the team that publishes it keeps it fresh.",
		Args: cobra.MinimumNArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			backend, err := cmd.reviewBackendFor()
			if err != nil {
				return err
			}
			return runVerify(context.Background(), backend, args[0], args[1:])
		},
	}
}

// runVerify verifies each source, reporting every one, and fails when any
// could not be verified.
func runVerify(ctx context.Context, backend reviewBackend, kb string, ids []string) error {
	failed := 0
	for _, id := range ids {
		health, err := backend.verify(ctx, kb, id)
		if err != nil {
			failed++
			fmt.Printf("Could not verify '%s': %v\n", id, err)
			continue
		}
		if health != nil {
			fmt.Printf("Verified '%s' in '%s': %s, next review due %s.\n", id, kb, health.State, dateOnly(health.DueAt))
		} else {
			fmt.Printf("Verified '%s' in '%s'.\n", id, kb)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d source(s) could not be verified", failed, len(ids))
	}
	return nil
}

func dateOnly(t string) string {
	if len(t) >= len("2006-01-02") {
		return t[:len("2006-01-02")]
	}
	return t
}

func (cmd *knowledgeCommand) reviewIntervalCommand() *cobra.Command {
	var clearOwn bool
	cobraCmd := &cobra.Command{
		Use:   "review-interval <knowledge_base_name> [<days>]",
		Short: "Show or set how often a knowledge base's sources are reviewed",
		Long: "Show or set a knowledge base's review interval: how many days a source stays\n" +
			"fresh before it needs review. A source is aging in the last quarter of the\n" +
			"interval and stale after it. With no <days>, the current interval is shown.\n" +
			"Without a base's own interval, knowledge.review.days applies (default 30);\n" +
			"--clear returns the base to it. <days> is a whole number from 1 to 3650.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			days, err := parseIntervalArgs(args, clearOwn)
			if err != nil {
				return err
			}
			backend, err := cmd.reviewBackendFor()
			if err != nil {
				return err
			}
			return runReviewInterval(context.Background(), backend, args[0], days, len(args) == 2 || clearOwn)
		},
	}
	cobraCmd.Flags().BoolVar(&clearOwn, "clear", false, "use the default interval (knowledge.review.days) again")
	return cobraCmd
}

// parseIntervalArgs reads the optional <days> argument; --clear and <days>
// cannot be combined.
func parseIntervalArgs(args []string, clearOwn bool) (*int, error) {
	if len(args) < 2 {
		return nil, nil
	}
	if clearOwn {
		return nil, fmt.Errorf("give either <days> or --clear, not both")
	}
	n, err := strconv.Atoi(args[1])
	if err != nil {
		return nil, fmt.Errorf("<days> must be a whole number from %d to %d, got %q", knowledge.MinReviewDays, knowledge.MaxReviewDays, args[1])
	}
	if err := knowledge.ValidateReviewDays(n); err != nil {
		return nil, err
	}
	return &n, nil
}

// runReviewInterval sets (days), clears (change with nil days) or shows the
// base's interval, then prints the interval in effect.
func runReviewInterval(ctx context.Context, backend reviewBackend, kb string, days *int, change bool) error {
	if change {
		if err := backend.setInterval(ctx, kb, days); err != nil {
			return err
		}
	}
	current, own, tracked, err := backend.interval(ctx, kb)
	if err != nil {
		return err
	}
	if !tracked {
		fmt.Printf("'%s' is subscribed from Google Drive: its sources are not reviewed here.\n", kb)
		return nil
	}
	fmt.Printf("Review interval for '%s': %s\n", kb, reviewText(current, own))
	return nil
}
