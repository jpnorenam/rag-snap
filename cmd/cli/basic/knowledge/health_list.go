package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ageScript returns a source record's age in whole days at params.now (epoch
// milliseconds), measured from the later of last_changed_at and
// last_verified_at, else ingested_at; -1 when the record has none. It is the
// aggregation twin of healthReference + ComputeSourceHealth's age:
// TestIntegrationSourceHealthByBase checks the two agree.
const ageScript = `long ref = 0;
if (doc['last_changed_at'].size() > 0) { ref = doc['last_changed_at'].value.toInstant().toEpochMilli(); }
if (doc['last_verified_at'].size() > 0) { long v = doc['last_verified_at'].value.toInstant().toEpochMilli(); if (v > ref) { ref = v; } }
if (ref == 0 && doc['ingested_at'].size() > 0) { ref = doc['ingested_at'].value.toInstant().toEpochMilli(); }
if (ref == 0) { return -1; }
long age = (params.now - ref) / 86400000L;
return age < 0 ? 0 : age;`

// checkErrorExists matches sources whose last check or refresh failed; a
// successful one clears the field.
var checkErrorExists = map[string]any{"exists": map[string]any{"field": "check_error"}}

// updateResults are the check results that make a source update available.
var updateResults = []string{CheckUpdateAvailable, CheckRemovedUpstream}

// SourceHealthByBase summarizes the source health of every custom base in
// bases, keyed by the base's index (alias) name. Subscribed and legacy bases
// are left out: subscribed bases report their sync state instead, and legacy
// bases have no v1 records. It costs two requests however many bases and
// sources there are: every base's settings in one mapping read, and the
// sources' ages counted per base and day by one aggregation (fetching every
// record took over 100 ms with about 7,000 sources; the aggregation takes
// under 10). defaultDays is the configured knowledge.review.days.
func (c *OpenSearchClient) SourceHealthByBase(ctx context.Context, bases []IndexInfo, defaultDays int, now time.Time) (map[string]BaseHealth, error) {
	genToBase := map[string]string{}
	var gens []string
	for _, b := range bases {
		if b.Legacy || b.Subscription != nil || b.Generation == "" {
			continue
		}
		genToBase[b.Generation] = b.Name
		gens = append(gens, b.Generation)
	}
	if len(gens) == 0 {
		return map[string]BaseHealth{}, nil
	}

	metas, err := c.generationMetas(ctx)
	if err != nil {
		return nil, err
	}
	ages, err := c.sourceAgesByGeneration(ctx, gens, now)
	if err != nil {
		return nil, err
	}

	out := make(map[string]BaseHealth, len(gens))
	for _, gen := range gens {
		days, overridden := ResolveReviewDays(metas[gen], defaultDays)
		b := BaseHealth{ReviewIntervalDays: days, IntervalOverridden: overridden}
		a := ages[gen]
		b.Counts.Error = a.failed
		b.Counts.UpdateAvailable = a.update
		for age, n := range a.done {
			for i := 0; i < n; i++ {
				b.Counts.Add(stateForAge(age, days))
			}
		}
		b.Worst = b.Counts.WorstState()
		out[genToBase[gen]] = b
	}
	return out, nil
}

// generationAges is one generation's sources: how many failed, how many
// finished ones have an update available, and how many of the other finished
// ones are each whole number of days old.
type generationAges struct {
	failed int
	update int
	done   map[int]int
}

// sourceAgesByGeneration counts the source records of gens by generation:
// failed ones, and finished ones by age in days. Sources still being
// ingested, and records with no times, are not counted.
func (c *OpenSearchClient) sourceAgesByGeneration(ctx context.Context, gens []string, now time.Time) (map[string]generationAges, error) {
	query := map[string]any{
		"size": 0,
		"query": map[string]any{"bool": map[string]any{"filter": []map[string]any{
			termFilter("record_type", RecordTypeSource),
			termsFilter("generation", gens),
		}}},
		"aggs": map[string]any{"gen": map[string]any{
			"terms": map[string]any{"field": "generation", "size": len(gens)},
			"aggs": map[string]any{
				// Failed ingests, and finished sources whose last check or
				// refresh could not read the origin: error, whatever their age.
				"failed": map[string]any{"filter": map[string]any{"bool": map[string]any{
					"should": []map[string]any{
						termFilter("status", StatusFailed),
						{"bool": map[string]any{
							"filter":   []map[string]any{checkErrorExists},
							"must_not": []map[string]any{termFilter("status", StatusProcessing)},
						}},
					},
					"minimum_should_match": 1,
				}}},
				// Finished sources whose last check found the origin changed
				// or gone: update available, whatever their age.
				"update": map[string]any{"filter": map[string]any{"bool": map[string]any{
					"filter": []map[string]any{termsFilter("check_result", updateResults)},
					"must_not": []map[string]any{
						termsFilter("status", []string{StatusFailed, StatusProcessing}),
						checkErrorExists,
					},
				}}},
				"done": map[string]any{
					"filter": map[string]any{"bool": map[string]any{"must_not": []map[string]any{
						termsFilter("status", []string{StatusFailed, StatusProcessing}),
						termsFilter("check_result", updateResults),
						checkErrorExists,
					}}},
					"aggs": map[string]any{"age": map[string]any{"histogram": map[string]any{
						"interval":      1,
						"min_doc_count": 1,
						"script": map[string]any{
							"lang":   "painless",
							"source": ageScript,
							"params": map[string]any{"now": now.UnixMilli()},
						},
					}}},
				},
			},
		}},
	}
	body, err := json.Marshal(query)
	if err != nil {
		return nil, err
	}
	resp, err := c.perform(ctx, http.MethodPost, "/"+sourcesIndexName+"/_search", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("counting source ages: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return map[string]generationAges{}, nil
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("counting source ages failed with status %d: %s", resp.StatusCode, string(b))
	}
	return parseSourceAges(resp.Body)
}

// parseSourceAges reads the aggregation response of sourceAgesByGeneration.
func parseSourceAges(r io.Reader) (map[string]generationAges, error) {
	var body struct {
		Aggregations struct {
			Gen struct {
				Buckets []struct {
					Key    string `json:"key"`
					Failed struct {
						DocCount int `json:"doc_count"`
					} `json:"failed"`
					Update struct {
						DocCount int `json:"doc_count"`
					} `json:"update"`
					Done struct {
						Age struct {
							Buckets []struct {
								Key      float64 `json:"key"`
								DocCount int     `json:"doc_count"`
							} `json:"buckets"`
						} `json:"age"`
					} `json:"done"`
				} `json:"buckets"`
			} `json:"gen"`
		} `json:"aggregations"`
	}
	if err := json.NewDecoder(r).Decode(&body); err != nil {
		return nil, fmt.Errorf("decoding source ages: %w", err)
	}
	out := make(map[string]generationAges, len(body.Aggregations.Gen.Buckets))
	for _, g := range body.Aggregations.Gen.Buckets {
		a := generationAges{failed: g.Failed.DocCount, update: g.Update.DocCount, done: map[int]int{}}
		for _, b := range g.Done.Age.Buckets {
			if b.Key < 0 {
				continue // no times recorded
			}
			a.done[int(b.Key)] += b.DocCount
		}
		out[g.Key] = a
	}
	return out, nil
}
