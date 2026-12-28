package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ipiton/agent-memory-mcp/internal/config"
	"github.com/ipiton/agent-memory-mcp/internal/dbutil"
	"github.com/ipiton/agent-memory-mcp/internal/hooks"
	"github.com/ipiton/agent-memory-mcp/internal/memory"
	"github.com/ipiton/agent-memory-mcp/internal/sessionclose"

	"github.com/ipiton/agent-memory-mcp/internal/textfmt"
	_ "modernc.org/sqlite"
)

// dedupConfigFrom builds a hooks.DedupConfig from the loaded runtime config.
// Thin wrapper over hooks.NewDedupConfig so CLI and server-side session
// tracker share construction logic.
func dedupConfigFrom(cfg config.Config) hooks.DedupConfig {
	return hooks.NewDedupConfig(
		cfg.HooksDedup.Disabled,
		cfg.HooksDedup.Threshold,
		cfg.HooksDedup.MinChars,
		cfg.HooksDedup.Window,
	)
}

// contextInjectRow holds the minimal fields needed for context-inject output.
type contextInjectRow struct {
	ID      string
	Title   string
	Content string
	Context string
	Tags    string // JSON array
}

func (r contextInjectRow) displayTitle(maxRunes int) string {
	if t := strings.TrimSpace(r.Title); t != "" {
		return memory.TruncateRunes(t, maxRunes)
	}
	value := strings.TrimSpace(r.Content)
	if idx := strings.IndexByte(value, '\n'); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	return memory.TruncateRunes(value, maxRunes)
}

func (r contextInjectRow) parseTags() []string {
	if r.Tags == "" || r.Tags == "null" {
		return nil
	}
	var tags []string
	_ = json.Unmarshal([]byte(r.Tags), &tags)
	return tags
}

// runContextInject outputs recent memories, pending raw summaries, and compilation
// instructions for session start injection.
//
// Lightweight path: opens SQLite directly, skips embedder/cache/background workers.
func runContextInject(args []string) error {
	fs := flag.NewFlagSet("context-inject", flag.ContinueOnError)
	limit := fs.Int("limit", 10, "Max recent knowledge items to include")
	pendingLimit := fs.Int("pending-limit", 5, "Max pending raw summaries to include for compilation")
	memContext := fs.String("context", "", "Filter by context")
	service := fs.String("service", "", "Filter by service")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if compilingSession() {
		return nil
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}

	// A project's first session starts before anything created its bank: there is
	// nothing to inject, and a read-only open would report that as an error.
	if _, err := os.Stat(cfg.Memory.DBPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}

	// T89 M11: goes through dbutil so the reader gets busy_timeout. The old
	// hand-built DSN used `_journal_mode`, which this driver ignores, and set no
	// busy timeout at all.
	db, err := dbutil.OpenSQLiteReadOnly(cfg.Memory.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	hasOutput := false

	// Output recent knowledge items.
	if *limit > 0 {
		knowledge, err := queryKnowledge(ctx, db, *limit, *memContext, *service)
		if err != nil {
			return fmt.Errorf("querying knowledge: %w", err)
		}
		if len(knowledge) > 0 {
			fmt.Println("# Session Context (from agent-memory-mcp)")
			fmt.Println()
			for _, r := range knowledge {
				fmt.Printf("## %s\n", r.displayTitle(80))
				if r.Context != "" {
					fmt.Printf("Context: %s\n", r.Context)
				}
				if tags := r.parseTags(); len(tags) > 0 {
					fmt.Printf("Tags: %s\n", strings.Join(tags, ", "))
				}
				content := strings.TrimSpace(r.Content)
				if utf8.RuneCountInString(content) > 500 {
					content = textfmt.TruncateSuffix(content, 500, "...")
				}
				fmt.Println(content)
				fmt.Println()
			}
			hasOutput = true
		}
	}

	// With background compilation the main model has nothing to do here: one line
	// says the queue exists, and the summaries stay out of the session's context.
	if cfg.Compile.Background {
		count, err := countPending(ctx, db, *memContext, compileSince(defaultCompileMaxAge))
		if err != nil {
			return fmt.Errorf("counting pending: %w", err)
		}
		if count > 0 {
			fmt.Printf("%d session summaries are waiting for background compilation.\n", count)
		}
		return nil
	}

	// Output pending raw summaries with compilation instructions.
	if *pendingLimit > 0 {
		pending, err := queryPending(ctx, db, *pendingLimit, *memContext, time.Time{})
		if err != nil {
			return fmt.Errorf("querying pending: %w", err)
		}
		if len(pending) > 0 {
			if hasOutput {
				fmt.Println("---")
				fmt.Println()
			}
			fmt.Printf("# Pending session summaries (%d uncompiled)\n\n", len(pending))
			fmt.Println("Review the raw session summaries below. For each one, extract reusable knowledge")
			fmt.Println("using the MCP memory tools (store_decision, store_memory, etc.).")
			fmt.Println("After processing a summary, call update_memory to add the tag \"compiled\" to it.")
			fmt.Println()
			for _, r := range pending {
				fmt.Printf("## [pending] %s (id: %s)\n", r.displayTitle(80), r.ID)
				if r.Context != "" {
					fmt.Printf("Context: %s\n", r.Context)
				}
				content := strings.TrimSpace(r.Content)
				if utf8.RuneCountInString(content) > 1000 {
					content = textfmt.TruncateSuffix(content, 1000, "...")
				}
				fmt.Println(content)
				fmt.Println()
			}
		}
	}
	return nil
}

// queryKnowledge returns recent knowledge items (excluding session/checkpoint/review records).
func queryKnowledge(ctx context.Context, db *sql.DB, limit int, memContext, service string) ([]contextInjectRow, error) {
	var conditions []string
	var params []any

	// Exclude internal record kinds.
	conditions = append(conditions, `(
		json_extract(metadata, '$.record_kind') IS NULL
		OR json_extract(metadata, '$.record_kind') NOT IN ('session_summary', 'session_checkpoint', 'review_queue_item')
	)`)

	// A read-only startup hook can run before the first writable schema migration.
	var hasSupersession bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (
        SELECT 1 FROM pragma_table_info('memories') WHERE name = 'superseded_by'
    )`).Scan(&hasSupersession); err != nil {
		return nil, err
	}
	if hasSupersession {
		// Match Store.isCurrentKnowledge before LIMIT. Deleting the successor
		// leaves the link behind, so the link alone is not enough to hide a row.
		conditions = append(conditions, `NOT EXISTS (
		SELECT 1 FROM memories AS successor WHERE successor.id = memories.superseded_by
	)`)
	}

	if memContext != "" {
		conditions = append(conditions, "context = ?")
		params = append(params, memContext)
	}
	if service != "" {
		conditions = append(conditions, "tags LIKE ?")
		params = append(params, `%"service:`+service+`"%`)
	}

	query := "SELECT id, COALESCE(title,''), content, COALESCE(context,''), COALESCE(tags,'') FROM memories"
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	query += " ORDER BY updated_at DESC LIMIT ?"
	params = append(params, limit)

	return queryRows(ctx, db, query, params)
}

// queryPending returns uncompiled session summary records, created since the given
// time if it is set.
func queryPending(ctx context.Context, db *sql.DB, limit int, memContext string, since time.Time) ([]contextInjectRow, error) {
	where, params := pendingWhere(memContext, since)
	query := "SELECT id, COALESCE(title,''), content, COALESCE(context,''), COALESCE(tags,'') FROM memories WHERE " +
		where + " ORDER BY created_at DESC LIMIT ?"
	return queryRows(ctx, db, query, append(params, limit))
}

// countPending is queryPending without a limit: how long the queue really is.
func countPending(ctx context.Context, db *sql.DB, memContext string, since time.Time) (int, error) {
	where, params := pendingWhere(memContext, since)
	var count int
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM memories WHERE "+where, params...).Scan(&count)
	return count, err
}

func pendingWhere(memContext string, since time.Time) (string, []any) {
	conditions := []string{
		"json_extract(metadata, '$.record_kind') = 'session_summary'",
		`tags NOT LIKE '%"` + tagCompiled + `"%'`,
		`tags NOT LIKE '%"` + tagCompileFailed + `"%'`,
	}
	var params []any
	if memContext != "" {
		conditions = append(conditions, "context = ?")
		params = append(params, memContext)
	}
	if !since.IsZero() {
		// By date: created_at holds Go's time.String(), which SQLite's date functions
		// cannot parse. All that its forms have in common is the leading date.
		conditions = append(conditions, "substr(created_at, 1, 10) >= ?")
		params = append(params, since.Format(time.DateOnly))
	}
	return strings.Join(conditions, " AND "), params
}

func queryRows(ctx context.Context, db *sql.DB, query string, params []any) ([]contextInjectRow, error) {
	rows, err := db.QueryContext(ctx, query, params...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var results []contextInjectRow
	for rows.Next() {
		var r contextInjectRow
		if err := rows.Scan(&r.ID, &r.Title, &r.Content, &r.Context, &r.Tags); err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

func hasTag(tags []string, target string) bool {
	for _, t := range tags {
		if t == target {
			return true
		}
	}
	return false
}

// runAutoCapture reads session transcript from stdin and runs the full extract/plan/apply pipeline.
func runAutoCapture(args []string) error {
	fs := flag.NewFlagSet("auto-capture", flag.ContinueOnError)
	stdin := fs.Bool("stdin", false, "Read the summary text from stdin")
	hookEvent := fs.Bool("hook-event", false, "Read a Claude Code hook event (JSON) from stdin and summarise the transcript it points at")
	summary := fs.String("summary", "", "Session summary text")
	mode := fs.String("mode", "", "Session mode: coding, incident, migration, research, cleanup")
	memContext := fs.String("context", "", "Project or task context")
	service := fs.String("service", "", "Service or component name")
	tags := fs.String("tags", "", "Comma-separated tags")
	dryRun := fs.Bool("dry-run", false, "Show what would be captured without saving")
	jsonOut := fs.Bool("json", false, "Output as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if compilingSession() {
		return nil
	}

	input, err := resolveSessionInput(*hookEvent, *summary, *stdin, *memContext, fs.Args())
	if err != nil {
		return err
	}
	if !input.Captured {
		fmt.Println("Auto-capture skipped: " + input.skipMessage())
		return nil
	}
	summaryText, contextValue := input.Summary, input.Context

	modeValue, err := parseSessionModeValue(*mode)
	if err != nil {
		return err
	}

	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}

	unlock, err := lockSessionCapture(cfg.Memory.DBPath)
	if err != nil {
		return err
	}
	defer unlock()

	store, cleanup, err := initHookMemoryStore(cfg)
	if err != nil {
		return err
	}
	defer cleanup()

	svc := sessionclose.New(store)
	sessionSummary := memory.SessionSummary{
		Mode:    modeValue,
		Context: contextValue,
		Service: strings.TrimSpace(*service),
		Summary: summaryText,
		Tags:    parseCSVTags(*tags),
		Metadata: map[string]string{
			memory.MetadataSessionOrigin: "hook_auto_capture",
		},
	}
	// T130: the session's own id, so consolidation can tell "this session
	// again" from "a different session in the same project".
	if sid := strings.TrimSpace(input.Event.SessionID); sid != "" {
		sessionSummary.Metadata[memory.MetadataAgentSessionID] = sid
	}

	// Only checkpoints participate in LastInContext. A checkpoint cannot
	// replace a pending summary, even for an identical transcript. Keep the
	// length and noise checks and let sessionclose fold repeated summaries.
	filter := dedupConfigFrom(cfg)
	filter.Threshold = 0
	dedup, err := hooks.Check(context.Background(), store, sessionSummary, filter)
	if err != nil {
		fmt.Fprintf(os.Stderr, "dedup check failed: %v (saving anyway)\n", err)
	} else if dedup.Skip {
		store.IncrementDedupSkipped(dedup.Reason)
		fmt.Println(dedupSkipMessage("Auto-capture", dedup))
		return nil
	}

	result, err := svc.Analyze(context.Background(), sessionclose.AnalyzeRequest{
		Summary:          sessionSummary,
		DryRun:           *dryRun,
		SaveRaw:          !*dryRun,
		AutoApplyLowRisk: !*dryRun,
	})
	if err != nil {
		return err
	}

	if *jsonOut {
		return printJSON(result)
	}
	fmt.Println(sessionclose.FormatAnalysis(result))
	return nil
}

// runCheckpoint saves a raw session checkpoint (used by PreCompact hook).
func runCheckpoint(args []string) error {
	fs := flag.NewFlagSet("checkpoint", flag.ContinueOnError)
	stdin := fs.Bool("stdin", false, "Read the checkpoint text from stdin")
	hookEvent := fs.Bool("hook-event", false, "Read a Claude Code hook event (JSON) from stdin and summarise the transcript it points at")
	summary := fs.String("summary", "", "Checkpoint summary text")
	boundary := fs.String("boundary", "checkpoint", "Boundary type: checkpoint or pre_compact")
	memContext := fs.String("context", "", "Project or task context")
	service := fs.String("service", "", "Service or component name")
	tags := fs.String("tags", "", "Comma-separated tags")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if compilingSession() {
		return nil
	}

	input, err := resolveSessionInput(*hookEvent, *summary, *stdin, *memContext, fs.Args())
	if err != nil {
		return err
	}
	if !input.Captured {
		fmt.Println("Checkpoint skipped: " + input.skipMessage())
		return nil
	}
	summaryText, contextValue := input.Summary, input.Context

	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}

	unlock, err := lockSessionCapture(cfg.Memory.DBPath)
	if err != nil {
		return err
	}
	defer unlock()

	store, cleanup, err := initHookMemoryStore(cfg)
	if err != nil {
		return err
	}
	defer cleanup()

	svc := sessionclose.New(store)
	sessionSummary := memory.SessionSummary{
		Context: contextValue,
		Service: strings.TrimSpace(*service),
		Summary: summaryText,
		Tags:    parseCSVTags(*tags),
	}

	boundaryValue := strings.TrimSpace(*boundary)
	if boundaryValue == "" {
		boundaryValue = "checkpoint"
	}
	// A PreCompact event says what boundary this is; making the caller repeat
	// it in a flag is how `checkpoint --stdin` ended up filed as a plain
	// checkpoint in some configs and as pre_compact in others.
	if boundaryValue == "checkpoint" && input.Event.Name == "PreCompact" {
		boundaryValue = "pre_compact"
	}

	extraTags := []string{"session-checkpoint"}
	if boundaryValue != "checkpoint" {
		extraTags = append(extraTags, boundaryValue)
	}

	dedup, err := hooks.Check(context.Background(), store, sessionSummary, dedupConfigFrom(cfg))
	if err != nil {
		fmt.Fprintf(os.Stderr, "dedup check failed: %v (saving anyway)\n", err)
	} else if dedup.Skip {
		store.IncrementDedupSkipped(dedup.Reason)
		fmt.Println(dedupSkipMessage("Checkpoint", dedup))
		return nil
	}

	rawID, err := svc.SaveRawSummaryWithOptions(context.Background(), sessionSummary, sessionclose.RawSaveOptions{
		RecordKind: memory.RecordKindSessionCheckpoint,
		ExtraTags:  extraTags,
		Metadata:   checkpointMetadata(boundaryValue, input.Event.SessionID),
	})
	if err != nil {
		return err
	}

	fmt.Printf("Checkpoint saved as memory %s (boundary: %s)\n", rawID, boundaryValue)
	return nil
}

// dedupSkipMessage explains why a write was skipped.
//
// T90 D7: the auto-capture and checkpoint paths each carried their own copy of
// this switch, and they had already drifted — the checkpoint copy never learned
// about ReasonHookNoise (T80), so a hook-metadata-only checkpoint reported the
// bare "Checkpoint skipped" and gave the operator nothing to act on.
func dedupSkipMessage(action string, dedup hooks.DedupResult) string {
	switch dedup.Reason {
	case hooks.ReasonSimilar:
		return fmt.Sprintf("%s skipped: similar to %s (jaccard=%.2f)", action, dedup.SimilarID, dedup.Similarity)
	case hooks.ReasonEmpty:
		return action + " skipped: content too short"
	case hooks.ReasonHookNoise:
		return action + " skipped: no session content (hook metadata only)"
	default:
		return action + " skipped"
	}
}

// checkpointMetadata assembles the metadata for a checkpoint record. The agent
// session id (T130) is only written when the event carried one — a manual
// `checkpoint --summary` has no session to name.
func checkpointMetadata(boundary, sessionID string) map[string]string {
	md := map[string]string{
		memory.MetadataSessionBoundary: boundary,
		memory.MetadataSessionOrigin:   "hook_checkpoint",
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		md[memory.MetadataAgentSessionID] = sid
	}
	return md
}
