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

// logMemory writes one debug line: phase duration, Go heap and peak RSS,
// which includes SQLite's memory. A zero start omits the duration.
func logMemory(logger *log.Logger, phase string, start time.Time) {
	line := fmt.Sprintf("debug: %s", phase)
	if !start.IsZero() {
		line += fmt.Sprintf(" (%s)", time.Since(start).Round(time.Millisecond))
	}
	logger.Print(line + ": " + diag.Read().String())
}

// noteIgnored tells someone typing a command that a flag of earlier versions
// no longer does anything. Scheduled jobs, which may still pass it, stay
// quiet.
func noteIgnored(e *env, flag, value string) {
	if value == "" {
		return
	}
	f, ok := e.stderr.(*os.File)
	if !ok {
		return
	}
	if info, err := f.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
		_, _ = fmt.Fprintf(f, "%s is ignored: it configured DuckDB, which chatstrata no longer uses.\n", flag)
	}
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
