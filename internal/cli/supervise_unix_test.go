//go:build unix

package cli

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
)

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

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
