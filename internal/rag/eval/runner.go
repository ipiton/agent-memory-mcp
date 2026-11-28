//go:build eval

package eval

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipiton/agent-memory-mcp/internal/config"
	"github.com/ipiton/agent-memory-mcp/internal/rag"
	"github.com/ipiton/agent-memory-mcp/internal/reranker"
)

// HarnessConfig controls where the harness sources corpus/QA data and how it
// runs queries.
type HarnessConfig struct {
	CorpusDir    string
	QAPath       string
	BaselinePath string
	K            int
	// Reranker, when non-nil, is injected into the engine via
	// rag.Engine.SetReranker after indexing. Used by T44 eval tests to
	// compare oracle/reversing/no-rerank retrieval quality. Production
	// plumbing goes through config.Config and does not touch this field.
	Reranker reranker.Reranker

	// Fusion / RRFK select the ranking arm under test (T124). Empty Fusion
	// keeps the production default, so an eval run that says nothing about
	// fusion measures what a deployment does.
	Fusion string
	RRFK   int

	// MaxChunksPerDoc is the per-document cap arm (T127). 0 keeps the
	// production default (no cap), for the same reason Fusion does.
	MaxChunksPerDoc int

	// Embeddings, when non-nil, replaces the deterministic fixture encoder
	// with a real provider. T119: the fixture is a hash of ASCII tokens — it
	// carries no semantics at all, and on a Russian corpus it produces no
	// tokens and therefore pure noise. That is fine for checking that the
	// pipeline ranks *something*, and useless for any question about
	// embedding quality (T74) or about the geometry of the vector space
	// (T76a). Those need a real encoder, so the harness has to be able to
	// take one.
	Embeddings *config.EmbeddingsConfig
}

// Harness wires up a temporary RAG engine against a test corpus and exposes
// a convenient RunAll method for evaluating a whole QA set.
type Harness struct {
	engine          *rag.Engine
	queries         []QAQuery
	k               int
	fusion          string
	maxChunksPerDoc int
}

// NewHarness builds a Harness that can be used in the enclosing test.
// Bootstrap failures call t.Fatalf; on success, cleanup is scheduled via t.Cleanup.
func NewHarness(t *testing.T, cfg HarnessConfig) *Harness {
	t.Helper()

	if cfg.K <= 0 {
		cfg.K = 5
	}

	corpusAbs, err := filepath.Abs(cfg.CorpusDir)
	if err != nil {
		t.Fatalf("abs corpus dir: %v", err)
	}
	if info, err := os.Stat(corpusAbs); err != nil || !info.IsDir() {
		t.Fatalf("corpus dir not a directory: %q (%v)", corpusAbs, err)
	}

	queries, err := LoadQASet(cfg.QAPath)
	if err != nil {
		t.Fatalf("load qa set: %v", err)
	}
	if len(queries) == 0 {
		t.Fatalf("qa set is empty: %s", cfg.QAPath)
	}

	const dim = 64
	embeddings := config.EmbeddingsConfig{
		Dimension: dim,
		Mode:      "local-only",
	}
	if cfg.Embeddings != nil {
		embeddings = *cfg.Embeddings
	} else {
		srv := newDeterministicEmbeddingServer(dim)
		t.Cleanup(srv.Close)
		embeddings.OllamaBaseURL = srv.URL
	}

	indexDir := t.TempDir()

	// T112: this literal used to be flat (RAGIndexPath, OllamaBaseURL, …). The
	// fields moved into nested structs and this file — invisible to
	// `go build ./...` behind its build tag — kept naming the old ones, so the
	// harness stopped compiling and nobody found out for four months. The
	// `-tags=eval,corpus` vet in `make vet` and CI is what closes that gap;
	// keeping the shape close to config.LoadFromEnv's output is what keeps the
	// harness measuring the same pipeline production runs.
	ragCfg := config.Config{
		RootPath: corpusAbs,
		// T99: a measurement that quietly falls back is not a measurement. A
		// cold reranker missing its first deadline would have the opening
		// question of the QA set scoring the no-rerank baseline under the
		// reranker's name, and the aggregate would never show it.
		RetrievalStrict: true,
		RAG: config.RAGConfig{
			Enabled:         true,
			IndexPath:       indexDir,
			MaxResults:      50,
			IndexDirs:       []string{corpusAbs},
			ChunkSize:       2000,
			ChunkOverlap:    200,
			AutoIndex:       false,
			FileWatcher:     false,
			Fusion:          config.NormalizeFusion(cfg.Fusion),
			RRFK:            cfg.RRFK,
			MaxChunksPerDoc: cfg.MaxChunksPerDoc,
		},
		Embeddings: embeddings,
	}

	engine := rag.NewEngine(ragCfg, nil)
	if engine == nil {
		t.Fatalf("rag.NewEngine returned nil")
	}
	t.Cleanup(engine.Stop)

	if err := engine.IndexDocuments(context.Background()); err != nil {
		t.Fatalf("index documents: %v", err)
	}

	if cfg.Reranker != nil {
		engine.SetReranker(cfg.Reranker)
	}

	return &Harness{
		engine:          engine,
		queries:         queries,
		k:               cfg.K,
		fusion:          ragCfg.RAG.Fusion,
		maxChunksPerDoc: cfg.MaxChunksPerDoc,
	}
}

// RunAll executes every loaded QAQuery and returns both raw results and the
// aggregate metrics.
func (h *Harness) RunAll(ctx context.Context) ([]QAResult, *EvalMetrics, error) {
	return h.runAll(ctx, false)
}

func (h *Harness) runAll(ctx context.Context, semanticOnly bool) ([]QAResult, *EvalMetrics, error) {
	results := make([]QAResult, 0, len(h.queries))
	for _, q := range h.queries {
		r, err := h.runQuery(ctx, q, semanticOnly)
		if err != nil {
			return nil, nil, fmt.Errorf("query %s: %w", q.ID, err)
		}
		results = append(results, r)
	}
	metrics := AggregateMetrics(h.queries, results, h.k)
	return results, metrics, nil
}

// RankingComparison contains aggregate measurements only, without source text or
// questions. Hybrid uses the harness's configured fusion; its default is weighted.
type RankingComparison struct {
	HybridFusion    string       `json:"hybrid_fusion"`
	K               int          `json:"k"`
	MaxChunksPerDoc int          `json:"max_chunks_per_doc"`
	Hybrid          *EvalMetrics `json:"hybrid"`
	Semantic        *EvalMetrics `json:"semantic"`
}

// CompareRankings measures both arms against the same index and QA set. It does
// not change RunAll, the engine configuration, or the committed baseline.
func (h *Harness) CompareRankings(ctx context.Context) (*RankingComparison, error) {
	_, hybrid, err := h.runAll(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("hybrid comparison: %w", err)
	}
	_, semantic, err := h.runAll(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("semantic comparison: %w", err)
	}
	return &RankingComparison{HybridFusion: h.fusion, K: h.k, MaxChunksPerDoc: h.maxChunksPerDoc, Hybrid: hybrid, Semantic: semantic}, nil
}

// RunQuery runs a single QAQuery through the engine and returns the matched
// QAResult including rank of the first expected doc ID.
func (h *Harness) RunQuery(ctx context.Context, q QAQuery) (QAResult, error) {
	return h.runQuery(ctx, q, false)
}

func (h *Harness) runQuery(ctx context.Context, q QAQuery, semanticOnly bool) (QAResult, error) {
	search := h.engine.Search
	if semanticOnly {
		search = h.engine.SearchSemanticForEval
	}
	resp, err := search(ctx, q.Question, h.k, q.SourceType, true)
	if err != nil {
		return QAResult{Query: q, FirstHit: -1}, err
	}

	topIDs := make([]string, 0, len(resp.Results))
	seen := map[string]struct{}{}
	topSemantic := 0.0
	for _, r := range resp.Results {
		// The harness always asks for debug, so the breakdown carries the raw
		// cosine the engine ranked on (T141).
		if r.Debug != nil && r.Debug.Breakdown.Semantic > topSemantic {
			topSemantic = r.Debug.Breakdown.Semantic
		}
		if _, dup := seen[r.Path]; dup {
			continue
		}
		seen[r.Path] = struct{}{}
		topIDs = append(topIDs, r.Path)
		if len(topIDs) >= h.k {
			break
		}
	}

	firstHit := -1
	for rank, id := range topIDs {
		if containsString(q.ExpectedDocIDs, id) {
			firstHit = rank
			break
		}
	}
	return QAResult{
		Query:       q,
		TopK:        topIDs,
		Hit:         firstHit >= 0,
		FirstHit:    firstHit,
		TopSemantic: topSemantic,
	}, nil
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// --- deterministic embedding server ---

// newDeterministicEmbeddingServer serves Ollama-compatible embedding endpoints
// where the returned vector is a stable function of the text content. This is
// NOT a good semantic encoder — it is a reproducible fixture so the evaluation
// does not depend on an external model. The RAG engine's keyword-based
// signals are expected to carry most of the retrieval quality here.
func newDeterministicEmbeddingServer(dim int) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/embeddings", func(w http.ResponseWriter, r *http.Request) {
		payload, err := readJSONPayload(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		text, _ := payload["prompt"].(string)
		vec := deterministicEmbedding(text, dim)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embedding": vec,
		})
	})
	mux.HandleFunc("/api/embed", func(w http.ResponseWriter, r *http.Request) {
		payload, err := readJSONPayload(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var inputs []string
		switch v := payload["input"].(type) {
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					inputs = append(inputs, s)
				}
			}
		case string:
			inputs = append(inputs, v)
		}
		out := make([][]float64, len(inputs))
		for i, text := range inputs {
			out[i] = deterministicEmbedding(text, dim)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"embeddings": out,
		})
	})
	return httptest.NewServer(mux)
}

func readJSONPayload(r io.Reader) (map[string]any, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if len(data) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// deterministicEmbedding produces a vector that is stable across runs and
// correlates with shared tokens between texts. The vector is built as a sum
// of per-token hash-derived unit vectors, then L2-normalized. Overlapping
// vocabularies produce higher cosine similarity, which is enough signal for
// the harness to sanity-check ranking; the hybrid search layer then adds
// keyword BM25-like scoring on top.
func deterministicEmbedding(text string, dim int) []float64 {
	vec := make([]float64, dim)
	tokens := tokenize(text)
	if len(tokens) == 0 {
		// avoid the all-zero embedding; seed with the text hash itself.
		seedVector(vec, []byte(text))
		return normalize(vec)
	}
	tmp := make([]float64, dim)
	for _, tok := range tokens {
		seedVector(tmp, []byte(tok))
		for i := range vec {
			vec[i] += tmp[i]
		}
	}
	return normalize(vec)
}

func tokenize(s string) []string {
	s = strings.ToLower(s)
	fields := strings.FieldsFunc(s, func(r rune) bool {
		switch {
		case r >= 'a' && r <= 'z':
			return false
		case r >= '0' && r <= '9':
			return false
		}
		return true
	})
	out := fields[:0]
	for _, f := range fields {
		if len(f) >= 3 {
			out = append(out, f)
		}
	}
	return out
}

func seedVector(vec []float64, seed []byte) {
	// Use sha256(seed) as a deterministic source. Expand the 32-byte digest
	// across the vector by repeatedly hashing the digest with a counter.
	counter := make([]byte, 8)
	for i := range vec {
		vec[i] = 0
	}
	written := 0
	for counter[0] = 0; written < len(vec); counter[0]++ {
		h := sha256.New()
		h.Write(seed)
		h.Write(counter)
		digest := h.Sum(nil)
		for j := 0; j+8 <= len(digest) && written < len(vec); j += 8 {
			u := binary.BigEndian.Uint64(digest[j : j+8])
			// Map to [-1, 1].
			vec[written] = (float64(u)/float64(math.MaxUint64))*2.0 - 1.0
			written++
		}
	}
}

func normalize(vec []float64) []float64 {
	var sum float64
	for _, v := range vec {
		sum += v * v
	}
	if sum == 0 {
		return vec
	}
	inv := 1.0 / math.Sqrt(sum)
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}
