# chatstrata

<p align="center">
  <img src="docs-site/docs/images/chatstrata.svg" alt="chatstrata" width="180">
</p>

**Your AI conversations, archived locally and queryable by your agents.**

chatstrata collects conversations from Claude Code, Codex CLI, OpenCode,
Oh My Pi, Hermes Agent, and claude.ai exports into a local SQLite archive.
Search across tools, run SQL, or let an MCP-connected agent analyze your
history. It is a single Go binary; no Python runtime or API key is required.

## Install

Linux and macOS, x86-64 and arm64:

```sh
curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | sh
```

The installer downloads a [GitHub release](https://github.com/brandonbosch/chatstrata/releases),
checks its SHA-256 checksum, and installs to `~/.local/bin` without sudo.
Add that directory to your PATH if the installer asks you to.
Set `CHATSTRATA_VERSION=v2.0.0` to pin a release, or
`CHATSTRATA_INSTALL_DIR` to choose another installation directory.
Re-run the installer to upgrade; then restart an installed daemon with
`chatstrata schedule install`.

Windows has no download; `go install
github.com/brandonbosch/chatstrata/v2/cmd/chatstrata@latest` builds it from
source, untested. Upgrading from 2.1.1 or earlier? The database engine changed:
read [Upgrading from a DuckDB version](docs-site/docs/migrations.md#upgrading-from-a-duckdb-version).

## Collect, search, connect an agent

```sh
chatstrata ingest --auto           # collect installed sources once
chatstrata schedule install        # collect in the background every 5 minutes
chatstrata search "auth refactor"
chatstrata stats
chatstrata doctor
```

To connect an agent, print the setup for your client:

```sh
chatstrata mcp config claude-code   # prints a command to run
chatstrata mcp config codex         # prints TOML to add to ~/.codex/config.toml
chatstrata mcp config claude-desktop # prints JSON to merge into the desktop config
```

`mcp config` prints instructions; it does not edit another application's config.
The MCP server runs as `chatstrata serve` and exposes `search`, `query`,
`get_schema` and the `chatstrata://schema` resource. The SQL is SQLite, with the
DuckDB and PostgreSQL forms agents usually write translated:

```sql
SELECT model, count(*) AS messages
FROM messages
WHERE model IS NOT NULL
GROUP BY model
ORDER BY messages DESC;
```

The CLI supports the same queries:

```sh
chatstrata query "SELECT source_id, count(*) FROM conversations GROUP BY source_id" --json
chatstrata analyze models
chatstrata analyze tools
chatstrata analyze activity --by month
```

Query access is read-only and restricted to the archive: no writes, other
files, extensions, settings or network. A response that had to be cut says so
and how to get the rest, and an error comes with a hint where one is known.
Queries time out after 30 seconds and never wait for the collector. Details:
[search and SQL](docs-site/docs/querying.md).

## Sources

| Source | Command / input |
|---|---|
| Claude Code | `chatstrata ingest claude_code` |
| Codex CLI | `chatstrata ingest codex_cli` |
| OpenCode 1.x and 2.x | `chatstrata ingest opencode` |
| Oh My Pi | `chatstrata ingest omp` |
| Hermes Agent | `chatstrata ingest hermes_agent` |
| claude.ai export | `chatstrata ingest claude_export --path conversations.json` |

`ingest --auto` discovers installed sources. For a different location, use
`ingest SOURCE --path PATH`. Repeated collection skips unchanged content.
Generic ChatGPT web exports are not supported yet.

## Your data

The archive stays on your machine. Normal collection, search, SQL, and MCP make
no network requests. Optional [device sync](docs/rewrite/sync.md) sends encrypted
observation-log segments to a relay you configure; no hosted account is needed.

Local transcripts, the observation log, and the database are **plaintext**.
[Redaction](docs-site/docs/redaction.md) and
[labeling](docs-site/docs/labeling.md) are opt-in; embeddings and semantic
search are not included. Choose which archive you expose to an agent, whose provider
may receive the query results. The HTTP MCP transports are intended for local
use; use the default stdio transport for agent setup.

```sh
chatstrata paths                   # archive and observation-log locations
chatstrata rebuild                 # recreate the database from the observation log
chatstrata schedule status
```

The database is `chatstrata-go.sqlite`; `CHATSTRATA_GO_DB` or `--db` overrides
it. Back up the adjacent `chatstrata-go.log/` directory: it is the source of
truth. Rebuilds preserve stored conversations even after the original tool
deletes its transcripts. If collection stalls, run `doctor` and check the daemon
logs.

## Coming from Python

This version can't read DuckDB files, so import the Python archive with 2.1.1
and then upgrade: [how](docs-site/docs/migrations.md#importing-a-python-archive).
The old application is preserved at the `python-final` Git tag. Existing PyPI
releases remain available, but new development and releases are Go-only.

## Development

One command checks everything, and CI runs the same script:

```sh
./scripts/check.sh        # gofmt, vet, tests (including the static gates), build
./scripts/check.sh --full # also go mod tidy -diff, golangci-lint, release build + smoke
```

`go test ./...` includes `internal/guard`, which enforces package boundaries,
a 400-line file ratchet and an escape-hatch allowlist; see `AGENTS.md`.
Benchmarks are separate: `go test ./internal/project -run '^$' -bench . -benchmem`.

See the [documentation](https://chatstrata.sprawlcommons.com/getting-started/),
[schema](docs/schema.md), [adapter guide](docs/adapter-guide.md),
[release instructions](docs/rewrite/release.md), and [regression fixtures](spec/README.md).

## License

Chatstrata is licensed under the [MIT License](LICENSE).
Third-party dependencies and bundled assets retain their respective licenses,
including the [JetBrains Mono font license](site/FONT-LICENSE.txt).
