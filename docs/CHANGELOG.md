# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed

- The Claude Code plugin reports a failed download of the server as a download error on macOS 27. The system `curl` returns success for some failed transfers when `--retry` is used, so the message was a checksum mismatch.

## [0.21.0] - 2026-12-29

### Added

- The binary builds and runs natively on Windows. `setup` and the seven `setup <agent>` targets write commands that start the executable directly, without a POSIX shell, through the new `serve-stdio <dir>` command. See [Windows](INSTALLATION.md#windows). Release archives still cover macOS and Linux only: on Windows, build it with `go build ./cmd/agent-memory-mcp`. The Claude Code plugin does not support Windows yet.

### Changed

- `MCP_TASK_ARCHIVE_ROOTS` and `--roots` are split the way the operating system splits `PATH`: a semicolon on Windows, still a colon on macOS and Linux.
- Checking a large corpus for changes no longer reads every file. The server remembers each file's modification time and size and reads, redacts and splits only new or changed files, so `index_documents` and the periodic check are fast when little has changed. On a 12,585-file corpus a repeated scan went from 21 s to 0.1 s. The first scan after a start or a config reload is still full. A file replaced with one of the same size and modification time is noticed after the next restart.
- Document search no longer ranks recently modified files higher. The boost used the file's modification time, which a clone or checkout resets, so the same repository could rank differently on two machines. On 313 questions over a 12,585-file corpus the average did not move (MRR 0.5244 before, 0.5240 after). The debug field `recency_boost` is gone; `last_modified` and the displayed `freshness` are still returned.

### Removed

- `steward_run` no longer runs the pairwise contradiction scan. It could only see pairs that were already resolved, and resolving a pair archives the old entry, which the scan skips: on a live bank it found nothing in 172 million pairs. The `semantic_conflicts` scope, the `flag_contradiction` action and the `contradictions_found` counter are gone. Conflicts between canonical entries and between statuses are still reported, and existing `contradiction_candidate` inbox items can still be resolved.

### Fixed

- Session start no longer injects knowledge that was explicitly superseded.
- The `SessionEnd` summary is kept when a `PreCompact` checkpoint already captured the same transcript.
- When Ollama cannot be reached, a connection that times out is no longer retried, just as a refused one was not. A slow answer after connecting and HTTP 503 are still retried.

## [0.20.0] - 2026-12-13

### Added

- `make test` and CI fail when a registered MCP tool has no catalog row in [MCP_TOOLS.md](MCP_TOOLS.md), or when the catalog lists a tool the server does not register. The failure names the tools. The catalog now covers `resolve_review_queue` and `recount_references`.
- The evaluation harness can compare three rerank arms on one index: hybrid, rerank replacing the hybrid order, and RRF of the two. Run `make eval-rerank`; MRR deltas carry a 95% bootstrap interval. Server ranking and rerank settings are unchanged.
- The retrieval eval QA set has negative queries, which the corpus cannot answer: six `decoy` and five `off-domain` questions, marked by an empty `expected_doc_ids`. They are left out of Hit@5 and MRR, so the regression gate is unchanged. The metrics report a `negatives` block: the share of such queries that search answers with nothing, the share above the `0.1` noise floor, the spread of the best raw cosine for negative and positive queries, and what thresholds from 0.1 to 0.9 would silence. The server has no similarity threshold; this only measures. See [negative queries](RAG_EVAL.md#negative-queries).
- macOS watchdog for the local launchd services the memory banks depend on: `deploy/macos/memory-watchdog.sh` with a launchd agent template and a service list. Every 5 minutes it notifies about a service that is not loaded, a restart loop, a health URL failing 3 passes in a row, a down embedder (one alert for all banks), a failed periodic job, and the watchdog itself not running. See [Watchdog for local daemons](INSTALLATION.md#watchdog-for-local-daemons-optional); logic is covered by `make memory-watchdog-smoke`.
- `agent-memory-mcp config opencode` prints the OpenCode entry to paste by hand, and [OpenCode on Linux](OPENCODE.md) covers the binary, config locations and HTTP mode as a remote server.

### Changed

- `make eval-recall` now recalls 50 results per query and also reports Hit@10, Hit@20 and Hit@50, plus where the expected record ranked for each Hit@5 miss: 6–10, 11–20, 21–50, or not in the top 50. Hit@5 and MRR are still scored on the first five results and do not change.
- `steward_run` finishes the contradiction scan faster: the cheap contradiction signals are checked before the embedding similarity, so pairs without a signal no longer cost a cosine. Findings, their order and the per-group limit are unchanged.
- `semantic_search` ranks vectors about three times faster: stored vector norms are computed once on write instead of on every query, and the dot product runs in parallel partial sums. On a 120k-chunk index the vector phase went from 121–144 ms to 42–50 ms per query. Scores are unchanged up to floating-point rounding, results the same.
- `semantic_search` runs its keyword phase about a third faster on a 120k-chunk index (about 115 to 75 ms of CPU per query, 20 typical queries). Two changes: Russian function words (`как`, `в`, `для`, `при`, `и` and the like) no longer enter the keyword query, since each of them matched most of the corpus and FTS5 scores every match (about 115 to 88 ms), and the keyword index is merged into one segment in the background, at most once a day after an indexing run that changed something (to about 65 ms; a single merge of the live index takes about 8 seconds, in short slices so other writers are not blocked; a merge that does not finish is not recorded, so the next indexing run tries again). A query made only of function words is still searched as written. Results for queries without Russian function words are identical; for those with them the keyword top 10 shifts as grammar words stop contributing.
- `setup opencode` follows the layout of the existing config: a file with servers under `mcp.servers` (OpenCode V2) gets a V2 entry without `enabled`, any other file keeps getting the V1 entry. An existing `opencode.jsonc` is edited in place when there is no `opencode.json`, instead of creating one next to it.

### Fixed

- The retrieval eval gives the same numbers in every checkout of one revision. It used to read the corpus files' modification times into the recency boost, so a long-lived clone scored MRR 0.9091 and a fresh worktree 0.8788. The harness now indexes a copy whose files all share one fixed time; the committed baseline is refreshed to MRR 0.8788, Hit@5 unchanged at 0.9394. Server ranking is unchanged.

## [0.19.1] - 2026-11-24

### Fixed

- Markdown files named `deployment.md`, `service.md` or `ingress.md`, or located under `k8s/` or `kubernetes/` directories, are indexed again. They were classified as Kubernetes manifests and silently skipped; Kubernetes YAML classification is unchanged. Such files are picked up on the next indexing run.

## [0.19.0] - 2026-11-19

### Added

- Read several indexed sections after search with the full-profile MCP tool `document_context`. It shares a character budget across sections. See [usage and limits](DOCUMENT_CONTEXT.md).
- Select a single Ollama embedding model with `OLLAMA_EMBEDDING_MODEL`; unset keeps the existing model fallback chain. Set its matching dimension and re-index when switching models.
- The evaluation harness can compare hybrid and semantic-only ranking on one index. Run `make eval-compare`; server ranking settings are unchanged.

### Changed

- The server no longer waits for the memory cache before it starts, so document search is available sooner. Memory tools wait up to 5 seconds for the cache, then return a retryable `starting` error. If the cache cannot be loaded, they stay listed and return an error. `/health` adds `memory_ready`; `memory_available` now means the store is open.

### Fixed

- Keyword search no longer lets English question wording promote unrelated prose. Common English function words (`what`, `is`, `which`, `should`…) are dropped from keyword candidate matching when other terms remain; queries with identifier punctuation or made only of such words keep all terms, and exact-phrase boosts use the original query. No re-index needed.
- The `auto-capture`, `checkpoint` and `close-session` hooks no longer load the whole memory bank when they only need one context, which reduces their time and memory use.
- Reads and writes no longer wait while the memory cache is rebuilt after another process writes to the bank.
- A stdio client no longer waits for the server to load on a busy machine. `initialize` is answered at once and `tools/list` within 20 seconds at most; until the stores are ready, other requests wait up to the same limit and then return a `starting` error to retry. The vector and memory stores log each startup step with its duration.
- Index directories explicitly configured through symbolic links, preserving document paths and exclusions. Replacing a directory with a link no longer silently removes its indexed documents.
- Indexing retains files under unavailable source paths while updating accessible sources. Missing optional paths no longer stop indexing. A model or chunker rebuild waits until indexed sources are available.
- `recall_as_of` and `knowledge_timeline` now see entries replaced through `mark_outdated` with `superseded_by`. A date before the replacement returns the entry that was current then, a later date returns its successor, and the timeline shows both. `recall_memory` still hides replaced entries. These two tools no longer raise `targeted_access_count` or write `recall_events`.
- `merge_duplicates` now ends each duplicate at the merge. The duplicate leaves `recall_memory`, `recall_as_of` returns it only for dates before the merge, and `knowledge_timeline` shows its link to the primary. The primary keeps its validity dates and still answers for earlier dates with its earlier text. Merging into a retired primary is now refused. On first start, existing merged duplicates are migrated once, using the merge time recorded in their metadata; records merged into each other are left visible. `recount_references` does not count merges as references.

## [0.18.0] - 2026-11-15

### Added

- **Tool safety annotations.** Every tool in `tools/list` now carries the MCP `annotations` object with `readOnlyHint`, `destructiveHint`, `idempotentHint` and `openWorldHint` set explicitly. Before, `delete_memory`, `merge_duplicates` or `sweep_archive` looked to a client the same as `recall_memory`, and confirmation on them alone meant listing their names by hand. Ten tools that delete, merge, archive or overwrite entries are marked destructive; grouped meta-tools take the strictest hints of their actions. The table with `dry_run` per destructive tool is in `docs/MCP_TOOLS.md` ([Tool safety annotations](MCP_TOOLS.md#tool-safety-annotations)). A test fails when a tool is added without a classification.
- **`accept_session_changes` can apply exactly the reviewed plan.** Review and accept each recomputed the plan from the summary, so a bank changed in between (parallel sessions, steward) was applied without a word. `review_session_changes` now returns `plan_fingerprint` and an `id` per action; `accept_session_changes` with that fingerprint applies only that plan and fails without writing anything if an action, its target or the target's content changed. Optional `decisions` (`action id → update | merge | keep_existing | reject`, requires the fingerprint) replace "all low-risk at once" for the actions they name. Without a fingerprint the old behaviour stays, with a warning in the response. Even without one, an update or merge whose target changed between planning and writing in the same call now stays `review_required`; a second action on a target the first one just rewrote does too.
- **Search time by phase.** `semantic_search` with `debug=true` (and `debug` on `/console/api/query`) now returns `debug.phases`: refresh, query embedding, vector load, vector ranking, chunk text, keyword search, fusion, rerank and total, in milliseconds. Every search also logs one `Search phases` line with the same numbers, so a day of logs can be split by phase without asking callers for `debug`. The `Reloaded vectors after external re-indexing` log line now carries `took`.
- **Memory store start time by step.** Opening the store logs one `Memory store startup step` line per finished step (`open`, `schema`, `utf8_repair`, `cache_load` with the number of records) with its `elapsed`. A start that once took 11 minutes under memory pressure left no trace of which part was slow; a stalled start now shows the last step that completed. On a copy of a 33.5k-record bank `cache_load` takes about 99% of the start: 0.8 s idle, 3.7–6.5 s at load average 66–140 with swap nearly full.
- **A rewritten record keeps the text it replaced.** A content update overwrote `content` in place, so `recall_as_of` on a date before the rewrite answered with today's text, and a session-close heuristic that swapped one value (`96 h` → `30 days`, word overlap still ≥ 0.95) left no trace of the old one. Every content change through `update_memory`, session-close consolidation, near-exact auto-update, session folding and `merge_duplicates` now stores the previous `content` and `title` in the new table `memory_revisions`, in the same transaction as the overwrite, with the path that replaced it. `recall_as_of` returns the text that was current at the requested date and marks such results (`metadata.content_as_of_revision`, "text as of the date" in the text format). `memory_stats` shows "Content revisions by path". Updates that leave the text unchanged write nothing. The table is created on start (`CREATE TABLE IF NOT EXISTS`), existing records are untouched and history before this change cannot be recovered. Revisions have no limit; `delete_memory` removes a record's revisions with it.

### Changed

- **Vectors take less memory, no longer hold a search while they load, and leave memory when idle.** Vectors were a map of chunks with a slice each; they are now one contiguous array, decoded straight from the row, and the load hands its garbage back to the system. On a copy of the 115 000-chunk Sema index the vector store alone holds 396 MB of heap instead of 501–567 MB (footprint 449–453 MB instead of 522–585 MB); ranking is no slower (p50 110–148 ms against 128–142 ms, `BenchmarkSearch` at 10 000 chunks 1.4–1.7 ms against 1.8–2.6 ms). The cold load still takes the same 5 s on that machine: it is bound by reading SQLite.
  - A search that finds the vectors not loaded starts the load in the background and answers at once from keywords, with `retrieval.vectors_skipped` and `degraded` set; under load the cold load used to take minutes and clients timed out. In strict mode such a search fails with a "still being loaded" error. CLI commands still wait. `MCP_RAG_BACKGROUND_VECTOR_LOAD=false` restores waiting in the server.
  - After `MCP_RAG_VECTOR_IDLE_UNLOAD` (default 30 minutes) without a vector search the vectors are dropped and their memory returned; the next search loads them again in the background.
  - The server sets a Go soft memory limit, `MCP_GOMEMLIMIT_MB` (default 1024; `GOMEMLIMIT` in the environment wins). On the whole server over copies of the Sema banks, after 200 searches: 983–986 MB, against 1 238–1 509 MB before and 1 328–1 363 MB with the new layout but no limit.

### Fixed

- **A chat session is no longer summarised as coding work.** The server-side session tracker gave every session without an explicit `mode` the `coding` default, so a claude.ai chat that only called `store_memory` got `session_mode_fallback:coding` and its lines landed in the review queue as engineering cards for `hard_review`. The server now remembers the `clientInfo.name` sent in `initialize` per client key; a client that is not a known coding agent (`claude-code`, `codex-mcp-client`, the names seen in live logs) gets the new session mode `chat`, which keeps the summary and extracts no engineering candidates. A client whose name is unknown (one that skipped `initialize`, such as Claude Code reconnecting to a restarted server) keeps the `coding` default. `chat` is also accepted as an explicit `mode` by `analyze_session` and `close_session`.
- **`drift_scan` no longer reports `source_changed` for a file rewritten with the same content.** The verdict was a newer mtime than the record's last verification, and `git checkout`, `rebase` or `touch` move mtime without changing a byte. `verify_entry` now stores the sha256 of each file the record references (metadata key `source_hashes`, server-owned like `last_verified_at`), and a newer mtime counts as drift only when the bytes differ. Records verified before this change, and files that were unreadable at verification, keep the mtime verdict until they are verified again. Measured on copies of three banks before the change: 1 of 20 `source_changed` findings was false. No schema change.
- **A Markdown table split across chunks keeps its header.** A section longer than the chunk budget was cut on the nearest whitespace, so a table inside it broke mid-row and every chunk after the first held rows like `| 6100 | 2026-08-01 | paid |` with no column names. A chunk now ends only between table rows, and a chunk that starts among a table's rows opens with that table's header and delimiter row (counted against the budget). Sections without a table are cut as before. On the fixture eval, eight new questions about values in the lower rows of long tables went from Hit@5 0.375 / MRR 0.208 to 0.750 / 0.521; the other 25 questions score the same. The index grows by about 1–1.6% in chunks. The chunker version is now `skeleton-v2`, so the next indexing run rebuilds the document index and embeds every chunk again.
- **One session, one summary and one checkpoint.** A Claude Code session in the desktop app lives for days and fires `SessionEnd` each time it is left; a summary arriving more than 6 h after the previous one started a new record, and every `PreCompact` added a checkpoint of its own. One Moving bank held 904 such records for about 350 sessions. Records that carry `agent_session_id` now fold by session alone, with no time window: the new transcript tail is appended from where the stored text ends (or after a `[…]` marker when no overlap is found), so the opening of a long session is kept. A record over 32 000 bytes keeps its opening and its latest part, with the middle trimmed. Records without a session id keep the 6 h window. Existing records are not merged.
- **`memory_stats` no longer reports review-queue cards as records without an embedding.** Since 0.9.1 these cards are stored without a vector on purpose, but the "⚠️ Without an embedding … usually a body the encoder refused" line counted them, raising a false alarm on banks with an active review queue. The count now covers only records that should have a vector and do not.
- **Homebrew formula uses `post_install_steps`.** `brew upgrade` warned that `post_install` is deprecated. The formula now declares the same steps (default `config.env` written only when missing, data and log directories created) through the declarative `post_install_steps` block. An existing config is left untouched, as before.

### Documentation

- **What the RAG corpus leaves out, and why.** `docs/CONFIGURATION.md` now states that application code is not indexed, that the line follows intent rather than syntax (Terraform, Helm, Kubernetes and CI files are in), and links the reasoning in issue #16.

## [0.17.0] - 2026-11-14

### Added

- **Retrieval log `recall_events`.** Each record returned by a bounded `recall` (`limit > 0`, the same rule as `targeted_access_count`) leaves one row: time, query (up to 500 characters), context filter, record id, rank and score. A sweep leaves none. The per-record counter says only that a record was retrieved, not when, for which question or at what rank; the log is what a "retrieved → used" measurement can join on. The table has no retention yet and grows by up to `limit` rows per recall.

### Fixed

- **Session tracking over HTTP mixed up clients.** The tracker kept one session per server process, so every HTTP client within the idle window landed in the same summary, under the context of whichever call came first. On a shared instance, notes saved from one chat were summarised together with another client's search. The HTTP transport now issues an `Mcp-Session-Id` on `initialize` and tracks each id separately. Requests without the header are no longer tracked: losing a summary is better than merging two. An unknown id is still accepted, because Claude Code reconnects to a restarted server with its old id. stdio is unchanged: one process is one client.
- **A session switched to another project kept the first project's label.** The session took the first `context` it saw. A call with a different explicit `context` now closes the session (`session_boundary=context_switch`) and starts a new one.
- **Checkpoints looked like session summaries.** `PreCompact` and tracker checkpoints were titled `Session close / <context>` and tagged `session-close`, so a long session showed in search as a dozen closing summaries. They are now titled `Session checkpoint / <context>` and tagged `session-checkpoint` only. Records already in the bank keep their old title.
- **Two hook processes could write the same session twice.** `auto-capture` and `checkpoint` check for a duplicate and then write. Two of them running at once on one bank both passed the check, and on a fresh bank one could fail to open it. They now take a file lock (`session-capture.lock` next to the database) from opening the store until the write.

## [0.16.1] - 2026-11-14

### Changed

- **The steward no longer flags episodic memories as stale by age.** Finished tasks and incidents do not become false with time. With `auto_mark_stale_beyond_days` set, one run on the Sema bank used to mark 1368 of them stale; now it marks none. Stale items already in the inbox for episodic memories are closed on the next run.
- **Duplicate groups where one record contains the others can auto-merge.** Under the existing opt-in (`auto_merge_duplicate_min_confidence` ≤ 0.75), verbatim containment now qualifies a group alongside Jaccard similarity, and the containing record becomes the primary, so its text stays as it is. Jaccard misses this case: a short record inside a long one shares few of its words.

### Fixed

- **Inbox reconciliation skipped items.** It advanced a full page after closing items, so it stepped over as many pending items as it had just closed. It also now closes duplicate groups with fewer than two live members left.
- **A restart during indexing no longer rebuilds the whole index.** A run that did not finish left the index marked dirty, and the next start deleted every chunk and embedded the corpus again. On a 33k-chunk corpus that took about 13 hours on one core, longer than the pod lived, so it started over at every restart. Search saw only the part rebuilt so far. Now a dirty index is checked file by file: records whose stored chunk count does not match are indexed again, and nothing else is. Files are recorded as soon as their last chunk is stored, not at the end of the run. A rebuild after a model or chunker change records the new model and chunker once the old chunks are gone, so a stopped rebuild continues where it stopped.
- **`semantic_search` timed out while indexing ran against llama.cpp.** llama-server queues every input of a request ahead of anything sent later, so a query's embedding waited behind an indexing batch of 50 texts. On a CPU pod that is about a minute, past the HTTP server's 60 s write timeout. Behind an OAuth proxy it showed as a 502. Batches now go to llama.cpp in requests of at most 4 texts, as Ollama batches already did with 10. A query waits for at most a few texts, and indexing throughput does not change.

## [0.16.0] - 2026-11-04

### Added

- **`agent-memory-mcp compile`** extracts decisions, facts, procedures and dead ends from pending session summaries with a headless `claude -p --model haiku`, so this no longer happens in the main model's context. With `MCP_COMPILE_BACKGROUND=true`, `context-inject` prints one line instead of the summaries. See [Background compilation](HOOKS.md#background-compilation).

### Changed

- **The Claude Code plugin uses less context.** Its tools are grouped (17→6 tools, 13.7→9.1 KB of schema; legacy names keep working). This shows at session start only where the client loads schemas up front; Claude Code can defer them until a tool is needed. And session summaries are compiled in the background: on a bank with 5 pending summaries, `context-inject` prints 5.3 KB instead of 11 KB, and the session's model no longer has to process them. Background calls run on your Claude account, up to 20 per session while a backlog lasts. Summaries older than 7 days are skipped (`compile --max-age 0` takes them). `MCP_COMPILE_BACKGROUND=false` in the plugin's `config.env` turns them off. Installs through `setup` and Homebrew keep their tool list, and compile stays off there until `MCP_COMPILE_BACKGROUND=true`.

### Fixed

- **Hooks from `setup` and `hooks-config` now run.** They were written in a format Claude Code skips, so on such an install no session was captured or injected by them. Run `agent-memory-mcp setup` again to replace them; it now adds `compile --detach` too.
- **`setup` keeps hooks that are not its own.** It used to replace all of `SessionStart`, `SessionEnd` and `PreCompact`, despite the docs. It also now recognises the quoted paths it writes itself.

## [0.15.1] - 2026-11-03

### Fixed

- **Keyword search no longer breaks for good when another process holds the database.** The first-time index build gave up after 50 s of waiting for a write lock, and keyword search then failed until a restart. It showed up on the upgrade to 0.15.0 on a loaded machine, where several processes share one database. The build now waits for as long as the lock is held, and stops when the service stops. Other errors still end it at once.

### Changed

- **Search no longer waits for the first index build.** While it runs, search answers from vectors and marks the result as degraded (`keyword_skipped`). Without vectors, and in strict mode, search reports that the index is still being built instead of hanging until the client times out.
- **The HTTP port opens before start-up work.** Until the server is ready, every path answers `503` with `{"status":"starting"}` and `Retry-After`, so a slow start is no longer mistaken for a dead service, and a taken port fails at once. Start-up itself is not faster: tools are unavailable until it finishes.

### Notes

- The figures in the 0.15.0 notes were measured on an idle machine. With load above 100 and swap nearly full, the same first start took minutes: 3 minutes to open the port on 31k chunks, 11 minutes on 110k.

## [0.15.0] - 2026-11-03

### Added

- **Claude Code plugin** — `/plugin install agent-memory --marketplace ipiton/agent-memory-mcp` gives memory, search and session hooks with no Homebrew, model or service. The first server start downloads the release archive and checks it against checksums shipped with the plugin. Sets `MCP_DATA_SCOPE=project`, `MCP_TOOL_PROFILE=core` and `MCP_RAG_KEYWORD_FALLBACK=true`, and reads only its own config, so it never touches the bank of a Homebrew install. Hooks from `setup` take priority over the plugin's, which keeps a session from being captured twice. See [PLUGIN.md](PLUGIN.md).
- **Search without an embedding model** — `MCP_RAG_KEYWORD_FALLBACK=true` indexes text only and answers by keywords, with `retrieval.keyword_only` and `retrieval.degraded` set. The index is rebuilt with vectors on the first start with a reachable model. Off by default.
- **One database per project in the user directory** — `MCP_DATA_SCOPE=project` keeps data, logs and stats in `~/.local/share/agent-memory-mcp/projects/<name>-<hash>`, keyed by the repository's common `.git`. Worktrees share it, the data survives deleting a clone, and nothing is written into the repository. Unset keeps `<root>/data`.
- **Tool profiles** — `MCP_TOOL_PROFILE=core` offers and accepts 17 tools chosen from 10 269 real calls. The default `full` is every tool.
- **Credentials are checked on the write path** — provider tokens are refused and other credentials masked before a memory is stored.

### Changed

- **Memory use is optimized.** The keyword index moved out of RAM into FTS5, and vectors load only when a vector query needs them. On a 110 000-chunk index a started server now idles at 48 MB instead of hundreds of MB and answers `initialize` in 0.2 s. The first vector query after a start loads the vectors, about 2 s and 500 MB; a project searched only by keywords never does. The first start after upgrading builds the keyword index in the background and blocks writes to that index meanwhile, about 20 s at this size on an idle machine (see 0.15.1). Hit Rate@5 on the real corpus is unchanged at 0.964.
- **README is shorter** (151 → 67 lines): install, what it does, links. Agent setup moved to `INSTALLATION.md`, output examples to `FEATURES.md`.

### Fixed

- **A stdio server stayed alive after SIGTERM while stdin was open**, and could outlive the agent that started it.
- **A prompt injection could survive transcript summaries** when it shared a message with real text; such blocks are now dropped one by one.
- **`context-inject` reported an error in a project's first session**, before anything had created the bank. It now prints nothing.
- **An absent embedding model was retried as if it were still loading**, which delayed every search by the full retry budget. A refused connection and a 404 now fail at once.

## [0.14.0] - 2026-11-01

### Added

- **`setup <agent>` registers the server in the agent's own config** — `claude-code`, `codex`, `cursor`, `gemini`, `opencode`, `vscode`, `windsurf`. Before, `setup` only wrote Claude Code hooks and `config` printed a snippet for three clients to paste by hand. It is a dry run by default and prints the entry it would add; `--yes` writes. The existing file keeps its other servers, keys and key order, a timestamped backup is written next to it, and a second run reports "already configured". An entry with the same name that launches something else is left alone unless `--force`, which replaces only its launch command and keeps the rest, such as Codex per-tool approval modes. JSON with comments is refused rather than rewritten. A bare `setup` still installs the Claude Code hooks.
- **A release artifact is now run from scratch before and after the tag** — `scripts/release-smoke.sh` unpacks an archive into an empty environment, runs `setup`, then stores a record over stdio in one process and recalls it in the next, local-only and without a network. CI runs it on a goreleaser snapshot, and the release workflow on the published archive on macOS and Linux; a failure there holds back the MCP Registry entry.

### Changed

- **README is a one-page overview** (1445 → 142 lines): what it is, how it differs, install, `setup <agent>`, three examples, and links. The reference moved to `docs/` verbatim: `INSTALLATION.md`, `CONFIGURATION.md`, `CLI.md`, `WORKFLOWS.md`, `FEATURES.md`, `ARCHITECTURE.md`, `TROUBLESHOOTING.md`; the tool catalog joined the JSON examples in `MCP_TOOLS.md`. A section for the comparison with other memory servers is reserved until it is measured.

### Fixed

- **Starting the server in another project silently wiped the RAG index** — indexed paths are relative to the root and the root itself was not recorded, so with a shared `MCP_DATA_PATH` another project's files looked deleted. `index` removed them, and so did the auto-index run of a server that was merely started there, with no error either way. The index now records its root (`index_root`), and a run from a different or unrecorded root that would remove more than half of the indexed files is refused, with both roots named. A moved repository keeps its relative paths and passes; deleting documents under the same root is unaffected. `index --allow-root-change` replaces the index deliberately.
- **A launched server could bind the background service's port instead of talking to the agent** — the client launcher (`config`, and now `setup <agent>`) ran the binary from the project root, where the config chain also merges the Homebrew `config.env`, which sets `MCP_HTTP_MODE=http` for the service. The agent's process then tried to bind `:18080`, collided with the service, and never answered over stdio. The launcher now sets `MCP_HTTP_MODE=stdio` in the environment, which wins over every config file.

### Security

- **A web page could reach a local HTTP instance through DNS rebinding** — the server checked neither `Origin` nor `Host`, and a loopback instance needs no token, so a page on a name rebound to `127.0.0.1` could read and write memory. Requests whose `Origin` does not name the `Host` now get 403, as the MCP transport spec requires, and so do requests with a non-loopback `Host` on a loopback bind without a token. Clients that send no `Origin` are unaffected. **A custom name pointing at a tokenless loopback instance (a `/etc/hosts` alias, say) is now rejected:** use `localhost` or `127.0.0.1`, or set `MCP_HTTP_AUTH_TOKEN`.
- **A caller could make a record trusted without `promote_to_canonical`** — the T77 promotion gate trusts `provenance` = `verified`/`external`, but `provenance` was an ordinary metadata key: `update_memory` merged any map, and `close_session` / `analyze_session` / `review_session_changes` / `accept_session_changes` copied theirs into the records they write. Setting `canonical=true`, `knowledge_layer=canonical`, or a `lifecycle_status`/`status` of `canonical`, which `store_decision`, `store_incident` and the other engineering tools also accept through `status`, made a record canonical outright, so it never reached the gate. One call was enough, and an agent could be talked into it by an instruction planted in a page. These tools now refuse to set server-owned trust keys (`provenance`, `canonical`, `knowledge_layer`, `canonical_promoted_at`, `last_verified_at`) or a canonical status, and the error says why. Removing such a key with an empty value in `update_memory` still works, because removal only lowers trust. Measured on the three live banks before the fix: no `external` provenance anywhere, and every canonical record carries the `canonical_promoted_at` stamp of a real promotion. No legitimate writer is broken, and no record needs cleanup.

## [0.13.4] - 2026-09-25

Two ways a vector went missing, and one way the RAG index went out of date
without a word. None of them raised an error: records were stored, searches
returned results, and the gaps showed up only when someone went looking.

### Added

- **`reembed --truncated`** — re-encodes records whose vector was built from the opening of the body (`embedding_truncated`) and clears the mark on the ones that now fit whole. These records already carry the current model id, so a plain `reembed` never revisits them once the encoder's batch has been raised. It is not part of the startup pass on purpose: a body that still does not fit would be re-encoded on every start.

### Fixed

- **Long-running processes kept answering from a stale RAG index** — search runs against maps built when the store opens, but `vectors.db` is written by a different process: the indexing run the git hook starts after a commit. An MCP session or the resident HTTP instance therefore kept its startup snapshot: the commit was in the database and missing from the results. SIGHUP only covered the resident instance, and only by accident. Before each search the store now compares the index version it loaded with the one in the database and re-reads the chunks when the version has moved. When nothing changed this costs one metadata lookup.

  The version is an `index_generation` counter bumped in the transaction that publishes the index, not `last_indexed` alone: that stamp has one-second resolution, so two runs finishing within the same second looked like one. An orphan sweep that removes chunks after the publish bumps the counter too. The process that did the indexing takes the new version without reloading, because it already updated its maps in place, unless another process published in between.

- **`reembed` failed on long records at every start** — `ReembedAll` called the encoder directly and skipped the prefix retry that writes got in T120. Session summaries larger than llama-server's physical batch failed on every startup and kept a stale model id, which left recall scoring them by text only. The re-embed now uses the write path and sets or clears `embedding_truncated` to match the stored vector. Failures now log the record id, where previously a startup pass reported `"failed": 38` and logged no ids.

- **A bulk `merge_duplicates` could silence the encoder for an hour** — the merge also called the encoder directly. A merged primary is the concatenation of every duplicate, so the encoder refused it; three refusals in a row tripped the llama.cpp circuit breaker, and on 2026-09-25 a merge of ~104 session-close groups left 85 primaries, plus every unrelated write in the following hour, without a vector.
  - The merge now goes through the write path and sets `embedding_truncated` to match its new vector.
  - A refusal for input size (413, or a body saying "too large" / "context length"; llama-server answers such inputs with 500) no longer counts toward the breaker: the provider answered, and the same input would be refused on every retry.
  - Local providers (llama.cpp, Ollama) now cool down for one minute instead of an hour.
  - The error when every provider fails now names the providers that were tried and the breakers that are open. It used to advise configuring JINA/OpenAI/Ollama whatever the actual cause.
  - The server's embedder writes to the file log, so provider failures and breaker trips show up in diagnostics.

- **Merged bodies could outgrow what `update_memory` accepts** — the merge budget was 256K runes, while `update_memory` limits content to 100 000 bytes. A merged primary reached 262 KB, and after that no edit of it passed through the tool. Merges now cap at the same 100 000 bytes, cutting on a rune boundary. ⚠️ Records merged before this release keep their size and need a manual trim.

- **Review-queue items got a vector on every re-embed (T84)** — these items are stored without a vector on purpose. `ReembedAll` compared only model ids, so it embedded them anyway (49 on 2026-09-25), and their empty model id re-triggered the startup re-embed on every start. Both the re-embed and the startup check now skip them; the CLI reports how many were skipped. ⚠️ Items that already received a vector keep it.

## [0.13.3] - 2026-09-04

Six defects, four of them in what the hooks write down. The pattern they share
is that each one kept working loudly while being wrong quietly: a hook that
stored its own event and reported a save, a help text that described this
machine, a summary that swallowed the previous one, a result list that spent
itself on one file.

### Added

- **`skip_promotion` — the promotion class finally has an off switch (T131)** — `promotion_threshold` could never turn promotion off, because `type=procedural` is the first disjunct in `decide()` and bypasses the threshold entirely. Measured on the Sema corpus (968 archived slugs), thresholds 0.7 and 1.0 produced the same 441 candidates against 10 useful `outdated` markings — so a sweep run for its markings alone had to either push 441 records into canonical or add 441 items to a review queue already holding 866.

  The new option (CLI `-skip-promotion`, MCP `skip_promotion` on `sweep_archive` and `end_task`, both default false) leaves those records untouched: `skipped_promotion_disabled`, not promoted, not queued — and 🔴 deliberately not marked `outdated` either, since declining to act on a record must not decide its fate the other way instead. The comment above the disjunction had claimed the branch "usually fires on importance only"; the same measurement disproved it, since all 441 survivors at threshold 1.0 came through the type disjunct.

### Changed

- **A top-5 spans five documents instead of two (T127)** — adjacent chunks of a file carry nearly the same cosine, so they land next to each other in the blend: on 250 questions with a real encoder, a top-5 of chunks unfolded into **2.07 distinct documents**, with more than half the list spent on more of a file the reader had already been shown. `MCP_RAG_MAX_CHUNKS_PER_DOC` decides how many chunks of one document may occupy the list, and it **ships at 1** — a default change, not a flag left off.

  | arm | distinct@5 | R@5 (doc) | nDCG@5 | Hit@5 | MRR |
  |---|---|---|---|---|---|
  | cap 0 (previous behaviour) | 2.068 | 0.5104 | 0.6184 | 0.9600 | 0.9580 |
  | cap 2 | 3.108 | 0.7648 | 0.8246 | 0.9600 | 0.9580 |
  | **cap 1 (new default)** | **5.000** | **0.8676** | **0.8927** | **0.9640** | **0.9590** |
  | rrf (T124, for scale) | 2.220 | 0.5444 | 0.6487 | 0.9600 | 0.9580 |

  R@5 moves by 0.357 against a 0.05 decision threshold, and the first-hit metrics do not pay for it — per query, 207 of 250 improved and **zero got worse**, one miss became a hit and no hit became a miss. RRF, the alternative T127 listed, buys 0.15 of a document. The cap is a preference rather than a quota: when fewer documents exist than the limit asks for, the skipped chunks are added back in ranking order, so a query with one relevant file still returns a full list. Set `0` to restore the uncapped order, `2` for the middle position.

  ⚠️ The QA set's own boundary is worth stating with the number: it scores by document, so R@5 is exactly the axis a cap improves, and nothing in it measures depth inside one document — that is what `ExpandSection` is for.

### Fixed

- **The `PreCompact` payload was stored as if it were the session summary (T132)** — the T80 guard tested "every key of this object is known hook metadata", with the key set copied from a `SessionEnd` payload. `PreCompact` also carries `custom_instructions`, and since 2026-08-07 `scratchpad_dir`, so the test was false for every `PreCompact` event ever passed in. Measured on the live brew bank 2026-09-04: **78 records hold a hook payload as their body**, 78 of them carry `custom_instructions`, and 0 would have matched the whitelist. 🔴 The guard did not stop working — it never applied to this event at all.

  `IsHookEventPayload` replaces the enumeration with the two fields every hook event carries, `session_id` and `hook_event_name`, so the next field the harness invents does not switch it off; the old whitelist stays as a second arm for payloads trimmed past the signature. The CLI now refuses earlier and names the fix: without `--hook-event`, `resolveSessionInput` recognises the event and skips with a reason pointing at the flag — exit 0, nothing stored.

- **Session summaries opened mid-codepoint (T133)** — both limits in `SummarizeTranscript` count bytes and both cuts used a raw byte index. A rune is two bytes in Cyrillic, so an arbitrary index lands inside a codepoint about half the time, and the tail cut does it to the *first* rune of the record. Measured on the live bank 2026-09-04: 335 records carry U+FFFD, 280 of them created after the transcript reader shipped on 08-19, all 280 session records, and 64 begin with it. `textfmt.AlignRuneStart` exists for exactly this class and names its two earlier instances in its own comment (T87 in memory, T118 in the RAG index) — this is the third. The budget may now overshoot by up to one rune, which is cheaper than a split codepoint.

- **Two sessions in one project overwrote each other (T130)** — `findConsolidationTarget` looked for "the most recent terminal episodic of this slug within six hours" and folded the new summary into it, while `shouldReplaceContent` only replaces the text at 0.95 lexical overlap — which two different sessions never reach. So the second session's tags and metadata were merged in and **its content was dropped**. Reproducible with two sessions in a row, and now pinned end-to-end through the hook path.

  The bank had no session identifier to group by: `MetadataSourceSessionID` exists, but despite the name it holds the id of the raw summary *record* a review-queue item derives from. The hook event carries the real one, so records written by `auto-capture` / `checkpoint` now store it as `agent_session_id`, and consolidation requires an equal id — records with no id (manual `close_session`, anything older) still consolidate with each other and never with an identified session.

  With identity in the metadata the 0.13.2 workaround comes out of the label: `ContextLabel` is the project name again, so `recall_memory --context Moving` finds the project's sessions. ⚠️ Records written by 0.13.2 keep their suffixed label and stay outside that exact match — documented in `HOOKS.md`.

- **The CLI help advertised this machine's paths, and `--config` only worked on `serve` (T129)** — `-root` printed `(default "/Users/vit/Sema")` because the flag was registered with the already-resolved env value as its default, and that value comes from the installed instance's `config.env`. Flags now register against fresh variables with contract defaults, and `flag.Visit` applies only the ones actually passed — so precedence stays flag > env > file while the help describes the flag instead of the machine. The same leak affected `-allow` and `-stats-path`; all nine flags go through the new path.

  `--config` turned out worse than reported: `extractConfigFlag` ran inside `runServe` only, so `auto-capture --config …` did not merely lack a help entry, it failed with `flag provided but not defined`. It is stripped in `run()` before dispatch — which is where a flag that picks the bank belongs on a machine running three of them — and listed under `Global flags` in the usage text.

## [0.13.2] - 2026-08-20

The session hooks had been storing their own metadata instead of the sessions,
and the startup re-embed had been keeping the process that found it alive.

### Added

- **`--hook-event` — the hooks read what Claude Code actually sends (T128)** — Claude Code writes an event object to a hook's stdin (`session_id`, `cwd`, `transcript_path`), and `auto-capture --stdin` took that object as the summary text. Every `SessionEnd` record stored the event instead of the session: 1102 of them accumulated in a live bank over 40 days, and `PreCompact` was writing the same shape as recently as 2026-08-14. 🔴 The hook looked healthy throughout — it ran, a record appeared, the counters moved; only the content told you it had saved its own name.

  Under the new flag the event is parsed and the transcript it points at is condensed into the record: last 40 messages, 1500 characters each, 12000 in total, text blocks only, so tool payloads and thinking signatures stay out of the bank. Prose on stdin is refused rather than stored — the exact failure that started this. `--stdin` keeps its old meaning, and `setup` / `hooks-config` now generate the new form (a test pins that the generated configuration carries no `--stdin`).

  Two things the flag settles by itself: the default context label is the working directory plus the first eight characters of the session id, because `sessionclose` folds same-context records within six hours and only replaces their text at 0.95 lexical overlap — a project-level label keeps the first session of an evening and silently drops the second. And a `PreCompact` event carries its own boundary, so `--boundary pre_compact` no longer has to be repeated by hand.

- **`MCP_RAG_FUSION` — Reciprocal Rank Fusion behind a flag (T124)** — the hybrid ranker adds a raw cosine to a keyword score normalised against the current result set, with weights set by eye. RRF sums `1/(k+rank)` instead, so the scales never meet. Measured on 250 questions with a real encoder: **Hit@5 and MRR do not move at all** — 0.9600 / 0.9580 in every arm, and the rank of the first expected document is identical in all 250 queries. The default stays `weighted`.

  ⚠️ That verdict is narrower than it sounds. The arms disagree on the order of 78 of the 250 queries and on the first result of 14 — the metrics simply cannot see it, because both stop at the first hit and the movement is below it. Metrics that look further do move: R@5 by document 0.5104 → 0.5444, nDCG@5 0.6184 → 0.6487, and a top-5 of chunks unfolds into 2.07 distinct documents under blending against 2.22 under RRF. Neither clears the 0.05 threshold, so the decision is still skip — recorded as T127 rather than as "no difference".

### Fixed

- **The startup re-embed outlived the process that started it** — `SessionEnd` had been dead since 2026-07-10: every `auto-capture` run hung until Claude Code killed it at the hook timeout. `ReembedAll` embedded every row and compared model IDs only afterwards, so a bank of 4771 memories with 16 stale rows cost 4771 embedder calls; and `Close` waits on the worker group the walk sits in, with a `context.Background()`, so a short-lived CLI could not exit until the whole bank had been walked. The model is now probed once up front, current rows are skipped before the call, and the walk runs on a context `Close` cancels first. Measured on a copy of the live bank: `auto-capture` went from never returning to 2.06s.

- **A session-tracker test raced against its own timer** — `waitForBackground` promised to drain idle-timer flushes but could not: `flushFromIdle` performs its `flushWG.Add(1)` when the timer fires, so a caller arriving earlier waited on a zero counter and returned having drained nothing. A `time.Sleep(40ms)` against a 20ms timeout covered the gap until a loaded CI runner missed it. The wait now drains the armed timer first, with a 2s deadline.

- **The goreleaser deprecation gate could not see deprecations** — the T117 gate reported `deprecations: none (all known)` on every CI run since it landed, with `DEPRECATED: brews` printed three lines above it. goreleaser colours its output on GitHub Actions, and the escape sequences sit between `DEPRECATED:` and the key, so the pattern matched an empty string. A gate blind to the deprecation it was built around would have been blind to the next one. Also: the workflow actions now declare the node24 runtime they were already being forced onto, and `goreleaser check` runs once instead of twice.

## [0.13.1] - 2026-08-19

### Fixed

- **The vector index dropped one chunk in 256 on load (T109, second instance)** — `decodeEmbedding` picked the format from the first byte alone: `blob[0] != '['` meant binary, anything else meant the legacy JSON array. A little-endian float32 vector starts with `0x5B` ('[') once every 256 vectors by chance, so those blobs went to `json.Unmarshal` and were dropped with `invalid character ... looking for beginning of value`. On the Moving index that silently cost 83 of 20565 chunks — 0.40%, against the 0.39% the birthday math predicts. Reindexing could not fix it: the stored bytes were fine, and a fresh vector hits the same odds.

  This is the same defect T109 fixed in the memory store in 0.10.0, surviving in the second store because the two kept their own copies of the codec. Both now share `dbutil.EncodeEmbedding` / `dbutil.DecodeEmbedding`, which is where the fix and its history live — a third copy is the only way this comes back. The prefix is a hint, not a verdict: JSON has to actually parse, and a blob that merely starts like it falls through to the binary path. Nothing about the stored format changes, so the affected chunks recover on the next load without a re-embed.

## [0.13.0] - 2026-08-15

Three things the cache, the write boundary and the tool surface were each
getting wrong, plus the eval harness learning to measure this system rather
than a neighbouring one.

### Added

- **`update_memory` accepts metadata, and an empty value removes a key (T96)** — the tool took no metadata at all, so a key could not be set or unset through any surface, and a direct SQL write is unsafe while the daemon holds its cache. The store has supported removal all along (`updateLocked` deletes on an empty value); what was missing was the edge. ⚠️ The same trap sits on the way to it twice — `NormalizeMetadata` drops empty values and so does the shared `getStringMap` — so the patch is read by a helper that keeps them, and treats JSON `null` as a removal too.

  This unblocks stripping `last_verified_at` from canonical records that got the stamp from their own promotion. Measured while checking it: the condition the task stated (`owner=archive-sweep`) matches nothing, because `owner` records who owns a memory rather than who promoted it. The real signature is `last_verified_at` equal to `canonical_promoted_at` with no `verified_by`, and 10 records carry it.

### Fixed

- **The daemon now sees records written by other processes (T116)** — everything but `Get` is answered from an in-memory cache, and nothing ever invalidated it. The CLI — `checkpoint`, `auto-capture`, `close-session`, and every SessionStart/SessionEnd/PreCompact hook — opens the same file with its own store rather than talking to the daemon, so a record written that way was durable, confirmed, and invisible to recall, to list, and to every steward scan, sediment cycle and archive sweep until someone restarted the service. Measured live: the daemon reported 4562 records against the file's 4564, and the two it could not see were a PreCompact checkpoint written 40 minutes earlier.

  The model is "the file is the source of truth, the cache is a derived view that has to converge". It fits one long-lived daemon plus a stream of short-lived CLI processes, and it keeps the CLI working when the daemon is down — which routing every CLI write through the daemon's HTTP endpoint does not, without a fallback that reintroduces the same problem.

  🔴 Detection is `PRAGMA data_version` on a connection the watcher holds open. The pinned connection is not an optimisation: `data_version` is per connection and `database/sql` hands out whatever is free in the pool, so reading it through `*sql.DB` compares numbers from different connections and means nothing. Costs measured rather than assumed: the check is one pragma; the reload it can trigger is 83ms for 4574 records with embeddings; the 2s ticker bounds it to one reload per interval however many writes land.

  ⚠️ Not fixed: the lost update. `updateMemoryRow` writes the whole row from an in-memory struct, so a CLI process that read a record before the daemon changed it still overwrites that change. Convergence makes the window visible; closing it needs a single writer.

- **Session activity lines point at a record instead of copying it (T123)** — `- Stored memory: …` carried the first 220 characters of the record's content, so every such bullet was a lossy copy of a record sitting in the bank in full, and the copy competes with its own original: the same vocabulary in less text scores denser. Measured after the encoder migration — 1020 copy/original pairs; querying with the copied text put the copy above the original in 2 of a 60-pair sample and displaced it entirely in another 4. The title is a pointer and cannot duplicate the record, and 1018 of the 1020 originals have one, so it goes first.

  The 1020 already in the bank stay. Detecting them needs a cross-record prefix comparison at cache load, which is not proportionate at 10% measured harm — and unlike the T122 journals, a copy can be the only surviving trace when its original was merged away.

### Changed

- **The recall eval harness assembles the deployed configuration instead of copying it** — the first run after the Granite migration reported Hit@5 0.0232, which read as a catastrophic regression and was a broken instrument. Two copied defaults had gone stale: the scoring knobs were literals under a comment claiming they followed config, and the encoder label was a literal that no longer matched any record in the bank. `Recall` compares the model id before the vectors and falls back to text matching on a mismatch, so the run completed, printed a number, and the number described text matching. The harness now loads `config.LoadFromEnv`, `make eval-recall` sources the service's config, and `assertEncoderMatchesBank` fails with both ids rather than printing a number about a different system. With the deployed configuration the same run gives **Hit@5 0.9130, MRR 0.7847** over 345 queries.
- **New eval arms `make eval-permute` and `make eval-flatten`** — built to settle T102 and kept because they measure what document structure is worth. Permuting heading texts corpus-wide moved Hit@5 0.9600 → 0.8320 and MRR 0.9580 → 0.5559; demoting headings to bold text, which removes the section tree and leaves every word in place, moved them to 0.9600 / 0.9493. The tree is worth 0.0000 and 0.0087 against a 0.05 discrimination threshold, so the permutation arm's collapse was the words moving, not the structure vanishing.

## [0.12.1] - 2026-08-14

### Fixed

- **Auto-captured incident queries still out-ranked their own answers (T122)** — verifying 0.12.0 on a live bank showed the top hits for a knowledge query were session records whose entire body was `- Incident investigation: <the search query>`. T85 had deliberately kept that label out of the guard, reasoning that a hand-written `- Incident investigation: root cause was X, fixed by Y` is a real report. That reasoning is about the shape of the text; what auto-capture actually writes on that line is `trimArg(args, "query")` — the question, not a finding — so the record's vector is built from the query and out-ranks the answer to it, which is the mechanism T84 named.

  Both things are true, so the verdict splits in two. Refusing a write is irreversible and keeps T85's caution unchanged; skipping a record in semantic ranking costs nothing, because it stays in the bank, in `List`, and in the unprocessed-summary queue. The label is therefore excluded from selection only. All 26 summaries in the bank built solely from this bullet carry queries, not writeups; excluded records go from 80 to 117 (1.75% → 2.56% of the bank).

## [0.12.0] - 2026-08-14

Four defects that shared a shape: something was wrong with what sat in the
index, and nothing anywhere said so. Three of the four turned out to have a
different root cause than the one they were reported with.

### Fixed

- **The no-knowledge guard was installed on one write path out of four (T122)** — a session summary whose body was nothing but `- Promoted canonical: <uuid>` lines ranked above the answer to a query about promotion. The guard for exactly this has existed since T80/T85, but `hooks.Check` was called only by the two session-*checkpoint* callers; the terminal session-*summary* write goes through `sessionclose.SaveRawSummaryWithOptions`, reached from `close-session`, from `executeActions` and from the auto-capture idle flush, and none of them consulted it.

  Measured on a live bank of 4571: the same predicate matches **0 of 63 checkpoints and 75 of 2296 summaries**, still arriving daily. The verdict now lives at the write boundary, where it is a property of the record rather than of the entry point.

  Three labels join the whitelist by the criterion T85 already stated — the value is a pointer, never a statement: `promoted canonical`, `runbook search`, `listed repo path`. The 80 such records already in the bank are excluded from semantic selection the way T84 excludes review-queue items, via a flag computed once at cache load. They stay visible to `List`, which is what keeps the unprocessed-summary queue intact.

  🔴 The task reported 469 records, counting bodies where half the lines or more are service lines. That conflated two classes: 80 are journals, and 151 are session summaries made entirely of `- Stored memory: <content>` bullets — **1019 of 1273 such bullets (80.0%) reproduce the opening of a record that exists separately and in full**. A truncated copy competing with its own original is a different defect with a different fix, and a whitelist would only address it by dropping genuine closure reports. Filed separately rather than folded in.

- **Chunks were cut on byte boundaries (T118)** — 2622 chunks (4.28%) across 746 documents did not decode as UTF-8. In every sampled case the first invalid byte sits immediately after the breadcrumb prefix, i.e. at the first byte of the body, which is exactly where the window offset lands: chunk windows advance by `chunkSize - overlap` arithmetic, and Cyrillic is two bytes per rune. Both ends are now aligned via `textfmt.AlignRuneStart`, next to `TruncateSuffix` — the same defect's fix for the truncation case (T87).

  The two splitters become one. `splitIntoChunks` was "intentionally a near-copy" of `splitTextByBudget`, so this defect existed twice.

  Existing chunks are not sanitized in place. A memory row was all there was, so T87 rewrote it with U+FFFD; a chunk has its source file on disk, so sanitizing would freeze a replacement character where a real letter belongs and leave the chunk looking healthy forever. Instead the affected documents get their stored hash cleared and the indexer re-chunks them. ⚠️ Clearing the hash, not deleting the `indexed_files` row: deleting it makes the file untracked, and the orphan sweep that runs immediately after would take all 746 documents out of search until someone re-indexed.

- **Every warning the memory store emitted in production was discarded (T120)** — the store was constructed with `zap.NewNop()`, so a refused embedding, a row that failed to scan and invalid UTF-8 all logged into nothing. That is why eight records sat in the bank with no vector at all — stored, confirmed and counted like any other record, and unreachable by any semantic query, because recall checks the embedding model before the cosine. The store now gets the file logger, as the steward service already did.

  The refusal is not about context length: llama-server rejects an input larger than its *physical batch* (`-ub`), and that diagnosis appears only in the server's own log. A refusal now costs a second attempt on a rune-safe prefix, and the record carries `embedding_truncated=true` — a 102 KB summary encoded from its opening is at least reachable, but only if the partiality is visible.

### Changed

- **`memory_stats` names records that no semantic query can reach** — a line for records with no embedding and a line for records embedded from their opening only. They were visible before only as an `(none)` row in the by-model breakdown, where they read as one more model.
- **CI fails on a *new* goreleaser deprecation (T117)** — `goreleaser check` exits non-zero on this config because `brews` is deprecated, and `brews` stays: Homebrew's cask `service` stanza only relocates a plist shipped inside the archive, while the formula's `service do` generates it from `run [...]`, and the cask has no `install` block where the SOPS wrapper is written. A plain check step could only ever be red, so the gate is on the set of deprecations instead.

## [0.11.0] - 2026-08-14

One change, measured. Recall no longer applies calendar age decay by default,
because the default it shipped with was costing roughly three quarters of the
answers.

### Changed

- **Age decay is off by default, and narrowed to `working` when enabled (T121)** — `MCP_RECALL_HALFLIFE_DAYS` moves from 30 to 0, and a new `MCP_RECALL_DECAY_TYPES` (default `working`) limits which types age at all.

  Measured on 345 machine-labelled queries against a live bank, through the production scoring path. Hit@5 by half-life with every type decaying: **off 0.7217, 365d 0.6087, 180d 0.4609, 90d 0.2870, 30d 0.1942** — monotone, and the last figure was the shipped default.

  The per-query-age breakdown existed to give decay a chance to prove itself where it was supposed to help. It did not: the freshest quarter scored 0.5778 with decay off against 0.5222 at 30 days, flat to slightly worse across the whole grid, while the three quarters in between fell from 0.7725 to 0.0784.

  🔴 **The type axis dominates the rate axis.** At the same 30-day half-life, decaying every type scored 0.1942 and decaying only `working` scored 0.7043. The old default was aging patterns and facts — the knowledge the bank exists to accumulate — on the same clock as session scratch state. Exactly one configuration beat decay-off anywhere (working+episodic at 30d, 0.6333 on fresh queries) and it paid half the middle bucket for that, which the totals do not survive.

  Preferring the current version of a fact is already handled semantically, twice: superseded entries are excluded from recall outright, and lifecycle marks the outdated ones. A calendar multiplier on top of those cannot tell "written a while ago" from "no longer true".

### Fixed

- **The CLI ranked differently from the service** — `agent-memory-mcp recall` applied the configured half-life but never the decay-type policy or centered scoring, so its answers could differ from the same query through MCP. All three settings now come from one place.

### Notes

- The evaluation harness (T119) had been building its store without age decay while the service ran it at 30 days, which is how 0.10.0's centering numbers were measured against a configuration production never had. The harness now assembles production's scoring configuration, and prints it alongside every result.

## [0.10.0] - 2026-08-14

A minor bump rather than a patch, for one reason: recall now scores over
mean-centered embeddings by default, and that changes which memories come back
for a given query. The rest of the release is the retrieval branch getting its
instruments — a strict mode that refuses instead of degrading, a report of what
the corpus actually contains, a usefulness counter that counts usefulness, and
an evaluation harness that had quietly stopped compiling four months ago.

### Added

- **Strict retrieval mode (T99)** — `MCP_RETRIEVAL_STRICT=true` turns every silent degradation on the read path into a failed call: an embedding provider that fell through to the next one, a reranker that timed out, a multihop query with no graph to walk. Graceful degradation stays the production default; what was missing was the ability to ask for the opposite, without which a measurement cannot know it measured what it meant to. Independently of the flag, `semantic_search` responses now carry a `retrieval` block naming the provider that served the query, any providers that failed first, and why reranking was skipped. The text surface prints a line only when something actually degraded.
- **Corpus coverage after indexing (T97)** — `index_documents` answered `"Documents indexed successfully."`, so the one question worth asking afterwards had no answer. It now reports files and chunks per configured root, and a root that contributed nothing is named on its own line — that state is exactly what once read as "there is nothing to find".
- **A usefulness counter that measures usefulness (T113)** — new `targeted_access_count`, incremented only by recalls with a result budget. `access_count` counts every appearance in a result set, sweeps included; on a live bank that drove its median to 110 and made it a function of age rather than use. The sediment promotion gates read the new counter, and both numbers appear in tool output. Deliberately not backfilled: the old values are the defect.
- **`MCP_RECALL_CENTERED` (T76a)**, default `true` — see Changed.
- **A retrieval evaluation instrument with headroom (T119)** — the committed QA set reports Hit@5 = 1.0 with an oracle reranker worth +0.032, so nothing decided "by measured win" could be decided on it. `make eval-corpus` builds a harder set from a local task archive, `make eval-real` runs against it, and `make eval-recall` measures memory recall itself (Hit@5 0.62 before this release's scoring change). The harness can now take a real encoder: the built-in fixture is a hash of ASCII tokens, which on a non-English corpus produces no tokens and therefore pure noise.
- **Secrets from SOPS (T101)** — the service starts through a wrapper that runs `sops exec-env --same-process` when an encrypted secrets file is present, and execs the binary directly when it is not. `--same-process` matters: without it launchd would supervise `sops` rather than the service. See `docs/SECRETS.md`.
- **`docs/EMBEDDING_MIGRATION.md`** — the order of operations for switching encoders, the batch-size failure that reads as a provider error while its real cause sits in the server log, and the reason the scoring code and the model have to ship together.

### Changed

- **Recall scores over mean-centered embeddings (T76a)** — raw cosine on a real corpus is anisotropic: unrelated pairs sat at a median of 0.555 and same-task pairs at 0.786, so most of the scale carried no information. Centering moves unrelated pairs to −0.033 and widens the separation from 0.231 to 0.527. Measured on 345 machine-labelled queries against a live bank: **Hit@5 0.6232 → 0.7217, MRR 0.4922 → 0.5739**. The second effect is on the gate rather than the ranking — `minScore = 0.05` was cleared by 100.0% of a sampled 68 025 candidate comparisons and by 34.1% after centering, so the threshold began doing its job without being retuned. Banks under 100 embeddings keep raw cosine, since a mean over a handful of vectors is dominated by the vectors it must cancel. Set `MCP_RECALL_CENTERED=false` to score the way earlier releases did.
- **The launchd service runs through `libexec/service-wrapper`** instead of the binary directly (see Added, secrets). With no secrets file the wrapper execs exactly what ran before.
- **`make vet` now covers tagged code and formatting** — `go vet` runs for `./...`, `-tags=eval` and `-tags=corpus`, and depends on a new `fmt-check` target. CI calls `make vet` rather than a bare `go vet`.

### Fixed

- **Dry-run promotion forecast was wrong by 15× (T92)** — `sweep_archive --dry-run` counted every aged entry as a promotion while the live path routed most of them to review, so the forecast bore no relation to what a real run would do. The decision is now computed once by the same predicate both paths use, and only the write is conditional.
- **`OPENAI_API_KEY` could travel to a third-party endpoint (T100)** — the triple extractor fell back to it whenever its own key was unset, regardless of where its base URL pointed. The fallback survives only when the extractor addresses the same endpoint as the embeddings config; otherwise the extractor refuses to start with a message naming both variables.
- **The contradiction detector was removed (T105)** — it fired on a keyword appearing in *either* entry of a pair, which made any entry containing "superseded" a universal hub. Measured on a live bank: 13 of 13 findings false. The obvious repair — requiring the marker in both — inverts the semantics, since two entries that agree about a supersession share the vocabulary of agreement. The layer is gone rather than left misfiring; the reasoning sits where the code was.
- **A memory embedding could be silently dropped (T109)** — embeddings are stored as a binary blob, and the loader treated a leading `0x5B` as the start of a legacy JSON array. One byte in 256 collides, and 21 entries in a live bank were affected. The loader now tries JSON only when the blob actually parses as JSON, and falls through to the binary path otherwise.
- **`resolve_review_queue` filters didn't compose (T110)** — `tags` and `created_before` were applied to different candidate sets, so the combination returned nothing and the date cutoff was useless as a guard on a bulk operation.
- **`sweep_archive` stamped `last_verified_at` on entries nobody verified (T111)** — 45 canonical entries in a live bank looked freshly verified without ever passing `verify_entry`. The stamp is now written only when verification actually happened.
- **The evaluation harness had not compiled for four months (T112)** — the config struct was reshaped and the file behind `//go:build eval` kept naming the old fields. Build, vet and test all skip tagged files, so one tag hid broken code from every gate at once. Repaired, and the committed baseline was corrected from a recorded MRR of 0.918 to the actual 0.968 — at the 0.05 tolerance the stale figure let a real regression pass unnoticed.
- **Rune-aware truncation restored across surfaces (T90)** and **reload scope, per-action schema fidelity, and oversized-file splits (T91)** — the tail of the previous review round, unreleased until now.

## [0.9.4] - 2026-08-13

Correctness release, the second wave of the same review that produced 0.9.3.
Two defects stand out because both were silent by construction: a concurrent
writer could have its change overwritten with no error anywhere, and config
hot-reload had never worked through a `.env` file — SIGHUP and the file watcher
both reported success while applying the values from the previous load.

### Fixed

- **Concurrent writes to the same memory could be lost (T89 H2)** — `MarkOutdated` and `PromoteToCanonical` read the memory outside any lock and wrote it back under one, so a writer that committed in between was silently overwritten. `MarkOutdated` was worse still: four independent transactions (the update, temporal fields on the retired entry, temporal fields on the successor, the successor's reference count), any of which could fail on its own, leaving an entry marked superseded while its successor knew nothing about it. Nothing retried and nothing rolled back. Both operations now hold the write lock across the whole read-modify-write and re-read under it, and the supersession pair commits in a single transaction. A `superseded_by` pointing at an entry that is not in the store is still accepted — the retirement is real regardless — but a half-written pair is not.
- **Config hot-reload silently applied nothing (T89 H5)** — the `.env` loader pushed values into the process environment and skipped keys already set. On first load that is the intended precedence: a real environment variable beats the file. On reload every key was "already set" because the first load had set it, so nothing was re-read, the new config compared equal to the old one, and the RAG-restart hook never fired. `LoadFromFile`'s own documentation claimed it cleared and restored `MCP_*` variables; it never did. The file is now parsed into a map consulted only where the real environment is silent — same precedence, but a reload observes the current file. This also removes the `os.Setenv` race between the watcher and the signal handler (M14). Two knobs that reached their readers only through that environment export, `MCP_STEWARD_ENABLED` and `SEMA_MCP_SUPPRESS_REVIEW_QUEUE_WRITES`, now travel through the config; an explicit `MCP_STEWARD_ENABLED=false` in `config.env` would otherwise have started being ignored.
- **A mistyped duration silently became the default (T89 M12)** — `MCP_EMBEDDING_TIMEOUT=abc` resolved to 5s without complaint. Numbers and booleans have failed the load on a typo since the previous hardening round; durations were read as raw strings and parsed after that check, so they kept the old silent-default behaviour. They now fail the same way, naming the offending variable.
- **The hooks reader opened SQLite without a busy timeout (T89 M11)** — `context-inject` built its DSN by string concatenation as `path + "?_journal_mode=WAL&mode=ro"`. This driver's knob is `_pragma`, so `_journal_mode` was ignored and no busy timeout was set at all: the reader returned `SQLITE_BUSY` the instant it met a writer — the exact shape of the incident that made these pragmas centralised in the first place. It now opens through `dbutil.OpenSQLiteReadOnly`.
- **Canonical promotion left the sediment layer behind (T89 M3)** — an entry promoted to canonical stayed at whatever sediment layer it had. The sediment cycle proposes the move to `character` only from `semantic`, and only as a non-automatic suggestion, so anything promoted from `surface` or `episodic` remained evictable while claiming to be load-bearing knowledge. Promotion now moves both axes.
- **Long sweeps ignored cancellation (T89 M6)** — the archive sweep never checked its context, so shutdown had to wait out a full pass and the writes it kept issuing ran on an already-cancelled context. Both loops now stop.
- **`importance` was rejected on one path and silently replaced on another (T89 M9)** — `store_memory` refused an out-of-range value while `store_decision` and its siblings accepted the same argument and quietly substituted their own default. Absent still means "use the default"; invalid is now an error on both paths.
- **Four report paths loaded the whole embedding corpus (T89 M2)** — `StaleDeadEnds`, `ConflictsReport`, `ListCanonical` and `ProjectBankView` went through `List`, round-tripping every memory through SQL with its embedding blob to produce reports that read only cache-resident fields. They now use `ListLightweight`, as the steward paths already did.
- **The steward policy's `updated_at` lagged the database (T108)** — `SavePolicy` stamped the timestamp on its own copy, so callers kept the un-stamped original in memory and `steward_policy get` reported an older time than the stored row until the service restarted. That field is what an operator reads to answer "when was this policy last changed" — it was the evidence that diagnosed the policy-wipe defect in 0.9.3 — so a stale value there is worse than none.

## [0.9.3] - 2026-08-12

Stability release. One crash reachable from ordinary tool arguments, three data
races, and two steward defects that silently undid earlier operator decisions.
The two steward defects were found by a `/memory-cleanup` pass on a live store
whose queue had regrown for the fourth month running even though the tasks
covering that class were closed — the mechanism they fixed was intact, the
configuration behind it had been reset.

### Fixed

- **A short `superseded_by` crashed the server (T88 C1)** — `formatKnowledgeTimeline` sliced `SupersededBy[:8]` unguarded. That value is arbitrary caller input (`MarkOutdated` only trims it), so `mark_outdated(id, superseded_by="x")` followed by `knowledge_timeline` panicked with `slice bounds out of range`. The tool dispatcher had no `recover()`, and in stdio mode the server is the process: one bad argument ended the whole session along with every other in-flight call. Both halves are fixed — the three remaining fixed-width ID slices are now `min(8, len)`, and `invokeTool` converts a panic into a JSON-RPC internal error naming the tool, with the stack written to the diagnostics log.
- **Cache updates raced with lock-free readers (T88 H1)** — `Recall` and `ListLightweight` take `*cachedMemory` pointers from a snapshot that copies pointers, not values, and then read their fields without holding the cache mutex. `flushAccessStats` and `updateCachedField` (access counters, sediment promote/demote, reference recount) edited those published structs in place under `mu.Lock`, which excludes other writers but not those readers. Both paths now clone, mutate the clone, and swap it into the map. The race detector reported four races on the regression test before the change.
- **Archive-sweep scheduler read config while SIGHUP rewrote it (T88 H3)** — the background sweep goroutine read `TaskArchiveRoots`, `RootPath` and `TaskSlugPattern` field by field while `ReloadConfig` reassigned `s.config` under `ragMu.Lock`, in breach of the write-barrier contract documented on `ReloadConfig` itself. Background consumers now take one consistent `configSnapshot()`. Request-path readers of `s.config` are unchanged; migrating them belongs with the config rework.
- **Overlapping steward triggers filed duplicate inbox items (T88 H4)** — the interval loop and every `session_close` event each spawned their own `Service.Run` goroutine with nothing serializing them, so two scans walked the same corpus concurrently and each filed its own items (`CreateInboxItem` does not deduplicate). `Run` is now serialized, and the scheduler drops an overlapping background trigger rather than queueing a second identical full scan behind it. An explicit `steward_run` is never dropped, only serialized.
- **The last session checkpoint could be lost on shutdown (T88 M4)** — a checkpoint registered with the WaitGroup after `Close()` had already drained it and cancelled the context, so it ran on a dead context and wrote nothing. Registration now happens under the same mutex that guards `closed`: either `Close` waits for the checkpoint, or the checkpoint declines and `Close` flushes the session itself.
- **`steward_policy set` wiped every field the caller did not send (T103)** — the handler decoded the request into `Policy` and saved it whole. Every `Policy` field is a value type, so "absent" and "zero" are the same bit pattern: a one-field call reset all the others. On a live store this silently undid earlier operator decisions — `auto_merge_duplicate_min_confidence` to `0` (which disables auto-merge outright), `auto_delete_expired_working` to `false`, both importance cutoffs to `0` — with no error and no audit trail, and the queue it was meant to drain grew instead. `set` now takes a `PolicyPatch` whose fields are pointers, so an omitted field is left alone and an explicitly sent `0`/`false` is still applied; the read-modify-write is atomic, and the call returns the resulting policy. The tool description says patch-not-replace outright, since the old one said nothing and the caller reasonably assumed a patch.
- **A disabled kill-switch queued the work instead of cancelling it (T104)** — with `auto_delete_expired_working: false` the scanner still produced `delete_expired_working` actions and routed them to review. No resolution verb could carry that kind out, so the items could only be suppressed (a lie — they are not false positives) or deferred: 409 such items on the measured run. The switch now revokes the action, and a `delete` verb exists for the entries that legitimately reach review on importance grounds. `executeResolution` takes a typed `ResolutionAction`, and a test asserts every `ActionKind` a scan can produce has a verb able to execute it — the two vocabularies were previously unrelated strings that no compiler tied together.
- **`working_memory_ttl_days: 0` never meant "disabled" (T106)** — the field's comment said it did, while `EffectiveWorkingTTLDays` falls back to 14 for any value ≤0. On 2026-08-12 the contradiction — a policy reading `0` next to an inbox reporting "TTL: 14 days" — read as a counter bug and cost debugging time. The comments now state the actual behaviour: there is no value of this field that turns the TTL off.

### Added

- **Published to the official MCP Registry** — a `server.json` descriptor (`io.github.ipiton/agent-memory-mcp`) and a `publish-registry` job that runs after every tagged release. Namespace ownership is proven by GitHub OIDC, so no secret is involved; the job rewrites `version` in `server.json` from the tag before publishing, which keeps the tag the single source of truth. The release job's `contents: write` moved from workflow scope to job scope so the publish job can hold `id-token: write` without inheriting write access to the repository. The entry currently carries no `packages` block: the binaries ship as GoReleaser tarballs and a Homebrew tap, neither of which is a registry-supported package type, so registry clients get the repository pointer rather than an install command.

## [0.9.2] - 2026-08-11

Retrieval-correctness release. Two silent-loss bugs are fixed: whole markdown
knowledge bases were dropped from the RAG index without a log line, and merged
entries kept competing with the successor that replaced them. Both were reported
from a live deployment ([#19](https://github.com/ipiton/agent-memory-mcp/issues/19),
[#18](https://github.com/ipiton/agent-memory-mcp/issues/18) — thanks
@ch405canova-sudo).

### Fixed

- **Markdown outside `docs/` was silently dropped from the index (#19)** — `classifySourceType` admitted a `.md` file living outside `docs/` only when it carried a `# ` heading, but both call sites passed an empty body, so that branch could never fire; `supportedSourceType` gated the path before the file was read, so such files were skipped without ever being opened. No log line, no counter — the startup entry still echoed `index_dirs` faithfully while the index quietly lacked them. Measured on two live repos: a family-archive checkout lost all 58 files of `memory/` plus `AGENTS.md`; a sibling project lost 43 of 49 files under `memory-bank/`. Fixing the call sites revived the heading heuristic, which measurement showed to be the larger defect — only 6 of 58 memory files carried a `# ` line, because memory-style notes are frontmatter plus prose and carry no heading by design. Markdown reaching the classifier was already walked from a configured index dir, so its presence is the operator's intent; the heuristic is gone and exclusion stays where it belongs, in `IndexExcludeDirs` / `IndexExcludeGlobs`.
- **Superseded entries stayed in semantic recall (#18)** — `Recall` never looked at `superseded_by`, so an entry retired by a merge or by `MarkOutdated` stayed in the result set with its original, unchanged vector and kept competing with — often out-ranking — the successor that replaced it. `MarkOutdated` only downranks (importance capped at `0.25`), which decides nothing when the two embeddings are near-identical. Recall now skips such entries; `List`/`ListLightweight` still return them, so the temporal-history and maintenance views are unchanged. The successor is looked up in the cache rather than trusted: `Delete` does not clear `superseded_by` on predecessors, and an unconditional skip would bury an entry forever once its successor is deleted — an archived entry beats no entry at all. `MarkOutdated` **without** a successor keeps the previous downrank behaviour: nothing replaced the entry, so hiding it would just lose the knowledge.

### Added

- **Protocol-migration telemetry (step 1 of MCP-PROTOCOL-MIGRATION-2026-07-28)** — `handleInitialize` discarded its params and always answered with the server's own `protocolVersion`, so a client moving to a newer MCP revision was unobservable: we would learn about it from a failure rather than from telemetry. The requested version is now logged along with a match flag (logging only — the response is unchanged and a mismatch is not an error). Watching `initialize` alone turned out to be blind, though: measured against a live client, Claude Code reconnects to a restarted HTTP server by going straight to `tools/call` and never re-sends `initialize`, which dispatch accepts because no handshake is required. Unknown methods are therefore logged as the reliable tripwire — a client on revision 2026-07-28 calls `server/discover`, a mandatory RPC this server does not implement, which until now returned method-not-found silently. The line carries the protocol version from `_meta` when present, so it reports which revision the caller speaks rather than only that something unknown was asked for.

## [0.9.0] - 2026-07-10

Security, zero-ops, and architecture release. Canonical promotion is now guarded
against memory poisoning, every write is verified to have landed, and archived
tasks consolidate themselves with no configuration or manual runs. The MCP tool
surface can optionally collapse into grouped meta-tools to cut discovery token
cost, and the Round 3 review split the largest god-files/god-structs into
focused units with no behavior change.

**Upgrade note:** task-memory consolidation now runs automatically by default
(see the Changed section). To keep the previous behavior set
`MCP_ARCHIVE_SWEEP_ENABLED=false`.

### Added

- **Zero-ops task-memory consolidation (T63)** — closing a task used to leave its working memories (`Task started`, per-phase notes, `Session close`, auto-extracted review items) lingering forever, growing linearly and surfacing in recall for done tasks. A background loop (on by default, `MCP_ARCHIVE_SWEEP_INTERVAL`, default 1h) now sweeps archived tasks: durable entries (procedural, or importance ≥ 0.70) are promoted to canonical, the rest are marked outdated. It runs a first pass shortly after startup that also backfills any pre-existing archive. Zero configuration: with `MCP_TASK_ARCHIVE_ROOTS` unset it watches the `<MCP_ROOT>/tasks/archive` convention, and a missing directory is a silent no-op. A periodic ticker is used rather than an `fsnotify` watch so it needs no extra dependency, survives restarts, and cannot miss an archive move that happened while the service was down. Disable with `MCP_ARCHIVE_SWEEP_ENABLED=false`.
- **Opt-in MCP tool grouping (T67)** — every MCP client loads the full JSON schema of every tool at `initialize`, so ~40 tools occupy tens of KB of context before the first message. Set `MCP_TOOL_GROUPING=true` to collapse the core toolset into grouped meta-tools (`repo`/`memory`/`memory_admin`/`engineering`/`search`/`session`) that dispatch by a required `action` discriminator, dropping the default surface from 41 tools to 8 (~42% smaller schema payload). It is purely a discovery-surface transform: `tools/call` always accepts both the grouped form (`memory` + `action=store`) and the legacy name (`store_memory`) regardless of the flag, so existing clients never break. Administrative and steward tools stay individual.
- **Read-after-write verification on the store path (T75)** — a silent write failure (a driver that reports success but persists nothing) would lose a memory without any signal, mirroring the scheduled-cross-agent-injection blind spot. Every writer funnels through `Store.Store`, which now checks `RowsAffected()==1` on insert and reads the row back by id before trusting its cache; a missing row is a hard error, not a silent success. Cost is one indexed primary-key select per write.
- **Memory-poisoning defense: provenance + promotion gate (T77)** — `PromoteToCanonical` used to canonicalize any record unconditionally, making the auto-promote pipelines (steward auto-run, archive sweep) an attack vector: a planted conversational record could become fully-trusted canonical knowledge. Promotion now carries provenance (`conversational` / `verified` / `external`, defaulting to conversational) and enforces a gate — an automated caller cannot canonicalize a conversational-origin record (`ErrPromotionRequiresVerification`); only a human/verified path or an already-trusted provenance passes. The archive sweep routes gated records to the review queue instead of hard-failing, so trusted-provenance promotions still proceed.
- **Bulk-cleanup API gaps closed (T81)** — `resolve_review_queue` gains `created_before` and `kind` filters (a large legacy backlog previously required a raw SQL workaround), a cross-run reconcile auto-resolves inbox items whose targets have all been deleted, and `merge_duplicates` is now idempotent and skips already-missing duplicate ids instead of erroring.

### Changed

- **Consolidation now runs by default (T63)** — the `end_task` and `sweep_archive` tools default `auto_promote=true` (previously `false`), and the background sweep is on by default. The T77 provenance gate keeps this safe: conversational-origin memories are routed to review, never auto-canonicalized. This is a behavior change on upgrade — opt out with `MCP_ARCHIVE_SWEEP_ENABLED=false` and/or an explicit `auto_promote=false`.
- **`steward_inbox_resolve` applies the resolution (T73)** — resolving an inbox item used to only mark it resolved without performing the chosen action (merge/mark_outdated/promote/…). It now executes the action and then records the resolution.
- **Content-free session-hook payloads dropped (T80)** — the SessionEnd / checkpoint hook paths could persist empty "stub" records that carried metadata but no usable content, cluttering the store. Such payloads are now discarded at the shared `hooks.Check` layer (both CLI and server callers).
- **Contradiction detector suppresses more false-positive classes (T82)** — beyond the T72 terminal-pair guard, `hasContradictionSignals` now also suppresses non-terminal kinship (`Pattern:`/`Lesson:` vs a terminal record in the same context), sequential periodic reviews (`Strategy review …`), and task-lifecycle pairs (`Task started:` ↔ `Task complete:` for the same subject).
- **Round 3 architecture split (T57, T58)** — internal refactor with no behavior change: the config god-struct was split into 12 focused sub-structs, `MCPServer.New` decomposed into `bootstrap.go` init helpers, `tools_registry.go` split into per-category schema/dispatch/args files, and the vectorstore/rag/sessionclose god-files broken up. Testability hardening added time injection and narrow store interfaces. A resolved-config golden and a tool-list count guard pin the equivalence.

### Documentation

- **Lifecycle consolidation policy (T62)** — new `docs/concepts/lifecycle.md` documents lifecycle-state derivation, the archive-sweep `decide` policy (working/procedural, 0.70 promotion threshold, type/importance split), the provenance gate on the auto path, idempotency/symlink/traversal guards, and the zero-ops trigger cadence.

## [0.8.9] - 2026-07-01

Steward hygiene release. On an un-maintained store the maintenance steward now
self-cleans instead of growing its review inbox: low-value stale and expired
working entries auto-apply under importance/canonical guards, and the legacy
`Task complete: X` ↔ `Session close / X` record pairs are no longer mis-flagged
as contradictions.

### Changed

- **Contradiction detector suppresses the T71 dual-write class (T72)** — after T71 stopped writing new `Task complete: X` / `Session close / X` duplicate pairs, the steward still flagged ~57 legacy pairs as contradictions: a `/finalize` task-complete summary naturally mentions words like "removed", "switched to" or "previously", tripping the content-signal check even though both records describe the same finished task. `hasContradictionSignals` now short-circuits when both members of a same-subject pair are terminal episodics (a session summary, or a `Task complete:` / `Session close` record), before any keyword or lifecycle signal fires. The terminal-record classification moved from `sessionclose` into a shared `memory.IsTerminalRecord` helper so the T71 idempotent writer and this guard apply the exact same rule.
- **Steward defaults tuned for self-cleaning (T72)** — `DefaultPolicy` now ships aggressive auto-cleanup: `auto_mark_stale_beyond_days` `0 → 30` and `working_delete_importance_cutoff` `0.5 → 0.6` (the effective fallback moves to `0.6` too). New installs, and stores whose persisted policy leaves these fields unset, self-clean out of the box. Auto-apply still only runs in auto/scheduled mode (the default is manual), so the classification change alone deletes nothing. A policy persisted with explicit `0.5`/`0` values keeps them — enabling self-clean there is a one-time `steward_policy` update.

### Added

- **Importance/canonical guards on auto-apply (T72)** — the `mark_stale` auto-apply path (`auto_mark_stale_beyond_days > 0`) now only auto-applies entries below the new `auto_mark_stale_importance_cutoff` policy field (default/fallback `0.6`) that are not canonical; high-importance or canonical knowledge always routes to review even when well past the threshold. Marking stale is reversible (a lifecycle flag), so this is safe to auto-run. The `delete_expired_working` scanner gains a canonical safety-net — a canonical entry never auto-deletes, even if it somehow carries the working type. Unit tests cover terminal-pair suppression (including the keyword case a non-terminal pair still flags) and the stale auto-apply guards (low-importance auto-applies; high-importance and canonical stay in review).

## [0.8.8] - 2026-06-04

Feature release. Recall now applies exponential age decay so stale memories sink,
and the duplicate `Session close / X` records that bloated the steward review
inbox are tackled on both sides — prevented at write time and auto-mergeable in
the steward.

### Added

- **Temporal decay for recall scoring (T68)** — recall ranking weighted relevance by importance, confidence, and a soft trust-freshness term, but had no explicit decay by age: a month-old episodic competed almost head-to-head with today's note. `Recall` now multiplies the weighted score by `e^(-ln2/halflife × ageDays)` (age from `created_at`), so a card at one half-life scores at ~50% and naturally falls under the `minScore` cutoff as it ages. The half-life is configurable via `MCP_RECALL_HALFLIFE_DAYS` (default 30; `0` disables decay). Decay is a multiplier kept deliberately separate from the existing `trust.FreshnessScore` term — they are different axes (source-verification recency vs calendar age) — and is applied before the additive sediment-layer boosts so character's always-surface boost is never eroded. Evergreen entries never decay: canonical knowledge (lifecycle/knowledge-layer `canonical`) and the character sediment layer. Unit tests cover the boundary values, monotonicity, evergreen/off exemptions, and an end-to-end recall ordering where the fresher of two equal-relevance memories ranks first.
- **Opt-in steward auto-merge for near-duplicate groups (T69)** — subject-key duplicate groups (e.g. several `Session close / X` for one context) were detected at confidence `0.75` but always queued as `review_required`, so an auto-mode steward accumulated hundreds of pending merges it never applied. `steward_policy` gains `auto_merge_duplicate_min_confidence` (default `0.95` = off, also the safe behaviour for policies persisted before the field) and `auto_merge_require_content_similarity` (default `0.85`). A group auto-applies only when the detection confidence is at or above the min-confidence **and** every non-primary member is textually near-identical to the primary (Jaccard ≥ the threshold, reusing the session-checkpoint dedup hashing so no embeddings are needed) **and** no member is canonical — otherwise it stays `review_required`. This is the cleanup-side complement to the write-time fix below.

### Changed

- **Idempotent session-close writes (T71)** — two independent paths wrote near-identical episodic records per slug: the `/finalize` workflow's `Task complete: X` and the `SessionEnd` auto-hook's `Session close / X`. On a large corpus this produced hundreds of duplicate pairs that the steward then flagged as duplicates/contradictions, drowning the review inbox. The session-close raw-summary write now folds into a recent terminal episodic of the same slug (a prior session summary or a `Task complete:` finalize record, within a 6h window) instead of creating a second one — merging tags/metadata, keeping the richer content and the higher importance. Only the terminal session-summary write consolidates; checkpoints and review-queue items keep their own pipelines. Cross-session duplicates remain the steward's job (now auto-mergeable via T69).

## [0.8.7] - 2026-05-30

Performance release. Fixes the recurring `index_documents` slowdown/timeouts on
local embedding backends by re-embedding only what actually changed and removing
a dead fallback provider.

### Added

- **Incremental re-index — reuse embeddings of unchanged chunks (T70)** — the indexer diffed at the file level: any edit (or even a `mod_time`-only touch) re-embedded **every** chunk of the file. A one-line change to a 507-chunk planning doc recomputed all 507 embeddings, producing 6-minute reindex cycles, embedding-slot starvation, and 60s batch timeouts on the local bge-m3 backend. `indexDocuments` now builds a content-hash → embedding reuse map from the file's existing chunks before deleting them; structure-aware chunking (T49) keeps unchanged sections byte-identical, so only the edited section's chunks are re-embedded and the rest reuse their stored vectors. Reuse is skipped on a full rebuild (a model or chunker-version change invalidates old vectors). An unchanged file now reuses every embedding (zero embed calls), neutralising the `mod_time`-triggers-full-reindex path.

### Fixed

- **Dead Ollama fallback tripled every llama.cpp failure** — `Embedder.New` force-defaulted `OLLAMA_BASE_URL` to `localhost:11434` whenever it was empty, so Ollama always joined the candidate chain. After a host switched from Ollama to llama.cpp, every llama.cpp batch failure was followed by two connection-refused retries (`bge-m3` + `mxbai-embed-large`) — hundreds of dead failures per day in the logs plus retry latency on the indexing hot path. Ollama now defaults only when no other local backend (llama.cpp) is configured; an explicit `OLLAMA_BASE_URL` still enables it, and Ollama-only setups are unaffected.

## [0.8.6] - 2026-05-29

Feature release. Memory preview truncation in MCP tool responses is now
configurable, and the legacy byte-slice truncation that could corrupt
multibyte content is gone.

### Added

- **`MCP_MEMORY_PREVIEW_RUNES` — configurable preview truncation** — memory `content`/`summary` fields in MCP tool responses (`recall_memory`, `list_memories`, `search_runbooks`, canonical-knowledge views, …) were hardcoded to per-surface caps (150/220/300). The new env var overrides that policy: `0` (default) keeps the built-in per-surface caps, a positive value forces that single rune cap on every surface, and a negative value disables truncation entirely so agents can read the full body of a runbook/decision. All preview paths now route through a single rune-aware `previewText` helper.

### Fixed

- **UTF-8 corruption on truncated previews** — `formatMemoryResults`/`formatMemoryList` still cut with the byte-based `s[:300]` idiom, which splits a multibyte sequence mid-codepoint on Cyrillic/CJK/emoji content and emits invalid UTF-8. Truncation is now rune-aware via `textfmt.Truncate` everywhere. Regression test `TestPreviewText` asserts the three policy branches and that a Cyrillic cut stays valid UTF-8.

## [0.8.5] - 2026-05-23

Bugfix release. Removes the last concurrent-writer path that could still reach
`SQLITE_BUSY` after 0.8.4 (RC5 in the SQLite busy incident postmortem).

### Fixed

- **Foreground `index_documents` could write concurrently with the file-watcher** — `server.callIndexDocuments` called `Engine.IndexDocuments` directly, bypassing the `indexWithLock` guard (`re.indexing`) that only the startup and file-watcher paths used. So a manual `index_documents` and a background watcher index could write to `vectors.db` at the same time. 0.8.4 made them queue politely (busy_timeout up to 5s), but a heavy index holding a write transaction longer than that could still hit `SQLITE_BUSY`. `IndexDocuments` now holds a dedicated `Engine.indexMu` for its whole duration, serialising every indexing run regardless of caller. The watcher's `indexing` flag is unchanged (it still coalesces debounced ticks); foreground callers now wait on the mutex and index for real instead of being skipped. Regression test `TestIndexDocumentsSerialisesWriters` asserts a second call blocks while the lock is held and completes once released. See `06-planning/2026-05-05-sqlite-busy-incident.md` §7 RC5.

## [0.8.4] - 2026-05-23

Bugfix release. Closes the SQLITE_BUSY recurrence on `index_documents` that the
0.8.0 incident fix (`internal/dbutil`) did not fully resolve.

### Fixed

- **SQLITE_BUSY recurred because `busy_timeout` never reached the whole pool** — `dbutil.OpenSQLite` applied the pragmas via `db.Exec` after Open. `journal_mode=WAL` is persisted at the database-file level (so WAL did engage), but `busy_timeout` is **per-connection**: a single `Exec` only configures the one pooled connection that served it, and every other connection `database/sql` opened for concurrent work defaulted to `busy_timeout=0` → instant `SQLITE_BUSY`. Observed when the background file-watcher index raced a write (logs 2026-05-22 14:54 `delete chunks`, 2026-05-23 00:24 `upsert chunk`, `trigger: file_watcher`). `OpenSQLite` now passes the pragmas through the DSN (`_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)`), which `modernc.org/sqlite` runs on **every** new pool connection (`Driver.Open`), plus `_txlock=immediate` so writers take the write lock at `BEGIN` — `busy_timeout` is not honored when a deferred transaction fails to upgrade a read lock to a write lock (SQLite returns `SQLITE_BUSY` immediately without invoking the busy handler). Regression test `TestOpenSQLite_BusyTimeoutPerConnection` asserts the timeout holds on a second pooled connection. The original `?_journal_mode=WAL` DSN form (incident RC2) was also a non-existent `modernc` parameter — the driver only honors `_pragma=...` — which is why the rollback journal appeared on disk in the first place. See `06-planning/2026-05-05-sqlite-busy-incident.md` §7. Known follow-ups (tracked in the incident doc): foreground `index_documents` bypasses the file-watcher's write guard (RC5), and heavy indexing can still hit the embedding HTTP timeout.

## [0.8.3] - 2026-05-22

Bugfix release. The llama.cpp backend shipped in 0.8.2 never reached the RAG
indexing path, so `index_documents` failed on any host without Ollama.

### Fixed

- **RAG embedder ignored llama.cpp** — `internal/rag/rag.go` built its embedder from a hand-written `embedder.Config` literal that omitted `LlamaCPPBaseURL`/`LlamaCPPModel` (and hardcoded `MaxRetries`/`Timeout`). T64 wired llama.cpp into `Config.EmbedderConfig()` and both embedder candidate chains, but this inline literal was never updated — so RAG indexing silently skipped llama.cpp and fell back to Ollama. With Ollama down, `index_documents` failed with `all embedding providers failed` surfaced as a generic `-32000`, while memory (which uses `cfg.EmbedderConfig()`) kept working. The RAG engine now uses `cfg.EmbedderConfig()` as the single source of truth, matching `server.go` and the CLI helpers, and honors `MCP_EMBEDDING_TIMEOUT`/`MCP_EMBEDDING_MAX_RETRIES`.
- **`LoadFromEnv` config tests leaked machine config.env** — `LoadFromEnv` walks the dotenv chain (`CWD/.env → XDG → Homebrew prefix`), so a real `/opt/homebrew/etc/agent-memory-mcp/config.env` with `LLAMACPP_BASE_URL` set broke `TestLoadFromEnvLlamaCPPDisabledByDefault` and siblings locally (CI lacks the file, so it passed there). A `hermeticDotEnv` test helper now points every chain source at an empty temp dir.

## [0.8.2] - 2026-05-20

Self-hosting and client-compatibility hardening. Slow local embedding
backends no longer time out, llama.cpp joins the local-only path, MCP
clients using the Streamable HTTP transport can connect, and the steward
stops drowning the contradiction inbox with dual-encoding false positives.

### Added

- **T64 llama.cpp embedding backend** — a `llama-server --embedding` instance (OpenAI-compatible `/v1/embeddings`) can now serve embeddings as a second local-only option alongside Ollama. Opt-in via `LLAMACPP_BASE_URL` (empty disables it); when set it joins the fallback chain before Ollama (`Jina → OpenAI → llama.cpp → Ollama`) and works under `MCP_EMBEDDING_MODE=local-only`. `LLAMACPP_EMBEDDING_MODEL` defaults to `bge-m3`. The adapter reuses the shared OpenAI-compatible transport and omits the `dimensions` parameter (the model returns its native dimension, validated at recall time).
- **T65 configurable embedding timeout and retries** — `MCP_EMBEDDING_TIMEOUT` (default `5s`) and `MCP_EMBEDDING_MAX_RETRIES` (default `1`) replace the previously hardcoded values in `EmbedderConfig()`. Slow self-hosted backends (Ollama with `bge-m3` on low-core/ARM VPS, where a single chunk takes 4–7s) no longer hit persistent timeouts. Negative values are rejected at config load; invalid values fall back to the defaults so the service still starts. Defaults match prior behaviour.
- **T66 GET SSE endpoint on `/mcp`** — the MCP Streamable HTTP transport opens a server-push channel with `GET /mcp` and `Accept: text/event-stream`. Previously any non-POST request returned `405`, so clients like Cursor failed to connect and retried indefinitely. The stream is held open behind the same Bearer auth as POST, with a keepalive comment every 25s; the write deadline is cleared so the server `WriteTimeout` does not abort it. A plain `GET` without the SSE `Accept` header still returns `405`.

### Fixed

- **T60 steward dual-encoding contradiction false positives** — conflict detection treated any lifecycle difference between two similar memories as a contradiction. The same event is routinely stored at two layers — a raw session summary (`draft`) and the extracted/promoted entity (`active`/`canonical`) — so a full scan over ~1879 memories returned 64 contradictions, all dual-encoding pairs, forcing dozens of manual `suppress` actions per cleanup. A lifecycle difference now counts as a conflict only on explicit invalidation (one side `outdated`/`superseded` while the other is live); `draft`↔`active`↔`canonical` maturation is ignored. Genuine same-layer disagreements are still caught via explicit supersession links, temporal-window overlap, and content contradiction keywords. See `docs/STEWARDSHIP.md` for the dual-encoding policy.

## [0.8.1] - 2026-05-12

Memory cleanup unblocked. `sweep_archive` no longer hides the underlying
configuration error behind a generic JSON-RPC `-32000`, and a new
`auto_promote` flag turns the promotion path into an in-place
`PromoteToCanonical` instead of growing the review queue
proportional to closed tasks. Additional guards at the `store_memory`
boundary stop common status-stub titles from polluting recall.

### Fixed

- **T61 `sweep_archive -32000` masked the real error** — `lifecycle.ErrNoRoots` (set when `MCP_TASK_ARCHIVE_ROOTS` is empty) bubbled up as a generic `sweep_archive failed` server-error. New `mapSweepError` in `internal/server/tools_workflow.go` maps it to `rpcErrInvalidParams` with an actionable hint (`"Set MCP_TASK_ARCHIVE_ROOTS in service config or pass roots[] explicitly"`). `end_task` shares the same mapper. Tests cover the typed-error path and the unknown-error fallthrough.
- **Config hot-reload covers non-RAG fields** — `MCPServer.ReloadRAG` only wrote `s.config = newCfg` inside the RAG-enabled happy path, so a SIGHUP after editing `MCP_TASK_ARCHIVE_ROOTS` could not be picked up while RAG was off or failed to initialise. Refactored to `ReloadConfig` which assigns `s.config` first, under the existing `ragMu` write lock; `ReloadRAG` kept as a deprecated alias. `main.go` watcher and SIGHUP handler now call `ReloadConfig`.

### Added

- **T62 `sweep_archive --auto_promote` / `end_task --auto_promote`** — when set, high-importance promotion candidates are promoted to canonical in-place via `store.PromoteToCanonical` instead of producing a new `review_queue_item` working memory. Stops the inbox from growing 5-10 items per closed task. `ArchiveSweepConfig.AutoPromote`, `SweepResult.TotalPromoted`, and per-slug `Promoted` counters are exposed; `storeAPI` interface extended with `PromoteToCanonical`. Default remains `false` so existing operator review flows are unchanged. Dry-run honours the flag (counts go to the Promoted bucket, no writes).
- **Noise guards at the `store_memory` boundary** — `callStoreMemory` rejects working-memory titles matching status-stub prefixes (`Task started:`, `Research complete:`, `Spec created:`, `Plan created:`, `Implementation complete:`, `Tests complete:`, `Review queue /`) with `rpcErrInvalidParams` and a remediation hint pointing at `store_decision` / `store_runbook` / `end_task`. Stops a recurring class of recall pollution.
- **`SEMA_MCP_SUPPRESS_REVIEW_QUEUE_WRITES=1`** opt-out env in `session_tracker.persistReviewQueue` — auto-generated review queue items (typically importance 0.35–0.55, 5–10 per `close_session`) are kept in `result.Actions` for the caller but no longer persisted as working memories. Useful while operators triage the inbox manually before flipping `auto_promote` on globally.

### Operational note

`MCP_TASK_ARCHIVE_ROOTS` must be set in the service config (`/opt/homebrew/etc/agent-memory-mcp/config.env` for brew installs) for `sweep_archive` and `end_task` to do anything. Without it, both tools now return a typed invalid-params error instead of running silently against nothing.

## [0.8.0] - 2026-05-06

Round 3 remediation roadmap waves 0-2 closed plus Phase 3 partial. Highlights:
24× steward perf regression closed via cache-resident metadata; shutdown
goroutine drain and SQLite WAL hardening (incident 2026-05-04 root cause
+ pragma fix); ~500 LOC of tools/memory dedup; deterministic time
injection for tests.

### Fixed

- **T54 shutdown stability + race fixes (Round 3 Phase 0)** —
  - C1 `Close()` drains `extractionWG` before closing the DB; in-flight triple-extraction goroutines no longer write to a closed store on shutdown (paniced and lost data previously).
  - H1 `console.go` reads `ragEngine`/`memoryStore` via `getRagEngine()` / new `getMemoryStore()` getters; `-race` CI no longer reports a HTTP-mode + ReloadRAG race.
  - M2 `defer recover()` on the extractor goroutine — panics are logged, no longer crash the server.
  - M7 ollama retry sleep is now ctx-aware via `select { time.After / ctx.Done() }`; shutdown no longer hangs up to 4 seconds on a pending retry.
  - H12 `cmd/.../setup.go` replaces the home-grown `containsStr`/`findSubstr` with `filepath.Base`-comparing `isOurHookCommand`. `agent-memory-mcp-old` no longer false-matches `agent-memory-mcp` and overwrites unrelated hooks.
- **T59 SQLite busy-timeout incident hardening** — root cause of the 2026-05-04 25-hour `index_documents` stall. New `internal/dbutil` package opens both `vectors.db` and `memories.db` with explicit `PRAGMA busy_timeout=5000`, `journal_mode=WAL` (verified via the returned mode — the previous DSN form `?_journal_mode=WAL` was silently ignored by `modernc.org/sqlite`, leaving the DB in rollback-journal mode), and `synchronous=NORMAL`. Backfill migration adds `defer tx.Rollback()`. `tools_search` logs `index_documents` / `search` failures via `fileLogger.Error` so the next incident leaves a trace in `service.err.log` rather than only the JSON-RPC `data` field. See `06-planning/2026-05-05-sqlite-busy-incident.md` for the postmortem.
- **T52 steward run perf regression** — ~24× slowdown after T48-T50 traced via `BenchmarkRunScanners_2000` to `loadActiveMemories → Store.List → getBatch` doing a full-corpus SQL roundtrip per scan invocation. Root cause: `cachedMemory` did not carry the raw `Metadata` map, so steward (which needs `MemoryService` / `EngineeringTypeOf` / `LifecycleStatusOf`) was forced through the SQL re-hydration path. Fix: cache `Metadata` (~300 bytes/memory, 30 MB on a 100k corpus) and add `Store.ListLightweight(filters)` cache-only path. `loadActiveMemories` switched. Bench: 32ms → 8.6ms/op on 2000-memory corpus; projected real-world 351-memory corpus drops from 8.44s to <1s.
- **T53 steward mode reset on restart** — `server.go` unconditionally overrode the persisted policy with config defaults on every start, so a user-set `steward_policy mode=scheduled` was clobbered to `manual` after `brew upgrade`. Each `MCP_STEWARD_*` override is now gated on `os.LookupEnv` — env unset honours DB; explicit env applies config. Bonus observability: warn at startup when `mode=manual` and pending review queue >100, with a hint to run `steward_policy mode=scheduled`.

### Performance

- **T56 Round 3 Phase 2 hotspots** — N+1 patterns and WAL-fsync waste eliminated:
  - **H3** `RecallMultihop` collects all top-K ids and calls `getBatch` once instead of N separate `Get` calls. For limit=100 this drops 100 SELECTs to 1.
  - **H4** `getBatch` chunks IN-clause by 500 ids; SQLite's `SQLITE_MAX_VARIABLE_NUMBER` (default 999 in `modernc.org/sqlite`) no longer crashes ExportAll or any massive batch load. New regression test covers a 1500-id load.
  - **H5** `RunSedimentCycle` and `loadPendingSedimentReviews` use `ListLightweight` (cache-only); no full-corpus SQL roundtrip per cycle.
  - **H6** sediment cycle pre-loads existing pending review-queue items into a `{targetID:struct{}{}}` set ONCE; `createSedimentReviewItem` does O(1) dedup instead of re-Listing the working memories per candidate (was O(n*m) inside the loop).
  - **H7** archive sweep builds `existingReviews` from the already-loaded slug cohort and passes it to `createPromotionCandidate`. One List per slug instead of N.
  - **M3** `flushAccessStats` wraps per-id UPDATEs in a single transaction with prepared statement — WAL fsync count drops from N to 1 per batch.
  - **M8** Sweeper now serialises per-slug invocations via a `sync.Map` of `*sync.Mutex`. Concurrent `SweepArchive + EndTask` on the same slug can no longer race the existence-check + Store write.
  - **M9** Sweeper uses `os.Lstat` and rejects symlinked candidates (new `statNoSymlink`). A symlink under an archive root cannot redirect the sweeper to mark an unrelated slug as stale.
  - **M10** Session-tracker checkpoints run on a cap-2 semaphore-bounded goroutine pool — `HandleToolCall` no longer pays the DB+embedder latency tax synchronously. `Close()` drains via `checkpointWG.Wait()`. Tests get `waitForCheckpoints` / `waitForBackground` for deterministic sync without `time.Sleep`.
  - **M11** `flushSession` runs on a fresh `context.WithTimeout(60s)` instead of inheriting `st.ctx` (which `Close()` had already cancelled by the time the shutdown flush arrived).
  - **M18** `matchCachedFilters` no longer allocates a `map[string]struct{}` from `m.Tags` per memory; new `buildFilterTagSet` builds the filter-tags set once outside the Recall/List/ListLightweight loops, allocations go from O(N) to O(1).
  - **L13** BM25 boost magic numbers (`1.4` / `0.8` / `1.0` / `0.9` / `0.6` / `0.5`) moved into a documented `keywordScoreConfig` struct. No behavioural change; the defaults match prior values exactly.

### Refactor

- **T55 Round 3 Phase 1 dedup quick wins** — ~500 LOC removed across server tools and memory store; no public API change:
  - **server side** — `parseFormat` + `renderFormatted(format, value, textFn)` helpers replace ~14 sites that hand-rolled `if format == "json" { JSON } else { text }`. Steward tools now reject `format=yaml` with explicit `InvalidParams` instead of silently coercing to text. `buildSessionSchema(summaryDesc, extras)` collapses the 35-LOC inline schemas of `review_session_changes` and `accept_session_changes`. `requiredString(args, key)` consolidates 20+ sites of `getString + !ok || TrimSpace == ""` with a consistent `"<key> parameter is required"` message. `boundedLimit` applied to remaining manual `if limit <= 0` clamps in steward.
  - **memory side** — `internal/textfmt.Truncate` is the canonical rune-aware string truncator (fixes the byte-aware `lifecycle.truncate` UTF-8 corruption bug for Cyrillic / CJK / emoji titles). `scanMemoryRow(rowScanner)` + `const memoryColumns` consolidate the ~70-LOC scan path that `Get` and `getBatch` previously duplicated. `parseMetadataJSON(sql.NullString)` replaces five sites of bespoke unmarshalling. `referencedByCount` becomes a thin wrapper over `referencedByCountFromMetadata`. `updateCachedField(id, fn)` consolidates the four `mu.Lock; if cm, ok := memories[id]; ok { ... }; mu.Unlock` sites and fixes a microsecond drift between SQL `updated_at` and cached `UpdatedAt` (two separate `time.Now()` calls per write). `CosineSimilarity` moves to `internal/scoring`; `vectorstore.CosineSimilarity` is a thin alias for back-compat. `newTrackedSession(now)` centralises the start/activity/checkpoint timestamp triple.

### Added

- **T57 Round 3 Phase 3 (partial) — testability infra**:
  - **H19** `Store.SetClock(now func() time.Time)` injects the clock for deterministic temporal tests; all `time.Now()` calls in `*Store` methods route through `ms.now()`. New `TestStore_SetClockInjection` pins the contract.
  - **M24** new `storeAPI` interface in `internal/steward` (mirrors `internal/lifecycle`); `Service` / `RunScanners` / `loadActiveMemories` accept the interface so unit tests can inject fakes without spinning up a full SQLite store.
- **`internal/dbutil` package** — `OpenSQLite(dbPath, logger)` + `ApplyPragmas(db, logger)` helpers shared between memory store and vector store. WAL verification + busy_timeout in one place.
- **`internal/textfmt` package** — `Truncate(s, maxRunes)` rune-aware string truncator with TrimSpace, ellipsis, and proper `maxRunes < 3` handling.
- **`internal/scoring/cosine.go`** — `scoring.CosineSimilarity` is now the canonical implementation; `vectorstore.CosineSimilarity` redirects to it.

### Migration notes

- **No env-var changes.** The new `MCP_*` lookups are explicitly opt-in: previously implicit defaults remain identical when env is unset.
- **CHANGELOG hygiene** — this release also folds the changelog entries that should have been split into `[0.7.0]` / `[0.7.1]` (Wave 1-4, T48-T50, T51) into their dedicated sections below; the formerly-[Unreleased] block is now correctly attributed.

## [0.7.1] - 2026-05-03

### Fixed

- **T51 empty-context duplicate cluster guard** — `internal/steward/scanner.go:groupKey` now returns an empty key when entity, service AND context are all blank. Generic-subject working memories (e.g. multiple "Session close" records from auto-session writers without explicit context) used to hash into one cluster; on a live v0.7.0 steward run this surfaced a 29-record cluster of unrelated tasks waiting for review-required merge — approving it would have collapsed 29 different tasks into one. The guard rejects such clusters at the grouping step so they never enter the review queue. Existing pending items from pre-fix runs can be resolved manually via `resolve_review_item`. Regression tests cover both the suppression and the legitimate same-context cluster case.
- **T50 extractor fan-out test determinism** — bumped async triple-extraction deadline for slow CI runners so tests stop flaking under load.

## [0.7.0] - 2026-05-03

### Added

- **Wave 4 retrieval depth (T49 + T50)** — structure-aware Markdown chunking and multi-hop graph recall.
  - T49 Structure-Aware Chunking: `internal/rag/skeleton.go` parses Markdown headers into a skeleton tree, prefixes every chunk with a breadcrumb `[doc > section > subsection]`, respects section boundaries, and drops noisy sections (Table of Contents / References / Changelog / etc.) at ingest. Escape hatch `MCP_RAG_KEEP_NOISE=true`. Pointer-based retrieval via `Engine.ExpandSection(docPath, sectionKey)` and `SearchResult.SectionPath` / `SectionKey`. `chunker_version` bumped to `skeleton-v1` so existing indices auto-rebuild on next index pass.
  - T50 Multi-hop retrieval: `memory_triples` table (subj/rel/obj/memory_id/link_type/weight) with cascade-on-memory-delete; LLM-backed `TripleExtractor` interface + OpenAI-compatible HTTP impl (`MCP_TRIPLE_EXTRACTOR_{ENABLED,BASE_URL,API_KEY,MODEL,TIMEOUT}`) firing async on every `Store`/`Update` write; retrofit CLI `agent-memory-mcp index-triples [--resume|--force|--limit N|--context X|--dry-run|--json]`; `Store.RecallMultihop` weighted-BFS PPR walk with damping 0.85 and per-result triple paths; new MCP tool `recall_multihop`.
- **T45 server-side dedup gap fix** — `internal/server/session_tracker.go` now applies the same `hooks.Check` content-similarity filter as the CLI hooks before persisting via `SaveRawSummaryWithOptions`. Closes the regression where the in-process auto-session pipeline regenerated near-duplicate session-checkpoint records within minutes of `/memory-cleanup`.
- **T46 hygiene scan** — `Store.StaleDeadEnds(ctx, olderThan)` + `agent-memory-mcp dead-ends-stale [-age 12mo] [-limit N] [-json]` surface dead_end memories whose original constraint may no longer apply, sorted oldest-first.
- **Wave 1 hygiene** — T45 checkpoint-hook content-similarity filter (`MCP_CHECKPOINT_DEDUP_*`, Jaccard dedup over session-checkpoint records); T47 task-lifecycle archive sweep (`sweep-archive` / `end-task` CLI + MCP tools, `MCP_TASK_ARCHIVE_ROOTS`).
- **Wave 2 quality** — T43 RAG eval suite with baseline regression gate (`//go:build eval`, `make eval`, `docs/RAG_EVAL.md`); T46 dead-end tracking (`EngineeringTypeDeadEnd`, `store_dead_end` MCP tool, `mark-dead-end` CLI, retrieval boost + blend on pitfall keywords via `scoring.IsPitfallQuery`); T44 Jina v2 neural reranker (`internal/reranker`, `MCP_RERANK_*`, `JINA_RERANKER_MODEL`, 5s timeout with graceful fallback, `docs/RERANKER_LOCAL.md`).
- **Wave 3 architecture** — T48 memory sedimentation (`sediment_layer` column, `promote_sediment` / `demote_sediment` / `sediment_cycle` MCP tools, `sediment-cycle` CLI, `project_bank_view(view=sediment_candidates)`, `MCP_SEDIMENT_ENABLED`, `docs/SEDIMENTATION.md`).

### Migration notes

- **Markdown re-indexing** — first run on an existing `data/rag-index/vectors.db` after upgrade triggers a full chunker rebuild because `chunker_version` changed from `char-v1` to `skeleton-v1`. Expect the first `index_documents` pass to reprocess every `.md` file. No action needed; auto-index handles it on startup when `MCP_RAG_AUTO_INDEX=true`.
- **Triple graph backfill (optional)** — to populate the multi-hop graph layer for existing memories, set `MCP_TRIPLE_EXTRACTOR_ENABLED=true` along with the matching `BASE_URL`/`API_KEY`/`MODEL`, then run `agent-memory-mcp index-triples`. Idempotent; `--resume` (default) skips memories that already have triples. New writes are extracted automatically.

## [0.6.0] - 2026-04-07

### Added

- **Claude Code hooks integration** — automatic session capture with zero manual effort
  - `setup` command auto-configures hooks in `~/.claude/settings.json` during `brew install`
  - `SessionStart` hook injects recent knowledge and pending raw summaries for agent-driven compilation
  - `SessionEnd` hook auto-captures session knowledge via the extract/plan/apply pipeline
  - `PreCompact` hook saves a checkpoint before context window compression
- `hooks-config` CLI command for manual hooks JSON generation
- `context-inject` CLI command — outputs knowledge context and uncompiled session summaries with compilation instructions
- `auto-capture` CLI command — full session consolidation pipeline from stdin transcript
- `checkpoint` CLI command — saves raw session checkpoints with configurable boundary type
- **Embedding-based contradiction scanner** in stewardship — detects semantically similar memories with conflicting signals (lifecycle status, temporal markers, content patterns)
- New steward scope `semantic_conflicts` and action kind `flag_contradiction`
- Pre-compact event support in session tracker (`pre_compact` notification)
- Version injection via ldflags — released binaries report actual version instead of "dev"

### Changed

- Homebrew formula runs `setup` automatically in `post_install` — hooks configured on install
- Homebrew caveats updated to reflect automatic hooks configuration
- `forceCheckpoint` now accepts boundary parameter for pre-compact vs regular checkpoints

## [0.4.1] - 2026-03-25

### Fixed

- RAG re-indexing now deletes old chunks by document path before upserting, preventing stale chunks from remaining when chunk count changes
- MCP `resources/templates/list` returns empty list instead of "method not found" error

## [0.3.0] - 2026-03-07

### Added

- Opinionated solo-local setup with one recommended `.agent-memory/` data layout
- Automatic `.env` loading from the current project directory
- `local-only` embedding mode (`MCP_EMBEDDING_MODE=local-only`) that keeps all embedding traffic on local Ollama
- `reembed` CLI command for migrating stored memories to the active embedding model
- `config` CLI command for generating ready MCP client config snippets (Claude Desktop, Cursor, Codex)
- Memory stats grouped by embedding model so you can see what needs re-embedding
- `make local-smoke` for quick first-run validation
- `MCP_INDEX_EXCLUDE_DIRS`, `MCP_INDEX_EXCLUDE_GLOBS`, and `MCP_REDACT_SECRETS` for safer RAG indexing
- Source-aware ingestion: docs, ADRs, RFCs, changelogs, runbooks, postmortems, CI configs, Helm, Terraform, and K8s files are classified and searchable by type
- Hybrid retrieval: semantic similarity combined with keyword/BM25 scoring, recency, and source-aware weighting
- Explainable retrieval: opt-in `debug` mode shows filters, ranking signals, score breakdowns, and applied boosts
- DevOps-first MCP tools: `store_decision`, `store_incident`, `store_runbook`, `store_postmortem`, `search_runbooks`, `recall_similar_incidents`, `summarize_project_context`
- Trust metadata on retrieval results: `source_type`, `confidence`, `last_verified_at`, `owner`, `freshness_score`
- Memory consolidation: `merge_duplicates`, `mark_outdated`, `promote_to_canonical`, `conflicts_report`
- Canonical knowledge layer with `list_canonical_knowledge` and `recall_canonical_knowledge`
- Shared service packaging: Docker Compose, shared env template, nginx reverse proxy, and deployment guide
- Built-in retrieval console at `/console` for inspecting search results and ranking in the browser
- End-of-session workflow: `close_session`, `review_session_changes`, `accept_session_changes` (MCP tools and CLI commands)
- Background session tracking with idle/shutdown auto-close, periodic raw checkpoints, and review queue
- `resolve_review_item` for clearing pending review queue items without deleting the audit trail
- `project_bank_view` for structured views: canonical knowledge, decisions, runbooks, incidents, caveats, migrations, review queue
- Auto-detection of embedding model mismatch with background re-embed on startup
- `MCP_HTTP_HOST` and `MCP_HTTP_INSECURE_ALLOW_UNAUTHENTICATED` for explicit HTTP exposure control
- Threat model and backup/restore documentation

### Changed

- Memory store now reads from SQLite directly and keeps only vector index data in RAM — significantly lower memory usage for large memory banks
- Quick start focuses on local-first time-to-value with a clear upgrade path to shared service mode
- MCP client setup uses a project-local config generator instead of manual JSON editing
- Semantic recall no longer mixes memories from different embedding spaces — avoids confident but incorrect matches across providers
- RAG search refuses to query an index built with a different embedding model and asks for re-indexing instead
- Search results include trust summaries in both CLI and MCP output
- HTTP mode binds to `127.0.0.1` by default; non-loopback binds require `MCP_HTTP_AUTH_TOKEN`
- `/health` endpoint now requires auth in shared HTTP mode
- POST endpoints now enforce `Content-Type: application/json`
- CLI and MCP now share the same validation rules for memory types, tags, and query/content limits
- Startup rejects invalid chunk overlap settings and `MCP_ALLOW_DIRS` entries that escape `MCP_ROOT`
- Interrupted RAG indexing runs are now detected and recovered automatically on the next rebuild
- Session consolidation tags actions as `safe_auto_apply`, `soft_review`, or `hard_review` with mode-aware review policy
- Session analysis auto-infers mode (`coding`/`incident`/`migration`/`research`/`cleanup`) and keeps incident/migration consolidation in stricter review-first policy
- Project context summaries surface canonical knowledge before raw memory when canonical entries exist

### Fixed

- Memory store partial writes no longer leave data in an inconsistent state
- Prevented silent cross-provider embedding mismatch that could return incorrect semantic matches
- Local-only mode no longer falls back to hosted embedding providers when Ollama is unavailable
- Explicit `importance=0` is now preserved instead of being rewritten to the default importance
- Invalid hosted batch embeddings are now rejected before they can corrupt memory or RAG vector stores
- Misconfigured chunk settings can no longer trigger an infinite chunking loop during indexing
- `repo_*` allowlists can no longer point outside the configured project root

## [0.2.1] - 2026-02-23

### Fixed

- Security hardening: data race fixes, code quality improvements

### Changed

- Updated installation options and examples in README

## [0.2.0] - 2026-02-23

### Added

- CLI subcommands architecture
- GoReleaser build pipeline
- Homebrew tap support

## [0.1.0] - 2025-02-20

### Added

- MCP server with stdio and HTTP transport
- Memory system with 4 types: episodic, semantic, procedural, working
- Semantic memory search via vector embeddings
- RAG document indexing and search
- Jina AI embeddings (primary) with Ollama fallback
- SQLite storage for memory and vector index
- Auto-indexing with file watcher
- macOS launchd service support
- PathGuard for secure file access
