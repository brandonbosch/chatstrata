# CLI reference

`chatstrata --help` lists commands; each command accepts `--help`.

| Command | Purpose |
|---|---|
| `ingest --auto` | Collect changed conversations from installed sources |
| `ingest SOURCE --path PATH` | Collect a particular source/location |
| `query SQL [--json]` | Read-only SQL; see [search and SQL](querying.md) |
| `search TERMS` | Keyword search across archived text, ranked |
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
| `reindex` | Repair the full-text index (it updates itself) |
| `rebuild` | Recreate the database from the observation log |
| `import-legacy` | Removed; [import with 2.1.1](migrations.md#importing-a-python-archive) |
| `pair --relay URL` | Configure sync and show a private pairing code |
| `join CODE` | Join another trusted device to the space |
| `sync [--set-relay URL] [--reseed]` | Exchange encrypted segments; change relay without printing the key, or reseed all locally held device history |
| `devices` | Show device/sync state |
| `relay` | Run the optional segment relay |
| `version` | Installed build version |

Most archive commands accept `--db PATH`. `CHATSTRATA_GO_DB` changes the default
archive. A `.duckdb` path means the `.sqlite` file beside it.
There is no `init` step: ingestion creates the archive and log as needed.

`TYPESAFE_API_KEY` is read by `label run`. `CHATSTRATA_REDACTION_CONFIG` and
`CHATSTRATA_PACKS_DIR` point at a redaction policy and a custom packs
directory. The Python-only `embed` command isn't available in v2.

`ingest`, `daemon`, `schedule install`, and `rebuild` leave the
`raw_events` projection table empty by default because the observation log
already preserves every source record. Pass `--raw-events` (or set
`CHATSTRATA_RAW_EVENTS=1`) when SQL needs that table for new conversations.
`chatstrata rebuild` recreates the projection from the log and drops existing
raw-event rows unless `--raw-events` is passed; the table and its columns stay
compatible either way.

## One writer at a time

Commands that write (`ingest`, `daemon`, `rebuild`, `reindex`, `redact apply`,
`label run`) take a lock file, `chatstrata-go.lock`. A second writer waits 10
seconds (a daemon run waits a minute), then fails naming the process that holds
it. Readers never take it.

## Debugging daemon memory

`chatstrata daemon` is a small timer. It starts `chatstrata daemon --once` for
each run and waits for it to exit, so nothing a run allocates is held between
runs. These flags show which phase of a run uses the memory:

| Flag | Effect |
|---|---|
| `--once` | Run one collect-and-sync cycle and exit, so you can reproduce in the foreground. |
| `--debug` | Log Go heap and peak RSS at each phase. |
| `--profile-dir DIR` | Write a Go heap profile at each phase boundary (`heap-<phase>-*.pprof`). |
| `--pprof 127.0.0.1:6060` | Serve `/debug/pprof/` while a run is in progress. |
| `--raw-events` | Keep the projection's `raw_events` table populated (`schedule install --raw-events`). |

`CHATSTRATA_DEBUG=1` enables the same logging for a scheduled daemon. Peak RSS
includes SQLite's memory. A writer starts collecting garbage harder at 768 MB;
`GOMEMLIMIT` overrides that. It is a soft limit.

A failed run is logged as `run failed: ...`, and the next one starts in a new
process. Inspect a profile with:

```sh
go tool pprof -top -sample_index=inuse_space heap-project-*.pprof
```
