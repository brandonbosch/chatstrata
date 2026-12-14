package cli

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/diag"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// debugEnabled reports whether a command should log memory and timings.
// CHATSTRATA_DEBUG lets a scheduled daemon be instrumented without changing
// its command line.
func debugEnabled(flag bool) bool {
	if flag {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CHATSTRATA_DEBUG"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// logMemory writes one debug line: phase duration, Go heap, peak RSS and
// DuckDB's own memory account. A nil store means DuckDB is closed. A zero
// start omits the duration.
func logMemory(logger *log.Logger, ctx context.Context, phase string, start time.Time, s *store.Store) {
	snap := diag.Read()
	line := fmt.Sprintf("debug: %s", phase)
	if !start.IsZero() {
		line += fmt.Sprintf(" (%s)", time.Since(start).Round(time.Millisecond))
	}
	line += ": " + snap.String()
	if s != nil {
		if m, err := s.MemoryUsage(ctx); err != nil {
			line += "; duckdb memory unavailable: " + err.Error()
		} else {
			line += "; " + formatDuckDBMemory(m)
		}
	}
	logger.Print(line)
}

func formatDuckDBMemory(m store.MemoryUsage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "duckdb %s / %s", diag.Bytes(uint64(m.Used)), m.Limit)
	if m.Temp > 0 {
		fmt.Fprintf(&b, " temp %s", diag.Bytes(uint64(m.Temp)))
	}
	// DuckDB sorts by usage; the top tags name the operator holding it.
	n := min(3, len(m.Tags))
	if n > 0 {
		b.WriteString(" (")
		for i := range n {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s %s", m.Tags[i].Name, diag.Bytes(uint64(m.Tags[i].Used)))
		}
		b.WriteString(")")
	}
	return b.String()
}

// writeHeapProfile writes a heap profile at a phase boundary when a profile
// directory is configured.
func writeHeapProfile(logger *log.Logger, dir, phase string) {
	if dir == "" {
		return
	}
	path, err := diag.WriteHeap(dir, phase)
	if err != nil {
		logger.Printf("debug: heap profile %s: %s", phase, err)
		return
	}
	logger.Printf("debug: heap profile %s: %s", phase, path)
}

// serveProfiles starts the standard Go profile endpoints on addr and returns
// a function that stops them. The daemon passes this to `go tool pprof`.
func serveProfiles(addr string, logger *log.Logger) (func(), error) {
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("serve profiles on %s: %w", addr, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	for _, name := range []string{"allocs", "block", "goroutine", "heap", "mutex", "threadcreate"} {
		mux.Handle("/debug/pprof/"+name, pprof.Handler(name))
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	logger.Printf("chatstrata daemon: profiles at http://%s/debug/pprof/ (heap: go tool pprof -http=:0 http://%s/debug/pprof/heap)",
		ln.Addr(), ln.Addr())
	return func() { _ = srv.Close() }, nil
}
