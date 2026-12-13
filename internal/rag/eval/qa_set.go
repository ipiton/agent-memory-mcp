// Package eval provides a retrieval evaluation harness for the RAG engine.
//
// The harness indexes a curated test corpus, runs a set of QA-pair queries,
// and computes retrieval quality metrics (Hit Rate@K, MRR). It is intended to
// be invoked under the //go:build eval tag so it stays out of the default
// test suite while still being runnable in CI as a regression gate.
package eval

import (
	"encoding/json"
	"fmt"
	"os"
)

// QAQuery describes a single evaluation query and its expected relevant docs.
type QAQuery struct {
	ID             string   `json:"id"`
	Type           string   `json:"type"`
	Question       string   `json:"question"`
	ExpectedDocIDs []string `json:"expected_doc_ids"`
	SourceType     string   `json:"source_type,omitempty"`
}

// Negative reports that the corpus holds no answer to the query (T141): its
// expected_doc_ids is empty. Negative queries are left out of Hit@K and MRR
// and measured by NegativeMetrics instead.
func (q QAQuery) Negative() bool {
	return len(q.ExpectedDocIDs) == 0
}

// QAResult captures what the harness observed when running one QAQuery.
type QAResult struct {
	Query    QAQuery  `json:"query"`
	TopK     []string `json:"top_k"`
	Hit      bool     `json:"hit"`
	FirstHit int      `json:"first_hit"`
	// TopSemantic is the highest raw cosine among the returned results, 0 when
	// nothing came back. A similarity threshold on the best match would
	// silence the query exactly when this is below it.
	TopSemantic float64 `json:"top_semantic"`
}

// TypeMetrics aggregates retrieval metrics over all queries of a given type.
type TypeMetrics struct {
	Count      int     `json:"count"`
	HitRateAtK float64 `json:"hit_rate_at_5"`
	MRR        float64 `json:"mrr"`
}

// EvalMetrics aggregates retrieval metrics across the whole evaluation set.
// TotalQueries, HitRateAtK, MRR and PerType cover the positive queries only;
// negative queries are summarised in Negatives, which the regression gate
// does not check.
type EvalMetrics struct {
	TotalQueries int                    `json:"total_queries"`
	HitRateAtK   float64                `json:"hit_rate_at_5"`
	MRR          float64                `json:"mrr"`
	PerType      map[string]TypeMetrics `json:"per_type"`
	Negatives    *NegativeMetrics       `json:"negatives,omitempty"`
}

// ScoreSummary is the spread of TopSemantic over a group of queries.
type ScoreSummary struct {
	Min    float64 `json:"min"`
	Median float64 `json:"median"`
	Max    float64 `json:"max"`
}

// ThresholdCut is what a threshold on TopSemantic would do to the QA set:
// the share of negative queries it would silence and the share of positive
// queries that are hits today and would be silenced too.
type ThresholdCut struct {
	Threshold         float64 `json:"threshold"`
	NegativesSilenced float64 `json:"negatives_silenced"`
	PositiveHitsLost  float64 `json:"positive_hits_lost"`
}

// NegativeMetrics measures the queries the corpus cannot answer (T141). It is
// a measurement only: the server has no similarity threshold.
type NegativeMetrics struct {
	Count int `json:"count"`
	// SilentRate is the share of negative queries for which search returned
	// nothing at all.
	SilentRate float64 `json:"silent_rate"`
	// AboveNoiseFloorRate is the share whose TopSemantic is at or above
	// NoiseFloor.
	AboveNoiseFloorRate float64        `json:"above_noise_floor_rate"`
	TopSemantic         ScoreSummary   `json:"top_semantic"`
	PositiveTopSemantic ScoreSummary   `json:"positive_top_semantic"`
	Sweep               []ThresholdCut `json:"sweep"`
}

// LoadQASet reads a JSON file of QAQuery entries.
func LoadQASet(path string) ([]QAQuery, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read qa set: %w", err)
	}
	var queries []QAQuery
	if err := json.Unmarshal(data, &queries); err != nil {
		return nil, fmt.Errorf("unmarshal qa set: %w", err)
	}
	return queries, nil
}

// LoadBaseline reads a JSON baseline metrics file.
func LoadBaseline(path string) (*EvalMetrics, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read baseline: %w", err)
	}
	var metrics EvalMetrics
	if err := json.Unmarshal(data, &metrics); err != nil {
		return nil, fmt.Errorf("unmarshal baseline: %w", err)
	}
	return &metrics, nil
}

// WriteBaseline writes EvalMetrics as pretty-printed JSON.
func WriteBaseline(path string, metrics *EvalMetrics) error {
	if metrics == nil {
		return fmt.Errorf("nil metrics")
	}
	data, err := json.MarshalIndent(metrics, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal baseline: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write baseline: %w", err)
	}
	return nil
}
