package eval

import (
	"math/rand/v2"
	"sort"
)

// HitRateAtK returns the fraction of results whose FirstHit rank falls inside
// [0, k). Non-hit entries (FirstHit < 0) are counted as misses.
func HitRateAtK(results []QAResult, k int) float64 {
	if len(results) == 0 || k <= 0 {
		return 0
	}
	hits := 0
	for _, r := range results {
		if r.Hit && r.FirstHit >= 0 && r.FirstHit < k {
			hits++
		}
	}
	return float64(hits) / float64(len(results))
}

// MRR computes Mean Reciprocal Rank over all results. Misses contribute 0 and
// are included in the denominator (standard MRR convention).
func MRR(results []QAResult) float64 {
	if len(results) == 0 {
		return 0
	}
	total := 0.0
	for _, r := range results {
		if r.Hit && r.FirstHit >= 0 {
			total += 1.0 / float64(r.FirstHit+1)
		}
	}
	return total / float64(len(results))
}

// AggregateMetrics groups results by query type and computes per-type and
// overall metrics. Results are matched to queries by position in the input
// slices, and the Query field on each QAResult is used to determine type.
func AggregateMetrics(queries []QAQuery, results []QAResult, k int) *EvalMetrics {
	metrics := &EvalMetrics{
		TotalQueries: len(results),
		HitRateAtK:   HitRateAtK(results, k),
		MRR:          MRR(results),
		PerType:      map[string]TypeMetrics{},
	}
	if len(results) == 0 {
		return metrics
	}

	groups := map[string][]QAResult{}
	for _, r := range results {
		t := r.Query.Type
		if t == "" {
			t = "unknown"
		}
		groups[t] = append(groups[t], r)
	}
	for t, g := range groups {
		metrics.PerType[t] = TypeMetrics{
			Count:      len(g),
			HitRateAtK: HitRateAtK(g, k),
			MRR:        MRR(g),
		}
	}
	return metrics
}

// ReciprocalRanks returns each result's contribution to MRR, in input order,
// so two arms run over the same queries can be compared pairwise.
func ReciprocalRanks(results []QAResult) []float64 {
	out := make([]float64, len(results))
	for i, r := range results {
		if r.Hit && r.FirstHit >= 0 {
			out[i] = 1.0 / float64(r.FirstHit+1)
		}
	}
	return out
}

// MetricDelta is the mean paired difference arm-minus-reference with a
// percentile bootstrap interval around it.
type MetricDelta struct {
	Mean float64 `json:"mean"`
	Low  float64 `json:"ci_low"`
	High float64 `json:"ci_high"`
}

// PairedBootstrap resamples query indices with replacement and returns the
// mean of arm[i]-ref[i] with its central 95% percentile interval. The seed is
// fixed by the caller, so a rerun on the same results prints the same interval.
// Both slices must be over the same queries in the same order.
func PairedBootstrap(ref, arm []float64, resamples int, seed uint64) MetricDelta {
	n := len(ref)
	if n == 0 || n != len(arm) || resamples <= 0 {
		return MetricDelta{}
	}
	diffs := make([]float64, n)
	total := 0.0
	for i := range ref {
		diffs[i] = arm[i] - ref[i]
		total += diffs[i]
	}
	rng := rand.New(rand.NewPCG(seed, 0))
	means := make([]float64, resamples)
	for s := range means {
		sum := 0.0
		for range n {
			sum += diffs[rng.IntN(n)]
		}
		means[s] = sum / float64(n)
	}
	sort.Float64s(means)
	return MetricDelta{
		Mean: total / float64(n),
		Low:  means[int(0.025*float64(resamples-1))],
		High: means[int(0.975*float64(resamples-1))],
	}
}

// FuseRRF merges two orderings of the same candidates by reciprocal rank
// fusion: each ID scores 1/(k+rank) in every list it appears in (ranks start
// at 1). Ties keep the order of the first list, so with identical inputs the
// output equals them.
func FuseRRF(first, second []string, k int) []string {
	score := make(map[string]float64, len(first))
	order := make([]string, 0, len(first))
	for _, list := range [][]string{first, second} {
		for rank, id := range list {
			if _, seen := score[id]; !seen {
				order = append(order, id)
			}
			score[id] += 1 / float64(k+rank+1)
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return score[order[i]] > score[order[j]] })
	return order
}
