# ADR 0014: Retry unfinished projections

**Status:** Accepted
**Date:** 2026-12-30
**Extends:** [0005](0005-sync-device-logs.md)

## Context

Catch-up indexes new log segments first and then projects the conversations
they touch. The list of those conversations was only in memory, while the
segments were already marked as indexed. If the process died, or projecting
one conversation failed (for example, out of memory), later runs saw nothing
to do. The content stayed in the log but not in the archive until the
conversation changed again or someone ran `rebuild`. Comparing a live archive
with a rebuild found a conversation missing five messages this way.

## Decision

1. `pending_projections` (migration 0011) lists conversations still to be
   projected. A row is added in the same transaction that marks the segment
   indexed.
2. Catch-up projects everything in that table. It removes a conversation only
   after it is projected and the redaction overlay and labels are replayed.
3. A conversation that fails stays in the table. Every run retries and
   reports it, and `doctor` counts it as an issue.

## Consequences

- A conversation that can never be projected is attempted on every run. That
  costs some work, but losing content silently is worse.
- After a crash, conversations that were already projected are done again,
  which leaves them unchanged.
- The migration can't tell what earlier versions skipped. `chatstrata rebuild`
  recovers it.
