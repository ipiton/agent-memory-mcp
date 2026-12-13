package eval

import (
	"math"
	"testing"
)

func floatEquals(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestHitRateAtK_AllHit(t *testing.T) {
	results := []QAResult{
		{Hit: true, FirstHit: 0},
		{Hit: true, FirstHit: 2},
		{Hit: true, FirstHit: 4},
	}
	got := HitRateAtK(results, 5)
	if !floatEquals(got, 1.0, 1e-9) {
		t.Fatalf("HitRateAtK all-hit = %f, want 1.0", got)
	}
}

func TestHitRateAtK_NoHit(t *testing.T) {
	results := []QAResult{
		{Hit: false, FirstHit: -1},
		{Hit: false, FirstHit: -1},
	}
	got := HitRateAtK(results, 5)
	if !floatEquals(got, 0.0, 1e-9) {
		t.Fatalf("HitRateAtK no-hit = %f, want 0.0", got)
	}
}

func TestHitRateAtK_PartialHit(t *testing.T) {
	results := []QAResult{
		{Hit: true, FirstHit: 0},
		{Hit: false, FirstHit: -1},
		{Hit: true, FirstHit: 3},
		{Hit: false, FirstHit: -1},
	}
	got := HitRateAtK(results, 5)
	if !floatEquals(got, 0.5, 1e-9) {
		t.Fatalf("HitRateAtK partial = %f, want 0.5", got)
	}
}

func TestHitRateAtK_RankOutsideK(t *testing.T) {
	// FirstHit at position 5 (0-indexed) should not count for k=5 (positions 0..4).
	results := []QAResult{
		{Hit: true, FirstHit: 5},
		{Hit: true, FirstHit: 4},
	}
	got := HitRateAtK(results, 5)
	if !floatEquals(got, 0.5, 1e-9) {
		t.Fatalf("HitRateAtK rank-outside-k = %f, want 0.5", got)
	}
}

func TestHitRateAtK_EmptyResults(t *testing.T) {
	got := HitRateAtK(nil, 5)
	if !floatEquals(got, 0.0, 1e-9) {
		t.Fatalf("HitRateAtK empty = %f, want 0.0", got)
	}
}

func TestMRR_AllRank1(t *testing.T) {
	results := []QAResult{
		{Hit: true, FirstHit: 0},
		{Hit: true, FirstHit: 0},
	}
	got := MRR(results)
	if !floatEquals(got, 1.0, 1e-9) {
		t.Fatalf("MRR all-rank-1 = %f, want 1.0", got)
	}
}

func TestMRR_MixedRanks(t *testing.T) {
	// 1/(0+1) + 1/(1+1) + 1/(3+1) = 1 + 0.5 + 0.25 = 1.75 / 3 = 0.58333...
	results := []QAResult{
		{Hit: true, FirstHit: 0},
		{Hit: true, FirstHit: 1},
		{Hit: true, FirstHit: 3},
	}
	got := MRR(results)
	want := (1.0 + 0.5 + 0.25) / 3.0
	if !floatEquals(got, want, 1e-9) {
		t.Fatalf("MRR mixed = %f, want %f", got, want)
	}
}

func TestMRR_NoHitsContribute(t *testing.T) {
	// No-hit (FirstHit=-1) contributes 0 but is still in the denominator.
	results := []QAResult{
		{Hit: true, FirstHit: 0},
		{Hit: false, FirstHit: -1},
	}
	got := MRR(results)
	want := 1.0 / 2.0
	if !floatEquals(got, want, 1e-9) {
		t.Fatalf("MRR with no-hit = %f, want %f", got, want)
	}
}

func TestMRR_EmptyResults(t *testing.T) {
	got := MRR(nil)
	if !floatEquals(got, 0.0, 1e-9) {
		t.Fatalf("MRR empty = %f, want 0.0", got)
	}
}

func TestMRR_AllNoHit(t *testing.T) {
	results := []QAResult{
		{Hit: false, FirstHit: -1},
		{Hit: false, FirstHit: -1},
	}
	got := MRR(results)
	if !floatEquals(got, 0.0, 1e-9) {
		t.Fatalf("MRR all-no-hit = %f, want 0.0", got)
	}
}

func TestAggregateMetrics_PerType(t *testing.T) {
	queries := []QAQuery{
		{ID: "s1", Type: "simple", ExpectedDocIDs: []string{"a.md"}},
		{ID: "s2", Type: "simple", ExpectedDocIDs: []string{"b.md"}},
		{ID: "m1", Type: "multi-hop", ExpectedDocIDs: []string{"c.md"}},
	}
	results := []QAResult{
		{Query: queries[0], Hit: true, FirstHit: 0},
		{Query: queries[1], Hit: false, FirstHit: -1},
		{Query: queries[2], Hit: true, FirstHit: 1},
	}
	m := AggregateMetrics(queries, results, 5)
	if m.TotalQueries != 3 {
		t.Fatalf("TotalQueries = %d, want 3", m.TotalQueries)
	}
	// Overall HitRate = 2/3
	if !floatEquals(m.HitRateAtK, 2.0/3.0, 1e-9) {
		t.Fatalf("HitRateAtK = %f, want %f", m.HitRateAtK, 2.0/3.0)
	}
	// Overall MRR = (1 + 0 + 0.5)/3 = 0.5
	if !floatEquals(m.MRR, 0.5, 1e-9) {
		t.Fatalf("MRR = %f, want 0.5", m.MRR)
	}

	simple, ok := m.PerType["simple"]
	if !ok {
		t.Fatal("PerType missing 'simple'")
	}
	if simple.Count != 2 {
		t.Fatalf("simple.Count = %d, want 2", simple.Count)
	}
	if !floatEquals(simple.HitRateAtK, 0.5, 1e-9) {
		t.Fatalf("simple.HitRateAtK = %f, want 0.5", simple.HitRateAtK)
	}
	if !floatEquals(simple.MRR, 0.5, 1e-9) {
		t.Fatalf("simple.MRR = %f, want 0.5", simple.MRR)
	}

	multi, ok := m.PerType["multi-hop"]
	if !ok {
		t.Fatal("PerType missing 'multi-hop'")
	}
	if multi.Count != 1 {
		t.Fatalf("multi.Count = %d, want 1", multi.Count)
	}
	if !floatEquals(multi.HitRateAtK, 1.0, 1e-9) {
		t.Fatalf("multi.HitRateAtK = %f, want 1.0", multi.HitRateAtK)
	}
	if !floatEquals(multi.MRR, 0.5, 1e-9) {
		t.Fatalf("multi.MRR = %f, want 0.5", multi.MRR)
	}
}

func TestAggregateMetrics_Empty(t *testing.T) {
	m := AggregateMetrics(nil, nil, 5)
	if m.TotalQueries != 0 {
		t.Fatalf("TotalQueries = %d, want 0", m.TotalQueries)
	}
	if !floatEquals(m.HitRateAtK, 0.0, 1e-9) {
		t.Fatalf("HitRateAtK = %f, want 0.0", m.HitRateAtK)
	}
	if !floatEquals(m.MRR, 0.0, 1e-9) {
		t.Fatalf("MRR = %f, want 0.0", m.MRR)
	}
	if len(m.PerType) != 0 {
		t.Fatalf("PerType size = %d, want 0", len(m.PerType))
	}
}

func TestFuseRRF(t *testing.T) {
	// b is second then first, so it overtakes a (first then last).
	got := FuseRRF([]string{"a", "b", "c"}, []string{"b", "c", "a"}, 60)
	want := []string{"b", "a", "c"}
	if len(got) != len(want) {
		t.Fatalf("FuseRRF = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("FuseRRF = %v, want %v", got, want)
		}
	}
	// A reversed second list ties the outer pair; ties keep the first list's order.
	tied := FuseRRF([]string{"x", "y"}, []string{"y", "x"}, 60)
	if tied[0] != "x" || tied[1] != "y" {
		t.Fatalf("FuseRRF tie = %v, want [x y]", tied)
	}
}

func TestPairedBootstrap(t *testing.T) {
	ref := []float64{1, 0.5, 0, 1}
	if d := PairedBootstrap(ref, ref, 500, 1); d != (MetricDelta{}) {
		t.Fatalf("identical arms delta = %+v, want zero", d)
	}
	arm := []float64{1, 1, 0.5, 1}
	d := PairedBootstrap(ref, arm, 500, 1)
	if !floatEquals(d.Mean, 0.25, 1e-9) || d.Low < 0 || d.High > 0.5 || d.Low > d.Mean || d.High < d.Mean {
		t.Fatalf("delta = %+v", d)
	}
	if again := PairedBootstrap(ref, arm, 500, 1); again != d {
		t.Fatalf("same seed gave %+v then %+v", d, again)
	}
	if d := PairedBootstrap(ref, arm[:2], 500, 1); d != (MetricDelta{}) {
		t.Fatalf("mismatched lengths delta = %+v, want zero", d)
	}
}

func TestAggregateMetrics_NegativesStayOutOfHitMetrics(t *testing.T) {
	pos := QAQuery{ID: "p1", Type: "simple", ExpectedDocIDs: []string{"a.md"}}
	pos2 := QAQuery{ID: "p2", Type: "simple", ExpectedDocIDs: []string{"b.md"}}
	neg := QAQuery{ID: "n1", Type: "decoy"}
	neg2 := QAQuery{ID: "n2", Type: "off-domain", ExpectedDocIDs: []string{}}
	results := []QAResult{
		{Query: pos, Hit: true, FirstHit: 0, TopK: []string{"a.md"}, TopSemantic: 0.8},
		{Query: pos2, Hit: true, FirstHit: 1, TopK: []string{"c.md", "b.md"}, TopSemantic: 0.3},
		{Query: neg, FirstHit: -1, TopK: []string{"a.md"}, TopSemantic: 0.5},
		{Query: neg2, FirstHit: -1},
	}
	m := AggregateMetrics(nil, results, 5)
	if m.TotalQueries != 2 || !floatEquals(m.HitRateAtK, 1, 1e-9) || !floatEquals(m.MRR, 0.75, 1e-9) {
		t.Fatalf("positive metrics = %+v, want N=2 hit=1 mrr=0.75", m)
	}
	if _, ok := m.PerType["decoy"]; ok {
		t.Fatal("negative type leaked into PerType")
	}
	n := m.Negatives
	if n == nil || n.Count != 2 {
		t.Fatalf("Negatives = %+v, want Count=2", n)
	}
	if !floatEquals(n.SilentRate, 0.5, 1e-9) || !floatEquals(n.AboveNoiseFloorRate, 0.5, 1e-9) {
		t.Fatalf("silent=%f above_floor=%f, want 0.5/0.5", n.SilentRate, n.AboveNoiseFloorRate)
	}
	if n.TopSemantic != (ScoreSummary{Min: 0, Median: 0.25, Max: 0.5}) {
		t.Fatalf("negative TopSemantic = %+v", n.TopSemantic)
	}
	if n.PositiveTopSemantic != (ScoreSummary{Min: 0.3, Median: 0.55, Max: 0.8}) {
		t.Fatalf("positive TopSemantic = %+v", n.PositiveTopSemantic)
	}
	if len(n.Sweep) != len(SweepThresholds) {
		t.Fatalf("sweep len = %d", len(n.Sweep))
	}
	cut := CutAt(results[:2], results[2:], 0.4)
	if !floatEquals(cut.NegativesSilenced, 0.5, 1e-9) || !floatEquals(cut.PositiveHitsLost, 0.5, 1e-9) {
		t.Fatalf("CutAt(0.4) = %+v, want 0.5/0.5", cut)
	}
}

func TestAggregateMetrics_NoNegativesLeavesBaselineShape(t *testing.T) {
	q := QAQuery{ID: "p1", Type: "simple", ExpectedDocIDs: []string{"a.md"}}
	m := AggregateMetrics(nil, []QAResult{{Query: q, Hit: true, FirstHit: 0}}, 5)
	if m.Negatives != nil {
		t.Fatalf("Negatives = %+v, want nil without negative queries", m.Negatives)
	}
}
