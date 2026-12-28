# Claude Code Hooks Integration

`agent-memory-mcp` ships with three Claude Code hooks that capture session knowledge automatically — no manual `store_memory` calls required.

| Hook | When it fires | What it does |
|------|---------------|--------------|
| `SessionStart`  | Claude Code starts a session in the project | Injects recent memories and pending raw summaries into the system prompt via `agent-memory-mcp context-inject` |
| `SessionEnd`    | Session ends (user closes, agent exits) | Reads the hook event, summarises the transcript it points at, and runs the extract → plan → apply pipeline via `agent-memory-mcp auto-capture --hook-event` |
| `PreCompact`    | Claude Code is about to compress context | Saves a raw checkpoint (`agent-memory-mcp checkpoint --hook-event`) so nothing is lost when the conversation is summarised |

Together these turn Claude Code into a memory-aware shell: every session contributes back to the project memory, every new session starts with relevant context surfaced.

The [Claude Code plugin](PLUGIN.md) ships the same hooks. If the hooks from `setup` are in place, the plugin's stand aside, so a session is captured once.

## Quick install

```bash
agent-memory-mcp setup
```

This merges the hook entries into `~/.claude/settings.json`, preserving any existing hooks. **Restart Claude Code** afterwards — hooks load at process start.

Useful flags:

- `--dry-run` — print the resulting `settings.json` without writing it
- `--force` — overwrite existing entries (use after `brew upgrade` so the binary path is refreshed)
- `--command /custom/path/to/agent-memory-mcp` — override the binary path (default: the binary that's running `setup`)

After install, verify:

```bash
jq '.hooks' ~/.claude/settings.json
```

## Manual install

If you prefer to copy-paste into `settings.json` yourself:

```bash
agent-memory-mcp hooks-config --json
```

This prints a JSON fragment ready to merge into the `hooks` block. Example output:

```json
{
  "SessionStart": [
    {
      "hooks": [
        {
          "type": "command",
          "command": "'/usr/local/bin/agent-memory-mcp' context-inject; '/usr/local/bin/agent-memory-mcp' compile --detach"
        }
      ]
    }
  ],
  "SessionEnd": [
    {
      "hooks": [
        {
          "type": "command",
          "command": "'/usr/local/bin/agent-memory-mcp' auto-capture --hook-event; '/usr/local/bin/agent-memory-mcp' compile --detach"
        }
      ]
    }
  ],
  "PreCompact": [
    {
      "hooks": [
        {
          "type": "command",
          "command": "'/usr/local/bin/agent-memory-mcp' checkpoint --hook-event"
        }
      ]
    }
  ]
}
```

⚠️ Before this format, `setup` and `hooks-config` wrote each hook straight into the event's array. Claude Code skips such an entry, with a warning at startup, so those hooks never ran. Run `agent-memory-mcp setup` again: it replaces them without `--force`.

The `setup` subcommand is just `hooks-config` plus a JSON merge into `~/.claude/settings.json` — they produce the same hook entries.

## What each hook actually does

### `SessionStart` — `context-inject`

Lightweight read-only path: opens `MCP_MEMORY_DB_PATH` in WAL `mode=ro` and prints two sections to stdout:

1. **Session Context** — recent knowledge items (excludes session summaries / checkpoints / review-queue records), filtered by `--context` and `--service` if provided. As in ordinary recall, a replaced entry is hidden while its successor exists. Default `--limit 10`, content truncated to 500 chars per entry.
2. **Pending session summaries** — raw `session_summary` records that are not yet tagged `compiled`. Includes inline instructions for the agent to extract reusable knowledge with `store_decision` / `store_memory` and tag the source as `compiled` once processed.

Why: Claude Code injects stdout into the system prompt, so the agent starts the session already aware of recent work.

With `MCP_COMPILE_BACKGROUND=true` the second section becomes one line with the number of pending summaries, and nothing asks the session's model to process them.

### Background compilation

`agent-memory-mcp compile` does for pending summaries what the second section above asks the main model to do, outside its context: one headless `claude -p` per summary, with no tools, MCP servers or session history. The answer must be JSON with `decision`, `fact`, `procedure`, `dead_end` and `noise` items. Everything but noise is stored like the matching `store_*` tool would store it, with the summary's id in `derived_from` and `conversational` provenance, and the summary gets the tag `compiled`.

- **Hooks.** The plugin and `setup` run `compile --detach` after `auto-capture` on `SessionEnd`, and after `context-inject` on `SessionStart` in case an earlier run did not finish. `--detach` returns at once. It starts nothing if `MCP_COMPILE_BACKGROUND` is off or the queue is empty. The plugin turns the variable on; with `setup` it stays off until you set it.
- **One run at a time.** A lock in the data directory makes a second run exit. A run takes 10 summaries, newest first (`--limit`), so a long backlog drains over several sessions.
- **Failures.** A summary whose answer is not valid stays pending and is tried again on later runs; after 3 bad answers it gets the tag `compile-failed` and leaves the queue. If `claude` itself fails, the run stops with no attempt counted. A background run writes to `compile.log` next to the diagnostics log.
- **No recursion.** The child runs with `AMM_COMPILING=1`, and `context-inject`, `auto-capture`, `checkpoint` and `compile` exit at once when they see it.
- **Cost.** Each summary is one call on your Claude account, about 7 s with `haiku`. With the plugin's hooks that is up to 20 calls per session while a backlog lasts.
- **Old summaries.** A run skips summaries older than 7 days, and the line in `context-inject` does not count them, so turning this on over an old bank does not spend a call on each. They stay pending: `compile --max-age 0` takes them, 10 per run unless `--limit` says otherwise. The cutoff goes by calendar date.
- **`claude` not found.** Hooks of an app started from the GUI may have a short `PATH`. Set `MCP_COMPILE_CLAUDE_BIN` to the full path.

### What a hook receives on stdin

Claude Code does not pipe the conversation to a hook. It writes a small JSON
event describing it:

```json
{"session_id":"…","transcript_path":"…","cwd":"…","hook_event_name":"SessionEnd","reason":"other"}
```

`--hook-event` is what reads that shape: the event is parsed, the transcript at
`transcript_path` is read, and the conversation is condensed into the record —
last 40 messages, 1500 characters each, 12000 in total, text blocks only (tool
calls, thinking blocks and injected `<system-reminder>` context are dropped).

The context label defaults to the working directory's name (`Moving`), and the
session's own id is written to the record's metadata as `agent_session_id`.
`sessionclose` folds records sharing a context within six hours into the first
one and only replaces the text at 0.95 lexical overlap — which two different
sessions never reach — so consolidation matches on that id: the same session
closing twice folds, two sessions in one evening do not. Pass `--context` to
override the label.

⚠️ Records written by 0.13.2 carry the session id **in the label** instead
(`Moving-abc123de`), because the id had nowhere else to live at the time. They
stay where they are: `recall_memory --context Moving` matches exactly and will
not return them.

⚠️ `--stdin` still means what it always meant: **stdin is the summary text**.
Wiring a Claude Code hook to `--stdin` stores the event object itself as the
session record — one live bank accumulated 1102 such records over 40 days before
this flag existed. Under `--hook-event`, prose on stdin is rejected with an
error rather than stored.

### `SessionEnd` — `auto-capture`

Summarises the transcript named by the event and runs the `sessionclose` pipeline:

1. **Filter** — skip empty, short or noise-only input. A recent checkpoint never suppresses a final summary. Repeated endings with the same project context and session ID fold into one summary.
2. **Extract** — the raw summary is saved as a `session_summary` memory record.
3. **Plan** — proposed `new` / `update` / `merge` / `outdate` / `raw_only` actions are computed with rationale.
4. **Apply** — low-risk actions auto-apply; risky ones go to the review queue (visible via `project_bank_view view=review_queue`).

CLI flags mirror the `close-session` subcommand (`--mode coding|incident|migration|research|cleanup`, `--context`, `--service`, `--tags`).

### `PreCompact` — `checkpoint`

Saves a `session_checkpoint` memory record with `boundary=pre_compact` — under
`--hook-event` the boundary comes from the event's own `hook_event_name`, so it
no longer has to be repeated in a flag. This is a crash/compression safety net: even if the in-conversation summary is later compressed away, the raw checkpoint stays in the memory store and can be recalled with `recall_memory tags=session-checkpoint`.

The checkpoint uses the same content checks as `auto-capture`. It also skips text similar to the most recent checkpoint in the same context within the configured window.

## Tuning

The hook commands inherit env from your shell, so any `MCP_*` env that affects the CLI applies. Most relevant:

| Env | What it changes |
|-----|------------------|
| `MCP_MEMORY_DB_PATH` | Which DB the hooks read/write |
| `MCP_CHECKPOINT_DEDUP_THRESHOLD` | Jaccard cutoff above which `checkpoint` skips the write (default `0.9`) |
| `MCP_CHECKPOINT_DEDUP_WINDOW` | Look-back window for dedup comparison (default `10m`) |
| `MCP_CHECKPOINT_DEDUP_MIN_CHARS` | Minimum content length for checkpoints and final summaries (default `100`) |
| `MCP_CHECKPOINT_DEDUP_DISABLED` | Bypass dedup for the hook CLI (default `false`) |

To pin a specific project root for the hook (useful if Claude Code's CWD is unpredictable), wrap the command:

```json
{
  "type": "command",
  "command": "cd /path/to/project && /usr/local/bin/agent-memory-mcp context-inject"
}
```

## Uninstall / rollback

There is no destructive uninstall — the hooks live in `~/.claude/settings.json`, so editing that file rolls them back:

```bash
# Backup before editing
cp ~/.claude/settings.json ~/.claude/settings.json.bak

# Drop the three keys
jq 'del(.hooks.SessionStart, .hooks.SessionEnd, .hooks.PreCompact)' \
  ~/.claude/settings.json > ~/.claude/settings.json.tmp \
  && mv ~/.claude/settings.json.tmp ~/.claude/settings.json
```

Memory data itself is unaffected — `MCP_MEMORY_DB_PATH` keeps everything captured by previous hook runs.

## Troubleshooting

**Hooks do not run after install.** Restart Claude Code. Hooks are loaded at process start.

**Hooks run but nothing appears in memory.** Check the binary path is correct and resolves from Claude Code's `$PATH`:

```bash
agent-memory-mcp setup --dry-run | jq '.hooks.SessionStart[0].hooks[0].command'
```

If the path is `agent-memory-mcp` (no leading `/`) and Claude Code can't find it, re-run `agent-memory-mcp setup --force --command "$(which agent-memory-mcp)"`.

**`checkpoint` reports "skipped: similar to …"** — the most recent checkpoint already covers similar text. Raise the threshold to keep more changes. This comparison does not apply to `SessionEnd`.

**`context-inject` returns nothing on a fresh project.** It only reads existing knowledge. Store one entry first (`agent-memory-mcp store -content "…" -type semantic`) and the next session start will pick it up.

## See also

- [Recommended Workflows](WORKFLOWS.md) — what to paste into `CLAUDE.md` so the agent uses these tools well
- [CLI commands](CLI.md#cli-commands) — full reference for `setup`, `hooks-config`, `context-inject`, `auto-capture`, `checkpoint`
- [docs/MCP_TOOLS.md](MCP_TOOLS.md) — JSON examples for the underlying memory tools
