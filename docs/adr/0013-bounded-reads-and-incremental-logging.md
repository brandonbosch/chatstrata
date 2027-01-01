# ADR 0013: Bounded reads and incremental logging of growing files

**Status:** Accepted
**Date:** 2026-12-30
**Extends:** [0005](0005-sync-device-logs.md), [0009](0009-collection-time-redaction.md)
**Amended by:** [0016](0016-use-sqlite.md)

## Context

Measured on a live archive in December 2026 (3,000 conversations, 420k blocks):

- An MCP server peaked at 5.7 GB over five ordinary agent queries and still
  held 5.0 GB afterwards. Readers ran with DuckDB's default of 80% of RAM.
- The writer could store a record that readers refused (over 32 MiB
  compressed). One 57 MB snapshot stopped collection and sync for two days.
- With collection-time redaction, any change to a transcript re-read and
  re-redacted all of it: about 10 seconds for a 55 MB file.
- Oh My Pi files were logged whole on every change, about two thirds of all
  logged bytes. Of 200 consecutive snapshot pairs, 192 only added to the end.
- A git worktree's stale copy of a session shared the live file's collector
  state, so the whole conversation was logged again when either changed.

## Decision

1. Read-only connections use 1 GB, two threads, a per-process spill directory
   next to the archive (at most 10 GB) and no insertion-order preservation,
   set before the engine is locked. `CHATSTRATA_DUCKDB_MEMORY_LIMIT` overrides
   the memory limit. The thread limit and ordering matter: with DuckDB's
   defaults for either, some large queries fail at 1 GB instead of spilling.
2. The writer and every reader share `MaxRecordBytes` (48 MiB compressed,
   under the relay's 64 MiB). Content over 16 MiB is split at newlines.
   Catch-up and sync report a damaged segment and continue; `rebuild` still
   stops, so it can't replace a good archive with an incomplete one.
3. Files that only grew are logged as `append` for every one-file-per-
   conversation source. For sources that aren't append-only the record names
   the content it follows (`base_sha256`) and is format version 2. A device's
   file is its latest snapshot plus the appends whose base matches.
4. `collector_state.tail_state` (migration 0009) holds the hash of the source
   bytes, a resumable hash of the logged bytes, and a policy fingerprint. It
   lets the collector redact only new lines. If anything doesn't match, or the
   new part isn't JSONL, the whole file is read as before.
5. A file that is an exact prefix of another file of the same conversation is
   not collected.

## Consequences

- Older versions refuse format 2 records with "newer than this version", so
  every synced device must be upgraded. Their own collection keeps working.
- `redact purge --hard` recomputes `base_sha256`, since it changes content.
- Rows without `ORDER BY` can come back in a different order than before.
- `tail_state` is a cache and holds only hashes. After a rebuild each file is
  read whole once.
- Projecting a very large conversation still loads all of it into memory.
