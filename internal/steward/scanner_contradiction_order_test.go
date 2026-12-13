package steward

import (
	"fmt"
	"math/rand"
	"reflect"
	"testing"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/memory"
	"github.com/ipiton/agent-memory-mcp/internal/scoring"
)

// scanSemanticConflictsCosineFirst is the pre-T192 loop body (cosine gate,
// then signals), kept verbatim as the reference the reordered scanner must
// reproduce exactly.
func scanSemanticConflictsCosineFirst(memories []*memory.Memory, _ Policy, result *ScanResult) {
	const (
		similarityThreshold = 0.75
		maxPairsPerGroup    = 50
	)
	type subjectGroup struct {
		members []*memory.Memory
	}
	groups := make(map[string]*subjectGroup)
	for _, m := range memories {
		if len(m.Embedding) == 0 {
			continue
		}
		key := subjectKey(m)
		if key == "" {
			continue
		}
		g, ok := groups[key]
		if !ok {
			g = &subjectGroup{}
			groups[key] = g
		}
		g.members = append(g.members, m)
	}
	seen := make(map[string]struct{})
	for _, g := range groups {
		if len(g.members) < 2 {
			continue
		}
		pairs := 0
		for i := 0; i < len(g.members) && pairs < maxPairsPerGroup; i++ {
			for j := i + 1; j < len(g.members) && pairs < maxPairsPerGroup; j++ {
				a, b := g.members[i], g.members[j]
				sim := scoring.CosineSimilarity(a.Embedding, b.Embedding)
				if sim < similarityThreshold {
					continue
				}
				if !hasContradictionSignals(a, b) {
					continue
				}
				pairKey := a.ID + "|" + b.ID
				if a.ID > b.ID {
					pairKey = b.ID + "|" + a.ID
				}
				if _, exists := seen[pairKey]; exists {
					continue
				}
				seen[pairKey] = struct{}{}
				pairs++
				titleA := displayTitle(a, 40)
				titleB := displayTitle(b, 40)
				result.Actions = append(result.Actions, Action{
					Kind:      ActionFlagContradiction,
					Handling:  HandlingReviewRequired,
					State:     StatePlanned,
					TargetIDs: []string{a.ID, b.ID},
					Title:     fmt.Sprintf("Contradiction: %s vs %s", titleA, titleB),
					Rationale: fmt.Sprintf("Semantically similar (%.2f) but conflicting signals detected", sim),
					Evidence: []string{
						fmt.Sprintf("similarity=%.3f", sim),
						fmt.Sprintf("lifecycle_a=%s, lifecycle_b=%s", memory.LifecycleStatusOf(a), memory.LifecycleStatusOf(b)),
					},
					Confidence: contradictionConfidence(sim),
				})
			}
		}
	}
}

// syntheticConflictCorpus builds `groups` subject groups of `size` members.
// Embeddings are a per-group base plus noise of varying scale, so cosine lands
// on both sides of 0.75; lifecycle, SupersededBy/Replaces, validity windows and
// terminal/procedural titles are mixed so every signal and suppression fires.
// A few IDs repeat inside a group to exercise the seen-pair dedup.
func syntheticConflictCorpus(seed int64, groups, size int) []*memory.Memory {
	r := rand.New(rand.NewSource(seed))
	const dim = 16
	statuses := []string{"", "", "active", "outdated", "superseded", "draft", "canonical"}
	titles := []string{"Fact %d", "Task complete: t%d", "Session close / t%d", "Pattern: p%d", "Task started: t%d", "Strategy review %d"}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var out []*memory.Memory
	for g := 0; g < groups; g++ {
		center := make([]float32, dim)
		for k := range center {
			center[k] = float32(r.NormFloat64())
		}
		ctx := fmt.Sprintf("ctx-%d", g)
		for i := 0; i < size; i++ {
			noise := r.Float64() * 1.5
			emb := make([]float32, dim)
			for k := range emb {
				emb[k] = center[k] + float32(r.NormFloat64()*noise)
			}
			id := fmt.Sprintf("g%d-m%d", g, i)
			if i > 0 && r.Intn(15) == 0 {
				id = fmt.Sprintf("g%d-m%d", g, r.Intn(i)) // duplicate ID
			}
			m := &memory.Memory{
				ID:        id,
				Title:     fmt.Sprintf(titles[r.Intn(len(titles))], r.Intn(5)),
				Type:      memory.TypeSemantic,
				Context:   ctx,
				Embedding: emb,
			}
			if s := statuses[r.Intn(len(statuses))]; s != "" {
				m.Metadata = map[string]string{"lifecycle_status": s}
			}
			if r.Intn(10) == 0 {
				m.SupersededBy = fmt.Sprintf("g%d-m%d", g, r.Intn(size))
			}
			if r.Intn(10) == 0 {
				m.Replaces = fmt.Sprintf("g%d-m%d", g, r.Intn(size))
			}
			if r.Intn(4) == 0 {
				from := base.Add(time.Duration(r.Intn(100)) * 24 * time.Hour)
				m.ValidFrom = &from
				if r.Intn(2) == 0 {
					until := from.Add(time.Duration(1+r.Intn(60)) * 24 * time.Hour)
					m.ValidUntil = &until
				}
			}
			out = append(out, m)
		}
	}
	return out
}

// byGroup splits actions by the subject key of their first target, keeping
// order within the group. Cross-group order follows Go map iteration and is
// random in both implementations, so only the per-group sequence is compared.
func byGroup(actions []Action, idx map[string]*memory.Memory) map[string][]Action {
	out := make(map[string][]Action)
	for _, a := range actions {
		k := subjectKey(idx[a.TargetIDs[0]])
		out[k] = append(out[k], a)
	}
	return out
}

// TestScanSemanticConflicts_SignalsFirstEquivalent pins T192(2): checking
// signals before cosine yields the same findings, fields, per-group order and
// maxPairsPerGroup cut-off as the original cosine-first order.
func TestScanSemanticConflicts_SignalsFirstEquivalent(t *testing.T) {
	cases := []struct {
		name         string
		groups, size int
	}{
		{"small groups", 20, 8},
		{"limit hit", 4, 120}, // >50 qualifying pairs per group
		{"single big group", 1, 200},
	}
	hitLimit := false
	for _, tc := range cases {
		for seed := int64(1); seed <= 5; seed++ {
			mems := syntheticConflictCorpus(seed, tc.groups, tc.size)
			idx := make(map[string]*memory.Memory, len(mems))
			for _, m := range mems {
				idx[m.ID] = m
			}
			oldRes, newRes := &ScanResult{}, &ScanResult{}
			scanSemanticConflictsCosineFirst(mems, DefaultPolicy(), oldRes)
			scanSemanticConflicts(mems, DefaultPolicy(), newRes)

			if len(oldRes.Actions) == 0 {
				t.Fatalf("%s seed %d: corpus produced no findings, test is vacuous", tc.name, seed)
			}
			if len(oldRes.Actions) != len(newRes.Actions) {
				t.Fatalf("%s seed %d: %d findings before, %d after", tc.name, seed, len(oldRes.Actions), len(newRes.Actions))
			}
			if tc.groups == 1 && !reflect.DeepEqual(oldRes.Actions, newRes.Actions) {
				t.Fatalf("%s seed %d: findings differ in content or order", tc.name, seed)
			}
			og, ng := byGroup(oldRes.Actions, idx), byGroup(newRes.Actions, idx)
			if !reflect.DeepEqual(og, ng) {
				t.Fatalf("%s seed %d: per-group findings differ", tc.name, seed)
			}
			for _, acts := range og {
				if len(acts) == 50 {
					hitLimit = true
				}
			}
		}
	}
	if !hitLimit {
		t.Fatal("no group reached maxPairsPerGroup; limit semantics not exercised")
	}
}

// BenchmarkScanSemanticConflicts compares the cosine-first reference with the
// signals-first scanner on one synthetic corpus (768-dim, like granite). As on
// the live bank (T182), no pair carries a signal, so every pair is visited.
func BenchmarkScanSemanticConflicts(b *testing.B) {
	mems := syntheticConflictCorpus(1, 20, 150)
	for _, m := range mems {
		m.Metadata, m.SupersededBy, m.Replaces, m.ValidFrom, m.ValidUntil = nil, "", "", nil, nil
		// Widen to a realistic embedding size; cosine cost scales with it.
		emb := make([]float32, 768)
		for k := range emb {
			emb[k] = m.Embedding[k%len(m.Embedding)]
		}
		m.Embedding = emb
	}
	b.Run("cosine_first", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			scanSemanticConflictsCosineFirst(mems, DefaultPolicy(), &ScanResult{})
		}
	})
	b.Run("signals_first", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			scanSemanticConflicts(mems, DefaultPolicy(), &ScanResult{})
		}
	})
}
