package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsNativeSetup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "Roaming"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex home"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "custom claude"))
	bin := filepath.Join(home, "O'Brien & тест", "agent-memory-mcp.exe")
	root := filepath.Join(home, "docs [v1 & $x")
	for _, target := range agentTargets {
		t.Run(target.Name, func(t *testing.T) {
			path := target.Path(home, "windows")
			switch target.Name {
			case "claude-code":
				path = filepath.Join(home, "custom claude", ".claude.json")
			case "codex":
				path = filepath.Join(home, "codex home", "config.toml")
			case "vscode":
				path = filepath.Join(home, "Roaming", "Code", "User", "mcp.json")
			}
			argv := []string{target.Name, "--command", bin, "--root", root}
			if err := runSetup(argv); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatal("preview modified target")
			}
			if err := runSetup(append(argv, "--yes")); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "/bin/sh") {
				t.Fatal("POSIX shell in Windows config")
			}
			spec := launchSpec{bin, []string{"serve-stdio", root}}
			if target.Format == formatCodexTOML {
				if string(data) != codexConfigSnippet("memory", spec) {
					t.Fatal("unexpected TOML")
				}
			} else {
				var doc map[string]json.RawMessage
				if err = json.Unmarshal(data, &doc); err != nil {
					t.Fatal(err)
				}
				var servers map[string]map[string]any
				if err = json.Unmarshal(doc[containerKey(target.Format)], &servers); err != nil {
					t.Fatal(err)
				}
				if !launchFieldsEqual(servers["memory"], launchEntry(target, spec)) {
					t.Fatal("lost executable or root")
				}
			}
			if err := runSetup(append(argv, "--yes")); err != nil {
				t.Fatal(err)
			}
			assertBytes(t, path, string(data), "repeat changed setup")
			if len(backups(t, path)) != 0 {
				t.Fatal("repeat made backup")
			}
		})
	}
	settings := filepath.Join(home, "custom claude", "settings.json")
	original := "{\"model\":\"keep\",\"hooks\":{\"SessionEnd\":[{\"hooks\":[{\"type\":\"command\",\"command\":\"other.exe\"}]}]}}"
	writeFixture(t, settings, original)
	for range 2 {
		if err := runSetup([]string{"--command", bin}); err != nil {
			t.Fatal(err)
		}
	}
	saved := backups(t, settings)
	if len(saved) != 1 {
		t.Fatalf("backups: %d", len(saved))
	}
	assertBytes(t, saved[0], original, "wrong backup")
	doc, err := readJSONFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if got := eventCommands(doc, "SessionEnd"); len(got) != 2 || got[0] != "other.exe" || got[1] != bin || doc["model"] != "keep" {
		t.Fatal("unrelated config lost or duplicate")
	}
	if err := runSetup([]string{"--command", "bad.cmd"}); err == nil {
		t.Fatal("accepted shell shim")
	}
}

func TestWindowsHookMatchesEvent(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "agent-memory-mcp.exe")
	data, err := json.Marshal(nativeHooks(bin))
	if err != nil {
		t.Fatal(err)
	}
	var hooks map[string]any
	if err := json.Unmarshal(data, &hooks); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{"hooks": hooks}
	entry := hooks["SessionStart"].([]any)[0].(map[string]any)["hooks"].([]any)[0].(map[string]any)
	entry["args"] = []any{"context-inject", "--limit", "3"}
	if !hooksAlreadyConfigured(settings, bin) {
		t.Fatal("custom arguments should survive setup")
	}
	entry["args"] = []any{"checkpoint", "--hook-event"}
	if hooksAlreadyConfigured(settings, bin) {
		t.Fatal("SessionStart accepted a PreCompact command")
	}
}
