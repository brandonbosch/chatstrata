package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/brandonbosch/chatstrata/v2/internal/catalog"
	"github.com/brandonbosch/chatstrata/v2/internal/query"
	"github.com/brandonbosch/chatstrata/v2/internal/search"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// The MCP server provides read-only `search`, `query` and `get_schema` tools,
// and the schema as the chatstrata://schema resource.

// archiveReader opens the archive read-only for each request. Reads don't wait
// for whatever is writing, and nothing stays open between them.
type archiveReader struct {
	dbPath string
}

// request runs fn against the archive within the time limit and the limit on
// requests at once, and gives memory back afterwards: a server stays open for
// days between uses.
func (a archiveReader) request(ctx context.Context, fn func(context.Context, *store.Store) (string, error)) (string, error) {
	ctx, done, err := query.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer debug.FreeOSMemory()
	defer done()
	s, err := query.Open(ctx, a.dbPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = s.Close() }()
	return fn(ctx, s)
}

// arguments decodes a tool's input, refusing names it doesn't know: an ignored
// filter would give a different answer from the one asked for.
func arguments(req *mcp.CallToolRequest, into any, usage string) error {
	raw := req.Params.Arguments
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return &query.Error{Msg: "bad arguments: " + strings.TrimPrefix(err.Error(), "json: "), Hint: usage}
	}
	return nil
}

type queryInput struct {
	SQL       string `json:"sql"`
	MaxRows   int    `json:"max_rows"`
	CellChars *int   `json:"max_cell_chars"`
	MaxBytes  int    `json:"max_bytes"`
}

func (a archiveReader) query(ctx context.Context, req *mcp.CallToolRequest) (string, error) {
	var in queryInput
	if err := arguments(req, &in, `query takes {"sql": string, "max_rows"?: int, "max_cell_chars"?: int, "max_bytes"?: int}`); err != nil {
		return "", err
	}
	opts := query.Options{Rows: in.MaxRows, CellChars: query.DefaultCell, Bytes: in.MaxBytes}
	if in.CellChars != nil {
		opts.CellChars = *in.CellChars
	}
	return a.request(ctx, func(ctx context.Context, s *store.Store) (string, error) {
		res, err := query.Run(ctx, s, in.SQL, opts)
		if err != nil {
			return "", err
		}
		return res.JSON(), nil
	})
}

func (a archiveReader) search(ctx context.Context, req *mcp.CallToolRequest) (string, error) {
	var in search.Params
	if err := arguments(req, &in, `search takes {"query": string, "in"?, "source"?, "project"?, "role"?, "conversation_id"?, "since"?, "until"?, "limit"?: int}`); err != nil {
		return "", err
	}
	return a.request(ctx, func(ctx context.Context, s *store.Store) (string, error) {
		res, err := search.Run(ctx, s, in)
		if err != nil {
			return "", err
		}
		return res.JSON(), nil
	})
}

func (a archiveReader) schema(ctx context.Context) (string, error) {
	return a.request(ctx, func(ctx context.Context, s *store.Store) (string, error) {
		text, err := catalog.Describe(ctx, s, time.Now())
		if err != nil {
			return "", query.Failure(ctx, s, "", err)
		}
		return text, nil
	})
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// addTool registers a read-only tool. A failure is a result, so that the
// client sees the message and hint.
func addTool(server *mcp.Server, name, description string, schema json.RawMessage, fn func(context.Context, *mcp.CallToolRequest) (string, error)) {
	closed := false
	server.AddTool(&mcp.Tool{Name: name, Description: description, InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closed}},
		func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			out, err := fn(ctx, req)
			if err != nil {
				var failed *query.Error
				if !errors.As(err, &failed) {
					failed = &query.Error{Msg: err.Error()}
				}
				res := text(failed.JSON())
				res.IsError = true
				return res, nil
			}
			return text(out), nil
		})
}

// newMCPServer builds the server for an archive.
func newMCPServer(a archiveReader) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "ChatStrata", Version: Version},
		&mcp.ServerOptions{Instructions: mcpInstructions})
	addTool(server, "search", searchDescription, searchSchema, a.search)
	addTool(server, "query", queryDescription, querySchema, a.query)
	addTool(server, "get_schema", schemaDescription, emptySchema,
		func(ctx context.Context, _ *mcp.CallToolRequest) (string, error) { return a.schema(ctx) })
	server.AddResource(&mcp.Resource{
		URI: "chatstrata://schema", Name: "schema", MIMEType: "text/markdown",
		Description: "The same text as get_schema.",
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
