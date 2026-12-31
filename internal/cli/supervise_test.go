package cli

import (
	"context"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestMain lets the test binary stand in for chatstrata: the daemon starts its
// own executable, which in tests is this binary.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "daemon" {
		if dir := os.Getenv("CHATSTRATA_TEST_STUCK_CYCLE"); dir != "" && os.Args[2] == "--once" {
			stuckCycle(dir)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		code := Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	}
	os.Exit(m.Run())
}

// stuckCycle records its process ID and waits to be stopped by SIGTERM.
func stuckCycle(dir string) {
	pid := strconv.Itoa(os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, pid), nil, 0o600); err != nil {
		os.Exit(3)
	}
	time.Sleep(time.Minute)
	os.Exit(4)
}

// syncBuffer is a buffer the daemon and the test can use at the same time.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestDaemonRunsCyclesInChildProcesses(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".claude", "projects", sample)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, transcript(t, sample, 0), 0o600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "a db.sqlite")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, []string{"daemon", "--interval", "1h", "--debug", "--memory-limit", "512MB", "--db", db}, &out, &out)
	}()
	waitFor(t, "the first cycle", func() bool { return strings.Contains(out.String(), "debug: run (") })
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("interrupted daemon exited %d", code)
	}
	for _, want := range []string{"every 1h0m0s", "claude_code: logged 1 changed", "debug: project"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("daemon output missing %q:\n%s", want, out.String())
		}
	}
	if n := len(dump(t, db).(map[string]any)["conversations"].([]any)); n != 1 {
		t.Errorf("archive has %d conversations, want 1", n)
	}
}

func TestDaemonKeepsGoingAfterFailedCycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	db := t.TempDir() // a directory can't be opened as a database
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stdout, stderr syncBuffer
	done := make(chan error, 1)
	go func() {
		e := &env{ctx: ctx, stdout: &stdout, stderr: &stderr}
		done <- superviseDaemon(ctx, e, log.New(&stdout, "", 0), 10*time.Millisecond, []string{"--db", db})
	}()
	waitFor(t, "two failed cycles", func() bool { return strings.Count(stdout.String(), "run failed: ") >= 2 })
	cancel()
	if err := <-done; err != nil {
		t.Errorf("daemon stopped with %v", err)
	}
	if !strings.Contains(stdout.String(), "(exit status 1)") || strings.Contains(stdout.String(), "failed: Error: ") || !strings.Contains(stderr.String(), "Error: ") {
		t.Errorf("failure reason missing\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
}

// Service managers stop the daemon with SIGTERM. It must take the running
// cycle with it and still look terminated, so launchd's KeepAlive and
// systemd's Restart behave as they did before.
func TestDaemonTerminatesItsCycle(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "daemon", "--interval", "10s")
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "CHATSTRATA_TEST_STUCK_CYCLE="+dir)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var child int
	waitFor(t, "the cycle to start", func() bool {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) == 0 {
			return false
		}
		child, err = strconv.Atoi(entries[0].Name())
		return err == nil
	})
	if child == cmd.Process.Pid {
		t.Fatal("the cycle ran in the daemon's own process")
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var exit *exec.ExitError
	if err := cmd.Wait(); !errors.As(err, &exit) {
		t.Fatalf("daemon exit = %v, want ended by SIGTERM", err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || status.Signal() != syscall.SIGTERM {
		t.Errorf("daemon exit = %v, want ended by SIGTERM", exit)
	}
	if alive(child) {
		_ = syscall.Kill(child, syscall.SIGKILL)
		t.Error("the cycle outlived the daemon")
	}
}

func TestErrorLine(t *testing.T) {
	var l errorLine
	for _, chunk := range []string{"warning\nErr", "or: index: Out of Memory", " Error\n\nPossible solutions:\n", "See also https://example.com\n"} {
		_, _ = l.Write([]byte(chunk))
	}
	if got, want := l.String(), "index: Out of Memory Error"; got != want {
		t.Errorf("error line = %q, want %q", got, want)
	}
	_, _ = l.Write([]byte("Error: " + strings.Repeat("x", 3*errorLineLimit)))
	if got := len(l.String()); got > errorLineLimit || got < errorLineLimit/2 {
		t.Errorf("kept %d bytes, want close to %d", got, errorLineLimit)
	}
}
