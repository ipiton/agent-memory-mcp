//go:build eval

package eval_test

import (
	"context"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/rag/eval"
	"github.com/ipiton/agent-memory-mcp/internal/reranker"
)

var updateBaseline = flag.Bool("update-baseline", false, "Write current metrics to baseline.json")

// regressionTolerance is the maximum allowed drop from baseline for either
// HitRateAtK or MRR before the test fails.
const regressionTolerance = 0.05

func TestRetrievalEval(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cfg := eval.HarnessConfig{
		CorpusDir:    filepath.Join(wd, "testdata", "corpus"),
		QAPath:       filepath.Join(wd, "testdata", "qa.json"),
		BaselinePath: filepath.Join(wd, "testdata", "baseline.json"),
		K:            5,
	}

	h := eval.NewHarness(t, cfg)
	results, metrics, err := h.RunAll(context.Background())
	if err != nil {
		t.Fatalf("run all: %v", err)
	}

	// Always log the raw metrics and any misses to help diagnose regressions.
	t.Logf("HitRateAtK@%d=%.4f MRR=%.4f (N=%d)", cfg.K, metrics.HitRateAtK, metrics.MRR, metrics.TotalQueries)
	for t_, tm := range metrics.PerType {
		t.Logf("  type=%s count=%d hitrate=%.4f mrr=%.4f", t_, tm.Count, tm.HitRateAtK, tm.MRR)
	}
	for _, r := range results {
		if !r.Hit && !r.Query.Negative() {
			t.Logf("  MISS id=%s type=%s q=%q top=%v expected=%v", r.Query.ID, r.Query.Type, r.Query.Question, r.TopK, r.Query.ExpectedDocIDs)
		}
	}
	// T141: measurement only, no gate — the server has no threshold to check.
	if n := metrics.Negatives; n != nil {
		t.Logf("negatives N=%d silent=%.4f top_semantic>=noise_floor(%.2f)=%.4f", n.Count, n.SilentRate, eval.NoiseFloor, n.AboveNoiseFloorRate)
		t.Logf("  top_semantic negatives min=%.4f median=%.4f max=%.4f", n.TopSemantic.Min, n.TopSemantic.Median, n.TopSemantic.Max)
		t.Logf("  top_semantic positives min=%.4f median=%.4f max=%.4f", n.PositiveTopSemantic.Min, n.PositiveTopSemantic.Median, n.PositiveTopSemantic.Max)
		for _, c := range n.Sweep {
			t.Logf("  threshold=%.1f negatives_silenced=%.4f positive_hits_lost=%.4f", c.Threshold, c.NegativesSilenced, c.PositiveHitsLost)
		}
		for _, r := range results {
			if r.Query.Negative() {
				t.Logf("  NEGATIVE id=%s type=%s top_semantic=%.4f top=%v", r.Query.ID, r.Query.Type, r.TopSemantic, r.TopK)
			}
		}
	}

	if *updateBaseline {
		if err := eval.WriteBaseline(cfg.BaselinePath, metrics); err != nil {
			t.Fatalf("write baseline: %v", err)
		}
		t.Logf("baseline updated at %s", cfg.BaselinePath)
		return
	}

	baseline, err := eval.LoadBaseline(cfg.BaselinePath)
	if err != nil {
		t.Fatalf("load baseline: %v (hint: first run with -args -update-baseline)", err)
	}

	if metrics.HitRateAtK+regressionTolerance < baseline.HitRateAtK {
		t.Errorf("HitRateAtK regression: got %.4f, baseline %.4f, tolerance %.2f",
			metrics.HitRateAtK, baseline.HitRateAtK, regressionTolerance)
	}
	if metrics.MRR+regressionTolerance < baseline.MRR {
		t.Errorf("MRR regression: got %.4f, baseline %.4f, tolerance %.2f",
			metrics.MRR, baseline.MRR, regressionTolerance)
	}
}

// TestRetrievalEvalIgnoresCheckout is the T193 regression: the same corpus
// under two roots, one with fresh mtimes and one with the old, uneven mtimes a
// long-lived clone has, must rank identically. While the server had a
// recency boost, the second copy scored MRR 0.9091 against the first copy's
// 0.8788; T194 removed the boost.
func TestRetrievalEvalIgnoresCheckout(t *testing.T) {
	// Relative ages: fixed dates drift out of any recency window over time.
	old := time.Now().AddDate(-1, 0, 0)
	copies := map[string]func(rel string) time.Time{
		filepath.Join(t.TempDir(), "fresh", "corpus"): func(string) time.Time { return time.Now() },
		filepath.Join(t.TempDir(), "a", "long", "lived", "clone", "corpus"): func(rel string) time.Time {
			if strings.HasPrefix(rel, "registers") {
				return time.Now().AddDate(0, 0, -1)
			}
			return old
		},
	}
	var rankings []map[string][]string
	for dir, mtime := range copies {
		if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "corpus"))); err != nil {
			t.Fatal(err)
		}
		if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, path)
			return os.Chtimes(path, mtime(rel), mtime(rel))
		}); err != nil {
			t.Fatal(err)
		}
		results, _, err := eval.NewHarness(t, eval.HarnessConfig{CorpusDir: dir, QAPath: filepath.Join("testdata", "qa.json"), K: 5}).RunAll(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ranking := make(map[string][]string, len(results))
		for _, r := range results {
			ranking[r.Query.ID] = r.TopK
		}
		rankings = append(rankings, ranking)
	}
	for id, top := range rankings[0] {
		if !slices.Equal(top, rankings[1][id]) {
			t.Errorf("query %s ranks differently across checkouts: %v vs %v", id, top, rankings[1][id])
		}
	}
}

// oracleReranker knows the expected-doc-path set for each question-hash and
// returns scores that strictly prefer those paths. It is used to establish
// the upper-bound MRR delta for T44 — if even an oracle reranker doesn't
// improve MRR, the rerank wiring itself is broken.
type oracleReranker struct {
	// expectedByQuery[question] = set of expected doc paths. The rerank
	// Candidate.ID corresponds to SearchResult.ID (chunk ID) in production,
	// but the harness already de-duplicates by Path before computing
	// metrics; to keep the oracle grounded on what's actually measured, we
	// match by ID-prefix against expected paths using the Content field
	// (which the test engine wires to the chunk body) too.
	expectedByQuery map[string]map[string]struct{}
	// lastQuery is captured per-Rerank call so we can look up the expected
	// set from the query text.
	lastQuery string
}

func newOracleReranker(qa []eval.QAQuery) *oracleReranker {
	m := make(map[string]map[string]struct{}, len(qa))
	for _, q := range qa {
		set := make(map[string]struct{}, len(q.ExpectedDocIDs))
		for _, id := range q.ExpectedDocIDs {
			set[id] = struct{}{}
		}
		m[q.Question] = set
	}
	return &oracleReranker{expectedByQuery: m}
}

func (o *oracleReranker) Rerank(ctx context.Context, query string, candidates []reranker.Candidate) ([]reranker.Scored, error) {
	expected := o.expectedByQuery[query]
	out := make([]reranker.Scored, len(candidates))
	for i, c := range candidates {
		score := 0.0
		// Chunk IDs look like "<path>::<index>"; match by path prefix so we
		// promote every chunk that belongs to an expected document.
		for exp := range expected {
			if strings.HasPrefix(c.ID, exp) {
				score = 1.0
				break
			}
		}
		out[i] = reranker.Scored{ID: c.ID, Score: score}
	}
	return out, nil
}

// reversingReranker assigns decreasing scores in input order so the last
// hybrid candidate ends up first. This is the worst-case for retrieval
// quality and should strictly degrade MRR.
type reversingReranker struct{}

func (reversingReranker) Rerank(ctx context.Context, query string, candidates []reranker.Candidate) ([]reranker.Scored, error) {
	out := make([]reranker.Scored, len(candidates))
	n := len(candidates)
	for i, c := range candidates {
		// score: first gets 1.0/n, last gets 1.0
		out[i] = reranker.Scored{ID: c.ID, Score: float64(n-i) / float64(n+1)}
	}
	// But we want reverse: so last-input → highest. Flip.
	for i := range out {
		out[i].Score = 1.0 - out[i].Score
	}
	return out, nil
}

// TestRetrievalEval_WithRerankMock measures the MRR delta from injecting
// trivial best-case and worst-case rerankers, verifying that the rerank
// wiring is observable end-to-end on the eval corpus.
func TestRetrievalEval_WithRerankMock(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}

	baseCfg := eval.HarnessConfig{
		CorpusDir:    filepath.Join(wd, "testdata", "corpus"),
		QAPath:       filepath.Join(wd, "testdata", "qa.json"),
		BaselinePath: filepath.Join(wd, "testdata", "baseline.json"),
		K:            5,
	}

	qaSet, err := eval.LoadQASet(baseCfg.QAPath)
	if err != nil {
		t.Fatalf("LoadQASet: %v", err)
	}

	// Baseline — no reranker.
	hNone := eval.NewHarness(t, baseCfg)
	_, mNone, err := hNone.RunAll(context.Background())
	if err != nil {
		t.Fatalf("baseline run: %v", err)
	}

	// Oracle — strictly preferring expected docs.
	bestCfg := baseCfg
	bestCfg.Reranker = newOracleReranker(qaSet)
	hBest := eval.NewHarness(t, bestCfg)
	_, mBest, err := hBest.RunAll(context.Background())
	if err != nil {
		t.Fatalf("oracle run: %v", err)
	}

	// Reversing — worst-case reorder.
	worstCfg := baseCfg
	worstCfg.Reranker = reversingReranker{}
	hWorst := eval.NewHarness(t, worstCfg)
	_, mWorst, err := hWorst.RunAll(context.Background())
	if err != nil {
		t.Fatalf("reversing run: %v", err)
	}

	t.Logf("MRR: none=%.4f oracle=%.4f reversing=%.4f (N=%d)",
		mNone.MRR, mBest.MRR, mWorst.MRR, mNone.TotalQueries)
	t.Logf("HitRateAtK@%d: none=%.4f oracle=%.4f reversing=%.4f",
		baseCfg.K, mNone.HitRateAtK, mBest.HitRateAtK, mWorst.HitRateAtK)
	t.Logf("delta_oracle_mrr = %+.4f", mBest.MRR-mNone.MRR)
	t.Logf("delta_reversing_mrr = %+.4f", mWorst.MRR-mNone.MRR)

	if mBest.MRR < mNone.MRR {
		t.Errorf("oracle reranker should strictly improve MRR: oracle=%.4f < none=%.4f", mBest.MRR, mNone.MRR)
	}
	if mWorst.MRR >= mNone.MRR {
		t.Errorf("reversing reranker should strictly degrade MRR: reversing=%.4f >= none=%.4f", mWorst.MRR, mNone.MRR)
	}
}

// TestRetrievalEvalCompareRerank prints the three T137 arms — hybrid, rerank
// replacing hybrid, and RRF(hybrid, rerank) — for the oracle and reversing
// mocks. Both mocks are rigged by construction (the oracle reads the QA
// answers), so the numbers check the arm's mechanics; they are not evidence
// for choosing a mode with a real reranker.
func TestRetrievalEvalCompareRerank(t *testing.T) {
	cfg := eval.HarnessConfig{CorpusDir: "testdata/corpus", QAPath: "testdata/qa.json", K: 5}
	qaSet, err := eval.LoadQASet(cfg.QAPath)
	if err != nil {
		t.Fatalf("LoadQASet: %v", err)
	}
	h := eval.NewHarness(t, cfg)
	_, before, err := h.RunAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, arm := range []struct {
		name string
		rr   reranker.Reranker
	}{{"oracle", newOracleReranker(qaSet)}, {"reversing", reversingReranker{}}} {
		c, err := h.CompareRerank(context.Background(), arm.rr)
		if err != nil {
			t.Fatalf("%s: %v", arm.name, err)
		}
		t.Logf("reranker=%s fusion=%s K=%d rerank_top_n=%d rrf_k=%d N=%d", arm.name, c.HybridFusion, c.K, c.RerankTopN, c.RRFK, c.Hybrid.TotalQueries)
		t.Logf("  %-6s Hit@%d=%.4f MRR=%.4f", "hybrid", c.K, c.Hybrid.HitRateAtK, c.Hybrid.MRR)
		t.Logf("  %-6s Hit@%d=%.4f MRR=%.4f dMRR=%+.4f [%+.4f, %+.4f]", "rerank", c.K, c.Rerank.HitRateAtK, c.Rerank.MRR, c.RerankMRRDelta.Mean, c.RerankMRRDelta.Low, c.RerankMRRDelta.High)
		t.Logf("  %-6s Hit@%d=%.4f MRR=%.4f dMRR=%+.4f [%+.4f, %+.4f]", "rrf", c.K, c.RRF.HitRateAtK, c.RRF.MRR, c.RRFMRRDelta.Mean, c.RRFMRRDelta.Low, c.RRFMRRDelta.High)

		if c.Hybrid.MRR != before.MRR {
			t.Errorf("%s: hybrid arm MRR %.4f differs from RunAll %.4f", arm.name, c.Hybrid.MRR, before.MRR)
		}
		// The reranker only reorders the K results it is given, so no arm can
		// change which documents are in the top K.
		if c.Rerank.HitRateAtK != c.Hybrid.HitRateAtK || c.RRF.HitRateAtK != c.Hybrid.HitRateAtK {
			t.Errorf("%s: Hit@K moved across arms: hybrid=%.4f rerank=%.4f rrf=%.4f", arm.name, c.Hybrid.HitRateAtK, c.Rerank.HitRateAtK, c.RRF.HitRateAtK)
		}
	}
	_, after, err := h.RunAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if after.MRR != before.MRR {
		t.Fatalf("CompareRerank left a reranker on the harness: MRR %.4f -> %.4f", before.MRR, after.MRR)
	}
}
