---
title: Overview
---

<div class="strata-masthead">chatstrata &nbsp; / &nbsp; field guide</div>

# Every conversation leaves a layer.

chatstrata collects your AI conversations from Claude Code, Codex, OpenCode,
Oh My Pi, Hermes and claude.ai into one archive on your disk. Your agents read
it with SQL. A decision model can label it, so you can pull evals and training
data from the work you actually did. One Go binary; nothing leaves your machine
unless you send it.

[Get started →](getting-started.md){ .md-button } &nbsp; [Build an eval from your history ↗](evals.md)

## Install

On Linux or Apple-silicon macOS, run this once.

```sh
curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | sh
```

The installer verifies the release checksum and puts one binary in
`~/.local/bin`, without sudo. [Other platforms and pinned versions](getting-started.md#install).

## Start collecting

```sh
chatstrata ingest --auto            # collect what is already on disk
chatstrata schedule install         # keep collecting in the background
chatstrata mcp config claude-code   # print setup for your agent
```

`mcp config` prints instructions; it doesn't edit your client's settings.
Use `codex` or `claude-desktop` in place of `claude-code` for those clients.

## What do you want to do?

<div class="routes" markdown="1">

[**Search your history** Find the session where you fixed that migration.](querying.md)

[**Give an agent your past** Let it read every session through read-only SQL.](mcp.md)

[**Label your sessions** Have Jev answer typed questions about each session, prompt or tool call.](labeling.md)

[**Build an eval from real work** Find replayable tasks and the prompts that started them.](evals.md)

[**Keep secrets out** Redact keys and personal details before text leaves, or scrub the archive.](redaction.md)

[**Bring your old archive** Import a Python-era archive without Python.](migrations.md)

</div>

## How it works

1. A collector reads each source in place and appends what changed to an
   observation log, `chatstrata-go.log/`. The log is the source of truth.
2. DuckDB (`chatstrata-go.duckdb`) is a projection of that log, with full-text
   search. `chatstrata rebuild` recreates it at any time, including
   conversations the original tool has since deleted.
3. Agents connect over MCP, or you use `chatstrata query`. Both are read-only
   and scoped to the archive, with file and network access switched off.
4. Labels and redactions live in their own append-only logs beside the
   archive, so a rebuild keeps them.

## What leaves your machine

Nothing, by default. Collection, search, SQL and MCP make no network requests.
Three things can send data, and only when you set them up:

- **An agent you connect** sees its query results, and so may its model provider.
- **Labeling** sends redacted excerpts to TypeSafe when you run it, under a
  cost cap you choose.
- **Device sync** sends encrypted segments to a relay you configure.

[Privacy and data handling](privacy.md) has the details.

## Check your setup

```sh
chatstrata version
chatstrata stats
chatstrata doctor
```

`stats` shows what's in the archive. `doctor` reports source-format changes,
conversations waiting to be collected, and sync that has been failing.
