# ADR 0011: Raw events are opt-in in projections; full-text rebuilds run outside the daemon

**Status:** Accepted
**Date:** 2026-12-20
**Amended by:** [0016](0016-use-sqlite.md)

## Context

[ADR 0002](0002-store-raw-alongside-normalized.md) stored every source record in
DuckDB's `raw_events` table so a better adapter could re-derive normalized data.
Since [ADR 0005](0005-sync-device-logs.md), the adjacent observation log
preserves the collected source bytes compressed and is the source of truth for
rebuilds. The projection's `raw_events` is now a duplicate kept for SQL access.

A live archive measured in December 2026:

- 8.8 GiB used blocks, of which `raw_events` held 24,135 of 32,519 blocks
  (about 6.0 GiB), `content_blocks` 6,824 blocks (about 1.7 GiB), and FTS
  `terms` 2,277 blocks (about 0.57 GiB).
- 388k full-text documents and 42.5M term rows from 459 MB of indexed text.
  Giant tool outputs are not the cause: only 101 blocks exceed 64 KiB,
  totaling 11 MB of the indexed text, so excluding them would not avoid the
  rebuild cost.
- A full index rebuild under the daemon's 256 MB DuckDB cap either ran out of
  memory (which invalidated the database in-process and stopped projection
  until restart) or took 80 seconds and spilled heavily.

## Decision

1. Keep the `raw_events` table and its columns unchanged, but make populating
   it opt-in for command-line writers. `ingest`, `ingest --auto`, `daemon`,
   `schedule install`, `rebuild`, and `import-legacy` leave it empty unless
   given `--raw-events` (or `CHATSTRATA_RAW_EVENTS=1`). The observation log
   still holds every source record. Library callers of `store.Open` default to
   storing raw events so existing fixtures and tests are explicit.
   Updating a conversation with raw events disabled removes that
   conversation's stale projection copies. Existing archives keep their rows
   until `chatstrata rebuild`, which uses the same opt-in default and therefore
   reclaims them. No migration is needed and saved SQL still sees the table.
2. Full-text rebuilds do not run inside the daemon. `project.Projector` gains
   `DeferFTSRebuild`, which the daemon sets. When the rebuild policy is due, it
   records `FTSDeferred` instead of calling `RebuildFTS`; pending blocks remain
   complete through `search`'s substring fallback. `chatstrata reindex` (and
   the redaction command) rebuilds the index in a separate process without the
   daemon's memory cap. The index schema and `FTSNeedsRebuild` policy are
   unchanged; `doctor` keeps reporting the pending count.
3. If DuckDB reports that the database has been invalidated (or another fatal
   engine error), the daemon exits instead of retrying an unusable in-process
   engine. The installed launchd/systemd service restarts it with a fresh
   process.

## Consequences

- New projections stop spending about 70% of their disk on duplicate raw
  events; `chatstrata rebuild` shrinks an existing archive without changing
  the schema. SQL that expects raw events for conversations collected after
  this change must pass `--raw-events` (or read the observation log).
- Search stays complete while the full-text index is stale, at the cost of
  substring scans for blocks that are not indexed. Full-text ranking refreshes
  when the user runs `chatstrata reindex`; the daemon's five-minute cycle is no
  longer blocked by an 80-second rebuild or an out-of-memory failure.
- The daemon no longer holds a DuckDB write lock between cycles, as before;
  this ADR does not change that tradeoff.
