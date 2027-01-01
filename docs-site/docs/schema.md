# Schema

**Schema version:** 12 (SQLite, [ADR 0016](https://github.com/brandonbosch/chatstrata/blob/main/docs/adr/0016-use-sqlite.md))

chatstrata stores conversations in a normalized form designed to be source-agnostic.
The same tables hold Claude Code sessions, Codex CLI sessions, and claude.ai
exports. ChatGPT web exports are not currently supported.

The database is SQLite. Timestamps are UTC text in one fixed-width form,
`2026-03-14 10:00:05.000000Z`, so text order is time order. JSON columns are
text; read them with `->` and `->>`.

## Versioning

`meta.schema_version` records the current version. Schema changes require:
1. An ADR in `docs/adr/` explaining the change.
2. A migration script.
3. A version bump.

Adapters implement `model.Source`; migrations are embedded from
`internal/store/migrations/`. The SQLite baseline is version 12; the version
numbers below say when a feature first appeared. Existing table and column names
remain compatible with saved SQL.

## Tables

### `sources`
One row per ingested source.

| column          | type          | notes                                          |
|-----------------|---------------|------------------------------------------------|
| id              | TEXT PK       | stable adapter name (e.g. `claude_code`)       |
| name            | TEXT          | display name                                   |
| adapter_version | TEXT          | version of the adapter that ingested data      |
| first_seen      | TIMESTAMP     |                                                |
| last_ingested   | TIMESTAMP     |                                                |
| config          | JSON          | snapshot of adapter config used                |

### `conversations`
One row per conversation/session/thread.

| column            | type        | notes                                                       |
|-------------------|-------------|-------------------------------------------------------------|
| id                | TEXT PK     | deterministic chatstrata ID                                 |
| source_id         | TEXT FK     | -> sources.id                                               |
| source_native_id  | TEXT        | source conversation identifier                              |
| title             | TEXT        | summary or fallback to first user turn                      |
| project           | TEXT        | cwd / workspace / project, if applicable                    |
| started_at        | TIMESTAMP   |                                                             |
| ended_at          | TIMESTAMP   |                                                             |
| message_count     | INTEGER     |                                                             |
| content_hash      | TEXT        | sha256 of concatenated content, for dedup                   |
| raw_path          | TEXT        | where the source data lives on disk                         |
| metadata          | JSON        | source-specific extras                                      |
| ingested_at       | TIMESTAMP   |                                                             |

`UNIQUE (source_id, source_native_id)` enforces idempotency.

### `messages`
One row per turn.

| column                 | type        | notes                                                |
|------------------------|-------------|------------------------------------------------------|
| id                     | TEXT PK     | deterministic chatstrata ID                           |
| conversation_id        | TEXT FK     |                                                      |
| source_native_id       | TEXT        | source-assigned id (uuid for Claude Code)            |
| parent_message_id      | TEXT        | for tree-shaped histories (ChatGPT branches)         |
| role                   | TEXT        | user / assistant / system / tool                     |
| model                  | TEXT        | model name when present                              |
| created_at             | TIMESTAMP   |                                                      |
| sequence_index         | INTEGER     | order within the conversation                        |
| metadata               | JSON        |                                                      |

### `content_blocks`
One row per content unit inside a message. This is where the data lives.

| column         | type    | notes                                                                  |
|----------------|---------|------------------------------------------------------------------------|
| id             | TEXT PK    |                                                                     |
| message_id     | TEXT    |                                                                        |
| block_index    | INTEGER | order within message                                                   |
| type           | TEXT    | text / tool_use / tool_result / thinking / image / attachment          |
| text           | TEXT    | text, thinking and tool output                                         |
| tool_name      | TEXT    | for tool_use                                                           |
| tool_use_id    | TEXT    | ties tool_use to its tool_result                                       |
| payload        | JSON    | type-specific structured data (tool input, image source, etc.)         |
| block_rowid    | INTEGER | last column; the key `search_index` refers to                          |

For `tool_use` blocks the arguments are under `payload->'input'`. A
`tool_result` block has the output in `text`.

### `search_index`
FTS5 full-text index over `content_blocks.text`, kept current by triggers:
`JOIN content_blocks cb ON cb.block_rowid = search_index.rowid ... WHERE
search_index MATCH 'words' ORDER BY rank`. Words are stemmed and numbers are
kept.

### `tool_calls` (view)
Convenience view exposing every `tool_use` block as a row with its conversation
and project context. Its `input` column is the block's `payload`. Use it for
"every bash command I ran via Claude Code" queries.

### `attachments`
File attachments referenced from messages.

### `raw_events`
Optional projection of source records for SQL access and legacy import. The
adjacent observation log preserves collected bytes and is the source of truth
for rebuilds. Command-line writers leave the table empty by default; pass
`--raw-events` (or set `CHATSTRATA_RAW_EVENTS=1`) to populate it for new
conversations, and `chatstrata rebuild` drops existing rows unless asked to
keep them. See [ADR 0011](https://github.com/brandonbosch/chatstrata/blob/main/docs/adr/0011-raw-events-opt-in-and-deferred-fts.md).
Back up the log; normalized tables alone are insufficient.

### `labels`
Classifier answers written by `chatstrata label` (schema v4, freshness in v7).
One row per target × question; see [labeling.md](labeling.md),
[ADR 0004](https://github.com/brandonbosch/chatstrata/blob/main/docs/adr/0004-classifier-labels.md) and
[ADR 0007](https://github.com/brandonbosch/chatstrata/blob/main/docs/adr/0007-go-classifier-labels.md). The append-only
`chatstrata-go.labels/` sidecar is the source of truth and `rebuild` replays it.
Labels from the Python application are not migrated.

| column         | type        | notes                                                    |
|----------------|-------------|----------------------------------------------------------|
| pack           | TEXT        | question pack name (e.g. `tool-failures`)                |
| target_kind    | TEXT        | `conversation` / `message` / `tool_call`                 |
| target_id      | TEXT        | `conversations.id`, `messages.id` or `content_blocks.id` |
| question       | TEXT        | question id within the pack                              |
| answer_type    | TEXT        | `noul` / `choice` / `score`                              |
| value          | REAL        | noul probability, or score expectation (0 = first criterion) |
| choice         | TEXT        | chosen option for choice answers                         |
| confidence     | REAL        | choice/score confidence; NULL for noul                   |
| probabilities  | JSON        | full distribution for choice/score                       |
| pack_version   | TEXT        | hash of the pack's questions; stale labels are re-run    |
| model          | TEXT        | versioned model id that answered                        |
| run_id         | TEXT        | -> label_runs.id                                         |
| created_at     | TIMESTAMP   |                                                          |
| target_fingerprint | TEXT    | conversation content hash when labeled (v7); a change triggers re-labeling |

Primary key `(pack, target_id, question)`.

### `label_runs`
One row per labeling run: pack, pack version, backend, model, start/finish
time, targets labeled, failures, input tokens used, and (v7) the
`redaction_version` of the policy that redacted its requests.

### `message_embeddings`
Retained for compatibility. Go does not generate or migrate embeddings.

## Git evidence (v10)

What transcripts record about git, derived during projection. See
[ADR 0012](https://github.com/brandonbosch/chatstrata/blob/main/docs/adr/0012-git-and-check-outcomes.md).
These rows are **candidates, not confirmed commits**: no repository is read, and
a hash printed by a commit command can name an older commit or not be a commit
at all.

### `git_evidence`

| column          | type        | notes                                                         |
|-----------------|-------------|---------------------------------------------------------------|
| id              | TEXT PK     | deterministic                                                 |
| conversation_id | TEXT        | -> conversations.id                                           |
| block_id        | TEXT        | -> content_blocks.id of the tool call that ran `git commit`   |
| kind            | TEXT        | `commit`                                                      |
| basis           | TEXT        | how it was found, below                                       |
| commit_sha      | TEXT        | as printed, possibly abbreviated; NULL for `commit_command`   |
| branch          | TEXT        | from the banner; NULL when unknown or detached                |
| observed_at     | TIMESTAMP   | time of the tool call                                         |

| basis            | meaning                                                         |
|------------------|-----------------------------------------------------------------|
| `commit_command` | one per `git commit` call, whether or not it printed a hash      |
| `commit_banner`  | git's own `[branch hash]` line in that call's output             |
| `command_output` | any other hash that call printed                                |

`repo`, `pr_number` and `pr_action`, and the `check_runs` table, exist but are
not filled in yet. A forked session repeats its parent's rows, so count distinct
hashes across sessions.

### `evidence_state`
`conversation_id` and the `extractor_version` that examined it. A conversation
with a row here and none in `git_evidence` was examined and had no commits.
`chatstrata doctor` counts conversations that are missing or outdated;
`chatstrata rebuild` fills them in.

## Observation-log projection tables (v5, v6 redaction flag)

- `observations`: source/scope/locator, device sequence, kind and byte range,
  content hash, path/project hints, legacy flag, redacted flag, and
  segment/position provenance. `redacted` marks content rewritten by
  `redact purge --hard`; the collector re-applies the policy to future source
  bytes for those conversations.
- `indexed_segments`: segments already indexed; rebuild derives this again.
- `pending_projections` (v11): conversations with indexed observations that
  aren't fully projected yet, normally empty between runs. `chatstrata doctor`
  reports any that remain.
- `collector_state`: this device's last logged length, hash, mtime, and source
  version token (nullable, ADR 0010), and tail state (nullable, ADR 0013) per source/scope/locator. A rebuild can
  reconstruct content without this cache.
- `divergences`: fork and branch message IDs plus device provenance when
  observations disagree.
- `redaction_runs`: one row per append-only redaction run, with its version and
  record count.
- `redactions`: target kind/id, the input text hash, and payload-free spans.
  The `chatstrata-go.redactions/` sidecar is the source of truth; these rows
  let SQL audit the overlay and are replayed by `rebuild`.
- `tool_calls` is a view over `content_blocks` of type `tool_use`, joining
  message and conversation information for analysis.

The observation log is the source of truth. Do not edit the database
as a way to change archived content: `rebuild` will overwrite those edits.
Redactions are the exception because their append-only sidecar is replayed
after every rebuild and re-ingest.

## Design principles

1. **Source-agnostic.** Adding a source should not require schema changes.
2. **Preserve the raw.** Normalization is lossy; raw is durable.
3. **Idempotent ingest.** Re-running an ingest is safe.
4. **Timestamps are UTC.** Adapters normalize on parse.
5. **Versioned.** Schema changes are ADRs with migrations.
