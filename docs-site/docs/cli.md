# CLI reference

`chatstrata --help` lists commands; each command accepts `--help`.

| Command | Purpose |
|---|---|
| `ingest --auto` | Collect changed conversations from installed sources |
| `ingest SOURCE --path PATH` | Collect a particular source/location |
| `query SQL [--json]` | Read-only SQL against DuckDB |
| `search TERMS` | Keyword search across archived text |
| `stats` | Archive counts and source date ranges |
| `analyze activity / tools / models / projects / conversations` | Built-in analyses |
| `label packs` | List built-in and custom [labeling](labeling.md) packs |
| `label run PACK \| --all` | Label targets with Jev through the redaction gate; `--dry-run` sends nothing |
| `label summary PACK [--by DIM]` | Tally a pack's answers |
| `label runs` / `label clear PACK --yes` | List recorded runs; delete a pack's labels |
| `redact text TEXT` | Show what the [redaction](redaction.md) gate does to some text |
| `redact rules` | List the rules in your policy |
| `redact scan` / `redact apply` | Audit the archive; redact what queries see |
| `redact purge --hard --yes` | Rewrite this device's log without the plaintext |
| `doctor` | Source-format, pending-collection, archive, and sync-health checks |
| `paths` | Archive, log, and data-directory locations |
| `sources` | Built-in source adapters |
| `serve` | MCP server (stdio by default) |
| `mcp config CLIENT` | Print setup for codex, claude-code, or claude-desktop |
| `schedule install / uninstall / status` | Background collection service |
| `daemon` | Foreground collection and optional sync loop |
| `reindex` | Refresh the full-text index |
| `rebuild` | Recreate DuckDB from the observation log |
| `import-legacy [PATH]` | Import an old Python archive without Python |
| `pair --relay URL` | Configure sync and show a private pairing code |
| `join CODE` | Join another trusted device to the space |
| `sync [--set-relay URL] [--reseed]` | Exchange encrypted segments; change relay without printing the key, or reseed all locally held device history |
| `devices` | Show device/sync state |
| `relay` | Run the optional segment relay |
| `version` | Installed build version |

Most archive commands accept `--db PATH`. `CHATSTRATA_GO_DB` changes the default
archive. `CHATSTRATA_DB` is used only to locate the old archive for legacy import.
There is no `init` step: ingestion creates the archive and log as needed.

`TYPESAFE_API_KEY` is read by `label run`. `CHATSTRATA_REDACTION_CONFIG` and
`CHATSTRATA_PACKS_DIR` point at a redaction policy and a custom packs
directory. The Python-only `embed` command isn't available in v2.

`ingest`, `daemon`, `schedule install`, `rebuild`, and `import-legacy` leave the
`raw_events` projection table empty by default because the observation log
already preserves every source record. Pass `--raw-events` (or set
`CHATSTRATA_RAW_EVENTS=1`) when SQL needs that table for new conversations.
`chatstrata rebuild` recreates the projection from the log and drops existing
raw-event rows unless `--raw-events` is passed; the table and its columns stay
compatible either way.

## Debugging daemon memory

`chatstrata daemon` is a small timer. It starts `chatstrata daemon --once` for
each run and waits for it to exit, so nothing a run allocates is held between
runs. During a run you'll see two `chatstrata` processes. The one doing the
work closes the archive before syncing. These flags show which phase of a run
uses the memory:

| Flag | Effect |
|---|---|
| `--once` | Run one collect-and-sync cycle and exit, so you can reproduce in the foreground. |
| `--debug` | Log Go heap, peak RSS and DuckDB's own memory at each phase. |
| `--profile-dir DIR` | Write a Go heap profile at each phase boundary (`heap-<phase>-*.pprof`). |
| `--pprof 127.0.0.1:6060` | Serve `/debug/pprof/` for a live capture. It is only up while a run is in progress. |
| `--memory-limit SIZE` | Cap the daemon's DuckDB memory, e.g. `512MB`; without it DuckDB uses about 80% of RAM. |
| `--raw-events` | Keep the projection's `raw_events` table populated (`schedule install --raw-events`). |

`CHATSTRATA_DEBUG=1` enables the same logging for a scheduled daemon.
`schedule install --debug --profile-dir DIR --memory-limit 512MB` bakes all
three flags into the service. Each run writes one profile per phase, so remove
`--profile-dir` when you are done.

The daemon does not rebuild the full-text index inside its capped process. When
the index needs a rebuild the debug `project` line shows `fts_deferred=true`;
pending blocks are still matched by `search`'s substring fallback. Run
`chatstrata reindex` in a separate process to refresh full-text ranking. A
failed run is logged as `run failed: ...`, and the next one starts in a new
process.

Inspect a profile with:

```sh
go tool pprof -top -sample_index=inuse_space heap-project-*.pprof
```

`ps` RSS counts the Go heap, DuckDB's native allocations and retained pages.
The debug line separates them: `go heap` is Go, `maxrss` is that run's peak,
and `duckdb` is the engine's own account by tag. Without a limit the
daemon's DuckDB may use about 80% of physical memory; `--memory-limit 512MB` (or
`CHATSTRATA_DUCKDB_MEMORY_LIMIT=512MB`) caps it, and large operators then spill
to disk instead of growing RSS.
