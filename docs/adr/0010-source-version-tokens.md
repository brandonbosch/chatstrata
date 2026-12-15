# ADR 0010: Source version tokens for lazy database discovery

**Status:** Accepted
**Date:** 2026-12-15
**Extends:** [0005](0005-sync-device-logs.md)

## Context

Database-backed adapters (`opencode`, `hermes_agent`) discover every session
by querying all of its rows and serializing them as one JSON document before
the collector compares the bytes with `collector_state.content_sha256`. SQLite
can keep changes in its write-ahead log without touching the main file's
mtime, so the file mtime shortcut cannot skip them.

On a real archive this made source discovery 70% of all Go allocations
(42.5 GiB of 59.4 GiB over 267 daemon runs): an unchanged 55 MiB OpenCode
session was re-queried, re-marshaled and hashed every 5 minutes, and all
sessions' documents were held in memory at once.

## Decision

Add a nullable `version VARCHAR` column to `collector_state` (migration 0008).

- A source may attach a cheap `Version` token to each `model.Handle` and set
  a lazy `Load func() ([]byte, error)` instead of `Content`. `Discover` then
  returns small handles and only computes version tokens.
- The collector skips a handle when its `Version` is non-empty and matches
  the stored `collector_state.version` for that conversation. Otherwise it
  calls `Load`, hashes the bytes, and stores both the version and the content
  hash. If the version changed but the bytes are identical, the content hash
  still suppresses the observation.
- Empty or missing versions keep the existing behavior: file-per-conversation
  sources use the mtime shortcut, and `claude_export` keeps inline content.
- Each source defines what its token covers. For `opencode`, it is a
  fingerprint of the session row plus per-session row counts, maximum rowids,
  and sums of `time_updated`/`time_created` from messages and parts (or
  `session_message`). For `hermes_agent`, it is a fingerprint of the session
  row plus message count, maximum id, timestamp sum, and active/compacted
  counts.
  Any source field that changes a serialized document must be covered by the
  token.

## Consequences

- Upgrading a shared-database source collects its sessions once without a
  token, then skips unchanged sessions on later cycles. File sources are
  unaffected.
- Discovery reads only aggregate columns, not message content, and holds one
  session's bytes at a time instead of every session's document.
- A token that misses an in-place update would delay re-collection; the
  source's update timestamps and row/flag aggregates are part of the contract
  and covered by source tests.
- The `collector_state` addition is derived cache data; `rebuild` still
  reconstructs content from the log and leaves versions empty for the next
  collection pass.
