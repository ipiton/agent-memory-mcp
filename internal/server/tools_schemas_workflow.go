package server

// sweepProperties are the archive-sweep options end_task and sweep_archive share.
func sweepProperties(thresholdDesc string) map[string]any {
	return map[string]any{
		"dry_run":             schemaBool(false, "Preview actions without modifying memories"),
		"roots":               schemaStrList("Optional override for archive roots (falls back to MCP_TASK_ARCHIVE_ROOTS)"),
		"promotion_threshold": described(schemaImportance(0.7), thresholdDesc),
		"keep_tag":            map[string]any{"type": "string", "default": "keep-after-archive", "description": "Tag that opts a memory out of the sweep"},
		"auto_promote":        schemaBool(true, "Promote candidates directly to canonical instead of creating review-queue items (T63 zero-ops default; the T77 provenance gate routes conversational-origin memories to review regardless). Set false to force review-queue items."),
		"skip_promotion":      schemaBool(false, "Run for outdated markings only: memories that would become promotion candidates are left untouched instead of being promoted or queued for review. promotion_threshold cannot express this — procedural memories become candidates regardless of it."),
		"format":              schemaFormat("Return a human-readable summary or structured JSON"),
	}
}

func workflowToolDefs() []tool {
	endTask := sweepProperties("Importance at/above which a memory becomes a promotion candidate instead of being marked outdated")
	endTask["context_slug"] = schemaStr("Task slug whose working memories should be consolidated (must exist under a configured archive root)")
	sweep := sweepProperties("Importance at/above which a memory becomes a promotion candidate")
	sweep["slug_pattern"] = schemaStr("Optional regex that slug basenames must match (falls back to MCP_TASK_SLUG_PATTERN)")
	return []tool{
		{
			Name:        "resolve_review_item",
			Description: "Resolve a pending review queue item so it disappears from the active inbox while keeping an audit trail",
			InputSchema: schemaObject(map[string]any{
				"id":         schemaStr("Review queue memory ID to resolve"),
				"resolution": schemaEnum("How this review item was handled", "resolved", "resolved", "dismissed", "deferred"),
				"note":       schemaStr("Optional resolution note for the audit trail"),
				"owner":      schemaStr("Optional owner or reviewer that handled this item"),
				"format":     schemaFormat("Return a human-readable report or structured JSON"),
			}, "id"),
		},
		{
			Name:        "end_task",
			Description: "Consolidate working memories tied to a specific archived task slug: mark low-importance ones as outdated and queue high-importance ones for review (does NOT auto-promote)",
			InputSchema: schemaObject(endTask, "context_slug"),
		},
		{
			Name:        "sweep_archive",
			Description: "Enumerate all archived task slugs and consolidate their working memories in one pass (pull-mode; iterates MCP_TASK_ARCHIVE_ROOTS)",
			InputSchema: schemaObject(sweep),
		},
		{
			Name:        "resolve_review_queue",
			Description: "Bulk-resolve pending review queue items by IDs or filter criteria, with optional dry-run to preview which items would be affected",
			InputSchema: schemaObject(map[string]any{
				"ids":            schemaStrList("Explicit list of review queue memory IDs to resolve; if omitted, uses filter criteria instead"),
				"resolution":     schemaEnum("How the matched review items should be handled", "resolved", "resolved", "dismissed", "deferred"),
				"note":           schemaStr("Optional resolution note for the audit trail"),
				"owner":          schemaStr("Optional owner or reviewer that handled these items"),
				"created_before": schemaTime("Only select items created before this RFC3339 timestamp (bulk cleanup of an aged backlog). Ignored when explicit ids are given."),
				"kind":           schemaStr("Only select items with this record kind. Ignored when explicit ids are given."),
				"context":        schemaStr("Filter by project or task context"),
				"service":        schemaStr("Filter by service name"),
				"tags":           schemaStrList("Filter by tags"),
				"limit":          schemaLimit(100, 20, "Maximum number of items to resolve in one call"),
				"dry_run":        schemaBool(false, "Preview which items would be resolved without actually changing them"),
				"format":         schemaFormat("Return a human-readable report or structured JSON"),
			}),
		},
	}
}

func engineeringToolDefs() []tool {
	return []tool{
		{
			Name:        "store_decision",
			Description: "Store an engineering decision with rationale and consequences",
			InputSchema: schemaObject(map[string]any{
				"title":               schemaStr("Short title for the decision"),
				"decision":            schemaStr("What was decided"),
				"rationale":           schemaStr("Why the decision was made"),
				"consequences":        schemaStr("Expected impact or tradeoffs"),
				"context":             schemaContext(),
				"service":             schemaService(),
				"owner":               schemaStr("Decision owner"),
				"status":              schemaStr("Decision status, for example proposed or accepted"),
				"tags":                schemaTags(),
				"importance":          schemaImportance(0.85),
				"avoided_dead_end_id": schemaStr("Optional ID of a previously recorded dead_end this decision avoids"),
			}, "decision"),
		},
		{
			Name:        "store_dead_end",
			Description: "Store an abandoned approach with its failure rationale so future agents can avoid repeating it",
			InputSchema: schemaObject(map[string]any{
				"title":              schemaStr("Short title for the dead end"),
				"attempted_approach": schemaStr("Short description of the failed attempt"),
				"why_failed":         schemaStr("Root cause of the failure"),
				"alternative_used":   schemaStr("What was used instead"),
				"related_task_slug":  schemaStr("Related task slug or session ID"),
				"context":            schemaContext(),
				"service":            schemaService(),
				"tags":               schemaTags(),
				"importance":         schemaImportance(0.80),
			}, "attempted_approach", "why_failed"),
		},
		{
			Name:        "store_incident",
			Description: "Store an incident record with impact, root cause, and resolution",
			InputSchema: schemaObject(map[string]any{
				"title":      schemaStr("Short incident title"),
				"summary":    schemaStr("Incident summary"),
				"impact":     schemaStr("What was affected"),
				"root_cause": schemaStr("Known root cause"),
				"resolution": schemaStr("How it was mitigated or resolved"),
				"context":    schemaContext(),
				"service":    schemaService(),
				"severity":   schemaSeverity(),
				"tags":       schemaTags(),
				"importance": schemaImportance(0.9),
			}, "summary"),
		},
		{
			Name:        "store_runbook",
			Description: "Store a runbook entry with procedure, rollback, and verification steps",
			InputSchema: schemaObject(map[string]any{
				"title":        schemaStr("Runbook title"),
				"procedure":    schemaStr("Main procedure or step list"),
				"trigger":      schemaStr("When to use this runbook"),
				"verification": schemaStr("How to verify success"),
				"rollback":     schemaStr("How to roll back if needed"),
				"context":      schemaContext(),
				"service":      schemaService(),
				"tags":         schemaTags(),
				"importance":   schemaImportance(0.85),
			}, "procedure"),
		},
		{
			Name:        "store_postmortem",
			Description: "Store a postmortem with summary, root cause, and follow-up actions",
			InputSchema: schemaObject(map[string]any{
				"title":        schemaStr("Postmortem title"),
				"summary":      schemaStr("Postmortem summary"),
				"impact":       schemaStr("Operational impact"),
				"root_cause":   schemaStr("Root cause analysis"),
				"action_items": schemaStr("Follow-up action items"),
				"follow_up":    schemaStr("Next verification or rollout notes"),
				"context":      schemaContext(),
				"service":      schemaService(),
				"severity":     schemaSeverity(),
				"tags":         schemaTags(),
				"importance":   schemaImportance(0.85),
			}, "summary"),
		},
		{
			Name:        "search_runbooks",
			Description: "Search runbook memories and indexed runbook docs for operational fixes",
			InputSchema: schemaObject(map[string]any{
				"query":   schemaStr("What you need to fix or verify"),
				"context": schemaStr("Optional project or task context"),
				"service": schemaStr("Optional service or component name"),
				"tags":    schemaTags(),
				"limit":   schemaLimit(20, 5, ""),
				"debug":   schemaBool(false, "Include explainable retrieval output for indexed docs"),
			}, "query"),
		},
		{
			Name:        "recall_similar_incidents",
			Description: "Recall similar incidents and postmortems from stored operational history",
			InputSchema: schemaObject(map[string]any{
				"query":   schemaStr("Incident symptoms, service, or failure mode"),
				"context": schemaStr("Optional project or task context"),
				"service": schemaStr("Optional service or component name"),
				"tags":    schemaTags(),
				"limit":   schemaLimit(20, 5, ""),
				"debug":   schemaBool(false, "Include explainable retrieval output for indexed postmortem docs"),
			}, "query"),
		},
	}
}
