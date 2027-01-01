# Connect an agent through MCP

The server is part of the binary. Collect an archive, then print the setup for
your client:

```sh
chatstrata ingest --auto
chatstrata mcp config claude-code     # a command to run
chatstrata mcp config codex           # TOML for ~/.codex/config.toml
chatstrata mcp config claude-desktop  # JSON to merge into its config
```

It prints instructions and changes nothing. For a custom archive, add
`"--db", "/absolute/path/archive.sqlite"` to the server's arguments. Reconnect
the client afterward.

The client starts `chatstrata serve` over stdio. All tools are read-only:

| Tool | Use it to |
|---|---|
| `search(query, source?, project?, role?, conversation_id?, since?, until?, in?, limit?)` | Find conversations by what was said |
| `query(sql, max_rows?, max_cell_chars?, max_bytes?)` | Count, aggregate, read |
| `get_schema()` | Learn the tables and values; also the resource `chatstrata://schema` |

Things an agent needs to know:

- SQL is SQLite, with common DuckDB and PostgreSQL forms translated.
- Times are UTC.
- A response that was cut says so and says how to continue.
- An error is `{"error": "...", "hint": "..."}`.

[Search and SQL](querying.md) has the details and examples.

## What a query can't do

Write, attach other files, load extensions, change settings, or reach the
network. A query stops after 30 seconds. One server runs at most two queries at
a time; others wait.

## When the archive isn't ready

The error says which it is: nothing collected yet, the database not built yet
(or being built, and by which process), or an archive written by a newer
chatstrata. Right after an [upgrade](migrations.md#upgrading-from-a-duckdb-version)
the database is being built; try again when it finishes.

## HTTP

`serve --transport streamable-http` (`/mcp`) or `--transport sse` (`/sse`)
listens on `127.0.0.1:8462`. Neither has authentication, so keep them local.
Query results may be sent to the agent's model provider.
