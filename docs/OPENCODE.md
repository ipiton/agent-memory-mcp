# OpenCode on Linux

Connect [OpenCode](https://opencode.ai) to agent-memory-mcp on a Linux machine. The same steps work on macOS; only the binary download differs.

OpenCode has no plugin channel for MCP servers. A server is an entry in OpenCode's own config, and `agent-memory-mcp setup opencode` writes that entry for you.

## 1. Install the binary

Pick one.

**Release archive** (amd64 and arm64, statically linked, no CGO):

```bash
VERSION=$(curl -fsSL https://api.github.com/repos/ipiton/agent-memory-mcp/releases/latest \
  | grep '"tag_name"' | head -1 | cut -d'"' -f4 | sed 's/^v//')
ARCH=$(uname -m | sed 's/x86_64/amd64/; s/aarch64/arm64/')
BASE="https://github.com/ipiton/agent-memory-mcp/releases/download/v${VERSION}"

curl -fsSLO "${BASE}/agent-memory-mcp-${VERSION}-linux-${ARCH}.tar.gz"
curl -fsSLO "${BASE}/agent-memory-mcp_${VERSION}_checksums.txt"
sha256sum --ignore-missing -c "agent-memory-mcp_${VERSION}_checksums.txt"

tar xzf "agent-memory-mcp-${VERSION}-linux-${ARCH}.tar.gz" agent-memory-mcp
install -m 0755 agent-memory-mcp ~/.local/bin/   # or sudo install … /usr/local/bin/
```

**Homebrew on Linux**: `brew install ipiton/tap/agent-memory-mcp`.

**From source** (Go toolchain, pure Go, no C compiler needed): `go install github.com/ipiton/agent-memory-mcp/cmd/agent-memory-mcp@latest`.

Check that it is on `PATH`: `command -v agent-memory-mcp`.

## 2. Configure an embedding provider

The server needs one embedding provider. On Linux the user-wide config file is `~/.config/agent-memory-mcp/config.env` (`$XDG_CONFIG_HOME` is honoured); a `.env` in the project root takes precedence over it.

```bash
mkdir -p ~/.config/agent-memory-mcp
cat > ~/.config/agent-memory-mcp/config.env <<'EOF'
# One of:
JINA_API_KEY=...
# OPENAI_API_KEY=...
# OLLAMA_BASE_URL=http://localhost:11434
EOF
chmod 600 ~/.config/agent-memory-mcp/config.env
```

Memory and the document index are stored per project under `~/.local/share/agent-memory-mcp/projects/` (`$XDG_DATA_HOME` is honoured). See [Configuration](CONFIGURATION.md) for every key and [Installation](INSTALLATION.md#local-only-mode) for a local-only setup with Ollama or llama.cpp.

## 3. Register the server in OpenCode (stdio)

Run this from the repository OpenCode should remember:

```bash
cd ~/src/your-repo
agent-memory-mcp setup opencode         # dry run: prints the entry it would add
agent-memory-mcp setup opencode --yes   # writes it
```

It edits the global config `~/.config/opencode/opencode.json`, or `opencode.jsonc` when only that one exists. Other keys and servers are kept, a timestamped backup is written next to the file, and a second run changes nothing. OpenCode starts the server itself over stdio, from the repository root, so the project's `.env` and per-project data work as they do for other agents.

The entry follows the layout the file already uses:

- a new file, or one with servers directly under `mcp`, gets the V1 entry, which every OpenCode release reads;
- a file with servers under `mcp.servers` (OpenCode V2) gets the V2 entry, without `enabled`.

```jsonc
// V1 (written into a new file)
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "memory": {
      "type": "local",
      "command": ["/bin/sh", "-lc", "cd '/home/you/src/your-repo' && MCP_HTTP_MODE=stdio exec '/home/you/.local/bin/agent-memory-mcp'"],
      "enabled": true
    }
  }
}

// V2 (written into a file that already uses mcp.servers)
{
  "mcp": {
    "servers": {
      "memory": {
        "type": "local",
        "command": ["/bin/sh", "-lc", "cd '/home/you/src/your-repo' && MCP_HTTP_MODE=stdio exec '/home/you/.local/bin/agent-memory-mcp'"]
      }
    }
  }
}
```

`MCP_HTTP_MODE=stdio` in the launcher is deliberate: it keeps the agent's process on stdio even when `config.env` sets HTTP mode for a background service.

A config with comments or trailing commas (common in `opencode.jsonc`) is not rewritten. Print the entry and paste it by hand instead:

```bash
agent-memory-mcp config opencode
```

Then restart OpenCode and check the connection:

```bash
opencode mcp list
```

Flags: `--name` (server name, default `memory`), `--root` (project root, default the current directory), `--command` (binary path), `--force` (replace the launch command of an existing entry with the same name; its other fields are kept).

The entry is global but pinned to one repository. For a second repository, either run `setup opencode --name memory-other` from it, or put the entry into that repository's own `opencode.json` by hand.

## 4. Alternative: one HTTP server, OpenCode as a remote client

Run the server once as a service and point OpenCode at its `/mcp` endpoint. This suits a team instance or several agents sharing one bank. A systemd user unit:

```ini
# ~/.config/systemd/user/agent-memory-mcp.service
[Unit]
Description=agent-memory-mcp

[Service]
Environment=MCP_HTTP_MODE=http
Environment=MCP_HTTP_HOST=127.0.0.1
Environment=MCP_HTTP_PORT=18080
ExecStart=%h/.local/bin/agent-memory-mcp serve --config %h/.config/agent-memory-mcp/config.env
Restart=on-failure

[Install]
WantedBy=default.target
```

```bash
systemctl --user daemon-reload
systemctl --user enable --now agent-memory-mcp
curl -fsS http://127.0.0.1:18080/health
```

Set `MCP_ROOT` (and `MCP_RAG_ENABLED=true`, `MCP_INDEX_DIRS=…` for document search) in `config.env`: an HTTP service has no project directory of its own. Then add a remote entry to OpenCode's config:

```jsonc
{
  "mcp": {
    "servers": {
      "memory": {
        "type": "remote",
        "url": "http://127.0.0.1:18080/mcp",
        "oauth": false,
        "headers": { "Authorization": "Bearer {env:MCP_HTTP_AUTH_TOKEN}" }
      }
    }
  }
}
```

`oauth: false` matters: OpenCode tries OAuth on remote servers by default, and agent-memory-mcp uses a bearer token instead. Drop `headers` for a loopback instance without `MCP_HTTP_AUTH_TOKEN`. A non-loopback bind requires the token; see [Shared Service](SHARED_SERVICE.md) for TLS and a reverse proxy. On an OpenCode V1 config, put the same entry directly under `mcp` with `"enabled": true`.

## Troubleshooting

- **`opencode mcp list` shows the server as failed.** Run the launcher line from the entry by hand (`/bin/sh -lc "cd … && MCP_HTTP_MODE=stdio exec …"`); it should wait for input on stdin. An immediate exit prints the reason, most often a missing embedding provider.
- **`setup opencode` writes to a file OpenCode does not read.** OpenCode reads `$XDG_CONFIG_HOME/opencode/`; `setup` always writes under `~/.config/opencode/`. With a custom `XDG_CONFIG_HOME`, use `agent-memory-mcp config opencode` and paste the entry.
- More in [Troubleshooting](TROUBLESHOOTING.md).
