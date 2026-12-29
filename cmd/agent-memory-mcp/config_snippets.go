package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const shellLauncher = "/bin/sh"

type clientConfigOptions struct {
	ServerName  string
	ProjectRoot string
	Command     string
}

func runConfig(args []string) error {
	fs := flag.NewFlagSet("config", flag.ContinueOnError)
	name := fs.String("name", "memory", "Server name in the client config")
	root := fs.String("root", "", "Project root to run from (default: current directory)")
	command := fs.String("command", defaultConfigCommand(), "Executable to launch")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if fs.NArg() != 1 {
		fs.Usage()
		return errors.New("target client is required: claude-desktop, cursor, codex, or opencode")
	}

	projectRoot := *root
	if projectRoot == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		projectRoot = cwd
	}

	snippet, configPath, err := generateClientConfig(fs.Arg(0), clientConfigOptions{
		ServerName:  *name,
		ProjectRoot: projectRoot,
		Command:     *command,
	})
	if err != nil {
		return err
	}

	if configPath != "" {
		fmt.Fprintf(os.Stderr, "Paste into %s\n\n", configPath)
	}
	fmt.Fprintf(os.Stderr, "Suggested workflow:\n%s\n\n", workflowHintSnippet())
	fmt.Println(snippet)
	return nil
}

func generateClientConfig(target string, opts clientConfigOptions) (snippet string, configPath string, err error) {
	projectRoot, err := filepath.Abs(opts.ProjectRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolve project root: %w", err)
	}
	if opts.ServerName == "" {
		opts.ServerName = "memory"
	}
	if opts.Command == "" {
		opts.Command = "agent-memory-mcp"
	}

	if !serverNamePattern.MatchString(opts.ServerName) {
		return "", "", errors.New("invalid server name")
	}
	launcher, err := clientLauncher(projectRoot, opts.Command)
	if err != nil {
		return "", "", err
	}

	switch strings.ToLower(target) {
	case "claude-desktop", "claude":
		snippet, err = jsonConfigSnippet(opts.ServerName, launcher)
		if err != nil {
			return "", "", err
		}
		if runtime.GOOS == "windows" {
			return snippet, filepath.Join(roamingAppData(os.Getenv("USERPROFILE")), "Claude", "claude_desktop_config.json"), nil
		}
		return snippet, "~/Library/Application Support/Claude/claude_desktop_config.json", nil
	case "cursor":
		snippet, err = jsonConfigSnippet(opts.ServerName, launcher)
		if err != nil {
			return "", "", err
		}
		return snippet, "~/.cursor/mcp.json", nil
	case "codex":
		path := "~/.codex/config.toml"
		if runtime.GOOS == "windows" && filepath.IsAbs(os.Getenv("CODEX_HOME")) {
			path = filepath.Join(os.Getenv("CODEX_HOME"), "config.toml")
		}
		return codexConfigSnippet(opts.ServerName, launcher), path, nil
	case "opencode":
		snippet, err = openCodeConfigSnippet(opts.ServerName, launcher)
		if err != nil {
			return "", "", err
		}
		return snippet, "~/.config/opencode/opencode.json", nil
	default:
		return "", "", fmt.Errorf("unsupported client %q: use claude-desktop, cursor, codex, or opencode", target)
	}
}

// openCodeConfigSnippet prints the same V1 entry `setup opencode` writes into
// a new file: OpenCode V1 and V2 both read it.
func openCodeConfigSnippet(serverName string, launcher launchSpec) (string, error) {
	target, _ := findAgentTarget("opencode")
	payload := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"mcp":     map[string]any{serverName: launchEntry(target, launcher)},
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // keep the launcher's "&&" readable
	enc.SetIndent("", "  ")
	if err := enc.Encode(payload); err != nil {
		return "", fmt.Errorf("marshal config snippet: %w", err)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

func jsonConfigSnippet(serverName string, launcher launchSpec) (string, error) {
	payload := map[string]any{
		"mcpServers": map[string]any{
			serverName: map[string]any{
				"command": launcher.command, "args": launcher.args,
			},
		},
	}

	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal config snippet: %w", err)
	}
	return string(data), nil
}

func codexConfigSnippet(serverName string, launcher launchSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[mcp_servers.%s]\n", serverName)
	fmt.Fprintf(&b, "command = %s\n", strconv.Quote(launcher.command))
	args := make([]string, len(launcher.args))
	for i, value := range launcher.args {
		args[i] = strconv.Quote(value)
	}
	fmt.Fprintf(&b, "args = [%s]\n", strings.Join(args, ", "))
	return b.String()
}

type launchSpec struct {
	command string
	args    []string
}

func clientLauncher(root, command string) (launchSpec, error) {
	if runtime.GOOS == "windows" {
		bin, err := windowsExecutable(command)
		if err != nil {
			return launchSpec{}, err
		}
		return launchSpec{bin, []string{"serve-stdio", root}}, nil
	}
	return launchSpec{shellLauncher, []string{"-lc", buildShellLauncher(root, command)}}, nil
}

// Keep executable and path separate. Clients start this process without a shell.
func windowsExecutable(command string) (string, error) {
	if strings.TrimSpace(command) == "" || strings.ContainsAny(command, "\x00\r\n\"") {
		return "", errors.New("expected an executable path")
	}
	if filepath.Ext(command) == "" {
		command += ".exe"
	}
	if !strings.EqualFold(filepath.Ext(command), ".exe") {
		return "", errors.New("Windows requires an .exe, not a shell command")
	}
	return filepath.Abs(command)
}

// buildShellLauncher pins MCP_HTTP_MODE=stdio: an agent always talks to this
// process over stdio, but the config chain merges the Homebrew config.env,
// which sets MCP_HTTP_MODE=http for the background service — so the launched
// process used to bind :18080, collide with that service and never answer the
// agent (T159). The environment beats every config file.
func buildShellLauncher(projectRoot string, command string) string {
	return fmt.Sprintf("cd %s && MCP_HTTP_MODE=stdio exec %s", shellQuote(projectRoot), shellQuote(command))
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func defaultConfigCommand() string {
	path, err := os.Executable()
	if err != nil {
		return "agent-memory-mcp"
	}
	if runtime.GOOS == "windows" {
		return path
	}
	// Use the symlink path (e.g. /opt/homebrew/bin/agent-memory-mcp)
	// instead of the resolved Cellar path, so hooks survive brew upgrades.
	if filepath.Base(path) == "agent-memory-mcp" && !strings.Contains(path, string(filepath.Separator)+"go-build") {
		return path
	}
	return "agent-memory-mcp"
}

func workflowHintSnippet() string {
	return strings.Join([]string{
		"- start sessions with summarize_project_context or project_bank_view",
		"- end sessions with close_session or review_session_changes",
		"- apply low-risk updates with accept_session_changes",
		"- fall back to raw-only capture when consolidation is too ambiguous",
	}, "\n")
}
