# ADR 0012: Record git and check outcomes separately from model judgments

**Status:** Accepted
**Date:** 2026-12-27
**Extends:** [0004](0004-classifier-labels.md), [0005](0005-sync-device-logs.md), [0007](0007-go-classifier-labels.md), [0008](0008-local-redaction-boundary.md)

## Context

The label packs find sessions that look like good eval or training data, but
they judge only the transcript. `ended_successfully` and `clean_start_likely`
are a classifier's opinion. An eval task needs a base commit that exists and a
check that ran; training data needs a better success signal than an assistant
saying it finished.

Much of that evidence is already collected but not queryable. Measured on one
live archive (3,011 conversations) and the local clones on one machine, in
December 2026:

**Commits**

- 572 sessions ran a `git commit` command and have its result. In 426 (74%),
  the output contains a hash that resolves in a local clone to a commit whose
  committer time is within 2 minutes before to 15 minutes after the call. In
  304, such a commit is on the clone's default branch. This shows the hashes
  are usable, not that each session made each commit: output of `git log` also
  names other people's and other sessions' commits.
- Git's `[branch abc1234]` banner alone is not enough. It appears in 16 of 779
  Claude Code commit results, because 755 of those commands commit quietly.
- 1,118 of the 1,397 resolved hashes exist in more than one local clone, so a
  hash does not identify a repository path.

**First review: 50 sessions**

A first version of the matching rules linked 438 of the 572 sessions. Fifty of
those, drawn at random, were compared with the local clones. Matches were judged
on evidence the rules did not use: the commit's subject appearing in the
command (109 of 122 commits), or reading the command and output (13).

| Result | Correct | 95% interval |
|---|---|---|
| Sessions whose linked commits were all their own | 50 of 50 | 93-100% |
| Linked commits | 122 of 122 | 97-100%, optimistic: commits cluster by session |
| Base commits containing none of the session's work | 39 of 45 | 74-94% |

The other five sessions had no single base: four began a repository and one
began with a merge. The six wrong bases came from two causes:

- Four sessions had an earlier commit the rules missed, so the "base" already
  held some of their work. Its hash was never printed, was rebased away, was
  all digits, or was in output Oh My Pi had since replaced with a placeholder.
- Two bases were made by the session without `git commit`: a merge, and a
  project generator's first commit.

The rules were then corrected: match quiet commits by message, start the time
window 10 seconds before the call, accept all-digit hashes, skip stashes, and
reject a base committed after the session started.

**Second review: 50 new sessions**

The corrected rules linked 498 of 572 sessions. Fifty were drawn at random after
excluding the first review's. Commits found by hash were judged by their message
(124) or by reading the command and output (20). Commit times and other
sessions' claims were then checked for all of them, which exposed five errors:
a replayed command carries the right message in the wrong session. Commits found
by message were judged by the hash appearing elsewhere in the session (15) or by
reading (10).

A base counts as correct when it predates the session and is the parent of a
commit the session really made. In 39 of the 43 cases the session also printed
the base's hash before its first commit. Neither shows that the working tree was
clean.

| Result | Correct | 95% interval |
|---|---|---|
| Sessions whose linked commits were all their own | 48 of 50 | 87-99% |
| Linked commits | 164 of 169 | 93-99%, optimistic as above |
| ... by `command_output` | 98 of 98 | |
| ... by `message_match` | 25 of 25 | |
| ... by `commit_banner` | 41 of 46 | |
| Base commits | 41 of 43 | 85-99% |

Every error had one cause. A forked Codex session replays its parent's history
with new timestamps, and banners were accepted at any time, so two sessions
claimed five commits their parents had made. Both wrong bases followed from
that. Of the 34 banner links outside the time window in the whole archive, 33
name a commit that another session also claims.

Applying the window to banners removes all five errors and both wrong bases, and
no correct link in the sample. It leaves 485 of 572 sessions linked. The only
commits still claimed by two sessions are in Claude Code forks that copy their
parent's timestamps. This last correction is checked against the whole archive
but, like the earlier ones, has **not been tested on a third sample**.

The start-time condition rejected 4 bases in the sample. One did hold the
session's own work; three were clean commits pulled in after the start. Across
the archive it rejects 62.

**Harness fields the adapters drop**

- Claude Code records `gitBranch`, `pr-link` records, and
  `toolUseResult.gitOperation` (commit hash, push branch, PR number and action).
- Codex records `session_meta.payload.git` with a starting `commit_hash`,
  `branch` and `repository_url`, though only in 3 of the 11 rollouts on that
  machine.
- Claude Code's `attachment.commit` is not a commit hash: all 229 values were
  53 to 57 characters and not hexadecimal. It must not be read as one.

**Checks**

- Exit status mostly describes the wrong command. 1,910 of 2,359 Claude Code
  test calls pipe the test command into another program and 7 mention
  `pipefail`. Only 33 are marked `is_error`, while a rough pattern finds
  failure text in the output of 351.
- Codex has an exit code for 489 of 1,307 test calls. Hermes Agent has no
  structured outcome at all.

Two kinds of fact are involved, with different sources of truth. What a
transcript says is a pure function of the observation log. Whether a commit
exists, landed or was reverted depends on a clone, on one machine, at one
moment, and cannot be recomputed by `rebuild`.

## Decision

### 1. Keep evidence and verification apart

- **Evidence** is what the transcript recorded. It is derived during
  projection, needs no git access, and is rebuilt from the log.
- **Verification** is what a local clone confirmed. It runs only when asked,
  and is stored in an append-only sidecar that `rebuild` replays.

Neither is written to `labels`. Labels stay model judgments, so the two can be
compared.

### 2. Evidence tables (migration 0010)

- `git_evidence`: one row per observed starting state, commit, push or pull
  request, with the hash, branch, repository or PR number as recorded.
- `check_runs`: one row per tool call that ran a recognized test or check
  command.
- `evidence_state`: the extractor version applied to each conversation. This
  separates "nothing found" from "never examined".

Every row names its `basis`. For git evidence:

| basis | meaning |
|---|---|
| `harness_field` | a structured field the harness wrote |
| `commit_banner` | git's own `[branch hash]` line in a commit command's output |
| `command_output` | a hash printed by a command that included `git commit`; it may name an older commit |
| `commit_command` | a `git commit` call, recorded without a hash |

Any 7 to 40 hexadecimal characters count as a possible hash, including all
digits. Verification discards the ones that aren't commits; requiring a letter
would have skipped 43 real commits in 41 sessions.

For checks, `status` is `passed`, `failed` or `unknown`:

1. A recognized runner summary in the output decides (`runner_summary`).
2. Otherwise the exit status decides, but only when the shell could not have
   masked it: the check is the last command and is not piped, or `pipefail` is
   set (`exit_status`).
3. Otherwise the status is `unknown`. Absence of failure text is never a pass.

If a summary and an unmasked exit status disagree, the result is `failed`.

### 3. Evidence does not change conversation identity

- Adapters return harness facts in a new `model.Conversation.GitFacts` field.
  Everything else is extracted from normalized blocks by one source-agnostic
  package, `internal/evidence`.
- `GitFacts` is not part of `Metadata` and not part of `content_hash`.
  Conversation labels use `content_hash` as their freshness fingerprint, so
  including it would mark every paid label stale.
- The projector replaces a conversation's evidence after `store.Ingest`, even
  when ingest reports the conversation unchanged. When devices saw different
  versions, facts from all versions are combined, not only the primary's.
- Existing conversations are filled in by `chatstrata rebuild`. `doctor`
  reports how many have missing or outdated evidence.

### 4. Verification is explicit, local and read-only

`chatstrata outcomes verify --repos DIR` checks evidence against clones the
user names. It is never run by the daemon.

- It runs git plumbing only, never fetches, and sets `GIT_NO_LAZY_FETCH=1` so a
  partial clone cannot reach the network. Git versions that don't know that
  variable would ignore it, so the command checks support first and skips
  partial clones without it. It disables external diff, textconv
  and fsmonitor, and does not take optional locks, so a clone's own config
  can't run programs and its index is not touched.
- It reads its candidates, closes DuckDB, runs git, then reopens DuckDB to
  write. Collection is not blocked while git runs.
- A repository is identified by its normalized `origin` URL (host and path, no
  credentials), or by its root commit when it has no remote. If a hash resolves
  in clones with different identities and the session doesn't say which, the
  link is recorded as `ambiguous`.

**Made in the session.** A verified commit counts as the session's own on any of
these grounds, strongest first:

1. `harness_field` or `commit_banner`, when the committer time is inside the
   window below. Without that check, a forked Codex session claims its parent's
   commits.
2. `command_output`, when the committer time is from 10 seconds before to 15
   minutes after the call. An earlier 2-minute allowance before the call added
   25 links across the 572 sessions, none with a matching message.
3. `message_match`: the commit's subject appears in the text of the
   `git commit` call and its committer time is in the same window. This finds
   quiet commits. All 25 in the second review were right.

Stash entries are never counted; two were linked in the review data. When a
call has both a printed hash and a message match, the hash wins. The two agreed
on 953 of 977 calls; many of the rest matched a later amended or rebased copy.
If several commits match a message, the closest in time is used. The basis is
kept so a query can demand stronger proof.

The subject is compared by reading the archived command during verification. It
is not copied into evidence or the sidecar.

**Base commit**, best first:

1. `logged`: the harness recorded the starting commit and it exists.
2. `first_commit_parent`: the only parent of the session's earliest own commit
   by committer time, provided that parent was committed before the session
   started.

The time condition rejects bases that may hold the session's own work. It is
deliberately strict and also drops some clean ones; the reason for an unknown
base is recorded so they can be found.

There is no third option. Picking the commit nearest the start time looks
plausible and is wrong whenever another session, branch or machine was active.
Without either, the base is unknown.

**Landed** is `ancestor` (on the default branch), `patch_equivalent` (same
patch ID, so it survived a rebase), `pull_request` (the default branch has a
merge or squash commit naming the session's PR), or `not_found`. A stale clone
also gives `not_found`, so it never means "rejected". The default branch's tip
is stored with each result.

**Reverted** means a later commit on the default branch says it reverts this
one. Partial and manual reverts are not detected.

### 5. Durable sidecar and tables (migration 0011)

Runs are immutable `chatstrata-go.outcomes/runs/<run-id>.jsonl.zst` files,
written atomically and then projected, in the format used for labels. They
project into `outcome_runs`, `session_repos` (one base per session and
repository) and `commit_outcomes`.

A run replaces only the sessions and repositories it examined. A machine
without a clone writes nothing about it, so it can't erase a better answer. The
sidecar stays on its device, like labels; syncing it needs its own decision.

### 6. Privacy

- Evidence keeps typed values: hashes must be hexadecimal, PR numbers integers,
  statuses from a fixed list. Commands and output are not copied; rows point to
  the block they came from.
- Branch and repository names are free text. URLs lose credentials, query and
  fragment. If a redaction policy is loaded and matches a value, it is stored
  as NULL.
- The sidecar holds no commit messages, author names, diffs or local paths.
- Nothing here is sent to TypeSafe. Adding outcomes to a pack's state needs a
  separate decision, and would also spoil them as an independent check on it.

## Alternatives rejected

- **Put facts in `conversations.metadata`:** changes `content_hash`, makes
  labels stale, and hides provenance in JSON.
- **Store outcomes as labels:** mixes measurement with prediction in one table.
- **Verify during collection:** makes the projection depend on the machine and
  the time it was built, and puts git processes in the daemon.
- **Ask the GitHub API about pull requests:** better coverage of squash merges,
  but adds network access and credentials. It can be an opt-in later.
- **Parse only commit banners:** loses nearly all Claude Code commits.

## Consequences

- Agents can select sessions by what happened, through the same read-only SQL,
  and see how each fact was established.
- Labels can be scored against outcomes that came from elsewhere. The sessions
  with outcomes are not a random sample: they are the ones that committed.
- The same commit can belong to two conversations. A forked Claude Code session
  repeats its parent's history with the original timestamps, so the time window
  can't tell the copies apart. Counts across sessions must use distinct `(repo_id, commit_sha)`.
- Many sessions will have an unknown base or check status. That is intended;
  callers must not treat unknown as failure.
- Runner summaries are a parsing surface that grows with each new test runner,
  and a changed format degrades to `unknown`.
- One `rebuild` is needed after upgrading. No existing table, column or ID
  changes.
- Whether the working tree was dirty at the start is not recorded. A base
  commit alone therefore doesn't prove a replay starts where the session did.
  A clean base may also be one the session pulled after it began reading.
