package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func expectedLauncher(t *testing.T, command string) launchSpec {
	t.Helper()
	root, err := filepath.Abs("/tmp/project")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		bin, err := filepath.Abs(command + ".exe")
		if err != nil {
			t.Fatal(err)
		}
		return launchSpec{bin, []string{"serve-stdio", root}}
	}
	return launchSpec{shellLauncher, []string{"-lc", "cd '" + root + "' && MCP_HTTP_MODE=stdio exec '" + command + "'"}}
}

func TestGenerateClientConfigClaudeDesktop(t *testing.T) {
	snippet, configPath, err := generateClientConfig("claude-desktop", clientConfigOptions{
		ServerName:  "memory",
		ProjectRoot: "/tmp/project",
		Command:     "/usr/local/bin/agent-memory-mcp",
	})
	if err != nil {
		t.Fatalf("generateClientConfig: %v", err)
	}
	wantPath := "~/Library/Application Support/Claude/claude_desktop_config.json"
	if runtime.GOOS == "windows" {
		wantPath = filepath.Join(roamingAppData(os.Getenv("USERPROFILE")), "Claude", "claude_desktop_config.json")
	}
	if configPath != wantPath {
		t.Fatalf("configPath = %q", configPath)
	}

	var payload map[string]map[string]struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal([]byte(snippet), &payload); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	server := payload["mcpServers"]["memory"]
	expected := expectedLauncher(t, "/usr/local/bin/agent-memory-mcp")
	if server.Command != expected.command {
		t.Fatalf("command = %q, want %q", server.Command, expected.command)
	}
	if len(server.Args) != 2 {
		t.Fatalf("args len = %d, want 2", len(server.Args))
	}
	if server.Args[0] != expected.args[0] {
		t.Fatalf("args[0] = %q, want %q", server.Args[0], expected.args[0])
	}
	if want := expected.args[1]; server.Args[1] != want {
		t.Fatalf("args[1] = %q, want %q", server.Args[1], want)
	}
}

func TestGenerateClientConfigOpenCode(t *testing.T) {
	snippet, configPath, err := generateClientConfig("opencode", clientConfigOptions{
		ServerName:  "memory",
		ProjectRoot: "/tmp/project",
		Command:     "/usr/local/bin/agent-memory-mcp",
	})
	if err != nil {
		t.Fatalf("generateClientConfig: %v", err)
	}
	if configPath != "~/.config/opencode/opencode.json" {
		t.Fatalf("configPath = %q", configPath)
	}
	if strings.Contains(snippet, "\\u0026") {
		t.Fatalf("snippet escapes &&, people paste it by hand:\n%s", snippet)
	}

	var payload struct {
		MCP map[string]struct {
			Type    string   `json:"type"`
			Command []string `json:"command"`
			Enabled bool     `json:"enabled"`
		} `json:"mcp"`
	}
	if err := json.Unmarshal([]byte(snippet), &payload); err != nil {
		t.Fatalf("json.Unmarshal: %v\n%s", err, snippet)
	}
	server := payload.MCP["memory"]
	expected := expectedLauncher(t, "/usr/local/bin/agent-memory-mcp")
	want := append([]string{expected.command}, expected.args...)
	if server.Type != "local" || !server.Enabled || strings.Join(server.Command, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("server = %+v, want local, enabled, command %q", server, want)
	}

	// The snippet is the entry `setup opencode` writes, so a pasted config is
	// recognised as already configured.
	target, _ := findAgentTarget("opencode")
	home := t.TempDir()
	writeFixture(t, target.Path(home, "linux"), snippet)
	r, err := setupAgent(target, home, "linux", agentSetupOptions{ServerName: "memory", Launcher: expected})
	if err != nil || r.Action != "unchanged" {
		t.Fatalf("setup on the pasted snippet = %+v, %v; want unchanged", r, err)
	}
}

func TestGenerateClientConfigCodex(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	snippet, configPath, err := generateClientConfig("codex", clientConfigOptions{
		ServerName:  "memory",
		ProjectRoot: "/tmp/project",
		Command:     "agent-memory-mcp",
	})
	if err != nil {
		t.Fatalf("generateClientConfig: %v", err)
	}
	if configPath != "~/.codex/config.toml" {
		t.Fatalf("configPath = %q", configPath)
	}

	if !strings.Contains(snippet, `[mcp_servers.memory]`) {
		t.Fatalf("snippet = %q, want mcp_servers section", snippet)
	}
	expected := expectedLauncher(t, "agent-memory-mcp")
	if !strings.Contains(snippet, "command = "+strconv.Quote(expected.command)) {
		t.Fatalf("snippet = %q, want launcher command", snippet)
	}
	if !strings.Contains(snippet, "args = ["+strconv.Quote(expected.args[0])+", "+strconv.Quote(expected.args[1])+"]") {
		t.Fatalf("snippet = %q, want launcher args", snippet)
	}
}

func TestGenerateClientConfigRejectsUnknownClient(t *testing.T) {
	_, _, err := generateClientConfig("unknown", clientConfigOptions{
		ServerName:  "memory",
		ProjectRoot: "/tmp/project",
		Command:     "agent-memory-mcp",
	})
	if err == nil {
		t.Fatal("expected error for unknown client")
	}
}

func TestShellQuoteEscapesSingleQuotes(t *testing.T) {
	got := shellQuote(`/tmp/it's/project`)
	want := `'/tmp/it'"'"'s/project'`
	if got != want {
		t.Fatalf("shellQuote = %q, want %q", got, want)
	}
}

func TestWorkflowHintSnippetMentionsSessionCloseFlow(t *testing.T) {
	hint := workflowHintSnippet()
	for _, expected := range []string{
		"summarize_project_context",
		"project_bank_view",
		"close_session",
		"accept_session_changes",
		"raw-only",
	} {
		if !strings.Contains(hint, expected) {
			t.Fatalf("workflow hint missing %q:\n%s", expected, hint)
		}
	}
}
