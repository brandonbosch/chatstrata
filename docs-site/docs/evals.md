# Evals from your history

Public benchmarks test someone else's work. Your archive holds yours: real
tasks, the prompts that started them, the corrections you had to make and the
tool calls that went wrong. This guide turns that history into eval cases and
training data with three [labeling](labeling.md) packs and some SQL.

## 1. Label

```sh
chatstrata label run --all --dry-run          # see counts and cost first
chatstrata label run --all --max-cost-usd 5.00 --yes
```

`--all` runs the packs in dependency order:

1. `session-triage` screens out pings, subagent spawns and harness replays, and
   scores whether each real session finished and could be checked by a test.
2. `user-turn-boundaries` reads your messages in those sessions. It separates
   the prompts you typed from text the harness injected, and marks which ones
   start a task, which correct the agent, and how self-contained each is.
3. `benchmark-candidacy` scores sessions that look like real, verifiable,
   non-trivial work, and that carry no apparent secrets, as eval tasks.
4. `tool-failures` classifies every tool call in real sessions.

Run the expensive part on a slice first, such as `--project` or `--since`,
then widen it. Re-runs only label what's new.

## 2. Find the candidates

Each `benchmark-candidacy` question is a separate row, so pivot them into one
row per session. `good_eval_candidate` and `model_difficulty_estimate` are
scores from 0 (poor or easy) to 3 (excellent or hard). The risk questions are
probabilities.

```sql
WITH bc AS (
  SELECT target_id,
         max(value)  FILTER (WHERE question = 'good_eval_candidate')       AS quality,
         max(value)  FILTER (WHERE question = 'model_difficulty_estimate') AS difficulty,
         max(value)  FILTER (WHERE question = 'clean_start_likely')        AS clean_start,
         max(value)  FILTER (WHERE question = 'external_dependency_risk')  AS external_risk,
         max(value)  FILTER (WHERE question = 'prompt_leakage_risk')       AS leakage,
         max(choice) FILTER (WHERE question = 'task_archetype')            AS archetype
  FROM labels
  WHERE pack = 'benchmark-candidacy'
  GROUP BY target_id
)
SELECT c.id, c.project, c.title, bc.archetype,
       round(bc.quality, 1) AS quality, round(bc.difficulty, 1) AS difficulty
FROM bc JOIN conversations c ON c.id = bc.target_id
WHERE bc.quality >= 2 AND bc.clean_start > 0.6
  AND bc.external_risk < 0.5 AND bc.leakage < 0.5
ORDER BY bc.quality DESC, bc.difficulty DESC
LIMIT 50
```

`task_archetype` sorts candidates into `reproducible_bug`,
`new_behavior_feature`, `api_or_schema_refactor`, `concurrency_or_state_bug`,
`build_or_tooling_fix`, `perf_optimization`, `test_or_harness_work` and
`cli_or_ops_workflow`. Group by it to build a suite that isn't all one kind of
task.

## 3. Pull the prompt

An eval case needs the instruction that started the work. For one candidate,
this finds the turns you wrote yourself that define a new task and would make
sense to an agent on their own:

```sql
SELECT m.conversation_id, m.sequence_index,
       string_agg(cb.text, chr(10) ORDER BY cb.block_index) AS prompt
FROM labels r
JOIN labels h ON h.target_id = r.target_id
 AND h.pack = 'user-turn-boundaries' AND h.question = 'is_human_authored'
JOIN labels s ON s.target_id = r.target_id
 AND s.pack = 'user-turn-boundaries' AND s.question = 'spec_self_contained'
JOIN messages m ON m.id = r.target_id
JOIN content_blocks cb ON cb.message_id = m.id AND cb.type = 'text'
WHERE r.pack = 'user-turn-boundaries' AND r.question = 'turn_role'
  AND r.choice = 'new_task_spec'
  AND h.value > 0.65 AND s.value >= 2
  AND m.conversation_id = 'CONVERSATION_ID'
GROUP BY m.conversation_id, m.sequence_index
ORDER BY m.sequence_index
```

The rest of the session is the reference: what the agent changed, which tests
it ran (`tool_calls`), and whether you accepted it (`ended_successfully` in
`session-triage`). `conversations.project` and the session's dates tell you
which commit to check out for a clean start.

## 4. Mine the rest

**Corrections.** Every time you told an agent it was wrong is a labeled
example of what you wanted instead:

```sql
SELECT m.conversation_id, m.sequence_index,
       round(sev.value, 1) AS severity,
       left(string_agg(cb.text, chr(10) ORDER BY cb.block_index), 400) AS correction
FROM labels r
JOIN labels sev ON sev.target_id = r.target_id
 AND sev.pack = 'user-turn-boundaries' AND sev.question = 'correction_severity'
JOIN messages m ON m.id = r.target_id
JOIN content_blocks cb ON cb.message_id = m.id AND cb.type = 'text'
WHERE r.pack = 'user-turn-boundaries' AND r.question = 'turn_role'
  AND r.choice = 'correction_steer' AND sev.value >= 2
GROUP BY ALL
ORDER BY severity DESC
LIMIT 100
```

Pair each correction with the last assistant message before it in the same
conversation to get a rejected answer and the feedback that fixed it.

**Tool failures.** Find the failures the agent caused itself, and how often it
recovered:

```sql
SELECT cb.tool_name, f.choice AS failure_mode, count(*) AS calls,
       round(avg(rec.value), 2) AS recovered
FROM labels f
JOIN labels a ON a.target_id = f.target_id
 AND a.pack = 'tool-failures' AND a.question = 'agent_caused'
JOIN labels rec ON rec.target_id = f.target_id
 AND rec.pack = 'tool-failures' AND rec.question = 'recovery_succeeded'
JOIN content_blocks cb ON cb.id = f.target_id
WHERE f.pack = 'tool-failures' AND f.question = 'failure_mode'
  AND f.choice <> 'succeeded' AND a.value > 0.65
GROUP BY ALL
ORDER BY calls DESC
```

Failure modes are `match_failed`, `file_not_found`, `invalid_arguments`,
`command_failed`, `sandbox_blocked`, `user_rejected`, `timeout` and
`other_error`. A harness or skill can target the most common ones.

## 5. Export

```sh
chatstrata query --json "$(cat candidates.sql)" > candidates.json
```

`query` is read-only. By default it returns 500 rows, 4000 characters per cell
and 100 KB per call, and says when it cut something; see
[limits](querying.md#limits-and-truncation). Page through larger sets with
`LIMIT`/`OFFSET`. An agent connected over [MCP](mcp.md) can do all of this for you:

> Read the schema. Find benchmark-candidacy sessions with quality ≥ 2, then for
> the top 20 pull the self-contained task prompt and summarise what a passing
> solution has to do.

## Before you share a dataset

Labels guide you, but they don't check for you.

- `benchmark-candidacy` already skips sessions that `session-triage` flagged
  with `sensitive_or_secrets_risk`, but the flag is a model's judgment, not a
  scan.
- Run `chatstrata redact scan` and then `redact apply` so the text you export
  is redacted. Exports come from the archive as it is now. See
  [Redaction](redaction.md).
- Read what you publish. Your prompts mention your projects, your colleagues
  and your mistakes.
