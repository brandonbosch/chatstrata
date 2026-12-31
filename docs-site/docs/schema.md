# Schema

**Schema version:** 10

chatstrata stores conversations in a normalized form designed to be source-agnostic.
The same tables hold Claude Code sessions, Codex CLI sessions, and claude.ai
exports. ChatGPT web exports are not currently supported.

## Versioning

`meta.schema_version` records the current version. Schema changes require:
1. An ADR in `docs/adr/` explaining the change.
2. A migration script.
3. A version bump.

Adapters implement `model.Source`; migrations are embedded from `internal/store/migrations/`. Existing table and column names remain compatible with saved SQL.

## Tables

### `sources`
One row per ingested source.

| column          | type          | notes                                          |
|-----------------|---------------|------------------------------------------------|
| id              | VARCHAR PK    | stable adapter name (e.g. `claude_code`)       |
| name            | VARCHAR       | display name                                   |
| adapter_version | VARCHAR       | version of the adapter that ingested data      |
| first_seen      | TIMESTAMPTZ   |                                                |
| last_ingested   | TIMESTAMPTZ   |                                                |
| config          | JSON          | snapshot of adapter config used                |

### `conversations`
One row per conversation/session/thread.

| column            | type        | notes                                                       |
|-------------------|-------------|-------------------------------------------------------------|
| id                | VARCHAR PK  | deterministic chatstrata ID                                 |
| source_id         | VARCHAR FK  | -> sources.id                                               |
| source_native_id  | VARCHAR     | source conversation identifier                              |
| title             | VARCHAR     | summary or fallback to first user turn                      |
| project           | VARCHAR     | cwd / workspace / project, if applicable                    |
| started_at        | TIMESTAMPTZ |                                                             |
| ended_at          | TIMESTAMPTZ |                                                             |
| message_count     | INTEGER     |                                                             |
| content_hash      | VARCHAR     | sha256 of concatenated content, for dedup                   |
| raw_path          | VARCHAR     | where the source data lives on disk                         |
| metadata          | JSON        | source-specific extras                                      |
| ingested_at       | TIMESTAMPTZ |                                                             |

`UNIQUE (source_id, source_native_id)` enforces idempotency.

### `messages`
One row per turn.

| column                 | type        | notes                                                |
|------------------------|-------------|------------------------------------------------------|
| id                     | VARCHAR PK  | deterministic chatstrata ID                           |
| conversation_id        | VARCHAR FK  |                                                      |
| source_native_id       | VARCHAR     | source-assigned id (uuid for Claude Code)            |
| parent_message_id      | VARCHAR     | for tree-shaped histories (ChatGPT branches)         |
| role                   | VARCHAR     | user / assistant / system / tool                     |
| model                  | VARCHAR     | model name when present                              |
| created_at             | TIMESTAMPTZ |                                                      |
| sequence_index         | INTEGER     | order within the conversation                        |
| metadata               | JSON        |                                                      |

### `content_blocks`
One row per content unit inside a message. This is where the data lives.

| column         | type    | notes                                                                  |
|----------------|---------|------------------------------------------------------------------------|
| id             | VARCHAR PK |                                                                     |
| message_id     | VARCHAR |                                                                        |
| block_index    | INTEGER | order within message                                                   |
| type           | VARCHAR | text / tool_use / tool_result / thinking / image / attachment          |
| text           | TEXT    | populated for text and thinking                                        |
| tool_name      | VARCHAR | for tool_use                                                           |
| tool_use_id    | VARCHAR | ties tool_use to its tool_result                                       |
| payload        | JSON    | type-specific structured data (tool input, image source, etc.)         |

### `tool_calls` (view)
Convenience view exposing every `tool_use` block as a row with its conversation
and project context. Use this for "every bash command I ran via Claude Code" queries.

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
| pack           | VARCHAR     | question pack name (e.g. `tool-failures`)                |
| target_kind    | VARCHAR     | `conversation` / `message` / `tool_call`                 |
| target_id      | VARCHAR     | `conversations.id`, `messages.id` or `content_blocks.id` |
| question       | VARCHAR     | question id within the pack                              |
| answer_type    | VARCHAR     | `noul` / `choice` / `score`                              |
| value          | DOUBLE      | noul probability, or score expectation (0 = first criterion) |
| choice         | VARCHAR     | chosen option for choice answers                         |
| confidence     | DOUBLE      | choice/score confidence; NULL for noul                   |
| probabilities  | JSON        | full distribution for choice/score                       |
| pack_version   | VARCHAR     | hash of the pack's questions; stale labels are re-run    |
| model          | VARCHAR     | versioned model id that answered                        |
| run_id         | VARCHAR     | -> label_runs.id                                         |
| created_at     | TIMESTAMPTZ |                                                          |
| target_fingerprint | VARCHAR | conversation content hash when labeled (v7); a change triggers re-labeling |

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
| id              | VARCHAR PK  | deterministic                                                 |
| conversation_id | VARCHAR     | -> conversations.id                                           |
| block_id        | VARCHAR     | -> content_blocks.id of the tool call that ran `git commit`   |
| kind            | VARCHAR     | `commit`                                                      |
| basis           | VARCHAR     | how it was found, below                                       |
| commit_sha      | VARCHAR     | as printed, possibly abbreviated; NULL for `commit_command`   |
| branch          | VARCHAR     | from the banner; NULL when unknown or detached                |
| observed_at     | TIMESTAMPTZ | time of the tool call                                         |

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
- `collector_state`: this device's last logged length, hash, and mtime per
  source/scope/locator. A rebuild can reconstruct content without this cache.
- `divergences`: fork and branch message IDs plus device provenance when
  observations disagree.
- `redaction_runs`: one row per append-only redaction run, with its version and
  record count.
- `redactions`: target kind/id, the input text hash, and payload-free spans.
  The `chatstrata-go.redactions/` sidecar is the source of truth; these rows
  let SQL audit the overlay and are replayed by `rebuild`.
- `tool_calls` is a view over `content_blocks` of type `tool_use`, joining
  message and conversation information for analysis.

The observation log is the source of truth. Do not edit the DuckDB projection
as a way to change archived content: `rebuild` will overwrite those edits.
Redactions are the exception because their append-only sidecar is replayed
after every rebuild and re-ingest.

## Design principles

1. **Source-agnostic.** Adding a source should not require schema changes.
2. **Preserve the raw.** Normalization is lossy; raw is durable.
3. **Idempotent ingest.** Re-running an ingest is safe.
4. **Timestamps are UTC.** Adapters normalize on parse.
5. **Versioned.** Schema changes are ADRs with migrations.
