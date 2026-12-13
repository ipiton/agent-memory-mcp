package server

func temporalToolDefs() []tool {
	return []tool{
		{
			Name:        "recall_as_of",
			Description: "Retrieve knowledge that was valid at a specific point in time, filtering by temporal validity (valid_from/valid_until)",
			InputSchema: schemaObject(map[string]any{
				"query":   schemaStr("Search query"),
				"as_of":   schemaTime("RFC3339 timestamp — retrieve knowledge valid at this time"),
				"context": schemaStr("Optional context filter"),
				"limit":   schemaLimit(50, 10, ""),
				"format":  schemaFormat(""),
			}, "query", "as_of"),
		},
		{
			Name:        "knowledge_timeline",
			Description: "Show the chronological evolution of knowledge on a topic — how entries were created, superseded, and replaced over time",
			InputSchema: schemaObject(map[string]any{
				"query":   schemaStr("Topic to trace"),
				"context": schemaStr("Optional context filter"),
				"service": schemaStr("Optional service filter"),
				"format":  schemaFormat(""),
			}, "query"),
		},
		// Sedimentation tools (T48).
		{
			Name:        "promote_sediment",
			Description: "Move a memory to the specified sediment layer (surface, episodic, semantic, or character). Used by reviewers to accept sediment-cycle proposals.",
			InputSchema: schemaObject(map[string]any{
				"id":           schemaStr("Memory ID to promote"),
				"target_layer": schemaEnum("Target sediment layer", "", "surface", "episodic", "semantic", "character"),
				"format":       schemaFormat(""),
			}, "id", "target_layer"),
		},
		{
			Name:        "demote_sediment",
			Description: "Demote a memory one sediment layer toward surface. No-op if already at surface.",
			InputSchema: schemaObject(map[string]any{
				"id":     schemaStr("Memory ID to demote"),
				"format": schemaFormat(""),
			}, "id"),
		},
		{
			Name:        "sediment_cycle",
			Description: "Run the sediment-cycle job: auto-apply trivial transitions (surface→episodic by age) and queue non-trivial ones for review",
			InputSchema: schemaObject(map[string]any{
				"dry_run":    schemaBool(false, "Preview only; AutoApplied and ReviewQueued in result count proposed transitions, not mutations"),
				"since_days": map[string]any{"type": "integer", "minimum": 0, "description": "Only consider memories OLDER than N days (0 = all). Useful for limiting cycle scope to stable memories."},
				"limit":      map[string]any{"type": "integer", "minimum": 0, "description": "Cap on transitions per run (0 = no limit)"},
				"format":     schemaFormat(""),
			}),
		},
		{
			Name:        "recount_references",
			Description: "Backfill referenced_by_count metadata from existing data (avoided_dead_end_id and superseded_by edges). Idempotent; feeds the T48 semantic→character 'by refs' promotion rule.",
			InputSchema: schemaObject(map[string]any{
				"dry_run": schemaBool(false, "Preview changes without writing. Updated counts rows that would change."),
				"format":  schemaFormat(""),
			}),
		},
	}
}

func stewardToolDefs() []tool {
	return []tool{
		{
			Name:        "steward_run",
			Description: "Run a knowledge stewardship cycle: scan for duplicates, conflicts, stale entries, and canonical promotion candidates",
			InputSchema: schemaObject(map[string]any{
				"scope":   schemaEnum("Which scanners to run", "full", "full", "duplicates", "conflicts", "stale", "canonical"),
				"dry_run": schemaBool(true, "If true, only report findings without applying any changes"),
				"context": schemaStr("Optional context filter to limit the scan scope"),
				"service": schemaStr("Optional service filter to limit the scan scope"),
				"format":  schemaFormat("Return a human-readable report or structured JSON"),
			}),
		},
		{
			Name:        "steward_report",
			Description: "Retrieve the latest stewardship report or a specific one by run ID",
			InputSchema: schemaObject(map[string]any{
				"run_id": schemaStr("Optional run ID; defaults to the latest report"),
				"format": schemaFormat("Return a human-readable report or structured JSON"),
			}),
		},
		{
			Name:        "steward_policy",
			Description: "Get or update the stewardship policy that controls detection thresholds, auto-apply rules, and scheduling. action=set applies a PARTIAL patch: only the fields you send are changed, the rest keep their current values. It returns the full resulting policy.",
			InputSchema: schemaObject(map[string]any{
				"action": schemaEnum("Get the current policy or patch it", "get", "get", "set"),
				"policy": map[string]any{
					"type":        "object",
					"description": "Patch object with the fields to change (required when action=set). Omitted fields are left untouched; a field sent as 0 or false is applied as that value.",
				},
			}),
		},
		{
			Name:        "steward_status",
			Description: "Show current stewardship status: policy mode, last run summary, pending review count, next scheduled run",
			InputSchema: schemaObject(map[string]any{
				"format": schemaFormat("Return a human-readable summary or structured JSON"),
			}),
		},
		{
			Name:        "drift_scan",
			Description: "Compare memory entries against live sources (repo files, docs) to detect drift, missing references, and stale unverified knowledge",
			InputSchema: schemaObject(map[string]any{
				"scope":   schemaEnum("Which memories to scan", "all", "all", "canonical", "decisions", "runbooks"),
				"context": schemaStr("Optional context filter"),
				"service": schemaStr("Optional service filter"),
				"format":  schemaFormat(""),
			}),
		},
		{
			Name:        "verification_candidates",
			Description: "List memories that need verification, ranked by urgency — never verified, stale, low confidence, or verification failed",
			InputSchema: schemaObject(map[string]any{
				"limit":        schemaLimit(50, 20, ""),
				"scope":        schemaEnum("", "all", "all", "canonical", "decisions", "runbooks"),
				"min_age_days": map[string]any{"type": "integer", "description": "Only entries older than N days"},
				"context":      schemaStr("Optional context filter"),
				"service":      schemaStr("Optional service filter"),
				"format":       schemaFormat(""),
			}),
		},
		{
			Name:        "verify_entry",
			Description: "Mark a memory as verified, updating its verification metadata (timestamp, method, status)",
			InputSchema: schemaObject(map[string]any{
				"memory_id": schemaStr("ID of the memory to verify"),
				"method":    schemaEnum("", "manual", "manual", "source_check", "repo_scan", "agent_verified"),
				"status":    schemaEnum("", "verified", "verified", "verification_failed", "needs_update"),
				"note":      schemaStr("Optional note about what was checked"),
			}, "memory_id"),
		},
		{
			Name:        "steward_inbox",
			Description: "List stewardship inbox items — review-required actions from maintenance runs, drift scans, and session consolidation",
			InputSchema: schemaObject(map[string]any{
				"status":  schemaEnum("", "pending", "pending", "resolved", "deferred", "all"),
				"kind":    schemaStr("Filter by item kind (duplicate_candidate, drift_detected, etc.)"),
				"limit":   schemaLimit(50, 20, ""),
				"sort_by": schemaEnum("", "urgency", "urgency", "created_at", "confidence"),
				"format":  schemaFormat(""),
			}),
		},
		{
			Name:        "steward_inbox_resolve",
			Description: "Resolve a steward inbox item, executing the action against its target memories before marking it resolved. Actions: merge (merge duplicate target_ids into the first), mark_outdated / mark_superseded (mark first target outdated; superseded links to the second target), promote (promote first target to canonical), verify (stamp last_verified_at on first target), suppress (dismiss a false positive, no target change), defer (postpone, no target change). A failed action leaves the item pending.",
			InputSchema: schemaObject(map[string]any{
				"item_id": schemaStr("ID of the inbox item to resolve"),
				"action": schemaEnum("Resolution action, applied immediately to target_ids: merge (MergeDuplicates), mark_outdated, mark_superseded (supersedes by target_ids[1]), promote (to canonical), verify (stamp last_verified_at), delete (removes the targets — the verb for expired working entries), suppress (dismiss as a false positive, no target change), defer (postpone, no target change)",
					"", "merge", "mark_outdated", "mark_superseded", "promote", "verify", "delete", "suppress", "defer"),
				"note": schemaStr("Optional note explaining the resolution"),
			}, "item_id", "action"),
		},
	}
}
