# Working in this repository

chatstrata is a Go application that archives AI conversations in SQLite and
exposes read-only SQL to agents through MCP. The Python application is retired;
`python-final` preserves its final source. Read `docs/rewrite/plan.md` for the
history and `docs/rewrite/observation-log.md` for the storage rules.

## Layout

| Path | Purpose |
|---|---|
| `cmd/chatstrata/` | Binary entry point |
| `internal/cli/` | CLI, MCP, scheduling |
| `internal/sources/` | Source adapters; shared helpers in `srcutil` |
| `internal/store/migrations/` | All SQL migrations, embedded in the binary |
| `internal/analysis/queries/` | Embedded analysis SQL |
| `internal/query/`, `internal/search/`, `internal/catalog/` | The agent-facing query surface |
| `internal/sqldialect/`, `internal/sqlfunc/` | DuckDB/PostgreSQL forms on SQLite |
| `internal/obslog/`, `internal/project/` | Observation log and database projection |
| `internal/devsync/`, `internal/relay/` | Optional encrypted device sync |
| `spec/` | Golden-output and projection regression fixtures |
| `docs/adr/` | Architecture decisions (append-only) |
| `docs-site/` | Published Go application documentation |

## Build and verify

There is one verification command. Run it before handing off any change:

```sh
./scripts/check.sh        # gofmt, go vet, go test ./..., build, `chatstrata version`
./scripts/check.sh --full # also go mod tidy -diff, golangci-lint, release builds + smoke
```

`--full` also cross-compiles every release target; run it before a release PR. CI runs the same script, so a
green local run means a green build. Do not run the underlying commands
separately and call that verified.

`go test ./...` includes `internal/guard`, which reads a tree and reports every
boundary, size and escape-hatch violation; it fails on the real repository. The
gates are configuration, not prose:

|Gate|Config|Add a deliberate change by|
|---|---|---|
|Package boundaries|`internal/guard/imports.json`|adding the import path to the importer's `may_use`|
|File-size ratchet|`internal/guard/ratchets.json`|splitting the file; baseline only when it is one concern|
|Escape hatches|`internal/guard/allow.json`|an entry with `path`, `pattern` and `reason`|

A new dependency, a file that grows past 400 non-test lines, or a `panic`/
`os.Exit`/`fmt` to `os.Stdout` without an allowlisted reason fails
`go test ./...` locally.

The build is pure Go (no C compiler), so releases cross-compile; see
`docs/rewrite/release.md`. Zensical is optional documentation tooling; the
application and its tests do not need Python.

Benchmarks are not part of the gate; run them when changing projection code:

```sh
go test ./internal/project -run '^$' -bench . -benchmem
```

## Rules

- Keep PRs to one milestone step or focused fix. Go code lands on `main` in
  small pieces; there is no long-lived rewrite branch.
- Standard library first, non-public code under `internal/`, contextual errors,
  tests next to code. Commit summaries are imperative; explain why in the body.
- A recurring review correction gets a static guard first, then a paragraph
  here -- never only the paragraph.
- Golden JSON is generated, never hand-edited. Run
  `go test ./internal/golden -run TestGolden -update` only for an intentional
  behaviour change, and explain the fixture diff. Ordinary changes must pass
  `go test ./...` without changing expected output.
- Keep SQL table and column names compatible with `docs/schema.md` and saved
  agent queries. Schema/storage changes need the next ADR and a migration.
  Never renumber existing migrations. Do not change projection expectations
  without an ADR or an explicit explanation in the PR.
- Never commit real transcripts. Fixtures must be synthetic or sanitized.
- No network calls by default. Only explicitly configured sync and labeling may
  access the network at runtime.
- Never log keys, `space.key`, or pairing codes. Only `pair` intentionally
  displays its pairing code.
- Use MCP or `chatstrata query` for analysis. Never write the live database with
  another tool.

## Storage and adapters

`chatstrata-go.sqlite` (or `$CHATSTRATA_GO_DB`; a `.duckdb` name means the
`.sqlite` beside it) is a rebuildable projection. The adjacent
`chatstrata-go.log/` is the source of truth. Never write archive content except
through `internal/project`, or `rebuild` will lose the change. Writers hold the
`.lock` file; readers never take it or wait (ADR 0016). Migrations continue
from 0013, and timestamp and JSON column types must contain `TEXT`.

Sync follows ADR 0005: each device writes its own log, IDs are deterministic
and include source identity/position rather than content alone, and merge
ordering never depends on wall clocks. Sync moves encrypted immutable segments.
The daemon runs each cycle in a child process (`daemon --once`) and never opens
the archive itself; the child lets readers work while it waits for the relay.
Details and security limits: `docs/rewrite/sync.md`.

Adapters implement `model.Source` and register in `internal/cli`. Each needs a
golden case and legacy `raw_events` import coverage. Sources without one file
per conversation set `Handle.Content` in `Discover`; the collector logs those
bytes. `model.Checker` lets `doctor` detect source-format changes.

MCP and the CLI share `internal/query` (translate, run, limits, response),
`internal/search` and `internal/catalog` (`get_schema`); tool descriptions are
in `internal/cli/mcptools.go` and sit in every session's context, so keep them
short. Check what `get_schema` claims against the adapters and a real archive.
Agent SQL runs on a read-only connection with an authorizer (`store.Restrict`).
Test this boundary through real SQL, not just keyword validation.

Triggers keep the FTS5 `search_index` current; `reindex` is only for repair.
`analyze` uses the SQL under `internal/analysis/queries/`.
