# Labeling with Jev

`chatstrata label` asks a decision model, TypeSafe's Jev, typed questions
about your history: was this session real work, did it finish, which tool calls
failed and whose fault was it. Each answer lands as a row in the `labels` table,
next to the conversations, messages and tool calls it describes. An agent can
then select and join on those rows with SQL.

Labeling is the one feature that sends text off your machine. Every request
passes the local [redaction gate](redaction.md#the-egress-gate) first, and
nothing is sent until you confirm or pass `--yes`.

## Try a pack without sending anything

```sh
chatstrata label packs
chatstrata label run session-triage --dry-run --show-state --limit 10
```

`label packs` lists each pack, what it labels, its questions and its
dependencies. A dry run needs no API key and makes no network request. It
prints how many targets would be labeled, what the redaction gate found
(rule IDs and counts, never the matched text), an estimated input-token count
and cost, and with `--show-state` the first redacted request exactly as it
would be sent.

## Run it

Create a key at [console.typesafe.ai](https://console.typesafe.ai/keys) and
export it in the shell that runs `label`:

```sh
export TYPESAFE_API_KEY=...
chatstrata label run session-triage --max-cost-usd 2.00
```

The run shows the target count and model, then asks before sending. With
`--max-cost-usd`, it stops before starting if the estimate is over the cap, and
stops partway if the actual cost passes it. `--yes` skips the prompt for
scripts.

Narrow a run before you widen it:

```sh
# a cheap calibration run on one source
chatstrata label run tool-failures --source claude_code --limit 500 --max-cost-usd 0.10 --yes

# one project, recent sessions only
chatstrata label run session-triage --project chatstrata --since 2026-11-01

# every pack, in dependency order
chatstrata label run --all --max-cost-usd 5.00 --yes
```

| Flag | Effect |
|---|---|
| `--limit N` | Label at most N targets per pack |
| `--source`, `--tool` | Only one source, or (for tool-call packs) one tool |
| `--project`, `--exclude-project` | Comma-separated exact project names to allow or deny |
| `--since`, `--until` | Date bounds, `YYYY-MM-DD` or RFC 3339 |
| `--min-age 30m` | Skip conversations still being written to (default 30m; `0` disables) |
| `--force` | Re-label targets that are already current |
| `--concurrency 8` | Parallel requests |
| `--model` | Pin a Jev version (default `jev-1.14.0`) |

## Built-in packs

| Pack | Labels | Depends on | Questions |
|---|---|---|---|
| `session-triage` | conversations | | `is_real_work_session`, `primary_activity`, `primary_domain`, `ended_successfully`, `scope_complexity`, `verifiable_outcome`, `multi_task_session`, `sensitive_or_secrets_risk` |
| `user-turn-boundaries` | your messages | `session-triage` | `is_human_authored`, `turn_role`, `spec_self_contained`, `states_acceptance_criteria`, `correction_severity`, `frustration` |
| `benchmark-candidacy` | conversations | `session-triage`, `user-turn-boundaries` | `good_eval_candidate`, `task_archetype`, `model_difficulty_estimate`, `clean_start_likely`, `external_dependency_risk`, `prompt_leakage_risk` |
| `tool-failures` | tool calls | `session-triage` | `failure_mode`, `agent_caused`, `stale_view`, `recovery_succeeded` |

`session-triage` is the first screen. The packs after it only label sessions
it judged to be real work, so run it first, or use `--all`.
`user-turn-boundaries` separates the prompts you typed from text a harness
injected. `tool-failures` tells a sandbox block from a rejection by you, and an
agent's own mistake from a broken environment.

## Read the answers

Each answer is one row per target and question:

| Column | Meaning |
|---|---|
| `pack`, `question` | Which pack asked which question |
| `target_kind`, `target_id` | `conversation` → `conversations.id`, `message` → `messages.id`, `tool_call` → `content_blocks.id` |
| `answer_type` | `noul` (yes/no), `choice` or `score` |
| `value` | For `noul`, the probability of yes. For `score`, the expected level, from 0 to the last criterion (0–3 in the built-in packs) |
| `choice`, `confidence` | For `choice`, the chosen option and its probability |
| `probabilities` | The full distribution for `choice` and `score` |

```sql
-- what kind of work do my real sessions do?
SELECT a.choice AS activity, count(*) AS sessions
FROM labels a
JOIN labels r ON r.target_id = a.target_id
 AND r.pack = 'session-triage' AND r.question = 'is_real_work_session'
WHERE a.pack = 'session-triage' AND a.question = 'primary_activity'
  AND r.value > 0.65
GROUP BY 1 ORDER BY 2 DESC;
```

For quick tallies there is a built-in summary:

```sh
chatstrata label summary session-triage --by project
chatstrata label summary tool-failures --by tool --min-confidence 0.6
```

`--by` accepts `source`, `project`, `month` and `quarter`, plus `tool` and
`model` for tool-call packs. [Evals from your history](evals.md) goes further
and shows how to combine packs.

## Re-runs and storage

Completed runs are written to `chatstrata-go.labels/` beside the archive, as
compressed append-only files, and then loaded into `labels` and `label_runs`.
`chatstrata rebuild` replays them, so a rebuild never loses labels you paid
for.

Re-runs are incremental. A message or tool call is skipped once it has a label
for the current pack version. A conversation is re-labeled only if new turns
have arrived since its last label. Editing a pack's questions or state changes
its version, so its targets are labeled again.

```sh
chatstrata label runs                         # recorded runs, tokens, failures
chatstrata label clear session-triage --yes   # remove a pack's labels everywhere
```

`label clear` takes `--version` or `--run` to remove only one experiment.

## Write your own pack

A pack is one TOML file. Put it in `~/.config/chatstrata/packs/` (or
`$CHATSTRATA_PACKS_DIR`) and it appears in `label packs`. A file with a
built-in pack's name replaces that pack. The built-ins in
[`internal/label/packs/`](https://github.com/brandonbosch/chatstrata/tree/main/internal/label/packs)
are working examples.

```toml
name = "docs-requests"
description = "Did I ask the agent to write documentation?"
target_kind = "conversation"          # conversation, message or tool_call
state_version = 1
depends_on = ["session-triage"]       # optional

# Must return target_id, source_id and created_at. A `project` column enables
# --project filters; a target_fingerprint column enables re-labeling on change.
# This is SQLite SQL, run as written: query's translations don't apply.
target_sql = """
SELECT c.id AS target_id, c.source_id, c.started_at AS created_at, c.project, c.title,
       c.content_hash AS target_fingerprint
FROM conversations c
"""

# What Jev sees: each field reads a column, optionally clipped.
[state]
project = { column = "project", default = "(none)" }
title = { column = "title", clip = 300 }

[questions.asks_for_docs]
type = "noul"
instructions = "Did the user ask for documentation to be written or edited?"

[questions.asks_for_docs.criteria]
true = "The user asked for docs, a README, a guide or other prose."
false = "No documentation was requested."
```

Questions come in three types. A `noul` question gets `true`/`false` criteria.
A `choice` question gets a table of options, each with a description. A `score`
question gets an ordered list, lowest first. Every state field passes the
redaction gate before it is sent.
