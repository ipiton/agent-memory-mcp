//go:build eval

package memory

// T119, second instrument. The first one — document retrieval over the task
// archive — turned out to have no headroom to give: Hit@5 was 0.9933 with long
// queries and 0.9680 with short ones, and every miss in the short run was a
// spec whose H1 is boilerplate ("Спецификация (Spec.md)"), i.e. a generator
// artifact rather than a retrieval failure. Engineering tasks are topically
// disjoint and each one's documents repeat each other, so finding *any* of a
// task's four files is easy no matter how the corpus is sized.
//
// The questions in the backlog are about memory recall, not document search:
// whether a different encoder retrieves better (T74), whether centering the
// vector space changes ranking (T76a), whether the graph walk earns its cost
// (T94). This harness measures that path directly — same machine-derived
// labels (a record's `context` is a task slug), the live bank as the corpus,
// and no indexing step because the embeddings are already there.
//
// First run: Hit@5 = 0.6232, MRR = 0.4922 over 345 queries — 130 misses, and
// the misses are ordinary tasks with ordinary titles, not generator artifacts.
// That is the headroom the document arm could not produce.
//
//	MCP_EVAL_MEMORY_DB     copy of memories.db — never the live file
//	MCP_EVAL_TASK_ARCHIVE  directory of <slug>/ task dirs, for query text
//	LLAMACPP_BASE_URL      encoder for the query side
//	MCP_EVAL_CENTERED      1 to score with mean-centered cosine (T76a)

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/config"
	"github.com/ipiton/agent-memory-mcp/internal/embedder"
	"go.uber.org/zap"
)

type recallCase struct {
	slug     string
	question string
	expected map[string]struct{}
	// ageDays is how old the freshest expected record is. Age decay is a
	// multiplier on relevance, so a grid over half-lives measured on one pool
	// only re-derives "decay hurts old material" — which is its definition,
	// not evidence. Bucketing by this lets the same run answer the question
	// that actually decides a default: is there a bucket where decay helps?
	ageDays float64
}

// ageBucket labels a case for the per-bucket breakdown. Boundaries follow the
// half-life being questioned: inside one half-life, inside six, beyond.
func ageBucket(days float64) string {
	switch {
	case days <= 30:
		return "fresh(<=30d)"
	case days <= 180:
		return "mid(30-180d)"
	default:
		return "old(>180d)"
	}
}

func TestRecallEval(t *testing.T) {
	dbPath := os.Getenv("MCP_EVAL_MEMORY_DB")
	archive := os.Getenv("MCP_EVAL_TASK_ARCHIVE")
	baseURL := os.Getenv("LLAMACPP_BASE_URL")
	if dbPath == "" || archive == "" || baseURL == "" {
		t.Skip("set MCP_EVAL_MEMORY_DB (a copy!), MCP_EVAL_TASK_ARCHIVE and LLAMACPP_BASE_URL")
	}

	// The harness exists to predict production, so it has to score the way
	// production scores — and "has to" means taking the numbers from the same
	// place, not copying them.
	//
	// 🔴 This trap has now fired twice. The first version left age decay off
	// while the service ran it at 30 days; the fix hardcoded 30.0 here with a
	// comment claiming it followed config. When T121 moved the production
	// defaults (half-life 30 → 0, decay narrowed to `working`, centering on),
	// the harness kept the old literals and reported Hit@5 0.0232 for a
	// configuration the service does not have. A copied default is a copy that
	// silently stops matching; only the load does not.
	defaults, cfgErr := config.LoadFromEnv()
	if cfgErr != nil {
		t.Fatalf("load production defaults: %v", cfgErr)
	}

	// The encoder label is part of that same configuration, and the sharpest
	// part: it goes into the derived model id the bank's records are compared
	// against. Held as a literal here it survived the Granite migration and
	// mismatched every record — see assertEncoderMatchesBank.
	embCfg := defaults.EmbedderConfig()
	embCfg.LlamaCPPBaseURL = baseURL
	emb, err := embedder.New(embCfg, zap.NewNop())
	if err != nil {
		t.Fatalf("embedder: %v", err)
	}

	store, err := NewStore(dbPath, embedder.AsService(emb), zap.NewNop())
	if err != nil {
		t.Fatalf("open store copy: %v", err)
	}
	defer func() { _ = store.Close() }()

	centered := defaults.RecallCentered
	if v := envOr("MCP_EVAL_CENTERED", ""); v != "" {
		centered = v == "1"
	}
	store.SetRecallCentered(centered)

	halfLife := defaults.Sediment.RecallHalfLifeDays
	if v := envOr("MCP_EVAL_HALFLIFE_DAYS", ""); v != "" {
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil {
			t.Fatalf("MCP_EVAL_HALFLIFE_DAYS=%q: %v", v, err)
		}
		halfLife = parsed
	}
	store.SetRecallHalfLife(halfLife)

	// T121 sub-hypothesis: events and working state age on a calendar, a
	// pattern or a fact does not. Empty means every type decays.
	decaySpec := envOr("MCP_EVAL_DECAY_TYPES", strings.Join(defaults.Sediment.RecallDecayTypes, ","))
	var decayTypes []Type
	for _, part := range strings.Split(decaySpec, ",") {
		if part = strings.TrimSpace(part); part != "" {
			decayTypes = append(decayTypes, Type(part))
		}
	}
	store.SetRecallDecayTypes(decayTypes)

	assertEncoderMatchesBank(t, store, emb)

	cases := buildRecallCases(t, store, archive)
	if len(cases) == 0 {
		t.Fatal("no cases: does the bank's `context` match the archive's directory names?")
	}

	// Hit@k and MRR are scored on the first k, as they always were; the recall
	// itself reaches depth so that a miss can say where the expected record
	// went (T144): just past the cut is an ordering problem a reranker could
	// fix, absent from the candidates is a recall problem it cannot. Recall
	// keeps a top-limit heap over the same scores, so a deeper limit does not
	// reorder the first k.
	const k = 5
	const depth = 50
	hits, mrrSum, misses := 0, 0.0, 0
	deepHits := map[int]int{10: 0, 20: 0, depth: 0}
	missRanks := map[string]int{}
	type bucket struct{ n, hits int }
	buckets := map[string]*bucket{}
	for _, c := range cases {
		results, err := store.Recall(context.Background(), c.question, Filters{}, depth)
		if err != nil {
			t.Fatalf("recall %s: %v", c.slug, err)
		}
		rank := -1
		for i, r := range results {
			if r == nil || r.Memory == nil {
				continue
			}
			if _, ok := c.expected[r.Memory.ID]; ok {
				rank = i
				break
			}
		}
		b := buckets[ageBucket(c.ageDays)]
		if b == nil {
			b = &bucket{}
			buckets[ageBucket(c.ageDays)] = b
		}
		b.n++
		for cut := range deepHits {
			if rank >= 0 && rank < cut {
				deepHits[cut]++
			}
		}
		if rank >= 0 && rank < k {
			b.hits++
			hits++
			mrrSum += 1.0 / float64(rank+1)
			continue
		}
		misses++
		missRanks[missRankBucket(rank)]++
		if misses <= 5 {
			t.Logf("  MISS %s q=%.70q", c.slug, c.question)
		}
	}

	n := float64(len(cases))
	t.Logf("recall eval: Hit@%d=%.4f MRR=%.4f (N=%d, centered=%v, halflife=%.0fd, decays=%s)",
		k, float64(hits)/n, mrrSum/n, len(cases), centered, halfLife, decaySpecLabel(decaySpec))
	for _, name := range []string{"fresh(<=30d)", "mid(30-180d)", "old(>180d)"} {
		if b := buckets[name]; b != nil && b.n > 0 {
			t.Logf("  bucket %-13s n=%3d Hit@%d=%.4f", name, b.n, k, float64(b.hits)/float64(b.n))
		}
	}
	t.Logf("misses: %d of %d (%.1f%% headroom)", misses, len(cases), 100*float64(misses)/n)
	t.Logf("deeper: Hit@10=%.4f Hit@20=%.4f Hit@%d=%.4f",
		float64(deepHits[10])/n, float64(deepHits[20])/n, depth, float64(deepHits[depth])/n)
	for _, name := range []string{"6-10", "11-20", "21-50", "not in top 50"} {
		share := 0.0
		if misses > 0 {
			share = 100 * float64(missRanks[name]) / float64(misses)
		}
		t.Logf("  miss rank %-13s %3d (%.1f%% of misses)", name, missRanks[name], share)
	}
}

// missRankBucket places a Hit@5 miss by where the expected record did land.
// rank is zero-based, -1 when it is not among the 50 results at all.
func missRankBucket(rank int) string {
	switch {
	case rank < 0:
		return "not in top 50"
	case rank < 10:
		return "6-10"
	case rank < 20:
		return "11-20"
	default:
		return "21-50"
	}
}

// buildRecallCases pairs every task slug that is both a memory `context` and a
// directory in the archive. Queries come from the spec title, with the slug
// scrubbed — a query carrying its own label would be answered by the label.
func buildRecallCases(t *testing.T, store *Store, archive string) []recallCase {
	t.Helper()

	byContext := map[string]map[string]struct{}{}
	freshest := map[string]time.Time{}
	for _, m := range store.ListLightweight(Filters{}) {
		if m.Context == "" {
			continue
		}
		if byContext[m.Context] == nil {
			byContext[m.Context] = map[string]struct{}{}
		}
		byContext[m.Context][m.ID] = struct{}{}
		if m.CreatedAt.After(freshest[m.Context]) {
			freshest[m.Context] = m.CreatedAt
		}
	}
	now := time.Now()

	slugs := make([]string, 0, len(byContext))
	for slug := range byContext {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)

	titleRe := regexp.MustCompile(`(?m)^#\s+(.*)$`)
	fmRe := regexp.MustCompile(`(?s)\A---\n.*?\n---\n`)

	var cases []recallCase
	for _, slug := range slugs {
		ids := byContext[slug]
		if len(ids) < 3 {
			continue
		}
		spec, err := os.ReadFile(filepath.Join(archive, slug, "Spec.md"))
		if err != nil {
			continue
		}
		m := titleRe.FindStringSubmatch(fmRe.ReplaceAllString(string(spec), ""))
		if m == nil {
			continue
		}
		q := strings.TrimSpace(m[1])
		for _, prefix := range []string{"Specification:", "Спецификация:", "Spec:"} {
			q = strings.TrimSpace(strings.TrimPrefix(q, prefix))
		}
		for _, form := range []string{slug, strings.ToUpper(slug), strings.ReplaceAll(slug, "-", " ")} {
			q = strings.ReplaceAll(q, form, " ")
		}
		q = strings.Join(strings.Fields(q), " ")
		if len([]rune(q)) < 15 {
			continue
		}
		cases = append(cases, recallCase{
			slug:     slug,
			question: q,
			expected: ids,
			ageDays:  now.Sub(freshest[slug]).Hours() / 24,
		})
	}
	return cases
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// decaySpecLabel renders the decay-type set for the result line. An empty set
// means every type decays, and printing "" there is how a run gets misread.
func decaySpecLabel(spec string) string {
	if strings.TrimSpace(spec) == "" {
		return "all"
	}
	return spec
}

// assertEncoderMatchesBank refuses to run when the query encoder's model id is
// not the one the bank's vectors were built with.
//
// 🔴 Recall compares the model id per record before it compares vectors and
// falls back to text matching on a mismatch — a safety net for a half-migrated
// bank, and a silent one. Point the harness at a bank encoded by another model
// and every record takes that path: the run completes, prints a number, and
// that number describes text matching. Measured: right after the Granite
// migration the harness still carried the literal "embeddinggemma-300m" and
// reported Hit@5 0.0232, which read as a catastrophic regression and was
// nothing of the kind.
//
// The result of a measurement must be a number or an error, never a number
// about a different system.
func assertEncoderMatchesBank(t *testing.T, store *Store, emb *embedder.Embedder) {
	t.Helper()

	probe, err := emb.EmbedDetailed(context.Background(), "model probe")
	if err != nil {
		t.Fatalf("probe the encoder: %v", err)
	}

	counts := map[string]int{}
	for _, m := range store.ListLightweight(Filters{}) {
		full, err := store.Get(m.ID)
		if err != nil || full == nil || len(full.Embedding) == 0 {
			continue
		}
		counts[full.EmbeddingModel]++
	}
	if len(counts) == 0 {
		t.Fatal("no embedded records in the bank copy")
	}

	dominant, dominantN, total := "", 0, 0
	for model, n := range counts {
		total += n
		if n > dominantN {
			dominant, dominantN = model, n
		}
	}
	if dominant != probe.ModelID {
		t.Fatalf("encoder/bank model mismatch — every comparison would silently fall back to text matching.\n"+
			"  queries would use: %s\n"+
			"  bank holds:        %s (%d of %d records)\n"+
			"Set LLAMACPP_EMBEDDING_MODEL to the label the bank was written with, or re-embed the copy.",
			probe.ModelID, dominant, dominantN, total)
	}
	if dominantN < total {
		t.Logf("note: bank copy is mixed — %d of %d records on %s, the rest answer by text match",
			dominantN, total, dominant)
	}
}
