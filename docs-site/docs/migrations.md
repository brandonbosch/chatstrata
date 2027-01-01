# Upgrading and migration

## Upgrading from a DuckDB version

chatstrata 2.1.1 and earlier kept the archive in DuckDB. It is now SQLite,
built from the same observation log, so there is nothing to convert.

1. Re-run the installer, then `chatstrata schedule install` to restart the
   daemon on the new binary. Reconnect MCP clients.
2. The daemon's next run builds `chatstrata-go.sqlite` from
   `chatstrata-go.log/`. To do it yourself: `chatstrata rebuild`.
3. Until it is built, `query`, `search` and MCP answer with an error saying the
   database has not been built yet, or which process is building it. Nothing
   is lost; try again when it finishes.
4. Upgrade every synced device.
5. Check the result with `chatstrata stats` and `chatstrata doctor`, then
   delete the old file. `chatstrata paths` shows where it is:

```sh
chatstrata paths                  # the "Unused:" line is the old DuckDB file
rm /path/from/that/line.duckdb
```

The `extensions/` folder in the data directory held DuckDB's search extension
and can be removed too.

Good to know:

- **Disk space.** Both databases exist until you delete the old one. The new
  one is usually smaller (3.6 GB became 2.1 GB on a 431,000-block archive).
- **Old paths still work.** `--db`, `CHATSTRATA_GO_DB` and installed schedules
  that name a `.duckdb` file use the `.sqlite` file beside it. The DuckDB file
  is never opened, changed or deleted.
- **First collection.** It reads every source file whole once. Some
  conversations may be logged again, because redaction rules changed in this
  release. This happens once.
- **Saved queries.** Table and column names are unchanged. Date literals are
  now UTC (DuckDB used local midnight), and a few DuckDB forms need rewriting;
  the error says how. See [the dialect](querying.md#dialect).
- **Custom label packs.** `target_sql` runs as SQLite SQL and is not
  translated. Rewrite packs that use DuckDB-only syntax.
- **Removed settings.** `--memory-limit`, `CHATSTRATA_DUCKDB_MEMORY_LIMIT` and
  `reindex --install-fts` are accepted and ignored.

## Importing a Python archive

This version can't read DuckDB files. Import with 2.1.1 first, then upgrade;
what it imports is kept in the observation log and carries over.

```sh
curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | CHATSTRATA_VERSION=v2.1.1 sh
chatstrata import-legacy /path/to/old/chatstrata.duckdb
curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | sh
```

2.1.1 has no Intel Mac download; there, build it with
`go install github.com/brandonbosch/chatstrata/v2/cmd/chatstrata@v2.1.1`
(needs a C compiler).

Before replacing the Python command, run `chatstrata schedule uninstall` to
remove its scheduled ingest. The old archive is left as it is; keep it as a
backup. Labels and embeddings are not migrated, and a conversation without raw
events can't be recovered.

## Schema versions

Migrations live in `internal/store/migrations/` and are embedded in the binary.
The SQLite archive starts at version 12. Opening it for writing applies newer
ones; reading never changes it. An archive written by a newer chatstrata is
refused with a message saying to upgrade.
