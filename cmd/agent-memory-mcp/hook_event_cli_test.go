package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// withStdin points os.Stdin at a file holding the given bytes, the way a hook
// runner would.
func withStdin(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write stdin file: %v", err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open stdin file: %v", err)
	}
	original := os.Stdin
	os.Stdin = file
	t.Cleanup(func() {
		os.Stdin = original
		file.Close()
	})
}

func writeTestTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	return path
}

func hookEventJSON(t *testing.T, fields map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	return string(raw)
}

func TestResolveSessionInputReadsTheTranscriptTheEventPointsAt(t *testing.T) {
	transcript := writeTestTranscript(t,
		`{"type":"user","message":{"content":[{"type":"text","text":"why did the hook go quiet"}]}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"Close waited on the re-embed"}]}}`,
	)
	withStdin(t, hookEventJSON(t, map[string]any{
		"session_id":      "abc123def456",
		"transcript_path": transcript,
		"cwd":             "/Users/vit/Documents/Moving",
		"hook_event_name": "SessionEnd",
	}))

	input, err := resolveSessionInput(true, "", false, "", nil)
	if err != nil {
		t.Fatalf("resolveSessionInput: %v", err)
	}
	if !input.Captured {
		t.Fatal("Captured = false for an event with a readable transcript")
	}
	if !strings.Contains(input.Summary, "why did the hook go quiet") {
		t.Errorf("summary lost the conversation: %q", input.Summary)
	}
	if input.Context != "Moving" {
		t.Errorf("context = %q, want the project label %q (T130: the session id moved to metadata)", input.Context, "Moving")
	}
	if input.Event.SessionID != "abc123def456" {
		t.Errorf("event session id = %q, want it preserved for the record's metadata", input.Event.SessionID)
	}
	if input.Event.Name != "SessionEnd" {
		t.Errorf("event name = %q", input.Event.Name)
	}
}

// The regression this whole flag is about: the event object must never become
// the record. Under --hook-event prose is refused outright.
func TestResolveSessionInputRefusesProseAsAnEvent(t *testing.T) {
	withStdin(t, "we fixed the decoder today")
	if _, err := resolveSessionInput(true, "", false, "", nil); err == nil {
		t.Fatal("prose accepted as a hook event")
	}
}

// An event with no transcript is a session with nothing to save, not an error
// the hook runner should see.
func TestResolveSessionInputWithoutTranscriptCapturesNothing(t *testing.T) {
	withStdin(t, hookEventJSON(t, map[string]any{"session_id": "x", "cwd": "/tmp", "hook_event_name": "SessionEnd"}))

	input, err := resolveSessionInput(true, "", false, "", nil)
	if err != nil {
		t.Fatalf("resolveSessionInput: %v", err)
	}
	if input.Captured {
		t.Error("Captured = true with no transcript path")
	}
	if input.Context != "tmp" {
		t.Errorf("context = %q, want %q", input.Context, "tmp")
	}
}

func TestResolveSessionInputMissingTranscriptFileCapturesNothing(t *testing.T) {
	withStdin(t, hookEventJSON(t, map[string]any{
		"transcript_path": filepath.Join(t.TempDir(), "gone.jsonl"),
		"cwd":             "/tmp",
		"hook_event_name": "SessionEnd",
	}))

	input, err := resolveSessionInput(true, "", false, "", nil)
	if err != nil {
		t.Fatalf("a missing transcript must not fail the hook: %v", err)
	}
	if input.Captured {
		t.Error("Captured = true for a transcript that does not exist")
	}
}

// Without the flag nothing changes: stdin is the summary text, as every
// existing invocation expects.
func TestResolveSessionInputKeepsTheTextContract(t *testing.T) {
	withStdin(t, "  released 0.13.1 and fixed the gate  ")

	input, err := resolveSessionInput(false, "", true, "release", nil)
	if err != nil {
		t.Fatalf("resolveSessionInput: %v", err)
	}
	if input.Summary != "released 0.13.1 and fixed the gate" {
		t.Errorf("summary = %q", input.Summary)
	}
	if input.Context != "release" {
		t.Errorf("context = %q, want the flag value", input.Context)
	}
	if !input.Captured {
		t.Error("Captured = false on the text path")
	}
}

// The generated configuration is the contract most users get; it must not hand
// them the shape that stored 1102 event objects.
func TestGeneratedHooksConfigUsesTheEventContract(t *testing.T) {
	cfg, err := buildHooksConfig("/usr/local/bin/agent-memory-mcp")
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"SessionEnd", "PreCompact"} {
		entries := cfg[hook]
		if len(entries) != 1 {
			t.Fatalf("%s: %d entries, want 1", hook, len(entries))
		}
		command := entries[0].Hooks[0].Command + " " + strings.Join(entries[0].Hooks[0].Args, " ")
		if !strings.Contains(command, "--hook-event") {
			t.Errorf("%s command = %q, want --hook-event", hook, command)
		}
		if strings.Contains(command, "--stdin") {
			t.Errorf("%s command still passes --stdin: %q", hook, command)
		}
	}
}

func TestSessionEndAfterPreCompact(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MCP_DATA_PATH", dir)
	t.Setenv("MCP_MEMORY_DB_PATH", filepath.Join(dir, "test.db"))
	t.Setenv("MCP_CHECKPOINT_DEDUP_DISABLED", "false")
	t.Setenv("MCP_CHECKPOINT_DEDUP_MIN_CHARS", "100")
	t.Setenv("MCP_CHECKPOINT_DEDUP_THRESHOLD", "0.9")
	t.Setenv("MCP_COMPILE_BACKGROUND", "false")
	t.Setenv("MCP_EMBEDDING_MODE", "local-only")
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()
	t.Setenv("OLLAMA_BASE_URL", server.URL)
	t.Setenv(envCompiling, "")

	capture := func(action func([]string) error, args ...string) string {
		t.Helper()
		var err error
		out := captureStdout(t, func() { err = action(args) })
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run := func(event, body string) string {
		t.Helper()
		line := hookEventJSON(t, map[string]any{"type": "user", "message": map[string]any{"content": body}})
		withStdin(t, hookEventJSON(t, map[string]any{
			"session_id": "same-session", "cwd": dir, "hook_event_name": event,
			"transcript_path": writeTestTranscript(t, line),
		}))
		action := runAutoCapture
		if event == "PreCompact" {
			action = runCheckpoint
		}
		return capture(action, "--hook-event")
	}
	pending := func() string { return capture(runContextInject) }

	const body = "The offline importer uses the green queue. Keep the staging copy until all records arrive and verify the checksum before switching readers."
	run("PreCompact", body)
	if !strings.Contains(run("PreCompact", body), "skipped: similar") {
		t.Fatal("duplicate checkpoint was not filtered")
	}
	if strings.Contains(pending(), "[pending]") {
		t.Fatal("checkpoint queued as a summary")
	}
	run("SessionEnd", body)
	run("SessionEnd", body)
	if got := pending(); strings.Count(got, "## [pending]") != 1 || !strings.Contains(got, "green queue") {
		t.Fatalf("want one pending summary, got %q", got)
	}
	run("SessionEnd", body+" Revision X947.")
	if got := pending(); strings.Count(got, "## [pending]") != 1 || !strings.Contains(got, "X947") {
		t.Fatalf("missing updated summary: %q", got)
	}
}
