package steward

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/hooks"
	"github.com/ipiton/agent-memory-mcp/internal/memory"
)

// dupGroupConfidence is the fixed detection confidence assigned to subject-key
// duplicate groups. It is the single source of truth shared by the emitted
// Action and the auto-merge gate (a group auto-merges only when the policy's
// min-confidence is at or below this value).
const dupGroupConfidence = 0.75

// maxScanMemories is the safety limit for the number of memories loaded into RAM
// during a single scan pass. Prevents OOM on large knowledge bases.
const maxScanMemories = 5000

// loadActiveMemories loads non-archived memories filtered by context and service.
// Returns at most maxScanMemories entries; if truncated, the boolean is true.
//
// Round 3 T52: uses ListLightweight (cache-only) instead of Store.List —
// the latter does a full-corpus getBatch SQL roundtrip that dominated
// `steward run` perf (~24× regression after T48-T50 widened the row
// shape). The replaces/observed_at fields ListLightweight skips are not
// read by any scanner.
//
// Takes storeAPI (Round 3 M24) so tests can inject fakes.
func loadActiveMemories(ctx context.Context, store storeAPI, memContext, service string) ([]*memory.Memory, bool, error) {
	memories := store.ListLightweight(memory.Filters{Context: memContext})
	var active []*memory.Memory
	for _, m := range memories {
		if memory.IsArchivedMemory(m) {
			continue
		}
		if service != "" && memory.MemoryService(m) != service {
			continue
		}
		active = append(active, m)
		if len(active) >= maxScanMemories {
			return active, true, nil
		}
	}
	return active, false, nil
}

// ScanResult collects actions from all scanners in a single run.
type ScanResult struct {
	Scanned         int
	Actions         []Action
	Errors          []RunError
	CanonicalHealth *CanonicalHealth
}

// RunScanners executes the requested scans and returns combined results.
// Takes storeAPI (Round 3 M24) so tests can inject fakes.
func RunScanners(ctx context.Context, store storeAPI, policy Policy, scope RunScope, memContext, service string) *ScanResult {
	result := &ScanResult{}

	active, truncated, err := loadActiveMemories(ctx, store, memContext, service)
	if err != nil {
		result.Errors = append(result.Errors, RunError{Phase: "list", Message: fmt.Sprintf("failed to list memories: %v", err)})
		return result
	}
	if truncated {
		result.Errors = append(result.Errors, RunError{
			Phase:   "list",
			Message: fmt.Sprintf("scan truncated at %d memories; results may be incomplete — consider narrowing context/service filters", maxScanMemories),
		})
	}
	result.Scanned = len(active)

	now := time.Now().UTC()

	switch scope {
	case ScopeFull:
		scanDuplicates(active, policy, result)
		scanConflicts(active, result)
		scanStale(active, policy, now, result)
		scanExpiredWorking(active, policy, now, result)
		scanCanonicalCandidates(active, policy, result)
	case ScopeDuplicates:
		scanDuplicates(active, policy, result)
	case ScopeConflicts:
		scanConflicts(active, result)
	case ScopeStale:
		scanStale(active, policy, now, result)
	case ScopeWorkingTTL:
		scanExpiredWorking(active, policy, now, result)
	case ScopeCanonical:
		scanCanonicalCandidates(active, policy, result)
		result.CanonicalHealth = scanCanonicalHealth(active, policy, now)
	}

	// Include canonical health for full scan as well.
	if scope == ScopeFull {
		result.CanonicalHealth = scanCanonicalHealth(active, policy, now)
	}

	return result
}

// scanDuplicates finds groups of memories with the same subject that are likely duplicates.
func scanDuplicates(memories []*memory.Memory, policy Policy, result *ScanResult) {
	type group struct {
		key     string
		members []*memory.Memory
	}

	groups := make(map[string]*group)
	for _, m := range memories {
		key := groupKey(m)
		if key == "" {
			continue
		}
		g, ok := groups[key]
		if !ok {
			g = &group{key: key}
			groups[key] = g
		}
		g.members = append(g.members, m)
	}

	for _, g := range groups {
		if len(g.members) < 2 {
			continue
		}

		// The merge keeps TargetIDs[0], so a member that contains all the others
		// goes first: session-close records accumulate, and the newest one holds
		// every earlier one verbatim.
		members := g.members
		if c := containerIndex(members); c > 0 {
			members = append([]*memory.Memory{members[c]}, append(append([]*memory.Memory{}, members[:c]...), members[c+1:]...)...)
		}

		ids := make([]string, len(members))
		for i, m := range members {
			ids[i] = m.ID
		}

		title := displayTitle(members[0], 60)

		handling := HandlingReviewRequired
		evidence := []string{fmt.Sprintf("group_size=%d", len(members))}
		if proof, ok := shouldAutoMergeGroup(members, policy); ok {
			handling = HandlingSafeAutoApply
			evidence = append(evidence, proof)
		}

		result.Actions = append(result.Actions, Action{
			Kind:       ActionMergeDuplicates,
			Handling:   handling,
			State:      StatePlanned,
			TargetIDs:  ids,
			Title:      fmt.Sprintf("Duplicate group: %s (%d entries)", title, len(g.members)),
			Rationale:  fmt.Sprintf("Memories share the same entity/service/context/subject key: %s", g.key),
			Evidence:   evidence,
			Confidence: dupGroupConfidence,
		})
	}
}

// shouldAutoMergeGroup reports whether a subject-key duplicate group is safe to
// auto-merge (T69), returning the minimum primary-vs-duplicate content
// similarity observed. A group qualifies only when:
//   - the policy opts in via AutoMergeDuplicateMinConfidence (<=0 disables it,
//     which is also the safe default for policies persisted before this field)
//     and that threshold is at or below the group's detection confidence;
//   - no member is canonical (canonical knowledge is never auto-archived);
//   - every non-primary member is either contained in the primary verbatim
//     (memory.ContentContains — the merge then leaves the primary's text as it
//     is) or textually near-identical to it (Jaccard >= the content-similarity
//     threshold), so merging archives no unique content.
//
// Containment is checked first because Jaccard misses it: a short record inside
// a long one shares few of the long one's words. Measured on the Sema bank
// 2026-11-06: 21 of 25 sampled duplicate groups were containment, and Jaccard
// let none of them through.
//
// The returned proof names which test admitted the group, for the evidence.
func shouldAutoMergeGroup(members []*memory.Memory, policy Policy) (string, bool) {
	minConf := policy.AutoMergeDuplicateMinConfidence
	if minConf <= 0 || dupGroupConfidence < minConf {
		return "", false
	}
	for _, m := range members {
		if memory.IsCanonicalMemory(m) {
			return "", false
		}
	}
	threshold := policy.EffectiveAutoMergeContentSimilarity()
	primary := members[0]
	minSim := 1.0
	contained := 0
	for _, m := range members[1:] {
		if memory.ContentContains(primary.Content, m.Content) {
			contained++
			continue
		}
		sim := hooks.JaccardSimilarity(primary.Content, m.Content)
		if sim < minSim {
			minSim = sim
		}
		if sim < threshold {
			return "", false
		}
	}
	if contained == len(members)-1 {
		return "contained_in_primary=all", true
	}
	return fmt.Sprintf("min_content_similarity=%.2f contained_in_primary=%d", minSim, contained), true
}

// containerIndex returns the index of a member whose content contains every
// other member's, or -1. The longest member is the only candidate: a text
// cannot contain a longer one.
func containerIndex(members []*memory.Memory) int {
	best := 0
	for i, m := range members {
		if len(m.Content) > len(members[best].Content) {
			best = i
		}
	}
	for i, m := range members {
		if i != best && !memory.ContentContains(members[best].Content, m.Content) {
			return -1
		}
	}
	return best
}

// scanConflicts finds memories with conflicting statuses or multiple canonical entries.
//
// T192 removed the other detector, scanSemanticConflicts, which compared pairs
// of similar records. Its signals (one side outdated or superseded, explicit
// supersession links) describe pairs that are already resolved, and resolving a
// pair archives the old side, which loadActiveMemories drops: 0 findings over
// 172 million pairs of a live bank. Similarity cannot replace the signals:
// labelled supersessions and rejected false positives have the same cosines.
func scanConflicts(memories []*memory.Memory, result *ScanResult) {
	type groupInfo struct {
		members        []*memory.Memory
		statuses       map[string]struct{}
		canonicalCount int
	}

	groups := make(map[string]*groupInfo)
	for _, m := range memories {
		key := groupKey(m)
		if key == "" {
			continue
		}
		g, ok := groups[key]
		if !ok {
			g = &groupInfo{statuses: make(map[string]struct{})}
			groups[key] = g
		}
		g.members = append(g.members, m)
		if s := metadataStatus(m); s != "" {
			g.statuses[s] = struct{}{}
		}
		if memory.IsCanonicalMemory(m) {
			g.canonicalCount++
		}
	}

	for key, g := range groups {
		if len(g.members) < 2 {
			continue
		}

		var reason string
		var kind ActionKind
		switch {
		case g.canonicalCount > 1:
			reason = "multiple canonical entries for the same subject"
			kind = ActionFlagConflict
		case len(g.statuses) > 1:
			reason = "conflicting lifecycle statuses within the same group"
			kind = ActionFlagConflict
		default:
			continue
		}

		ids := make([]string, len(g.members))
		for i, m := range g.members {
			ids[i] = m.ID
		}

		title := displayTitle(g.members[0], 60)

		result.Actions = append(result.Actions, Action{
			Kind:       kind,
			Handling:   HandlingReviewRequired,
			State:      StatePlanned,
			TargetIDs:  ids,
			Title:      fmt.Sprintf("Conflict: %s", title),
			Rationale:  fmt.Sprintf("%s (group key: %s)", reason, key),
			Evidence:   []string{fmt.Sprintf("canonical_count=%d, status_count=%d", g.canonicalCount, len(g.statuses))},
			Confidence: 0.80,
		})
	}
}

// scanStale finds memories that haven't been verified within the configured stale threshold.
func scanStale(memories []*memory.Memory, policy Policy, now time.Time, result *ScanResult) {
	if policy.StaleDays <= 0 {
		return
	}
	threshold := now.AddDate(0, 0, -policy.StaleDays)

	for _, m := range memories {
		// An episodic record says what happened on a date; age does not make it
		// false, and re-verifying it has nothing to check against. Flagging by age
		// filled the inbox with them: 16 of 16 sampled stale episodic items on the
		// Sema bank (2026-11-06) were finished tasks and incidents.
		if m.Type == memory.TypeEpisodic {
			continue
		}
		verified := memory.LastVerifiedAt(m)
		if verified.After(threshold) {
			continue
		}

		handling := HandlingReviewRequired
		if policy.AutoMarkStaleBeyondDays > 0 {
			staleSince := now.Sub(verified)
			autoThreshold := time.Duration(policy.AutoMarkStaleBeyondDays) * 24 * time.Hour
			// T72: auto-mark only low-importance, non-canonical entries. Marking
			// stale is reversible (a lifecycle flag), but high-importance or
			// canonical knowledge always goes to review — auto-staling live signal
			// unattended would hide it. Everything else past the threshold is safe
			// to apply so an un-maintained store self-cleans instead of piling up.
			if staleSince >= autoThreshold &&
				m.Importance < policy.EffectiveAutoMarkStaleImportanceCutoff() &&
				!memory.IsCanonicalMemory(m) {
				handling = HandlingSafeAutoApply
			}
		}

		title := displayTitle(m, 60)

		daysSince := int(now.Sub(verified).Hours() / 24)
		result.Actions = append(result.Actions, Action{
			Kind:       ActionMarkStale,
			Handling:   handling,
			State:      StatePlanned,
			TargetIDs:  []string{m.ID},
			Title:      fmt.Sprintf("Stale: %s", title),
			Rationale:  fmt.Sprintf("Last verified %d days ago (threshold: %d days)", daysSince, policy.StaleDays),
			Evidence:   []string{fmt.Sprintf("last_verified=%s", verified.Format(time.DateOnly))},
			Confidence: 0.70,
		})
	}
}

// scanExpiredWorking finds working-memory entries older than the configured TTL.
// Working memory is short-lived by design (transient task state, session-extracted
// noise) — entries past TTL get auto-deleted unless they exceed the importance
// cutoff or look like canonical promotion candidates, in which case they go to
// review queue.
func scanExpiredWorking(memories []*memory.Memory, policy Policy, now time.Time, result *ScanResult) {
	ttlDays := policy.EffectiveWorkingTTLDays()
	if ttlDays <= 0 {
		return
	}
	threshold := now.AddDate(0, 0, -ttlDays)
	cutoff := policy.EffectiveWorkingDeleteImportanceCutoff()

	// Recently verified entries (within 7 days) get a grace period — somebody
	// touched them, they're still relevant working state.
	graceThreshold := now.AddDate(0, 0, -7)

	for _, m := range memories {
		if m.Type != memory.TypeWorking {
			continue
		}

		// Use Updated as the recency anchor; falls back to verified.
		anchor := m.UpdatedAt
		if anchor.IsZero() {
			anchor = memory.LastVerifiedAt(m)
		}
		if anchor.After(threshold) {
			continue
		}
		if memory.LastVerifiedAt(m).After(graceThreshold) {
			continue
		}

		// Decide handling based on importance.
		// - Below cutoff → safe_auto_apply (delete the noise)
		// - At or above cutoff → review_required (could be promotion candidate)
		// - Canonical → review_required (T72 safety net; canonical is never noise,
		//   even if it somehow carries the working type).
		handling := HandlingSafeAutoApply
		if m.Importance >= cutoff || memory.IsCanonicalMemory(m) {
			handling = HandlingReviewRequired
		}
		// AutoDelete kill-switch (T104): when disabled, the action is not
		// produced at all.
		//
		// It used to reroute the entry to review instead. That reads as caution
		// but is worse than either alternative: the operator asked for this work
		// NOT to happen, and got an unbounded queue of it — 409 items on the
		// 2026-08-12 scan, none of which the inbox can actually carry out,
		// leaving `suppress` (a lie: it is not a false positive) or `defer` as
		// the only ways out. A switch that is off must revoke the right to act,
		// not hide the button and file a ticket.
		if !policy.AutoDeleteExpiredWorking {
			continue
		}

		title := displayTitle(m, 60)
		daysSince := int(now.Sub(anchor).Hours() / 24)

		result.Actions = append(result.Actions, Action{
			Kind:      ActionDeleteExpiredWorking,
			Handling:  handling,
			State:     StatePlanned,
			TargetIDs: []string{m.ID},
			Title:     fmt.Sprintf("Expired working: %s", title),
			Rationale: fmt.Sprintf("Working entry idle %d days (TTL: %d days, importance: %.2f)", daysSince, ttlDays, m.Importance),
			Evidence: []string{
				fmt.Sprintf("anchor=%s", anchor.Format(time.DateOnly)),
				fmt.Sprintf("importance=%.2f", m.Importance),
			},
			Confidence: 0.75,
		})
	}
}

// scanCanonicalCandidates finds memories that could be promoted to canonical.
func scanCanonicalCandidates(memories []*memory.Memory, policy Policy, result *ScanResult) {
	// Gather existing canonical subjects to avoid promoting duplicates.
	canonicalSubjects := make(map[string]struct{})
	for _, m := range memories {
		if memory.IsCanonicalMemory(m) {
			canonicalSubjects[subjectKey(m)] = struct{}{}
		}
	}

	for _, m := range memories {
		if memory.IsCanonicalMemory(m) {
			continue
		}
		if memory.RequiresReview(m) {
			continue
		}
		if m.Importance < policy.CanonicalMinConfidence {
			continue
		}

		// Skip if there's already a canonical entry for this subject.
		if _, exists := canonicalSubjects[subjectKey(m)]; exists {
			continue
		}

		// Must be a recognized engineering type.
		entity := memory.EngineeringTypeOf(m)
		if entity == "" {
			continue
		}

		// Must be active lifecycle.
		lifecycle := memory.LifecycleStatusOf(m)
		if lifecycle != memory.LifecycleActive && lifecycle != memory.LifecycleDraft {
			continue
		}

		title := displayTitle(m, 60)

		result.Actions = append(result.Actions, Action{
			Kind:       ActionPromoteCanonical,
			Handling:   HandlingReviewRequired,
			State:      StatePlanned,
			TargetIDs:  []string{m.ID},
			Title:      fmt.Sprintf("Promote: %s", title),
			Rationale:  fmt.Sprintf("High-importance %s (%.2f) with active lifecycle, no existing canonical", entity, m.Importance),
			Evidence:   []string{fmt.Sprintf("entity=%s, importance=%.2f, lifecycle=%s", entity, m.Importance, lifecycle)},
			Confidence: 0.65,
		})
	}
}

// scanCanonicalHealth produces a health summary of all canonical entries.
func scanCanonicalHealth(memories []*memory.Memory, policy Policy, now time.Time) *CanonicalHealth {
	health := &CanonicalHealth{}

	staleDays := policy.EffectiveStaleDays()
	staleThreshold := now.AddDate(0, 0, -staleDays*2) // 2x stale for canonical

	// Track canonical subjects for conflict detection.
	subjectCounts := make(map[string]int)

	for _, m := range memories {
		if !memory.IsCanonicalMemory(m) {
			continue
		}
		health.Total++

		title := displayTitle(m, 60)

		verified := memory.LastVerifiedAt(m)
		vStatus := verificationStatusOf(m)

		// Stale canonical.
		if verified.Before(staleThreshold) {
			health.Stale++
			health.Issues = append(health.Issues, CanonicalIssue{
				MemoryID: m.ID,
				Title:    title,
				Issue:    fmt.Sprintf("Not verified in %d days (threshold: %d)", int(now.Sub(verified).Hours()/24), staleDays*2),
				Urgency:  "high",
			})
		}

		// Unverified canonical.
		if vStatus == StatusUnverified {
			health.Unverified++
			health.Issues = append(health.Issues, CanonicalIssue{
				MemoryID: m.ID,
				Title:    title,
				Issue:    "Promoted to canonical but never explicitly verified",
				Urgency:  "medium",
			})
		}

		// Low support — importance below canonical threshold.
		if m.Importance < policy.CanonicalMinConfidence {
			health.LowSupport++
			health.Issues = append(health.Issues, CanonicalIssue{
				MemoryID: m.ID,
				Title:    title,
				Issue:    fmt.Sprintf("Importance %.2f below canonical threshold %.2f", m.Importance, policy.CanonicalMinConfidence),
				Urgency:  "low",
			})
		}

		subjectCounts[subjectKey(m)]++
	}

	// Conflicting canonical — multiple canonical for same subject.
	for _, count := range subjectCounts {
		if count > 1 {
			health.Conflicting++
		}
	}

	return health
}

// --- helpers ---

// groupKey builds a composite key for grouping memories by entity, service, context, and subject.
// Used by both duplicate and conflict scanners.
//
// T51 guard: when entity, service AND context are all empty the subject
// alone is too weak a signal to identify duplicates — generic working
// records like "Session close" would otherwise hash 29-record clusters
// (real evidence on a v0.7.0 steward run) of unrelated tasks. Returning
// an empty key skips such memories from grouping; they remain
// individually queryable via Recall but do not get proposed for merge.
func groupKey(m *memory.Memory) string {
	subject := subjectWords(m, 10)
	if subject == "" {
		return ""
	}
	entity := string(memory.EngineeringTypeOf(m))
	service := memory.MemoryService(m)
	context := strings.TrimSpace(m.Context)
	if entity == "" && service == "" && context == "" {
		return ""
	}
	return strings.Join([]string{entity, service, context, subject}, "|")
}

func subjectKey(m *memory.Memory) string {
	return strings.Join([]string{
		string(memory.EngineeringTypeOf(m)),
		memory.MemoryService(m),
		strings.TrimSpace(m.Context),
	}, "|")
}

func subjectWords(m *memory.Memory, maxWords int) string {
	base := strings.TrimSpace(m.Title)
	if base == "" {
		base = strings.TrimSpace(m.Content)
	}
	words := strings.Fields(base)
	if len(words) > maxWords {
		words = words[:maxWords]
	}
	return strings.ToLower(strings.Join(words, " "))
}

func metadataStatus(m *memory.Memory) string {
	if m == nil || len(m.Metadata) == 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.Metadata["status"]))
}

// displayTitle returns a short display title for a memory, falling back to truncated content.
func displayTitle(m *memory.Memory, maxRunes int) string {
	if m.Title != "" {
		return m.Title
	}
	return truncate(m.Content, maxRunes)
}

func truncate(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "..."
}
