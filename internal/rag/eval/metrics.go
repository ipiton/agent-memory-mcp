package eval

import "sort"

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

// NoiseFloor is the raw-cosine floor below which rag.buildHybridSearchResults
// drops a candidate that has no keyword match. Kept in step by hand: it is the
// only cut the engine applies today, and AboveNoiseFloorRate measures it.
const NoiseFloor = 0.1

// SweepThresholds are the TopSemantic thresholds NegativeMetrics.Sweep
// reports, from the noise floor up to the top of the cosine range.
var SweepThresholds = []float64{0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9}

// AggregateMetrics groups results by query type and computes per-type and
// overall metrics. Results are matched to queries by position in the input
// slices, and the Query field on each QAResult is used to determine type.
// Negative queries are left out of every hit-based figure and summarised in
// Negatives, which stays nil when the set has none.
func AggregateMetrics(queries []QAQuery, results []QAResult, k int) *EvalMetrics {
	var positives, negatives []QAResult
	for _, r := range results {
		if r.Query.Negative() {
			negatives = append(negatives, r)
		} else {
			positives = append(positives, r)
		}
	}
	metrics := &EvalMetrics{
		TotalQueries: len(positives),
		HitRateAtK:   HitRateAtK(positives, k),
		MRR:          MRR(positives),
		PerType:      map[string]TypeMetrics{},
	}
	if len(negatives) > 0 {
		metrics.Negatives = negativeMetrics(positives, negatives)
	}
	if len(positives) == 0 {
		return metrics
	}

	groups := map[string][]QAResult{}
	for _, r := range positives {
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

func negativeMetrics(positives, negatives []QAResult) *NegativeMetrics {
	silent, aboveFloor := 0, 0
	for _, r := range negatives {
		if len(r.TopK) == 0 {
			silent++
		}
		if r.TopSemantic >= NoiseFloor {
			aboveFloor++
		}
	}
	m := &NegativeMetrics{
		Count:               len(negatives),
		SilentRate:          float64(silent) / float64(len(negatives)),
		AboveNoiseFloorRate: float64(aboveFloor) / float64(len(negatives)),
		TopSemantic:         summarizeTopSemantic(negatives),
		PositiveTopSemantic: summarizeTopSemantic(positives),
	}
	for _, threshold := range SweepThresholds {
		m.Sweep = append(m.Sweep, CutAt(positives, negatives, threshold))
	}
	return m
}

// CutAt reports what a threshold on TopSemantic would silence. Lost positive
// hits are counted against all positive queries, so the figure is the drop
// Hit@K would take.
func CutAt(positives, negatives []QAResult, threshold float64) ThresholdCut {
	cut := ThresholdCut{Threshold: threshold}
	silenced := 0
	for _, r := range negatives {
		if r.TopSemantic < threshold {
			silenced++
		}
	}
	if len(negatives) > 0 {
		cut.NegativesSilenced = float64(silenced) / float64(len(negatives))
	}
	lost := 0
	for _, r := range positives {
		if r.Hit && r.TopSemantic < threshold {
			lost++
		}
	}
	if len(positives) > 0 {
		cut.PositiveHitsLost = float64(lost) / float64(len(positives))
	}
	return cut
}

func summarizeTopSemantic(results []QAResult) ScoreSummary {
	if len(results) == 0 {
		return ScoreSummary{}
	}
	scores := make([]float64, len(results))
	for i, r := range results {
		scores[i] = r.TopSemantic
	}
	sort.Float64s(scores)
	median := scores[len(scores)/2]
	if len(scores)%2 == 0 {
		median = (scores[len(scores)/2-1] + scores[len(scores)/2]) / 2
	}
	return ScoreSummary{Min: scores[0], Median: median, Max: scores[len(scores)-1]}
}
