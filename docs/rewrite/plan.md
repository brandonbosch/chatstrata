# chatstrata v2: Go rewrite with multi-device sync

> This is the record of the rewrite. Where it says DuckDB, the database is now
> SQLite: [ADR 0016](../adr/0016-use-sqlite.md).

**Status:** Go-only (M6); current release procedure in [release.md](release.md)
**Date:** 2026-10
**Supersedes:** the earlier "language, sync, and rewrite decision plan" draft

## Why

chatstrata has been in daily use for months. The things that hurt now are:

1. **Installation.** Colleagues who don't have Python, or don't know how to set
   up a venv and extras, don't install it.
2. **Speed.** CLI cold start (Python plus duckdb, pydantic and click imports) is
   paid on every command and every agent call. Ingestion inserts rows one at a
   time.
3. **One archive per machine.** I use four computers. Each has its own archive.

This rewrite fixes all three by moving to a single Go binary and adding sync
between my own machines. Nothing else is in scope.

## Goals

- Feature parity with the Python app for daily use: ingest, search, query,
  stats, analyze, MCP server, scheduling. See [Scope](#scope).
- One static-ish binary per platform (linux/amd64, darwin/arm64), no Python.
- Sync across my personal machines over my tailnet. Each machine collects
  offline and catches up later, without other machines needing to be online.
- Relay sees only ciphertext.
- The existing SQL schema stays compatible, so saved queries, `analysis/queries/*.sql`
  and agents' MCP habits keep working.

## Non-goals (for v2.0)

- Embeddings and semantic search.
- PII redaction (Presidio/spaCy).
- Classifier labels (TypeSafe/Jev).
- Python entry-point adapters from third parties.
- Team / shared spaces. The design keeps the *space* concept so this stays
  possible later, but nothing is built for it.
- Work machine sync. Pending a check on whether work transcripts may leave
  that machine. If it ever joins, it joins as a separate space.
- Full local encryption of the archive.
- Public relay endpoint. Tailnet only for now.

The Python application has been retired. The sections below preserve the rewrite
design and milestone history; current usage is in the README and documentation site.

## Scope

| Feature (Python today) | v2.0 | Notes |
|---|---|---|
| `ingest` (incl. `--incremental`, `--auto`) | Yes | Becomes a continuous collector in the daemon; one-shot command kept |
| Adapters: claude_code, codex_cli, opencode, omp, hermes_agent, claude_export | Yes | claude_code first; the rest in M4 |
| `query`, `search` (FTS), `stats`, `doctor`, `paths`, `sources` | Yes | |
| `analyze` | Yes | Reuses `chatstrata/analysis/queries/*.sql` unchanged |
| `mcp` server (`query`, `get_schema`) + `mcp config` | Yes | Go MCP SDK; same tool names and read-only SQL rules (`mcp/safety.py`) |
| `schedule` (launchd/systemd) | Yes | Installs the daemon instead of a periodic ingest |
| `init`, `migrate`, `reindex`, `compact` | Reworked | DuckDB becomes a rebuildable projection, see below |
| `embed`, semantic search | No | Possible later via an optional worker |
| `redact` | No | |
| `label` | No | |
| Third-party adapter entry points | No | Deprecated |
| — | **New** | `sync`, `pair`, `devices`, `rebuild`, `import-legacy`, `relay` |

## Architecture

```
           ┌─────────────────────────── each machine ────────────────────────────┐
           │                                                                      │
 transcripts ─► collector ─► observation log ─► projector ─► archive.duckdb ◄─ CLI / MCP
 (~/.claude,      (adapters)   (append-only,      (normalize,    (disposable,
  ~/.codex, …)                  local segments)    dedupe)        same schema)
           │                        ▲   │                                         │
           │                        │   ▼                                         │
           │                      sync client                                     │
           └────────────────────────│───│─────────────────────────────────────────┘
                                    │   │  HTTPS over tailnet (WireGuard)
                                    │   ▼
                       ┌──────── relay (tsnet node) ────────┐
                       │ spaces/<space>/devices/<dev>/*.seg │  ciphertext only
                       └────────────────────────────────────┘
```

Three ideas carry the design; [ADR 0005](../adr/0005-sync-device-logs.md) has
the reasoning.

1. **The observation log is the source of truth, not DuckDB.** The collector
   records what it saw in source files (original bytes, where they came from,
   which device saw them) as immutable observations. DuckDB is a projection
   that can be deleted and rebuilt from the log at any time.
2. **Each device appends only to its own log.** Sync is "upload my new
   segments, download everyone else's". The relay never merges or resolves
   anything, so there are no write conflicts at the transport level.
3. **Merging is a deterministic projection step.** Given the same set of
   observations, every device builds the same archive, regardless of arrival
   order.

### Local process ownership

DuckDB allows one read-write process, *or* many read-only processes, not both.
v2 runs a single long-lived daemon (`chatstrata daemon`) that owns the
read-write connection and does collection, sync and projection. The CLI and
MCP server talk to the daemon over a local Unix socket when it is running, and
open the database directly when it is not. Decide in M1 whether the MCP server
runs inside the daemon process (simplest) or as a thin stdio proxy to it.

## Data model

### Observations

An observation says "device D saw these bytes from this source location".

| field | meaning |
|---|---|
| `space_id` | which archive this belongs to |
| `device_id` | the device that observed it |
| `device_seq` | strictly increasing per device; used for ordering and catch-up, never wall clock |
| `source` | adapter name, e.g. `claude_code` |
| `scope` | account / install scope where the adapter knows it (e.g. claude.ai org), else empty |
| `locator` | source-native conversation identity (session id, export conversation id) |
| `kind` | `append` (byte range of an append-only file), `snapshot` (whole file), `tombstone` (archive deletion) |
| `offset`, `length` | for `append` |
| `content` | original source bytes, zstd-compressed |
| `observed_at` | device clock, informational only |
| `format_version` | observation format version |

Claude Code and Codex transcripts are append-only JSONL, so most observations
are small `append` records. If a file shrinks or its prefix changes (e.g. a
rewrite after compaction), the collector emits a `snapshot` instead.

### Segments

Observations are batched into segments: `zstd(observations) → age-encrypt →
<device_seq_start>.seg`. Segments are immutable and named by sequence so a
device can ask "give me everything from device X after seq N".

### Identity

Python today assigns random UUIDs (`core/ingest.py:_uuid`). That cannot work
across devices: two machines ingesting the same session would create two
conversations. v2 IDs are deterministic:

- conversation id = hash(`space_id`, `source`, `scope`, `locator`)
- message id = hash(conversation id, source-native message id) where one
  exists; otherwise an adapter-defined fallback that includes position, never
  content alone (identical repeated messages are legitimate)
- device provenance is stored separately (`observations` table in the
  projection), not mixed into ids

### Projection rules

These need fixtures before code. Minimum cases:

- The same session observed by two devices → one conversation; overlapping
  byte ranges deduplicated by (locator, offset).
- A stale or truncated snapshot arriving after a fuller one → the fuller
  history wins; nothing is deleted by a shorter observation.
- Divergent snapshots for the same locator (two devices saw different
  rewrites) → keep both; project the longest consistent history and record the
  divergence.
- Tombstone → hide from projection; later observations of the same locator
  stay hidden unless explicitly undeleted.
- Parser upgrade → `chatstrata rebuild` reprojects everything from the log.

## Sync

### Transport: a tiny Go relay on the tailnet

The relay is part of the same binary (`chatstrata relay`) and embeds a
Tailscale node with [`tsnet`](https://pkg.go.dev/tailscale.com/tsnet), so it
joins the tailnet as its own machine (e.g. `chatstrata-relay`) with a stable
MagicDNS name and a TLS certificate from Tailscale. No public domain, no open
ports, no NAT traversal on my side: every client makes outbound connections
over WireGuard.

**Tailscale Services** (stable service names/VIPs that hosts advertise) could
give the relay an address that doesn't depend on which machine hosts it. Worth
trying once the basic relay works; a tsnet node name gives most of the same
benefit with less setup. Verify current feature status and ACL syntax at
implementation time.

The relay should run on something that is usually on: the Linux desktop if it
stays up, otherwise a Raspberry Pi or small VPS on the tailnet. If the relay is
down, devices keep collecting and catch up later.

API (all paths scoped to one space):

```
PUT  /v1/spaces/{space}/devices/{device}/segments/{seq}   upload (idempotent; rejects changed content)
GET  /v1/spaces/{space}/devices                           list devices and their latest seq
GET  /v1/spaces/{space}/devices/{device}/segments?after=N list segment names
GET  /v1/spaces/{space}/devices/{device}/segments/{seq}   download
```

Storage is plain files on the relay's disk. Backups are a copy of that
directory.

Authorization: the relay uses tsnet's `WhoIs` to identify the calling tailnet
node and user, and checks it against an allowlist per space. A device may
write only to its own device folder. Tailscale ACLs restrict who can reach the
relay at all.

The client talks to a `Transport` interface (`Put`, `List`, `Get`). The relay is
the first implementation. An S3-compatible bucket or a public HTTPS relay can be
added later without changing the log format.

### Encryption

- **In transit:** WireGuard (tailnet) plus TLS.
- **At rest on the relay:** each segment is encrypted with
  [age](https://github.com/FiloSottile/age) using a per-space key before upload.
  The relay never has the key. This costs very little now and means the relay's
  disk can later move to a VPS or bucket without changing the threat model.
- **Locally:** plaintext, as today. Not changing in v2.0.

### Devices and keys

- `chatstrata init` on the first machine creates a space and its key, stored
  in the macOS Keychain or the Linux secret service, with a file fallback
  (mode 0600).
- `chatstrata pair` prints a one-time code containing the space id and key.
  `chatstrata join <code>` on another machine stores them and registers the
  device with the relay.
- `chatstrata devices` lists devices, their last seq and last sync time.
- Removing a device: remove it from the relay allowlist and rotate the space
  key (new segments use the new key). Data it already downloaded can't be
  recalled.

## Migrating the existing archive

Months of history exist only in today's DuckDB files: Claude Code deletes
transcripts after 30 days by default. `chatstrata import-legacy <path>` reads a
Python-era database and emits observations from its `raw_events` table, marked
`legacy`. Those are re-serialized JSON rather than original bytes (see ADR
0002), which is acceptable as long as it is marked. Run it once per machine.
Overlap with live transcripts is deduplicated by the projection rules.

Python-era message and conversation UUIDs are not preserved. Nothing in v2.0
references them (labels and embeddings are out of scope). Keep the old
database files as backups.

## Milestones

Each milestone ends with something I can use. A milestone that fails its
acceptance check gets fixed or redesigned before the next one starts.

**M0 · Contract (Python, ~1 week)**: done except real-machine timings. See
[`spec/`](../../spec/README.md) and [baseline.md](baseline.md).
- Golden fixtures: run the Python ingester over the existing adapter fixtures
  and dump the projection (conversations, messages, content_blocks, tool
  calls) as canonical JSON. Go must reproduce these.
- Baseline timings on one real archive: `--help` cold start, full ingest,
  incremental no-op ingest, a search, a `stats`.
- Write the projection-rule fixtures listed above as test cases.

**M1 · Local Go core**: done. Golden cases for claude_code pass, and the
numbers are in [baseline.md](baseline.md). Decisions made along the way:
the Go archive defaults to `chatstrata-go.duckdb` next to the Python one
(override with `CHATSTRATA_GO_DB`) so the two never mix during parallel use;
DuckDB's FTS extension is not bundled with the Go driver, so
`reindex --install-fts` downloads it once on request; ids are deterministic.
- Go module at the repo root (`cmd/chatstrata`, `internal/`). CLI with `ingest` (claude_code only),
  `query`, `search`, `stats`, `doctor`. DuckDB via `duckdb-go`, schema from
  the existing migrations.
- Acceptance: matches the M0 golden output for claude_code; faster than the
  M0 baseline on the same archive; builds on Linux and macOS.

**M2 · Observation log and projection**: done. See
[observation-log.md](observation-log.md) for the format and merge rules as
built. All `spec/projection` scenarios pass except the one that needs the
claude.ai export adapter.
- Collector writes observations and segments; projector builds DuckDB from
  them. `rebuild` and `import-legacy`.
- Acceptance: deleting `archive.duckdb` and running `rebuild` gives an
  identical result. Killing the process between log write and projection
  update loses nothing.

**M3 · Relay and sync**: built; see [sync.md](sync.md). The relay is a plain
HTTP service behind `tailscale serve` rather than a `tsnet` node (reasons in
sync.md). Tested with simulated devices and a local relay; the run on two real
machines is still to do.
- `chatstrata relay` (tsnet), `daemon`, `pair`, `join`, `devices`, `sync`.
- Acceptance on two real machines: both ingest different sessions offline,
  reconnect, and end up with the same `search` and `stats` output, no
  duplicates. Then: interrupt an upload mid-way, restart, resend; deliver a
  stale snapshot; restore a third empty machine from the relay with the other
  two offline.

**M4 · Parity**, in three PRs:
- M4a, adapters: done. `codex_cli`, `omp`, `claude_export`, `opencode` and
  `hermes_agent` are ported and pass their golden cases; `import-legacy` of
  a Python archive reproduces the golden output for every source. Sources
  without one file per conversation hand the collector each conversation's
  bytes, and for sources logged as snapshots a device's newer snapshot
  replaces its older ones (see [observation-log.md](observation-log.md)).
- M4b: done. `analyze` runs the shared `chatstrata/analysis/queries/*.sql`
  and prints byte-identical output to Python's (the queries gained
  tie-breakers in their ORDER BY, so neither implementation returns ties in
  arbitrary order). `serve` is the MCP server: the `query` tool and the
  `chatstrata://schema` resource as in Python, plus a `get_schema` tool for
  clients that don't read resources, over stdio, streamable HTTP or SSE. It
  opens the archive read-only per request and waits out the daemon's write
  lock. `mcp config` prints setup for Claude Code, Claude Desktop and Codex,
  pointing at the binary's absolute path. `paths` adds the observation log.
  `doctor` now checks each source installed on this machine: conversations
  there but none archived, most recently collected conversations producing
  no messages (the signature of a format change), and, through an adapter's
  optional `Check`, missing or newer storage tables (problems) and record
  types it skips (notes). OpenCode implements `Check`; the JSONL adapters
  rely on the generic checks.
- M4c: done. `schedule install|uninstall|status` installs `chatstrata
  daemon` as a systemd user service or launchd agent (the Python app's
  `schedule` ran a one-shot ingest from a timer; it is pointed out if still
  installed). The search index is no longer rebuilt on every change:
  DuckDB's FTS index can't be updated in place, so catch-up rebuilds it only
  when the blocks it doesn't hold reach max(2000, 5% of those it does), which
  keeps the cost per new block constant as the archive grows, and `search`
  covers those blocks by substring matching. One changed conversation on a
  240k-block archive: 16.5 s on M4b, 2.7 s now. (Found in the M3 acceptance
  run, brandonbosch/chatstrata#29.)
- Acceptance: golden fixtures pass for every adapter; MCP works from Claude
  Code and Codex with the same queries agents use today; a daemon cycle that
  changed one conversation doesn't scale with archive size.

### M4b verification

Checked on `cf808e0` from echo-1, the device that runs no daemon.
`go test ./...`, `go vet ./...` and `gofmt -l .` are clean, and
`~/.local/bin/chatstrata` is a regular file, rebuilt from this commit.
`--help` lists `analyze`, `serve`, `mcp` and `paths`; `paths` shows the
database, the observation log and the data dir.

`doctor` reports every check passing, with no ⚠ and no ℹ. OpenCode 2.x's
database here holds only the message types (`assistant`, `idle`, `user`) and
content types (`reasoning`, `tool`, `text`) the adapter reads, and its two
recent sessions both project to conversations, so the "no messages" and "not
archived" checks correctly stay silent — not a false negative.

All five `analyze` subcommands run, table and `--json` (matching row counts:
activity 7, activity `--by day --source codex_cli` 22, tools 53,
conversations `--longest 5` 5, models 28, projects 14). MCP from Codex over
stdio returned the same source counts as `chatstrata query`, and `get_schema`
lists the 14 tables plus the `tool_calls` view. MCP from Claude Code (user
scope) reproduced `analyze models` row for row.

Parity with Python on the same data — the Python archive imported into a
scratch database (128 conversations) — matches for every variant once
timestamps are normalized to UTC, except three differences. The one codex
conversation with no `raw_events` (`01a0a7b4…`) is skipped by `import-legacy`,
so codex_cli counts drop by one conversation and 240 messages (models
`gpt-5.6-luna` −161/−1; tools `exec` −66/−1 and `wait` −7/−1; the September
activity bucket −240/−1). Legacy imports carry no session row, so OpenCode
conversation titles are blank, as the adapter documents. And Python prints
timestamps in the host's local time while Go prints UTC — the same instants,
so the byte-identical claim holds only where the host time zone is UTC.

The daemon-side steps — restarting `chatstrata-daemon.service`, and `serve`
while a writer holds the lock — belong to omarchy-macbook, the relay and
daemon node.

#### omarchy-macbook (relay and daemon node)

The same commit, rebuilt in place with `chatstrata-daemon.service` restarted.
`go test ./...` is clean, and `--help`, `paths` and every `analyze` variant
match echo-1's row counts. `doctor`'s only line is one ⚠, "source
'claude_export' has no conversations", which is a false positive:
`claude_export` has no default location, so the ingest cycle registers its
`sources` row with nothing to collect, while the check that calls `Discover`
correctly stays silent.

MCP from Codex (stdio) returned the same source counts as `chatstrata query`
(claude_code 34, codex_cli 79, omp 91, opencode 2); `get_schema` lists the 14
tables plus the `tool_calls` view. `serve` over streamable HTTP answered every
request as a result, never a lock error, while `ingest claude_code` and `sync`
repeatedly held the write lock (with a writer running continuously, retries
reached about 12 s, inside the 15 s budget).

Parity with Python here uses a scratch archive built with Python (this machine
has no Python-era database): `import-legacy` reports imported 40, failed 0,
and the per-source counts match. All 12 `analyze` variants agree with
timestamps normalized to UTC except one — `conversations --longest 5 --json`,
where Go HTML-escapes `<` and `>` in a title and Python does not. The
conversation without `raw_events` (`01a0a7b4…`) is echo-1's, so no count shift
appears here. MCP from Claude Code is echo-1's step.

#### M4b re-check (`79255e5`)

The findings above are fixed: `analyze` prints timestamps in the host's local
time (byte-identical to Python for every variant, `projects` included) and
`--json` no longer escapes `<`, `>` or `&`; `doctor` is "All checks passed" on
echo-1 and the `claude_export` false positive is gone on omarchy-macbook; and
`mcp config --name` picks the server name. On echo-1 parity now differs only on
`01a0a7b4…`'s counts (no `raw_events`) and on OpenCode titles, which a legacy
import cannot recover — its `raw_events` carry no session row. Omarchy-macbook
concurs on its node: `go test ./...` clean, `doctor` "All checks passed", all
12 `analyze` variants byte-identical to Python in the host time zone (including
`conversations --longest 5 --json`), and `mcp config --name chatstrata-go`
registers `chatstrata-go` for Codex and Claude Code.

### M4c verification

Checked on `90a17cb` from echo-1. `go test ./...` is clean and
`~/.local/bin/chatstrata` is a regular file, rebuilt. `schedule status` said no
daemon was installed — a failed Python-era `chatstrata-sync.service` still
lingers in systemd, but no unit or timer file exists, so there was nothing to
warn about. `schedule install` wrote `chatstrata-daemon.service`; `status`
shows active (running), this binary and the 5m0s interval, and the journal a
clean start and cycle. `uninstall` removed it, `status` reported "No scheduled
daemon is installed", and a second `install` restored it; it is left running.
`Linger=no`.

The index no longer rebuilds on small changes: no cycle in the journal logs a
rebuild, and a fresh claude_code probe (`M4CPROBE-echo-…`) was found by
`search` at `score: 1.00` right after its collecting cycle. omarchy-macbook's
probe (`M4CPROBE-omarchy-…`) synced in and is findable here too. Before
`reindex`, `doctor` showed one ℹ ("1140 content blocks are newer than the
search index") with `indexed`/text-blocks 39337/24159; `reindex` cleared the ℹ
and the probe then scored BM25 (11–13), not 1.00.

Convergence: 218 conversations / 31657 messages, `divergences` 0, and the
conversation-id fingerprint stable across cycles. Only the two live agent
sessions move the message fingerprint: echo-1's own (`025f96ab…`, device
`92b529…`) and omarchy-macbook's (`1f40ea9f…`, device `919cce…`). Excluding
both, the settled figures are 216 conversations / 30988 messages,
conversation-id md5 `0c7b511af9407034b85822c82d7952e5`, message-id md5
`bd104c9eea96cd55e04448068681e19a`.

#### omarchy-macbook (relay and daemon node)

Checked on `90a17cb` from omarchy-macbook (relay and daemon node): `go test
./...` clean, binary rebuilt in place. `schedule status` found the hand-made
unit, `schedule install` announced it was replacing a unit it had not
installed, and status then showed active (running), this binary, 5m0s. The
journal showed a clean cycle and `chatstrata-relay.service` stayed active;
`Linger=no`.

`doctor` reported 13 content blocks newer than the search index (of 39,879
indexed). A fresh Codex conversation carrying `M4CPROBE-omarchy-…` was
collected on the next cycle and `search` found it straight away with
`score: 1.00`; the indexed count stayed at 39,879 across cycles and the
journal never showed an index rebuild, so a small change did not rebuild it.
echo-1's `M4CPROBE-echo-…` probe arrived by sync and was findable here too.
`reindex` rebuilt 24,248 blocks, cleared the `doctor` note, and the probes
then scored BM25 (11–13) instead of 1.00.

Convergence: 218 conversations / 31,590 messages, divergences 0; per source
claude_code 36/3,865, codex_cli 87/10,748, omp 93/16,968, opencode 2/9;
conversation-id md5 `b4812de2…`, message-id md5 `04925267…`. Omitting
omarchy-macbook's live omp session (`1f40ea9f…`) the fingerprints are
`9a9a0bd1…` and `3e8b0d3b…`; echo-1's are its half of the comparison.

**M5 · Cutover**
- M5a: release builds. Tags `v2.*` build on native runners for linux/amd64,
  linux/arm64 and darwin/arm64 and publish to GitHub Releases with
  checksums; `scripts/install.sh` installs the newest one without Python.
  Release builds embed DuckDB's signed fts extension, so search needs no
  download. See [release.md](release.md). `go install` keeps working for
  anyone with a C toolchain. A Homebrew tap follows once a first release
  candidate exists (it needs its own `homebrew-chatstrata` repository).
- M5b: PyPI. One final Python release, `chatstrata 0.5.0`, that still works
  but whose README and CLI (one line on stderr, on a terminal only) point to
  the Go install. The Go binary takes over where the Python one was:
  `ingest --auto` (what the Python app's scheduled ingest runs) collects every
  installed source, and `import-legacy` with no argument reads the Python
  archive from its default location.
  Nothing on PyPI is yanked or deleted: the name stays held, and anyone who
  needs what v2 drops (`embed`, `redact`, `label`) pins
  `chatstrata==0.5.*`. This doesn't close the wheel route: platform wheels
  carrying the Go binary (the way ruff and uv ship) can be published later
  as `2.x` under the same name if `pip install`/`uvx chatstrata` should
  install Go.
- Source-format drift in CI, so a tool's storage change is caught the week
  it ships rather than on a user's machine:
  - A scheduled job (weekly) installs the latest release of each tool
    (OpenCode, Codex, Hermes, omp), lets it create its empty store, dumps the
    schema and diffs it against `spec/golden/captures/<source>/`, opening an
    issue when it changed. No API keys needed. It sees tables and columns,
    not changes inside JSON payloads.
  - Then real sessions against a stub model: tools that accept a custom
    OpenAI-compatible endpoint (OpenCode, Codex) are pointed at a small stub
    server returning canned replies with a tool call, so each writes a real
    throwaway session in its current format. The job ingests it and fails if
    the adapter drops or mangles messages; refreshing a golden capture
    becomes a job run instead of a manual capture on a machine.
- Two weeks of parallel use on all three personal machines; then make v2 the
  daily driver. Python stays installable as a fallback, and `import-legacy` is
  how anything it collected in the meantime comes back.

**M6 · Remove Python**: implemented after the parallel-use period. The owner
confirmed that labeling, redaction and semantic search do not block release.
The application, tests and golden updater are Go-only; SQL assets moved under
`internal/`, the module uses `/v2`, and Python publishing has been removed.
`python-final` preserves the previous application. Original checklist:
- Tag the last commit that has the Python app (`python-final`) so it stays
  one checkout away, then delete `chatstrata/`, `tests/` and `pyproject.toml`.
- Move the schema migrations and `analysis/queries/*.sql` from `chatstrata/`
  under `internal/` (what `embed.go` embeds today).
- `spec/` stops being a contract between two implementations and becomes the
  Go regression suite: the Go golden test's `-update` generates
  `spec/golden/expected/`, and `scripts/golden.py` goes. Freeze the Python
  numbers in `baseline.md`; benchmarks become Go benchmarks or a script
  around the binary.
- Drop the rule that `internal/cli/read.go` stays in step with
  `chatstrata/mcp/safety.py`; rewrite AGENTS.md for a Go-only repo; remove the
  Python CI jobs and `publish.yml` (the release workflow replaces it); rewrite
  `docs-site/` for the Go app.
- `import-legacy` stays: it reads a Python-era archive with SQL alone, so old
  archives import without Python installed.
- Official release `v2.0.0`. Go modules require a module path ending in `/v2`
  for v2+ tags, so this PR changes it to
  `github.com/brandonbosch/chatstrata/v2` (a mechanical import rewrite);
  `go install github.com/brandonbosch/chatstrata/v2/cmd/chatstrata@latest`
  then resolves the tag.

## Open questions

- Can work transcripts leave the work machine? (Decides whether a work space
  ever exists.)
- Where does the relay live long-term: Linux desktop, Pi, or VPS?
- MCP server inside the daemon or as a stdio proxy? M4b: neither. `serve`
  is its own process that opens the archive read-only per request, which
  works next to the daemon because the daemon holds the write lock only for
  a few seconds per run.
- Segment size and how often to flush (latency vs. number of files).
- When can old segments be compacted, given devices that stay offline for a
  long time?
