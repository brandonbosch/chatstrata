package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// childStopGrace is how long a cycle may take to stop once the daemon is
// asked to. launchd kills a service 20 seconds after asking, so stay below it.
const childStopGrace = 15 * time.Second

// superviseDaemon runs one `daemon --once` process per interval until ctx
// ends. This process never opens the archive: memory that DuckDB's allocator
// keeps after a cycle goes back to the system when the child exits, and a
// crash or an unusable database handle ends only that cycle (ADR 0015).
func superviseDaemon(ctx context.Context, e *env, logger *log.Logger, interval time.Duration, args []string) error {
	bin, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the chatstrata binary: %w", err)
	}
	for {
		// Waiting for the child before the timer starts keeps cycles from
		// overlapping, however long one takes.
		if err := runCycle(ctx, e, bin, args); err != nil && ctx.Err() == nil {
			logger.Printf("run failed: %s", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// runCycle runs one collect-and-sync cycle in a child process. Cancelling ctx
// asks the child to stop, then kills it after childStopGrace.
func runCycle(ctx context.Context, e *env, bin string, args []string) error {
	cmd := exec.CommandContext(ctx, bin, append([]string{"daemon", "--once"}, args...)...)
	var reason errorLine
	cmd.Stdout = e.stdout
	cmd.Stderr = io.MultiWriter(e.stderr, &reason)
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = childStopGrace
	err := cmd.Run()
	if err == nil {
		return nil
	}
	// launchd writes stderr to another file, so repeat the reason here.
	if msg := reason.String(); msg != "" {
		return fmt.Errorf("%s (%w)", msg, err)
	}
	return err
}

// errorLine keeps the last line that Run reported as an error, up to a limit.
// DuckDB adds lines of general advice after the cause, so the last line of
// output isn't the useful one.
type errorLine struct {
	line, partial []byte
}

const errorLineLimit = 4096

func (l *errorLine) Write(p []byte) (int, error) {
	for rest := p; len(rest) > 0; {
		chunk, after, ended := bytes.Cut(rest, []byte("\n"))
		if room := errorLineLimit - len(l.partial); len(chunk) > room {
			chunk = chunk[:room]
		}
		l.partial = append(l.partial, chunk...)
		if ended {
			l.flush()
		}
		rest = after
	}
	return len(p), nil
}

func (l *errorLine) flush() {
	if msg, ok := bytes.CutPrefix(l.partial, []byte("Error: ")); ok {
		l.line = append(l.line[:0], msg...)
	}
	l.partial = l.partial[:0]
}

func (l *errorLine) String() string {
	l.flush()
	return strings.TrimSpace(string(l.line))
}

// stopOnTerminate returns a context that ends on SIGTERM, which service
// managers send to stop the daemon. The returned function must run last: if
// SIGTERM arrived it ends the process with that signal, so launchd and systemd
// see the same exit as from a program that doesn't handle it.
func stopOnTerminate(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM)
	var terminated atomic.Bool
	go func() {
		select {
		case <-signals:
			terminated.Store(true)
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		signal.Stop(signals)
		cancel()
		if !terminated.Load() {
			return
		}
		if self, err := os.FindProcess(os.Getpid()); err == nil && self.Signal(syscall.SIGTERM) == nil {
			time.Sleep(time.Second) // the signal ends the process here
		}
	}
}
