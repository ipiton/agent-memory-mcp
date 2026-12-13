//go:build corpus

// Corpus measurement for the similarity gate of the contradiction scanner
// (T182). scanSemanticConflicts admits a same-subject pair when the raw cosine
// is ≥ 0.75; the T76(a) scoping measured the raw cosine of same-context pairs
// at a median of 0.786, which puts the gate inside the noise of the very
// population it is meant to sort. This harness reports, on a copy of a bank,
// the raw and mean-centered cosine of three populations — pairs inside the
// scanner's subject groups, same-context pairs outside a group, random pairs —
// together with how many group pairs each gate admits and how many of those
// hasContradictionSignals then keeps. It measures; it asserts nothing.
//
// Run against a copy — never the live file, opening a store migrates it:
//
//	sqlite3 /opt/homebrew/var/agent-memory-mcp/memory-store/memories.db ".backup /tmp/snap.db"
//	go test -tags=corpus ./internal/steward/ -run TestContradictionGateCorpus -v \
//	    -timeout 40m -corpus-db /tmp/snap.db
//
// The whole-bank input enumerates every pair of every subject group, as the
// scanner does: on a 30k-record bank with one 18k-record group that is 172M
// pairs and about 20 minutes.
package steward

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"sort"
	"testing"

	"github.com/ipiton/agent-memory-mcp/internal/memory"
)

// gateVec is one record prepared for pair scoring: unit-length raw and
// mean-centered embeddings, so either cosine is a single dot product.
type gateVec struct {
	m        *memory.Memory
	raw, cen []float32
}

func gateDot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}

func gateUnit(v []float64) []float32 {
	var n float64
	for _, x := range v {
		n += x * x
	}
	n = math.Sqrt(n)
	out := make([]float32, len(v))
	if n == 0 {
		return out
	}
	for i, x := range v {
		out[i] = float32(x / n)
	}
	return out
}

// gateHist is a fixed-bin histogram over [-1, 1]; group-pair populations run
// to millions of pairs, so quantiles come from bins of 0.001 instead of a
// sorted slice.
type gateHist struct {
	bins       [2001]int64
	n          int64
	sum, sumSq float64
}

func (h *gateHist) add(x float64) {
	i := int(math.Round((x + 1) * 1000))
	if i < 0 {
		i = 0
	}
	if i > 2000 {
		i = 2000
	}
	h.bins[i]++
	h.n++
	h.sum += x
	h.sumSq += x * x
}

func (h *gateHist) quantile(q float64) float64 {
	target := int64(math.Ceil(q * float64(h.n)))
	var acc int64
	for i, c := range h.bins {
		acc += c
		if acc >= target && c > 0 {
			return float64(i)/1000 - 1
		}
	}
	return 1
}

func (h *gateHist) mean() float64 { return h.sum / float64(h.n) }
func (h *gateHist) sd() float64 {
	m := h.mean()
	return math.Sqrt(h.sumSq/float64(h.n) - m*m)
}

// above returns the share of the population at or above x.
func (h *gateHist) above(x float64) float64 {
	i := int(math.Ceil((x + 1) * 1000))
	if i < 0 {
		i = 0
	}
	var acc int64
	for j := i; j <= 2000; j++ {
		acc += h.bins[j]
	}
	return float64(acc) / float64(h.n)
}

func TestContradictionGateCorpus(t *testing.T) {
	if *corpusDB == "" {
		t.Skip("no -corpus-db given")
	}
	store, err := memory.NewStore(*corpusDB, nil, nil)
	if err != nil {
		t.Fatalf("open snapshot: %v", err)
	}
	defer func() { _ = store.Close() }()

	// The mean is taken the way the store takes it for Recall: over every
	// cached embedding, archived included, of the dominant dimension.
	everything := store.ListLightweight(memory.Filters{})
	dim := 0
	dims := map[int]int{}
	for _, m := range everything {
		if len(m.Embedding) > 0 {
			dims[len(m.Embedding)]++
		}
	}
	for d, n := range dims {
		if n > dims[dim] {
			dim = d
		}
	}
	if dim == 0 {
		t.Fatal("no embeddings in snapshot")
	}
	mean := make([]float64, dim)
	nMean := 0
	for _, m := range everything {
		if len(m.Embedding) != dim {
			continue
		}
		for i, x := range m.Embedding {
			mean[i] += float64(x)
		}
		nMean++
	}
	for i := range mean {
		mean[i] /= float64(nMean)
	}
	prep := func(m *memory.Memory) *gateVec {
		raw := make([]float64, dim)
		cen := make([]float64, dim)
		for i, x := range m.Embedding {
			raw[i] = float64(x)
			cen[i] = float64(x) - mean[i]
		}
		return &gateVec{m: m, raw: gateUnit(raw), cen: gateUnit(cen)}
	}

	// Two inputs. "scan" is exactly what a full steward_run sees: the 5000
	// most recently updated active records (loadActiveMemories). "active" is
	// the whole active bank — the population a context-scoped run draws from.
	scanInput, truncated, err := loadActiveMemories(context.Background(), store, "", "")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var activeInput []*memory.Memory
	for _, m := range everything {
		if !memory.IsArchivedMemory(m) {
			activeInput = append(activeInput, m)
		}
	}
	t.Logf("bank: %d records, %d with %d-dim embeddings (mean over these); active %d; scan input %d (truncated=%v)",
		len(everything), nMean, dim, len(activeInput), len(scanInput), truncated)

	vecByID := map[string]*gateVec{}
	for _, m := range everything {
		if len(m.Embedding) == dim {
			vecByID[m.ID] = prep(m)
		}
	}

	// A single context can swamp both inputs (a burst of thousands of
	// same-template session summaries); the third input drops the largest
	// context so the other groups are visible on their own.
	ctxCount := map[string]int{}
	for _, m := range activeInput {
		ctxCount[m.Context]++
	}
	largestCtx := ""
	for c, n := range ctxCount {
		if n > ctxCount[largestCtx] {
			largestCtx = c
		}
	}
	var restInput []*memory.Memory
	for _, m := range activeInput {
		if m.Context != largestCtx {
			restInput = append(restInput, m)
		}
	}
	t.Logf("largest active context holds %d of %d active records", ctxCount[largestCtx], len(activeInput))

	for _, run := range []struct {
		name  string
		input []*memory.Memory
	}{{"scan", scanInput}, {"active", activeInput}, {"active_without_largest_context", restInput}} {
		t.Run(run.name, func(t *testing.T) {
			measureGate(t, run.input, vecByID)
		})
	}

	// Pairs the scanner once put into the inbox and the owner resolved. They
	// were flagged under an older encoder, so their stored similarity is not
	// comparable; rescore them with today's embeddings.
	rows, err := store.DB().Query(`SELECT target_ids, COALESCE(resolution,'') FROM steward_inbox WHERE kind = 'contradiction_candidate'`)
	if err != nil {
		t.Fatalf("inbox: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var rawH, cenH gateHist
	byResolution := map[string]int{}
	missing := 0
	for rows.Next() {
		var ids, res string
		if err := rows.Scan(&ids, &res); err != nil {
			t.Fatalf("scan: %v", err)
		}
		var pair []string
		if json.Unmarshal([]byte(ids), &pair) != nil || len(pair) != 2 {
			missing++
			continue
		}
		a, b := vecByID[pair[0]], vecByID[pair[1]]
		if a == nil || b == nil {
			missing++
			continue
		}
		byResolution[res]++
		rawH.add(gateDot(a.raw, b.raw))
		cenH.add(gateDot(a.cen, b.cen))
	}
	if rawH.n > 0 {
		t.Logf("inbox contradiction pairs rescored: %d (resolutions %v), %d unrecoverable (record gone or no embedding)", rawH.n, byResolution, missing)
		t.Logf("  raw      median %.3f p10 %.3f p90 %.3f  ≥0.75 %.1f%%", rawH.quantile(.5), rawH.quantile(.1), rawH.quantile(.9), 100*rawH.above(.75))
		t.Logf("  centered median %.3f p10 %.3f p90 %.3f", cenH.quantile(.5), cenH.quantile(.1), cenH.quantile(.9))
	}

	// Labelled true pairs: a record closed with superseded_by and its
	// successor (T138's labelling). How many would the gate let through if
	// both were in front of it, and do they even share a subject group?
	var supRaw, supCen gateHist
	sameGroup, archivedOld := 0, 0
	for _, m := range everything {
		if m.SupersededBy == "" {
			continue
		}
		a, b := vecByID[m.ID], vecByID[m.SupersededBy]
		if a == nil || b == nil {
			continue
		}
		supRaw.add(gateDot(a.raw, b.raw))
		supCen.add(gateDot(a.cen, b.cen))
		if subjectKey(a.m) == subjectKey(b.m) {
			sameGroup++
		}
		if memory.IsArchivedMemory(a.m) {
			archivedOld++
		}
	}
	if supRaw.n > 0 {
		t.Logf("superseded_by pairs: %d; same subject group %d; old side archived (invisible to scanner) %d", supRaw.n, sameGroup, archivedOld)
		t.Logf("  raw      median %.3f p10 %.3f p90 %.3f  ≥0.75 %.1f%%", supRaw.quantile(.5), supRaw.quantile(.1), supRaw.quantile(.9), 100*supRaw.above(.75))
		t.Logf("  centered median %.3f p10 %.3f p90 %.3f", supCen.quantile(.5), supCen.quantile(.1), supCen.quantile(.9))
	}
}

func measureGate(t *testing.T, input []*memory.Memory, vecByID map[string]*gateVec) {
	// Subject groups, built the same way scanSemanticConflicts builds them.
	groups := map[string][]*gateVec{}
	byContext := map[string][]*gateVec{}
	var all []*gateVec
	for _, m := range input {
		v := vecByID[m.ID]
		if v == nil || len(m.Embedding) == 0 {
			continue
		}
		all = append(all, v)
		if key := subjectKey(m); key != "" {
			groups[key] = append(groups[key], v)
		}
		byContext[m.Context] = append(byContext[m.Context], v)
	}
	multi, largest := 0, 0
	for _, g := range groups {
		if len(g) >= 2 {
			multi++
		}
		if len(g) > largest {
			largest = len(g)
		}
	}

	rng := rand.New(rand.NewSource(182))
	const nullSamples = 50000

	// (b) same context, different subject group — the "same genre" noise.
	var ctxRaw, ctxCen gateHist
	var ctxKeys []string
	for c, vs := range byContext {
		if len(vs) >= 2 {
			ctxKeys = append(ctxKeys, c)
		}
	}
	sort.Strings(ctxKeys)
	// Weight contexts by their cross-group pair count so the sample reflects
	// pairs, not contexts, and a context that is one big group gets no weight.
	var cum []float64
	total := 0.0
	for _, c := range ctxKeys {
		sizes := map[string]float64{}
		for _, v := range byContext[c] {
			sizes[subjectKey(v.m)]++
		}
		n := float64(len(byContext[c]))
		cross := n * n
		for _, s := range sizes {
			cross -= s * s
		}
		total += cross / 2
		cum = append(cum, total)
	}
	for tries := 0; ctxRaw.n < nullSamples && tries < nullSamples*500 && total > 0; tries++ {
		r := rng.Float64() * total
		ci := sort.SearchFloat64s(cum, r)
		vs := byContext[ctxKeys[ci]]
		a, b := vs[rng.Intn(len(vs))], vs[rng.Intn(len(vs))]
		if a == b || subjectKey(a.m) == subjectKey(b.m) {
			continue
		}
		ctxRaw.add(gateDot(a.raw, b.raw))
		ctxCen.add(gateDot(a.cen, b.cen))
	}

	// (c) random pairs from different contexts.
	var rndRaw, rndCen gateHist
	for tries := 0; rndRaw.n < nullSamples && tries < nullSamples*50; tries++ {
		a, b := all[rng.Intn(len(all))], all[rng.Intn(len(all))]
		if a == b || a.m.Context == b.m.Context {
			continue
		}
		rndRaw.add(gateDot(a.raw, b.raw))
		rndCen.add(gateDot(a.cen, b.cen))
	}

	// Data-derived gates: the same-context-outside-group population is the
	// null ("same template, different subject"); a group pair has to stand
	// z standard deviations above its mean.
	type gate struct {
		name string
		cen  bool
		thr  float64
	}
	gates := []gate{
		{"raw ≥ 0.75 (prod)", false, 0.75},
		{"raw z≥2 vs ctx", false, ctxRaw.mean() + 2*ctxRaw.sd()},
		{"raw z≥3 vs ctx", false, ctxRaw.mean() + 3*ctxRaw.sd()},
		{"centered z≥2 vs ctx", true, ctxCen.mean() + 2*ctxCen.sd()},
		{"centered z≥3 vs ctx", true, ctxCen.mean() + 3*ctxCen.sd()},
		{"centered z≥3 vs random", true, rndCen.mean() + 3*rndCen.sd()},
		{"no gate", false, -2},
	}
	pass := make([]int64, len(gates))
	cand := make([]int64, len(gates))
	capped := make([]int64, len(gates))

	// (a) every pair the scanner iterates. maxPairsPerGroup caps only pairs
	// that are flagged, so the scanner visits all n(n-1)/2 pairs of a group.
	var grpRaw, grpCen, sigRaw, sigCen gateHist
	var groupPairs, signalPairs int64
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		perGroup := make([]int64, len(gates))
		for i := 0; i < len(g); i++ {
			for j := i + 1; j < len(g); j++ {
				a, b := g[i], g[j]
				r := gateDot(a.raw, b.raw)
				c := gateDot(a.cen, b.cen)
				grpRaw.add(r)
				grpCen.add(c)
				groupPairs++
				sig := hasContradictionSignals(a.m, b.m)
				if sig {
					signalPairs++
					sigRaw.add(r)
					sigCen.add(c)
				}
				for k, gt := range gates {
					s := r
					if gt.cen {
						s = c
					}
					if s < gt.thr {
						continue
					}
					pass[k]++
					if sig {
						cand[k]++
						perGroup[k]++
					}
				}
			}
		}
		for k := range gates {
			capped[k] += min(perGroup[k], 50)
		}
	}

	t.Logf("input: %d records with embeddings, %d subject groups (%d with ≥2, largest %d), %d contexts", len(all), len(groups), multi, largest, len(byContext))
	t.Logf("%-30s %10s %8s %8s %8s %8s %8s %8s %8s", "population", "pairs", "median", "p10", "p90", "p99", "mean", "sd", "≥0.75")
	row := func(name string, h *gateHist) {
		if h.n == 0 {
			t.Logf("%-30s %10d", name, 0)
			return
		}
		t.Logf("%-30s %10d %8.3f %8.3f %8.3f %8.3f %8.3f %8.3f %7.1f%%", name, h.n,
			h.quantile(.5), h.quantile(.1), h.quantile(.9), h.quantile(.99), h.mean(), h.sd(), 100*h.above(.75))
	}
	row("(a) subject group, raw", &grpRaw)
	row("(a) subject group, centered", &grpCen)
	row("(a+sig) signal pairs, raw", &sigRaw)
	row("(a+sig) signal pairs, centered", &sigCen)
	row("(b) same ctx, other group, raw", &ctxRaw)
	row("(b) same ctx, other grp, cen", &ctxCen)
	row("(c) random, raw", &rndRaw)
	row("(c) random, centered", &rndCen)

	t.Logf("group pairs %d; hasContradictionSignals true on %d of them regardless of similarity", groupPairs, signalPairs)
	t.Logf("%-24s %8s %12s %8s %12s %12s", "gate", "thr", "pass", "pass%", "candidates", "after cap50")
	for k, gt := range gates {
		t.Logf("%-24s %8.3f %12d %7.2f%% %12d %12d", gt.name, gt.thr, pass[k], 100*float64(pass[k])/float64(max(groupPairs, 1)), cand[k], capped[k])
	}

	// Baseline check: the production scanner on the same input must report
	// what the "prod" row computes after dedup and cap.
	res := &ScanResult{}
	scanSemanticConflicts(input, DefaultPolicy(), res)
	t.Logf("scanSemanticConflicts on this input: %d findings", len(res.Actions))
}
