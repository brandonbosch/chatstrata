# Get started

## Install

```sh
curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | sh
```

Downloads cover Linux x86-64/arm64 and macOS on Apple silicon and Intel. Add
`~/.local/bin` to PATH if prompted. The installer needs curl or wget, tar, and
sha256sum or shasum. No sudo, Python, or compiler is needed.

To pin a release, pass the variable to `sh`:

```sh
curl -fsSL https://chatstrata.sprawlcommons.com/install.sh | CHATSTRATA_VERSION=v2.1.1 sh
```

Windows has no download. It builds from source with Go, but isn't tested:

```sh
go install github.com/brandonbosch/chatstrata/v2/cmd/chatstrata@latest
```

The PyPI package is the retired Python application. `pip install chatstrata`
does not install Go v2. See [legacy migration](migrations.md) if you used it.

## Collect and connect

```sh
chatstrata ingest --auto
chatstrata stats
chatstrata search "migration"
chatstrata schedule install
chatstrata mcp config codex
```

Choose `claude-code` or `claude-desktop` instead of `codex` for those clients.
Follow the printed instructions, then reconnect/restart the client so it sees
the MCP tools. Ask the agent to call `get_schema` before writing queries.
[Connect an agent](mcp.md) lists the tools.

## Next

- [Label your sessions](labeling.md) with Jev, then
  [build evals from your history](evals.md).
- [Set a redaction policy](redaction.md) before any text leaves your machine.

## Upgrade

Re-run the installer, then `chatstrata schedule install` to restart the daemon
on the new binary. `chatstrata version` prints the installed version. Coming
from 2.1.1 or earlier, read
[Upgrading from a DuckDB version](migrations.md#upgrading-from-a-duckdb-version).

A Python-era archive is imported with 2.1.1:
[how](migrations.md#importing-a-python-archive).

## Check collection

`chatstrata doctor` reports source-format problems and local changes awaiting
collection, and, on a device that syncs, sync that has been failing for over a
day. `chatstrata schedule status` shows the daemon and its log location.
