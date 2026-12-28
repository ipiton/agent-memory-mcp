package server

import "encoding/json"

// JSON-RPC error codes.
const (
	rpcErrInvalidParams  = -32602
	rpcErrMethodNotFound = -32601
	rpcErrInternalError  = -32603
	rpcErrServerError    = -32000
)

type tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema map[string]any   `json:"inputSchema"`
	Annotations *toolAnnotations `json:"annotations,omitempty"`
}

// buildSessionSchema returns a JSON-Schema object literal that describes the
// shared input shape of close_session, review_session_changes, and
// accept_session_changes. Pass `extras` to add tool-specific properties
// (e.g. dry_run, save_raw) or override the default summary description.
// `extras` keys are merged into properties; nil is fine.
func buildSessionSchema(summaryDesc string, extras map[string]any) map[string]any {
	if summaryDesc == "" {
		summaryDesc = "Raw session summary text"
	}
	properties := map[string]any{
		"summary":    schemaStr(summaryDesc),
		"mode":       schemaEnum("Optional session mode that influences conservative type fallback", "coding", "coding", "incident", "migration", "research", "cleanup", "chat"),
		"context":    schemaStr("Optional project, task, or workflow context"),
		"service":    schemaStr("Optional service or component name"),
		"started_at": schemaTime("Optional RFC3339 session start timestamp"),
		"ended_at":   schemaTime("Optional RFC3339 session end timestamp"),
		"tags":       schemaStrList("Optional tags copied into extracted candidates and raw session memory"),
		"metadata":   schemaStrMap("Optional string metadata for the raw session summary"),
		"format":     schemaFormat("Return a human-readable report or structured JSON"),
	}
	for k, v := range extras {
		properties[k] = v
	}
	return schemaObject(properties, "summary")
}

// reviewedPlanProperties are the T139 write-time guards. runSessionAnalysis
// honours them on every writing call, so close_session/analyze_session with
// dry_run=false declare them too, not only accept_session_changes.
func reviewedPlanProperties() map[string]any {
	return map[string]any{
		"plan_fingerprint": schemaStr("From review_session_changes: write only that plan, fail without writing if it changed"),
		"decisions":        schemaStrMap("action id -> update|merge|keep_existing|reject; needs plan_fingerprint"),
	}
}

var sessionAnalysisSchema = buildSessionSchema("Raw session summary text to analyze", withReviewedPlan(map[string]any{
	"dry_run":             schemaBool(true, "If true, only plan actions without saving the raw summary"),
	"save_raw":            schemaBool(false, "Persist the raw session summary when dry_run is false"),
	"auto_apply_low_risk": schemaBool(false, "Auto-apply only low-risk actions such as near-exact updates; risky changes stay in review_required"),
}))

func withReviewedPlan(props map[string]any) map[string]any {
	for k, v := range reviewedPlanProperties() {
		props[k] = v
	}
	return props
}

func mainToolDefs() []tool {
	var tools []tool
	tools = append(tools, repoToolDefs()...)
	tools = append(tools, ragToolDefs()...)
	tools = append(tools, memoryToolDefs()...)
	tools = append(tools, sessionToolDefs()...)
	tools = append(tools, workflowToolDefs()...)
	tools = append(tools, engineeringToolDefs()...)
	tools = append(tools, projectBankToolDefs()...)
	tools = append(tools, temporalToolDefs()...)
	return tools
}

// handleToolsList returns the MCP tool list, filtered to the subsystems that
// are actually available (RAG engine / memory store / steward service). Tool
// definitions live in per-category *ToolDefs builders (Round 3 H16). When
// config.ToolGrouping is set, the core toolset is collapsed into grouped
// meta-tools (T67) after availability filtering.
func (s *MCPServer) handleToolsList(_ json.RawMessage) (any, *rpcError) {
	return s.toolsListResult(s.availableToolDefs()), nil
}

func (s *MCPServer) toolsListResult(tools []tool) map[string]any {
	if s.configSnapshot().ToolGrouping {
		tools = buildGroupedList(tools)
	}
	return map[string]any{"tools": tools}
}

// availableToolDefs returns the flat tool list filtered to the subsystems that
// are actually available. Shared by the flat and grouped tools/list paths so
// grouping never advertises an action whose backing tool is absent.
func (s *MCPServer) availableToolDefs() []tool {
	return s.toolDefsFor(s.hasRAGEngine(), s.memoryStore != nil, s.stewardService != nil)
}

func (s *MCPServer) toolDefsFor(hasRAG, hasMemory, hasSteward bool) []tool {
	tools := mainToolDefs()
	if hasSteward {
		tools = append(tools, stewardToolDefs()...)
	}

	filtered := make([]tool, 0, len(tools))
	for _, t := range tools {
		if !s.toolInProfile(t.Name) {
			continue
		}
		if !hasRAG && ragTools[t.Name] {
			continue
		}
		if !hasMemory && memoryTools[t.Name] {
			continue
		}
		if !hasMemory && !hasRAG && hybridTools[t.Name] {
			continue
		}
		t.Annotations = annotationsFor(t.Name)
		filtered = append(filtered, t)
	}
	return filtered
}

func repoToolDefs() []tool {
	return []tool{
		{
			Name:        "repo_list",
			Description: "List files and folders under an allowlisted path",
			InputSchema: schemaObject(map[string]any{
				"path":      schemaStr("Relative path to list (empty for root)"),
				"max_depth": map[string]any{"type": "integer", "minimum": 0, "description": "Maximum directory depth to traverse (0 = unlimited)"},
			}),
		},
		{
			Name:        "repo_read",
			Description: "Read a file from the allowlisted paths",
			InputSchema: schemaObject(map[string]any{
				"path":      schemaStr("Relative path to the file to read"),
				"offset":    map[string]any{"type": "integer", "minimum": 0, "description": "Byte offset to start reading from (default: 0)"},
				"max_bytes": map[string]any{"type": "integer", "minimum": 1, "description": "Maximum number of bytes to read (default: 2MB)"},
			}, "path"),
		},
		{
			Name:        "repo_search",
			Description: "Search for a query string in allowlisted paths",
			InputSchema: schemaObject(map[string]any{
				"query":       schemaStr("Search query string"),
				"path":        schemaStr("Relative path to search within (empty for all allowed paths)"),
				"max_results": map[string]any{"type": "integer", "minimum": 1, "description": "Maximum number of search results to return (default: 200)"},
			}, "query"),
		},
	}
}

func ragToolDefs() []tool {
	return []tool{
		{
			Name:        "document_context",
			Description: "After semantic_search, read sections of one file within a shared character budget. Use query or section_keys, or omit both for document order. Indexed text may be stale.",
			InputSchema: map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"path":         map[string]any{"type": "string", "description": "Index-root-relative file path from semantic_search"},
					"query":        map[string]any{"type": "string", "description": "Semantic selection within this file; requires matching vectors"},
					"section_keys": map[string]any{"type": "array", "minItems": 1, "maxItems": 8, "items": map[string]any{"type": "string"}},
					"max_chars":    map[string]any{"type": "integer", "minimum": 256, "maximum": 32000, "default": 12000, "description": "Unicode keys + text (not JSON)"},
					"max_sections": map[string]any{"type": "integer", "minimum": 1, "maximum": 8, "default": 4},
				}, "required": []string{"path"},
			},
		},
		{
			Name:        "semantic_search",
			Description: "Hybrid search across indexed documents using semantic similarity, keyword matching, source-aware ranking, and trust metadata",
			InputSchema: schemaObject(map[string]any{
				"query":       schemaStr("Natural language search query"),
				"source_type": schemaStr("Optional source type filter: docs, adr, rfc, changelog, runbook, postmortem, ci_config, helm, terraform, k8s"),
				"debug":       schemaBool(false, "Include score breakdown, applied filters, and ranking boosts in the response"),
				"limit":       schemaLimit(50, 10, "Maximum number of results (default: 10)"),
			}, "query"),
		},
		{
			Name:        "index_documents",
			Description: "Re-index documents for RAG search",
			InputSchema: schemaObject(map[string]any{}),
		},
	}
}

func sessionToolDefs() []tool {
	return []tool{
		{
			Name:        "close_session",
			Description: "Analyze a finished session into raw summary metadata, candidate knowledge items, and review-safe consolidation actions",
			InputSchema: sessionAnalysisSchema,
		},
		{
			Name:        "analyze_session",
			Description: "Compatibility alias for close_session with the same planning and reporting behavior",
			InputSchema: sessionAnalysisSchema,
		},
		{
			Name:        "review_session_changes",
			Description: "Re-run session analysis in explicit review mode and return only the review-oriented consolidation report",
			InputSchema: buildSessionSchema("Raw session summary text to review", nil),
		},
		{
			Name:        "accept_session_changes",
			Description: "Persist the raw session summary, auto-apply low-risk session changes, and return the remaining review backlog",
			InputSchema: buildSessionSchema("Raw session summary text to apply", reviewedPlanProperties()),
		},
	}
}

func projectBankToolDefs() []tool {
	return []tool{
		{
			Name:        "summarize_project_context",
			Description: "Summarize recent decisions, runbooks, incidents, and related docs for a project context",
			InputSchema: schemaObject(map[string]any{
				"context": schemaStr("Optional project or task context"),
				"focus":   schemaStr("Optional focus query for narrowing the summary"),
				"service": schemaStr("Optional service or component name"),
				"limit":   schemaLimit(20, 5, ""),
			}),
		},
		{
			Name:        "project_bank_view",
			Description: "Show a structured project bank view for canonical knowledge, decisions, runbooks, incidents, caveats, migrations, the review queue, or sediment candidates",
			InputSchema: schemaObject(map[string]any{
				"view": schemaEnum("Which project bank view to render", "canonical_overview",
					"canonical_overview", "overview", "decisions", "runbooks", "incidents", "caveats", "migrations", "review_queue", "sediment_candidates"),
				"context": schemaStr("Optional project or task context"),
				"service": schemaStr("Optional service or component filter"),
				"status":  schemaStr("Optional lifecycle or status filter such as canonical, active, draft, outdated, superseded, or review_required"),
				"owner":   schemaStr("Optional owner filter for canonical or maintained knowledge"),
				"tags":    schemaStrList("Optional tags that all returned items must contain"),
				"limit":   schemaLimit(50, 10, "Maximum number of items per section"),
				"format":  schemaFormat("Return a human-readable report or structured JSON"),
			}),
		},
	}
}
