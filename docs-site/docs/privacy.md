# Privacy and data handling

Your archive stays on your disk. Collection, search, SQL and MCP make no
network requests. Release binaries bundle their full-text search extension; a
source build downloads it only when you run `reindex --install-fts`.

## What is stored

The archive (`chatstrata-go.duckdb`), its observation log
(`chatstrata-go.log/`) and the original transcripts are plaintext on disk.
`chatstrata paths` shows where they are. Disk encryption and backups are up to
you. The log keeps content after the source tool deletes its own transcript;
that's the point of it, but it also means a secret stays until you
[redact](redaction.md) it.

## What can leave, and when

| Path | What is sent | Where | When |
|---|---|---|---|
| An agent you connect | Query results | The agent, and its model provider | Each query it runs |
| [Labeling](labeling.md) | Redacted excerpts selected by a pack | TypeSafe's API | Only when you run `label run` |
| Device sync | Encrypted log segments | A relay you configure | Only after `pair` or `join` |

**Agents.** MCP and `chatstrata query` are read-only and archive-scoped, with
external file and network access disabled. They can't send anything
themselves, but whatever an agent reads goes into its context. Point it at an
archive that fits the task.

**Labeling.** Before anything is serialized, every string in a request passes
the local [redaction gate](redaction.md#the-egress-gate). Project allowlists
and denylists apply first. If the gate fails, nothing is sent. Run with
`--dry-run --show-state` to see exactly what would be sent, without an API key
or network.

**Sync.** Segments are encrypted before upload and the relay stores only
ciphertext. Local copies on each device stay plaintext. The pairing code
contains the space key, so share it only with your own devices. Key rotation
and device revocation aren't available yet; see the
[sync security limits](https://github.com/brandonbosch/chatstrata/blob/main/docs/rewrite/sync.md#security-limits-v20).

## Redacting what you keep

The same rules that guard labeling can clean the archive:

- `redact apply` rewrites the database view and keeps an overlay that survives
  rebuilds.
- `redact purge --hard` rewrites this device's log itself.
- Setting `collect = true` in the policy redacts new turns before they are
  written.

None of these can reach copies on other devices, the relay, backups or the
original source files. A key that reached a transcript should be rotated, not
just redacted. [Redaction](redaction.md) covers each option.

## Not included

Embeddings and semantic search aren't part of chatstrata 2. The
`python-final` tag preserves the retired Python implementation.
