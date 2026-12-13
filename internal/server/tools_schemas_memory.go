package server

func memoryToolDefs() []tool {
	return []tool{
		{
			Name:        "store_memory",
			Description: "Store a memory in the agent's long-term memory",
			InputSchema: schemaObject(map[string]any{
				"content": schemaStr("Memory content"),
				"title":   schemaStr("Short title for the memory"),
				"type": schemaEnum("Memory type: episodic (events), semantic (facts), procedural (patterns), working (current context)",
					"semantic", "episodic", "semantic", "procedural", "working"),
				"tags":       schemaStrList("Tags for categorization"),
				"context":    schemaStr("Context (task slug, session, project)"),
				"importance": described(schemaImportance(0.5), "Memory importance (0.0 - 1.0)"),
			}, "content"),
		},
		{
			Name:        "recall_memory",
			Description: "Recall information from memory by semantic or text query with trust-aware ranking",
			InputSchema: schemaObject(map[string]any{
				"query":   schemaStr("Query to search in memory"),
				"type":    schemaMemoryType("Filter by memory type"),
				"context": schemaStr("Filter by context"),
				"tags":    schemaStrList("Filter by tags"),
				"limit":   schemaLimit(50, 10, "Maximum number of results"),
			}, "query"),
		},
		{
			Name:        "update_memory",
			Description: "Update an existing memory",
			InputSchema: schemaObject(map[string]any{
				"id":         schemaStr("Memory ID to update"),
				"content":    schemaStr("New content"),
				"title":      schemaStr("New title"),
				"tags":       schemaStrList("New tags"),
				"importance": map[string]any{"type": "number", "minimum": 0, "maximum": 1, "description": "New importance"},
				"metadata": schemaStrMap("Metadata keys to set. Merged into the existing metadata; " +
					"an empty string REMOVES the key. Removal had no surface at all before " +
					"T96 — the store supported it, no tool exposed it — which left canonical " +
					"records stamped as verified by their own promotion with no way to correct them. " +
					"Trust keys (provenance, canonical, knowledge_layer, canonical_promoted_at, last_verified_at, source_hashes) " +
					"and a canonical status are server-owned: setting them is refused, removing them is allowed."),
			}, "id"),
		},
		{
			Name:        "delete_memory",
			Description: "Delete a memory",
			InputSchema: schemaObject(map[string]any{"id": schemaStr("Memory ID to delete")}, "id"),
		},
		{
			Name:        "list_memories",
			Description: "List all memories with optional filtering",
			InputSchema: schemaObject(map[string]any{
				"type":    schemaMemoryType("Filter by memory type"),
				"context": schemaStr("Filter by context"),
				"limit":   schemaLimit(100, 20, "Maximum number of results"),
			}),
		},
		{
			Name:        "memory_stats",
			Description: "Get agent memory statistics",
			InputSchema: schemaObject(map[string]any{}),
		},
		{
			Name:        "merge_duplicates",
			Description: "Merge duplicate memories into a primary entry and archive the rest",
			InputSchema: schemaObject(map[string]any{
				"primary_id":    schemaStr("Memory ID to keep as the primary consolidated entry"),
				"duplicate_ids": schemaStrList("Memory IDs to merge into the primary entry"),
			}, "primary_id", "duplicate_ids"),
		},
		{
			Name:        "mark_outdated",
			Description: "Mark a memory as outdated or superseded so it is downranked in future recall",
			InputSchema: schemaObject(map[string]any{
				"id":            schemaStr("Memory ID to mark outdated"),
				"reason":        schemaStr("Why this memory is outdated"),
				"superseded_by": schemaStr("Optional newer memory ID that supersedes this one"),
			}, "id"),
		},
		{
			Name:        "promote_to_canonical",
			Description: "Promote a memory to canonical (highest-trust) knowledge so trust-aware retrieval prefers it. This is a human-verified promotion — it stamps provenance=verified. Automated pipelines cannot canonicalize conversational-origin records without such a verify step (T77 memory-poisoning defense), so promote only records you have reviewed.",
			InputSchema: schemaObject(map[string]any{
				"id":    schemaStr("Memory ID to promote"),
				"owner": schemaStr("Owner or team responsible for this canonical entry"),
			}, "id"),
		},
		{
			Name:        "conflicts_report",
			Description: "Report duplicate candidates, conflicting statuses, and multiple canonical entries in memory",
			InputSchema: schemaObject(map[string]any{
				"context": schemaStr("Optional project or task context"),
				"service": schemaStr("Optional service or component name"),
				"type":    schemaMemoryType("Optional memory type filter"),
				"tags":    schemaStrList("Optional tags that all reported groups must contain"),
				"limit":   schemaLimit(50, 10, "Maximum number of conflict groups to return"),
			}),
		},
		{
			Name:        "list_canonical_knowledge",
			Description: "List canonical knowledge entries projected from confirmed memories",
			InputSchema: schemaObject(map[string]any{
				"type":    schemaMemoryType("Optional memory type filter"),
				"context": schemaStr("Optional project or task context"),
				"service": schemaStr("Optional service or component filter"),
				"tags":    schemaStrList("Optional tags that canonical entries must contain"),
				"limit":   schemaLimit(50, 10, "Maximum number of canonical entries to return"),
			}),
		},
		{
			Name:        "recall_multihop",
			Description: "Recall memories via multi-hop knowledge-graph walk (T50). Seeds via semantic recall, expands through (subj, rel, obj) triples up to MaxHops with damping, returns memories ranked by aggregated path score plus the chain of triples that earned each result. Use for cross-memory reasoning queries (\"why did we choose X — what feedback led to it, what incidents confirmed?\") that single-hop search cannot trace.",
			InputSchema: schemaObject(map[string]any{
				"query":    schemaStr("Free-text query that anchors the graph walk via semantic seed recall."),
				"max_hops": schemaLimit(4, 2, "BFS depth bound (1-4, default 2). Higher hops capture more distant evidence at the cost of precision."),
				"seed_k":   schemaLimit(20, 5, "How many memories drive the seed-entity selection (1-20, default 5)."),
				"limit":    schemaLimit(50, 10, "Maximum number of memories to return (default 10, capped at 50)."),
				"context":  schemaStr("Optional context filter applied to the seed recall step."),
			}, "query"),
		},
		{
			Name:        "recall_canonical_knowledge",
			Description: "Recall canonical knowledge only, excluding raw memories from the result set",
			InputSchema: schemaObject(map[string]any{
				"query":   schemaStr("What canonical knowledge to retrieve"),
				"type":    schemaMemoryType("Optional memory type filter"),
				"context": schemaStr("Optional project or task context"),
				"service": schemaStr("Optional service or component filter"),
				"tags":    schemaStrList("Optional tags that canonical entries must contain"),
				"limit":   schemaLimit(50, 10, "Maximum number of canonical entries to return"),
			}, "query"),
		},
	}
}
