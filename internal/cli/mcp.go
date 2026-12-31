package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// The MCP server provides a read-only `query` tool
// and the schema as the chatstrata://schema resource, plus a get_schema tool
// for clients that don't read resources.

const mcpInstructions = "You have access to a personal conversation archive stored in SQLite. " +
	"Use the `query` tool to run read-only SQL against it. " +
	"Read the chatstrata://schema resource (or call `get_schema`) first to understand the tables, " +
	"column types, row counts, and relationships."

const queryToolDescription = `Run a read-only SQL query against the ChatStrata conversation archive.

The database contains conversations from Claude Code, claude.ai exports, Codex CLI,
OpenCode, Oh My Pi and Hermes Agent, normalized into a common schema.

Key tables:
- conversations: id, source_id, title, project, started_at, ended_at, message_count
- messages: id, conversation_id, role (user/assistant/system/tool), model, created_at
- content_blocks: id, message_id, type (text/tool_use/tool_result/thinking), text, tool_name, payload (JSON)
- tool_calls (VIEW): call_id, tool_name, input, conversation_id, project, created_at
- sources: id, name
- attachments: id, message_id, filename, mime_type
- git_evidence: git commit calls and the hashes they printed, as recorded in the
  transcript; candidates only, not checked against a repository
- divergences: conversations whose devices saw different continuations

Full-text search (FTS5, best matches first):
    FROM search_index JOIN content_blocks cb ON cb.block_rowid = search_index.rowid
    WHERE search_index MATCH 'search terms' ORDER BY rank

Tips:
- Use substr(cb.text, 1, 500) to truncate long text content
- tool_calls view is convenient for tool usage analysis
- payload column is JSON -- use ->> for extraction
- The SQL dialect is SQLite; only reading statements are allowed
- Timestamps are UTC text: '2026-01-31 12:00:00.000000Z'
- External file/network access and configuration changes are disabled
- Results limited to 500 rows / 512 KB`

const exampleQueries = `-- Recent conversations
SELECT title, source_id, started_at, message_count
FROM conversations ORDER BY started_at DESC LIMIT 10;

-- Tool usage frequency
SELECT tool_name, COUNT(*) AS calls, COUNT(DISTINCT conversation_id) AS conversations
FROM tool_calls GROUP BY tool_name ORDER BY calls DESC;

-- Bash commands by project (Claude Code)
SELECT c.project, cb.payload->'input'->>'command' AS command, COUNT(*) AS times_run
FROM content_blocks cb
JOIN messages m ON m.id = cb.message_id
JOIN conversations c ON c.id = m.conversation_id
WHERE cb.type = 'tool_use' AND cb.tool_name = 'Bash' AND c.source_id = 'claude_code'
GROUP BY c.project, command ORDER BY times_run DESC LIMIT 30;

-- Full-text search for a topic
SELECT c.title, c.started_at, substr(cb.text, 1, 500)
FROM search_index
JOIN content_blocks cb ON cb.block_rowid = search_index.rowid
JOIN messages m ON m.id = cb.message_id
JOIN conversations c ON c.id = m.conversation_id
WHERE search_index MATCH 'your search terms'
ORDER BY rank
LIMIT 10;

-- Messages per month by source
SELECT s.id AS source, strftime('%Y-%m', m.created_at) AS month, COUNT(*) AS messages
FROM messages m
JOIN conversations c ON c.id = m.conversation_id
JOIN sources s ON s.id = c.source_id
WHERE m.created_at IS NOT NULL
GROUP BY source, month ORDER BY month DESC, source;

-- Most-used models
SELECT model, COUNT(*) AS messages FROM messages
WHERE model IS NOT NULL GROUP BY model ORDER BY messages DESC;

-- Conversation length distribution
SELECT
    CASE
        WHEN message_count < 5 THEN 'very short (< 5)'
        WHEN message_count < 20 THEN 'short (5-19)'
        WHEN message_count < 50 THEN 'medium (20-49)'
        ELSE 'long (50+)'
    END AS length_bucket,
    COUNT(*) AS conversations
FROM conversations GROUP BY length_bucket ORDER BY conversations DESC;

-- Per-project conversation counts
SELECT c.project, COUNT(*) AS conversations, SUM(c.message_count) AS total_messages
FROM conversations c WHERE c.project IS NOT NULL
GROUP BY c.project ORDER BY conversations DESC;
`

// archiveReader opens the archive read-only for one request. Reads don't
// wait for whatever is writing.
type archiveReader struct {
	dbPath string
}

func (a archiveReader) open(ctx context.Context) (*store.Store, error) {
	s, err := store.OpenReadOnly(ctx, a.dbPath)
	if errors.Is(err, store.ErrNoArchive) {
		return nil, fmt.Errorf("chatstrata database not found at %s; run `chatstrata ingest <source>` first", a.dbPath)
	}
	return s, err
}

type queryInput struct {
	SQL string `json:"sql" jsonschema:"the read-only SQL query to run"`
}

// queryResult is the JSON the query tool returns, field order as in Python.
type queryResult struct {
	Columns   []string          `json:"columns"`
	Rows      []json.RawMessage `json:"rows"`
	RowCount  int               `json:"row_count"`
	Truncated bool              `json:"truncated,omitempty"`
	Note      string            `json:"note,omitempty"`
}

func (a archiveReader) query(ctx context.Context, sqlText string) string {
	errorJSON := func(msg string) string {
		// SQLite errors can echo SQL, including very long string literals.
		// Leave room for worst-case JSON escaping as well as the envelope.
		if len(msg) > maxResultBytes/8 {
			msg = msg[:maxResultBytes/8] + "... (error shortened)"
		}
		b, _ := marshalReadable(map[string]string{"error": msg})
		return string(b)
	}
	if err := validateReadOnly(sqlText); err != nil {
		return errorJSON(err.Error())
	}
	s, err := a.open(ctx)
	if err != nil {
		return errorJSON(err.Error())
	}
	defer func() { _ = s.Close() }()

	cols, values, truncated, err := selectRows(ctx, s, sqlText)
	if err != nil {
		return errorJSON("SQLite error: " + err.Error())
	}
	res := queryResult{Columns: cols, Rows: make([]json.RawMessage, 0, len(values)), RowCount: len(values)}
	if cols == nil {
		res.Columns = []string{}
	}
	for _, row := range values {
		obj, err := orderedRow(cols, row)
		if err != nil {
			return errorJSON(err.Error())
		}
		res.Rows = append(res.Rows, obj)
	}
	if truncated {
		res.Truncated = true
		res.Note = "Results were truncated. Use substr() for large text, add LIMIT, or narrow your WHERE clause."
	}
	b, err := marshalReadable(res)
	if err != nil {
		return errorJSON(err.Error())
	}
	if len(b) > maxResultBytes {
		return errorJSON("Result exceeds the response limit. Use shorter column aliases and substr() for large text.")
	}
	return string(b)
}

// marshalReadable is indented JSON without HTML escaping, so text such as
// "<source>" reaches the model as written, as Python's json.dumps leaves it.
func marshalReadable(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// orderedRow encodes a row as a JSON object with keys in column order.
func orderedRow(cols []string, row []any) (json.RawMessage, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, c := range cols {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := marshalCompact(c)
		v, err := marshalCompact(jsonValue(row[i]))
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return json.RawMessage(b.String()), nil
}

func marshalCompact(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// newMCPServer builds the server for an archive.
func newMCPServer(a archiveReader) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "ChatStrata", Version: Version},
		&mcp.ServerOptions{Instructions: mcpInstructions})
	mcp.AddTool(server, &mcp.Tool{Name: "query", Description: queryToolDescription},
		func(ctx context.Context, _ *mcp.CallToolRequest, in queryInput) (*mcp.CallToolResult, any, error) {
			return text(a.query(ctx, in.SQL)), nil, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "get_schema", Description: "Complete schema of the ChatStrata conversation archive: tables, column types, row counts, relationships and example queries."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
			s, err := a.schema(ctx)
			if err != nil {
				//nolint:nilerr // MCP reports a tool failure in the result so the client sees the message
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil, nil
			}
			return text(s), nil, nil
		})
	server.AddResource(&mcp.Resource{
		URI: "chatstrata://schema", Name: "schema", MIMEType: "text/markdown",
		Description: "Complete schema of the ChatStrata conversation archive.",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		s, err := a.schema(ctx)
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: "text/markdown", Text: s}}}, nil
	})
	return server
}

func runServe(e *env, args []string) error {
	fs := newFlagSet(e, "serve", "serve [--transport stdio|streamable-http|sse] [--host HOST] [--port PORT] [--db PATH]")
	transport := fs.String("transport", "stdio", "MCP transport: stdio, streamable-http or sse.")
	host := fs.String("host", "127.0.0.1", "Host for HTTP transports.")
	port := fs.Int("port", 8462, "Port for HTTP transports.")
	db := fs.String("db", "", "Override the database path.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	dbPath, err := store.ResolvePath(*db)
	if err != nil {
		return err
	}
	server := newMCPServer(archiveReader{dbPath: dbPath})

	switch *transport {
	case "stdio":
		return server.Run(e.ctx, &mcp.StdioTransport{})
	case "streamable-http", "sse":
	default:
		return usageError{"--transport must be stdio, streamable-http or sse"}
	}
	mux := http.NewServeMux()
	getServer := func(*http.Request) *mcp.Server { return server }
	path := "/mcp"
	if *transport == "sse" {
		path = "/sse"
		mux.Handle(path, mcp.NewSSEHandler(getServer, nil))
	} else {
		mux.Handle(path, mcp.NewStreamableHTTPHandler(getServer,
			&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	}
	addr := net.JoinHostPort(*host, fmt.Sprint(*port))
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-e.ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	_, _ = fmt.Fprintf(e.stderr, "ChatStrata MCP server on http://%s%s\n", addr, path)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
