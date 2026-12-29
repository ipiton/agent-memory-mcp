//go:build eval

package eval

// T185: does a query that names a thing by its abbreviation, slug or agent
// name, or by a synonym in the other language, find the document worse than
// the same query with the full name? The question is about a real multilingual
// corpus and a real encoder, and re-embedding the whole of it per run takes
// hours, so this test does not index from scratch the way NewHarness does: it
// opens a COPY of a deployed index and brings it up to date incrementally.
//
// The QA set is private (it quotes the corpus) and stays out of git, like the
// generated set of T119. Each query's type is "<class>/<form>" with form one
// of full, short, xlang, and its id is "<triple>-<form>": the three forms of a
// triple share the question template and the expected documents and differ
// only in how the term is spelled.
//
//	cp: sqlite3 <live>/vectors.db ".backup <copy>/vectors.db"
//	set -a; . /opt/homebrew/etc/agent-memory-mcp/config.env; set +a
//	MCP_EVAL_INDEX_COPY=<copy> MCP_EVAL_TERMS_QA=<qa.json> \
//	  go test -tags=eval ./internal/rag/... -run TestRetrievalLiveIndexTermForms -v -timeout 60m
//
// Configuration comes from config.LoadFromEnv, so the run scores the way the
// service scores; only the index location and the background machinery
// (auto-index, watcher, background vector load) are overridden.

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ipiton/agent-memory-mcp/internal/config"
	"github.com/ipiton/agent-memory-mcp/internal/rag"
)

var termForms = []string{"full", "short", "xlang"}

func TestRetrievalLiveIndexTermForms(t *testing.T) {
	indexCopy := os.Getenv("MCP_EVAL_INDEX_COPY")
	qaPath := os.Getenv("MCP_EVAL_TERMS_QA")
	if indexCopy == "" || qaPath == "" {
		t.Skip("set MCP_EVAL_INDEX_COPY (a directory with a COPY of vectors.db) and MCP_EVAL_TERMS_QA")
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("load production config: %v", err)
	}
	copyAbs, err := filepath.Abs(indexCopy)
	if err != nil {
		t.Fatalf("abs index copy: %v", err)
	}
	if live, err := filepath.Abs(cfg.RAG.IndexPath); err == nil && live == copyAbs {
		t.Fatalf("MCP_EVAL_INDEX_COPY is the live index %s; point it at a copy", live)
	}
	if _, err := os.Stat(filepath.Join(copyAbs, "vectors.db")); err != nil {
		t.Fatalf("no vectors.db in %s: %v", copyAbs, err)
	}

	cfg.RAG.IndexPath = copyAbs
	cfg.RAG.AutoIndex = false
	cfg.RAG.FileWatcher = false
	cfg.RAG.BackgroundVectorLoad = false
	cfg.RAG.VectorIdleUnload = 0
	cfg.RetrievalStrict = true

	queries, err := LoadQASet(qaPath)
	if err != nil {
		t.Fatalf("load qa set: %v", err)
	}

	engine := rag.NewEngine(cfg, nil)
	if engine == nil {
		t.Fatal("rag.NewEngine returned nil")
	}
	t.Cleanup(engine.Close)
	// Incremental: only files changed since the copy was taken are re-embedded,
	// so the expected documents are scored against their current text.
	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatalf("index documents: %v", err)
	}

	h := &Harness{engine: engine, queries: queries, k: 5, fusion: cfg.RAG.Fusion, maxChunksPerDoc: cfg.RAG.MaxChunksPerDoc}
	ctx := context.Background()
	hybrid, _, err := h.runAll(ctx, false)
	if err != nil {
		t.Fatalf("hybrid arm: %v", err)
	}
	semantic, _, err := h.runAll(ctx, true)
	if err != nil {
		t.Fatalf("semantic arm: %v", err)
	}
	t.Logf("root=%s model=%s fusion=%s max_chunks_per_doc=%d K=%d queries=%d",
		cfg.RootPath, cfg.Embeddings.LlamaCPPModel, h.fusion, h.maxChunksPerDoc, h.k, len(queries))

	for _, arm := range []struct {
		name    string
		results []QAResult
	}{{"hybrid", hybrid}, {"semantic", semantic}} {
		byClass := AggregateMetrics(queries, arm.results, h.k)
		byForm := AggregateMetrics(queries, retype(arm.results, formOf), h.k)
		for _, form := range termForms {
			m := byForm.PerType[form]
			t.Logf("%-8s form=%-5s n=%d Hit@5=%.3f MRR=%.3f", arm.name, form, m.Count, m.HitRateAtK, m.MRR)
		}
		classes := make([]string, 0, len(byClass.PerType))
		for c := range byClass.PerType {
			classes = append(classes, c)
		}
		sort.Strings(classes)
		for _, c := range classes {
			m := byClass.PerType[c]
			t.Logf("%-8s type=%-12s n=%d Hit@5=%.3f MRR=%.3f", arm.name, c, m.Count, m.HitRateAtK, m.MRR)
		}
		// Paired by triple: the delta of a form against the full name, with the
		// same bootstrap interval the rerank comparison uses. Pairs follow the QA
		// file order, so a rerun resamples the same sequence.
		perForm := map[string]map[string]QAResult{}
		var triples []string
		for _, r := range arm.results {
			id, form := splitFormID(r.Query.ID)
			if perForm[form] == nil {
				perForm[form] = map[string]QAResult{}
			}
			if form == "full" {
				triples = append(triples, id)
			}
			perForm[form][id] = r
		}
		for _, form := range termForms[1:] {
			var ref, alt []QAResult
			for _, id := range triples {
				if other, ok := perForm[form][id]; ok {
					ref, alt = append(ref, perForm["full"][id]), append(alt, other)
				}
			}
			d := PairedBootstrap(ReciprocalRanks(ref), ReciprocalRanks(alt), bootstrapResamples, bootstrapSeed)
			t.Logf("%-8s MRR %s-full n=%d delta=%+.3f 95%%CI=[%+.3f, %+.3f]", arm.name, form, len(ref), d.Mean, d.Low, d.High)
		}
	}

	for i, q := range queries {
		t.Logf("  %-18s hybrid=%2d semantic=%2d top=%v", q.ID, hybrid[i].FirstHit+1, semantic[i].FirstHit+1, hybrid[i].TopK)
	}
}

// retype returns copies of results with the query type replaced, so the
// existing per-type aggregation can group them another way.
func retype(results []QAResult, typeOf func(QAQuery) string) []QAResult {
	out := make([]QAResult, len(results))
	for i, r := range results {
		r.Query.Type = typeOf(r.Query)
		out[i] = r
	}
	return out
}

func formOf(q QAQuery) string {
	_, form := splitFormID(q.ID)
	return form
}

func splitFormID(id string) (triple, form string) {
	i := strings.LastIndex(id, "-")
	if i < 0 {
		return id, ""
	}
	return id[:i], id[i+1:]
}
