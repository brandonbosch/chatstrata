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
