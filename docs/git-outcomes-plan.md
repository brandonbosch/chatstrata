# Git and check outcomes: migration plan

Implements [ADR 0012](adr/0012-git-and-check-outcomes.md). Status: accepted;
step 1 is built. The matching rules were corrected twice, after reviews of 50
sessions each. Step 4 tests the final version on new sessions.

Each step is one PR to `main` and leaves the archive usable. Steps 1 to 3 need
no git access. Step 4 is where evidence meets real clones.

| Step | Delivers | Schema | Depends on |
|---|---|---|---|
| 1 | Evidence tables and commit extraction | 0010 | ADR accepted |
| 2 | Harness git fields from adapters | none | 1 |
| 3 | Check results | none | 1 |
| 4 | `outcomes verify`, sidecar, replay | 0011 | 1, 2 |
| 5 | Agent-facing view, docs, label calibration | 0012 | 3, 4 |

## Schema

### Migration 0010: `0010_session_evidence.sql`

```sql
CREATE TABLE IF NOT EXISTS evidence_state (
    conversation_id VARCHAR PRIMARY KEY,
    extractor_version VARCHAR NOT NULL
);

CREATE TABLE IF NOT EXISTS git_evidence (
    id VARCHAR PRIMARY KEY,           -- deterministic
    conversation_id VARCHAR NOT NULL,
    block_id VARCHAR,                 -- content_blocks.id of the tool_use; NULL for session-level fields
    kind VARCHAR NOT NULL,            -- start | commit | push | pull_request
    basis VARCHAR NOT NULL,           -- harness_field | commit_banner | command_output | commit_command
    commit_sha VARCHAR,               -- as recorded, possibly abbreviated; NULL for commit_command
    branch VARCHAR,
    repo VARCHAR,                     -- normalized host/owner/name
    pr_number INTEGER,
    pr_action VARCHAR,                -- created | merged | edited | ...
    observed_at TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS check_runs (
    call_id VARCHAR PRIMARY KEY,      -- content_blocks.id of the tool_use
    conversation_id VARCHAR NOT NULL,
    result_id VARCHAR,                -- content_blocks.id of the tool_result
    runner VARCHAR NOT NULL,          -- go_test | pytest | cargo_test | ...
    status VARCHAR NOT NULL,          -- passed | failed | unknown
    basis VARCHAR,                    -- runner_summary | exit_status; NULL when unknown
    exit_code INTEGER,
    exit_masked BOOLEAN NOT NULL,     -- the exit status may be another command's
    tests_passed INTEGER,
    tests_failed INTEGER,
    observed_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_git_evidence_conversation ON git_evidence(conversation_id);
CREATE INDEX IF NOT EXISTS idx_check_runs_conversation ON check_runs(conversation_id);
```

`check_runs` is created in step 1 and stays empty until step 3, so both steps
share one migration. Neither table has a foreign key: an update deletes and
rewrites messages, and evidence is replaced as a whole per conversation.

### Migration 0011: `0011_git_outcomes.sql`

```sql
CREATE TABLE IF NOT EXISTS outcome_runs (
    id VARCHAR PRIMARY KEY,
    verifier_version VARCHAR NOT NULL,
    started_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,
    repos INTEGER NOT NULL DEFAULT 0,
    conversations INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS session_repos (
    conversation_id VARCHAR NOT NULL,
    repo_id VARCHAR NOT NULL,         -- normalized origin, or root:<sha>
    link_status VARCHAR NOT NULL,     -- linked | ambiguous
    base_sha VARCHAR,                 -- full hash; NULL when unknown
    base_basis VARCHAR,               -- logged | first_commit_parent
    base_unknown_reason VARCHAR,      -- no_commit | root | merge | after_start
    default_branch VARCHAR,
    default_sha VARCHAR,              -- tip the results were checked against
    run_id VARCHAR NOT NULL,
    PRIMARY KEY (conversation_id, repo_id)
);

CREATE TABLE IF NOT EXISTS commit_outcomes (
    conversation_id VARCHAR NOT NULL,
    repo_id VARCHAR NOT NULL,
    commit_sha VARCHAR NOT NULL,      -- full hash
    basis VARCHAR NOT NULL,           -- harness_field | commit_banner | command_output | message_match
    made_in_session BOOLEAN NOT NULL,
    committed_at TIMESTAMPTZ,
    landed VARCHAR NOT NULL,          -- ancestor | patch_equivalent | pull_request | not_found
    landed_sha VARCHAR,               -- commit on the default branch
    reverted_by VARCHAR,
    run_id VARCHAR NOT NULL,
    PRIMARY KEY (conversation_id, repo_id, commit_sha)
);
```

### Migration 0012: `0012_session_outcomes_view.sql`

```sql
CREATE VIEW IF NOT EXISTS session_outcomes AS
WITH commits AS (
    SELECT conversation_id, repo_id,
           count(*) FILTER (WHERE made_in_session) AS commits_made,
           count(*) FILTER (WHERE made_in_session AND landed <> 'not_found') AS commits_landed,
           count(*) FILTER (WHERE made_in_session AND reverted_by IS NOT NULL) AS commits_reverted
    FROM commit_outcomes
    GROUP BY conversation_id, repo_id
),
last_check AS (
    SELECT conversation_id,
           arg_max(status, observed_at) AS last_check_status,
           max(observed_at) AS last_check_at
    FROM check_runs
    GROUP BY conversation_id
)
SELECT r.conversation_id, r.repo_id, r.link_status, r.base_sha, r.base_basis,
       coalesce(c.commits_made, 0) AS commits_made,
       coalesce(c.commits_landed, 0) AS commits_landed,
       coalesce(c.commits_reverted, 0) AS commits_reverted,
       k.last_check_status, k.last_check_at
FROM session_repos r
LEFT JOIN commits c USING (conversation_id, repo_id)
LEFT JOIN last_check k USING (conversation_id);
```

`last_check_status` belongs to the session, not the repository: a check run
doesn't say which repository it tested. The docs must say so.

## Steps

### 1. Evidence tables and commit extraction

- Add migration 0010 and `internal/evidence`, which takes a
  `*model.Conversation` and returns rows. It may import only `internal/model`.
- Extract `commit_banner` and `command_output` evidence from tool results whose
  call ran `git commit`. Accept any 7 to 40 hexadecimal characters, including
  all digits; step 4 discards the ones that aren't commits.
- Record a `commit_command` row, without a hash, for every `git commit` call.
  Step 4 needs it to find quiet commits. `block_id` points to the call, so the
  message is not copied.
- Add `Store.ReplaceEvidence` in a new file. `internal/store/ingest.go` is
  already over the 400-line ceiling at its baseline of 414.
- Call it from `Projector.Project` after `Ingest` for every outcome, including
  `Unchanged`. Delete evidence in both conversation removal paths.
- Skip tools that write files (`write`, `edit`, `apply_patch` and similar):
  their text can mention `git commit` without running it.
- Record the extractor version; add the missing and outdated count to `doctor`.
- Add the imports to `internal/guard/imports.json`.

**Done when:** `content_hash` is byte-identical for every golden case; running
projection twice gives the same rows; a tombstone removes them; a grown
conversation has no leftovers; a rebuild equals incremental projection; an
all-digit hash and a quiet commit both produce a row.

### 2. Harness git fields

- Add `GitFacts` to `model.Conversation`.
- Claude Code: `gitBranch`, `pr-link`, `toolUseResult.gitOperation`. Branch can
  change within a session (70 of 204 transcripts have more than one), so record
  each change. Ignore `attachment.commit`, with a test that says why.
- Codex: `session_meta.payload.git` as `start` evidence.
- Combine facts across versions in `merge`, which currently copies only the
  primary's fields. `internal/project/project.go` has 376 lines, so put this in
  a new file.
- Normalize repository URLs in one function: strip credentials, query,
  fragment and `.git`; map SSH and HTTPS forms to the same value.

**Done when:** golden cases cover both sources and legacy `raw_events` import;
two divergent versions contribute facts from both; a URL containing a token
never reaches the table.

### 3. Check results

- Recognize `go test`, `pytest`, `cargo test`, `cargo nextest`, `npm`/`pnpm`/
  `yarn`/`bun` test, `vitest`, `jest`, and a script named `check.sh`.
- Split commands well enough to tell a check that ran from one that is quoted,
  in a heredoc, or in a commit message. When unsure, record `exit_masked` and
  don't guess.
- Apply the ADR's order: summary, then unmasked exit status, then `unknown`.
- Treat a missing error flag per source. Oh My Pi writes `isError` only when
  true, and Hermes Agent writes nothing.

**Done when:** a table test covers pass, fail, piped, `pipefail`, `;` and `&&`
chains, truncated output and disagreement, per source. Then hand-review 100
real results, stratified by source and status. Go ahead only if at most 2 of
the reviewed `passed` or `failed` rows are wrong; otherwise narrow the parser.
Record counts in the PR, never transcript text.

### 4. Verification

- Add migration 0011 and `internal/outcomes`: git runner, matching, sidecar,
  replay. Follow `internal/label/log.go` for the file format.
- Add `chatstrata outcomes verify --repos DIR`, with `--project`, `--since` and
  `--dry-run`, plus `outcomes runs` and `outcomes clear --yes`.
- Match by hash, then by message, as the ADR orders them, with a window of 10
  seconds before to 15 minutes after the call. Apply the window to every basis,
  including banners and harness fields. Skip stash entries.
- Choose the session's earliest own commit by committer time, not by the order
  of calls: ordering by call picked a wrong base for one reviewed session.
  Leave the base unknown, with a reason, when its parent was committed after the
  session started.
- Scan each repository once. Linked worktrees share a git directory: 106 clones
  were 91 repositories. Read reflog files directly, because `git log --reflog`
  took over a minute on one clone.
- Look hashes up in one `git cat-file --batch-check` per clone, and read the
  default branch once with `git rev-list`. A prototype that started a process
  per hash passed two minutes; the batched one checked 1,823 hashes against 106
  clones in about 30 seconds.
- Replay the sidecar in `CatchUp` and `rebuild` after labels.

**Done when:** tests build throwaway repositories covering a direct commit,
rebase, squash with a PR number, merge commit, revert, amended commit that no
longer exists, a forked session that replays its parent's commits with new
timestamps, a quiet commit, an all-digit hash, a stash, a base made by a
merge during the session, two clones of one repository, a fork, a shallow clone
and a missing one. A partial clone with an unreachable remote finishes without a
network attempt. The clone's files are unchanged afterwards. `rebuild`
reproduces the tables. Collection can take the DuckDB lock while git runs.

Two reviews of a prototype have set the baseline:

| Measure | First rules, 50 sessions | Corrected rules, 50 new sessions | After the banner fix, same 50 |
|---|---|---|---|
| Linked commits that are the session's | 122 of 122 | 164 of 169 | 164 of 164 |
| Correct bases | 39 of 45 | 41 of 43 | 41 of 41 |
| Sessions with commits that are linked | 438 of 572 | 498 of 572 | 485 of 572 |

The last column was measured on the sessions that exposed the error, so it is
not an independent result. The second review's session IDs are saved outside the
repository, in `~/.local/share/chatstrata-reviews/adr-0012-sample-2.txt`.

Before merging, run the real command on the same archive:

- It must reproduce the last column on the saved sessions, or explain each
  difference.
  Expect some: step 1 also finds commits the prototype missed, made with inline
  settings (`git -c user.name=... commit`) or in scripts stored with escaped
  line breaks.
- Review 50 more sessions, excluding the saved ones. Include at least 25
  `commit_banner` commits from Codex, the only basis that has failed. Commits
  and bases must each be at least 95% correct. If a basis is lower, keep its
  evidence but stop counting it as `made_in_session`.
- Check commit times and other sessions' claims, not only messages. A replayed
  command carries the right message in the wrong session.

### 5. View, docs and calibration

- Add migration 0012. Update `docs/schema.md`, the MCP tool description in
  `internal/cli/mcp.go`, and `docs-site/docs/evals.md`, which now tells readers
  to infer the commit from the project and dates.
- Document that counts across sessions need distinct `(repo_id, commit_sha)`,
  because forked Claude Code sessions repeat their parent's commits.
- Label a sample, then compare `ended_successfully` with `commits_landed > 0`,
  and `clean_start_likely` with a known base. Report the Brier score beside the
  score from always guessing the base rate, as `experiments/jev_error_triage`
  does. A label that doesn't beat it shouldn't be used as a filter.

**Done when:** one documented SQL query returns sessions with a known base, a
landed commit that wasn't reverted, and a passing last check.

## Upgrade and rollback

1. Install the new binary and restart the daemon. Opening the archive for
   writing applies the migration; new and changed conversations get evidence.
2. Stop the daemon, run `chatstrata rebuild`, start it again. This fills in
   history. `rebuild` leaves the old archive untouched if it fails.
3. From step 4 on, run `chatstrata outcomes verify --repos ~/git --dry-run`,
   then without `--dry-run`.

The migrations only add tables and a view, so an older binary can still query
the archive. An older binary that writes won't maintain evidence, so rebuild
after going back and forward again. To remove the feature's data, delete
`chatstrata-go.outcomes/` and rebuild.

## Not in this plan

- Exporting `workeval` tasks or training pairs. The export needs a known base
  and a trustworthy check result, so design it after step 4's precision review.
- Dirty working trees at the start of a session. `workeval` asks for this
  state, so its exporter must leave it unresolved.
- Recovering tool output that Oh My Pi replaced with a placeholder (13 of its
  510 sessions with tool results). Message matching covers the commits; test
  output is lost to the projection.
- GitHub API lookups, syncing the sidecar, and scheduled verification.

## Questions to settle in review

1. Is a full `rebuild` acceptable for backfill, or is a separate command that
   only fills in evidence worth its extra code path?
2. Is `--repos DIR` on each run enough, or should the clone locations be saved
   in config?
