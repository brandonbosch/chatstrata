# Changelog

## Unreleased

- **The archive is now SQLite instead of DuckDB** (ADR 0016), to stop competing
  for memory with whatever else the machine runs. On a real archive (3,055
  conversations, 431,000 blocks) peak memory went from 734 to 35 MiB for a
  substring query, 165 to 35 MiB for a daemon run with nothing new, 2.4 GiB to
  474 MiB for a run after one 65 MB conversation grew, and 5.1 to 0.9 GiB for a
  full rebuild (217 to 138 s). The file shrank from 3.6 to 2.1 GB. Counting and
  grouping over the whole archive is slower, about a second or less.

Upgrading (see "Upgrading from a DuckDB version" in the migration guide):

- The first daemon run builds `chatstrata-go.sqlite` from the observation log.
  Readers say it isn't ready until then. The `.duckdb` file is left alone;
  delete it when you're satisfied. Until then you need disk space for both.
- Upgrade every synced device. Redaction rules changed, so the first collection
  may log some conversations again once.
- Timestamps are UTC text, and date literals mean UTC, not local midnight. The
  SQL dialect is SQLite with the common DuckDB and PostgreSQL forms translated;
  other forms fail with an error naming the replacement. Custom label packs are
  not translated.
- `import-legacy` is removed; run it with 2.1.1 before upgrading.
  `--memory-limit`, `CHATSTRATA_DUCKDB_MEMORY_LIMIT` and `reindex
  --install-fts` are ignored.

For agents:

- New MCP tool `search`, ranked and safe to pass any text; the CLI `search`
  uses the same code.
- A cut response says what was left out and how to get it. Errors come with a
  hint. `query` takes row, cell and response size limits.
- Queries no longer wait for the collector, and the search index is always
  current.
- CLI: `query` now cuts cells at 4,000 characters and responses at 100 KB by
  default (`--max-cell-chars 0`, `--max-bytes`), and `search --json` prints an
  object with a `results` list instead of an array.

Also new:

- `chatstrata label` classifies archive data with TypeSafe's Jev model, through
  the redaction gate. Codex tool outcomes are recorded.
- `git_evidence` records `git commit` calls and the hashes they printed
  (ADR 0012).
- Downloads for Intel Macs. Release binaries are pure Go, so Linux no longer
  needs glibc 2.35.
- The daemon runs each cycle in its own process, and a failed run no longer
  stops it. `--debug`, `--profile-dir` and `--pprof` show where memory goes.
- `raw_events` is empty unless you pass `--raw-events` (ADR 0011).

Fixed:

- Messages missing after a run crashed or failed part way; they are now retried,
  and `doctor` reports any left (ADR 0014).
- Collection stopping with "corrupt segment" after a very large conversation.
- Redaction treating part of a SQL cast or `::` path as an IPv6 address, and
  missing some prefixes and labelled addresses. Text already stored mangled is
  not repaired.
- Only what a transcript gained is redacted and logged, Oh My Pi growth is
  logged as appends, and stale copies of a session left by git worktrees are
  skipped.

## 2.1.1 and 2.1.0 - 2026-11-27

- Add `./scripts/check.sh` as the one verification command, used by agents and
  CI. `--full` adds `go mod tidy -diff`, the pinned golangci-lint, and the
  release smoke.
- Add `internal/guard`, run by `go test ./...`: package-boundary table, a
  400-line file ratchet with locked-in baselines, and an escape-hatch
  allowlist with required reasons.
- Pin golangci-lint through `go.mod`'s `tool` directive and start green,
  fixing the error-checking, error-wrapping, context and SQL-row findings it
  surfaced.

## 2.0.0 - 2026-10-30

- Ship a single Go binary for local chat archiving, keyword search, DuckDB SQL,
  built-in analysis, MCP, background collection, and optional encrypted sync.
- Support Claude Code, Codex CLI, OpenCode 1.x/2.x, Oh My Pi, Hermes Agent, and
  claude.ai exports; retain Python archive import without a Python runtime.
- Retire the Python app, tests, benchmark harness and publishing workflow.
  Preserve its source at `python-final` and retain the existing SQL schema,
  migration numbering, archive locations and golden expectations.
- Restrict MCP/CLI queries to the archive, disable external access and extension
  auto-install/loading, lock query settings, and enforce bounded responses.
- Detect uncollected local changes and explain persistent-reader locks. Release
  DuckDB before relay waits so an unavailable relay does not block local reads.
- Publish checksum-verified native releases with bundled full-text search. Test
  auto-ingest, rebuild, stdio MCP and installer failure/upgrade paths.
- Labeling/Jev, automatic PII sanitization, embeddings and semantic search are
  outside this release. Local archives and observation logs remain plaintext.

## 0.5.0 - unreleased

The last release of the Python app. chatstrata 2 is a single Go binary that
replaces it; see the README's [Install](README.md#install) section.

- Every command run in a terminal prints one line on stderr pointing to
  chatstrata 2 (`CHATSTRATA_NO_GO_NOTICE=1` hides it). Scripts, scheduled
  runs and agents reading the output see nothing new.
- The README now leads with chatstrata 2 and how to move over: remove the
  scheduled ingest, install, then `chatstrata import-legacy`.
- No other changes. The package stays on PyPI; nothing is yanked.

## 0.4.0 - 2026-10-04

- Add Linux support to `chatstrata schedule`: `install`, `uninstall`, and `status` now manage a systemd user timer (`chatstrata-sync.timer` / `chatstrata-sync.service`) that runs `chatstrata ingest --auto` on the configured interval, with logs in the journal.
- Add `chatstrata label` (optional `jev` extra) to classify archive data with TypeSafe's Jev model. Built-in packs: `tool-failures` labels every tool call's failure mode and whether the agent caused it; `user-turns` labels your own messages by intent, frustration, and whether they state done criteria. `label run` prints an item count and cost estimate and asks before sending anything (`--dry-run --show-state` shows exactly what would be sent); re-runs skip items already labelled under the same pack version. `label summary` aggregates by source, tool, model, project, month, or quarter. `label clear` deletes a pack's labels (scoped to a `--version` or `--run` if given) so an experiment can be thrown away without touching the archive.
- Packs can now be defined as TOML files (no Python), discovered from a bundled directory and from `$CHATSTRATA_PACKS_DIR` (default `<config>/chatstrata/packs`). A TOML pack declares its target SQL, a declarative `[state]` mapping (`column`, `clip`, `json`, `unwrap`, `default`), and its `[questions]`; editing the state mapping re-versions the pack automatically. Ships the `cyber` pack as a worked example: it flags security / offensive-security tool calls (`security_related`, `posture`, `sensitive_capability`) so they can be filtered out of exports and model input.
- Schema v4 adds the `labels` and `label_runs` tables (ADR 0004).

## 0.3.4 - 2026-09-17

- Fix the `hermes_agent` adapter ignoring `$HERMES_HOME`: it read one hardcoded path (`~/.hermes/state.db`), so any install whose Hermes home differed was invisible, and a non-default profile could not be ingested at all. It now resolves the store from `$HERMES_HOME` (falling back to `~/.hermes`) and reads the default store plus every `<root>/profiles/<name>/state.db`, including when `$HERMES_HOME` itself points at a named profile. Sessions from a named profile are archived under a profile-qualified id (`work/<session-id>`) because a cloned profile shares session ids with its origin.
- Fix a missing or unreadable Hermes store being reported as "No conversations found", which made an installed Hermes Agent indistinguishable from an empty one. Discovery now raises with the path and the reason (`Hermes state database not found: <path>`, or a store with no usable `sessions` table); `chatstrata ingest <source>` prints it and exits 1, and `chatstrata ingest --auto` names the adapters it skipped and why. A readable store that holds no sessions is now the only silent outcome.
- Correct the `hermes_agent` docs to match the code: the source README documented a `--config` flag that does not exist (use `--path`), and the docstring and manifest promised `$HERMES_HOME` support the implementation did not have.

## 0.3.3 - 2026-09-15

- Fix `chatstrata compact` breaking full-text search: the FTS index was rebuilt while the compacted copy was attached as `compacted_db`, and DuckDB baked that catalog alias into the stored `match_bm25` macro, so every later connection failed with `Catalog "compacted_db" does not exist!`. The index is now recreated on the final database after the swap; if that fails, the original is restored from backup. The CLI's silent LIKE fallback had masked the breakage.

## 0.3.2 - 2026-09-15

- Prevent database growth from repeated ingestion: unchanged conversations now keep their existing rows, and append-only sessions insert only new messages, content blocks, and raw events. Full replacement is reserved for conversations whose stored prefix changed.
- Add `chatstrata compact` to copy live rows into a fresh database, rebuild and verify the full-text index, validate core table counts, atomically swap files, and optionally retain the original database as a backup.

## 0.3.1 - 2026-09-15

- Fix `chatstrata.__version__`: it was hardcoded (`0.2.1`) and stopped matching the package version at every release since; it is now read from installed package metadata, so `chatstrata --version` always agrees with the PyPI version.

## 0.3.0 - 2026-09-15

- Add Hermes Agent (`hermes_agent`) source adapter: ingests conversations from Hermes Agent's canonical SQLite session store (`~/.hermes/state.db`, or `$HERMES_HOME/state.db`). Maps assistant tool calls to `tool_use` blocks, tool rows to `tool_result`, reasoning columns to `thinking` blocks; skips superseded rows after rewinds, flags compaction summaries, and preserves raw session/message rows for re-parsing. The database is opened read-only. A `{"path": ...}` source config targets profile-specific databases.

## 0.2.3 - 2026-09-12

- Add Oh My Pi (`omp`) source adapter: ingests session transcripts from `~/.omp/agent/sessions/`, including tool calls/results, thinking blocks, extension (`custom_message`) turns, titles, and project paths from the session header.
- Fix `codex_cli` adapter: newer Codex rollouts encode tool-result `output` fields as content arrays instead of plain strings; these now parse correctly.

## 0.2.2 - 2026-07-29

- Cap the `mcp` dependency at `>=1.12.0,<2`. `mcp` 2.0.0 removed the `mcp.server.fastmcp` module that `chatstrata/mcp/server.py` imports, so the previously unbounded pin resolved 2.0.0 and crashed `chatstrata-mcp` on startup with `ModuleNotFoundError: No module named 'mcp.server.fastmcp'`.

## 0.2.1 - 2026-07-22

- Fix `claude_code` conversation `project` paths: derive the project from the lossless `cwd` recorded in each transcript instead of decoding the session folder name. The folder-name encoding collapses `/`, `_`, `-`, and `.` all into `-`, so decoding it produced wrong, non-existent paths (e.g. `bstaq_git/pepstaq` became `bstaq/git`). New ingests are now correct automatically; `codex_cli` and `opencode` were unaffected.

## 0.2.0 - 2026-06-16

- Add `chatstrata schedule` command group for automatic background sync.
- macOS: install a launchd agent that runs `chatstrata ingest --auto` on a configurable interval (default 15m).
- Subcommands: `schedule install`, `schedule uninstall`, `schedule status`.
- Supports `--interval`, `--no-embed`, and `--binary` options.
- Catches up automatically after sleep/wake via RunAtLoad.
- Logs to `~/Library/Logs/chatstrata/`.
- Linux (systemd) scheduling planned for a future release.

## 0.1.1 - 2026-06-01

- Add `chatstrata ingest --auto` to detect default local sources, ingest all available conversations, choose full vs incremental ingest per source, and generate missing embeddings.
- Add `--no-embed`, `--model`, `--min-tokens`, and `--batch-size` controls for auto ingest.
- Document auto ingest as the recommended first-run path.

## 0.1.0 - 2026-05-19

Initial public alpha.

- Ingest Claude Code, claude.ai exports, Codex CLI, and OpenCode conversations.
- Store normalized conversations, messages, content blocks, tool calls, and raw events in DuckDB.
- Query archives with SQL, keyword search, and bundled analysis commands.
- Support incremental re-ingestion for file-backed sources.
- Provide optional local redaction via Presidio and chatstrata-specific recognizers.
- Provide optional semantic and hybrid search through local embeddings.
- Provide an MCP server for read-only archive querying.
