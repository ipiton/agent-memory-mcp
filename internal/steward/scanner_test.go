package steward

import (
	"testing"
	"time"

	"github.com/ipiton/agent-memory-mcp/internal/memory"
)

// TestScanStale_AutoApplyGuards covers the T72 auto-mark classification: past
// the auto-threshold a low-importance non-canonical entry is safe_auto_apply,
// while high-importance and canonical entries stay review_required.
func TestScanStale_AutoApplyGuards(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -90) // well past StaleDays and AutoMarkStaleBeyondDays

	policy := DefaultPolicy() // StaleDays=30, AutoMarkStaleBeyondDays=30, cutoff=0.6

	lowImp := &memory.Memory{ID: "stale-low", Title: "Old note", Type: memory.TypeSemantic, Importance: 0.4, UpdatedAt: old}
	highImp := &memory.Memory{ID: "stale-high", Title: "Old important", Type: memory.TypeSemantic, Importance: 0.9, UpdatedAt: old}
	canon := &memory.Memory{
		ID: "stale-canon", Title: "Old canonical", Type: memory.TypeSemantic, Importance: 0.4, UpdatedAt: old,
		Metadata: map[string]string{"knowledge_layer": "canonical"},
	}

	res := &ScanResult{}
	scanStale([]*memory.Memory{lowImp, highImp, canon}, policy, now, res)

	handling := map[string]ActionHandling{}
	for _, a := range res.Actions {
		if a.Kind == ActionMarkStale && len(a.TargetIDs) == 1 {
			handling[a.TargetIDs[0]] = a.Handling
		}
	}

	if got := handling["stale-low"]; got != HandlingSafeAutoApply {
		t.Errorf("low-importance stale: handling = %q, want safe_auto_apply", got)
	}
	if got := handling["stale-high"]; got != HandlingReviewRequired {
		t.Errorf("high-importance stale: handling = %q, want review_required", got)
	}
	if got := handling["stale-canon"]; got != HandlingReviewRequired {
		t.Errorf("canonical stale: handling = %q, want review_required", got)
	}
}
