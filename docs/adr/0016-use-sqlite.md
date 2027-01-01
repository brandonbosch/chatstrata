# ADR 0016: Use SQLite as the archive database

**Status:** Accepted
**Date:** 2026-12-31
**Supersedes:** [0001](0001-use-duckdb.md)
**Amends:** [0011](0011-raw-events-opt-in-and-deferred-fts.md) (no deferred search rebuilds), [0013](0013-bounded-reads-and-incremental-logging.md) (reader limits), [0014](0014-retry-unfinished-projections.md) (replacing a conversation is atomic)

## Context

chatstrata is used now and then, mostly by agents, on machines that also run
local inference. DuckDB made it one of the larger memory users there: one
query could take 0.3-3.5 GB, and the 1 GB reader limit of ADR 0013 still
allowed about 2.3 GB per process. DuckDB is faster at pure aggregation, but an
archive of a few hundred thousand messages doesn't need that. Issue #65 has the
measurements.

DuckDB also rebuilt the search index whole, locked readers out while the
daemon wrote, never returned freed space, and needed a separate signed
extension in every release build.

The observation log is the source of truth and the database is a projection of
it (ADR 0005), so the engine can change without converting any data.

## Decision

### Engine and file

1. The projection is a SQLite database in WAL mode. The driver is
   `github.com/ncruces/go-sqlite3`, SQLite translated to Go, for the archive and
   for sources that are themselves SQLite databases. Without CGo, releases
   cross-compile from one machine and need no C compiler or minimum glibc. In a
   benchmark on a real archive (431k content blocks) its queries peaked at
   27-58 MB, the lowest or close to it of three drivers; `mattn/go-sqlite3`
   (CGo) loaded 13% faster, and `modernc.org/sqlite` used the most memory. It
   caps memory per connection and rejects unknown double-quoted names instead of
   reading them as strings. It is a 0.x module, so the version is pinned, and it
   panics when a connection reaches its memory cap, so query execution recovers
   and reports that as an error.
2. The default file is `chatstrata-go.sqlite`, next to `chatstrata-go.log`.
   `CHATSTRATA_GO_DB`, `--db` and installed schedules may still name a
   `.duckdb` file; that means the `.sqlite` file beside it, so the log,
   redactions and labels are still found. A DuckDB file is never opened,
   changed or deleted.
3. If the database doesn't exist but the log has content, the next command
   that writes (normally the daemon) builds it with the `rebuild` routine:
   into a separate file, then renamed into place. Until then readers say that
   it is being built, or how to build it.
4. The DuckDB migrations 0001-0011 are retired. A SQLite archive starts from
   one baseline, version 12, with the same tables and columns. Later
   migrations continue from 0013.
5. Writers take an exclusive lock file for as long as they have the archive
   open. DuckDB's file lock used to be what kept two writers off one log. A
   second writer waits briefly, then reports which process holds the lock.
   Readers never take it and never wait for writers.
6. Replacing a conversation, its search entries and its pending mark is one
   transaction.

### Values

7. Timestamps are UTC text in one fixed-width form,
   `2026-12-31 08:15:30.123456Z`, enforced by CHECK constraints. Text order is
   time order, and SQLite's date functions accept it. Date filters are
   therefore **UTC**; DuckDB read `'2026-12-01'` as local midnight. Use
   `datetime(created_at, 'localtime')` for local time.
8. Column types contain `TEXT`, never plain `TIMESTAMP` or `JSON`. Those would
   give the column numeric affinity, and `created_at >= '2026'` would silently
   compare text with a number and always be true.
9. A NUL character in text or a title is stored as `␀`. SQLite's `length`,
   `substr` and `LIKE` stop at a NUL, so the rest of the value would be missing
   from every answer. Redactions recorded before and after the replacement both
   apply.

### Search

10. `search_index` is an FTS5 table over `content_blocks.text`, kept up to date
   by triggers, so it always covers everything. It keeps numbers, which the
   DuckDB index dropped.
11. MCP gains a `search` tool that handles quoting and ranking. `search` in the
    CLI uses the same code.

### SQL dialect

12. The dialect is SQLite's, plus the DuckDB/PostgreSQL forms agents already
    write. A tokenizer (not regular expressions over the text) translates
    them; functions with no SQLite counterpart are registered from Go.
13. A form that can't be translated exactly is an error that names the
    replacement. It is never approximated.
14. Where SQLite would silently give a different answer, the query is either
    translated (`CAST(x AS DATE)`, `->> 'flag' = 'true'`), rejected (subtracting timestamps) or answered with
    a note (integer division). `LIKE` ignores ASCII case, NULLs sort first in
    ascending order, and a column missing from `GROUP BY` takes an arbitrary
    row: these are documented, not changed.

### Read boundary

15. Agent SQL runs on a connection that is read-only at the file level and
    `query_only`, accepts one SELECT/WITH statement or allowlisted metadata
    form, and has limits on time, memory, value size and response size.
16. A response never drops data silently. Long cells are cut with a marker
    saying how much is missing and how to read the rest; a cut result says why
    it was cut and how to continue. Errors carry a hint where one is known.

### Removed

17. `import-legacy` read the Python app's DuckDB file and goes away with
    DuckDB. Conversations it imported are in the log and stay. To import an old
    archive, run `import-legacy` with v2.1.1, then upgrade.
18. `--memory-limit`, `CHATSTRATA_DUCKDB_MEMORY_LIMIT` and
    `reindex --install-fts` are accepted and ignored, so installed schedules
    keep working.

## Consequences

- Measured on a real archive (3,055 conversations, 431k blocks), peak memory
  before and after: a substring query 734 to 35 MiB, a daemon run with nothing
  new 165 to 35 MiB, a run after one 65 MB conversation grew 2.4 GiB to 474 MiB,
  a full rebuild 5.1 GiB to 0.9 GiB (217 s to 138 s). The file shrank from 3.6
  to 2.1 GB. Every row and content hash matched between the two engines.
- Upgrading needs disk space for a second database until the user deletes the
  old `.duckdb` file.
- After the upgrade each source file is read whole once, as after any rebuild.
- Grouping and counting over the whole archive is slower than in DuckDB, but
  still takes around a second or less.
- Some saved queries need changes. The errors say which.
