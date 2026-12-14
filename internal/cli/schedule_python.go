package cli

import (
	"fmt"
	"os"
	"path/filepath"
)

// warnPythonSchedule points out the Python app's scheduled ingest, which
// keeps running the Python version next to the Go daemon.
func warnPythonSchedule(e *env, s *scheduler) {
	var path, remove string
	switch s.goos {
	case "linux":
		path = filepath.Join(s.configHome, "systemd", "user", pythonSystemdTimer)
		remove = "systemctl --user disable --now " + pythonSystemdTimer
	case "darwin":
		path = filepath.Join(s.home, "Library", "LaunchAgents", pythonLaunchdLabel+".plist")
		remove = fmt.Sprintf("launchctl bootout gui/%d/%s", s.uid, pythonLaunchdLabel)
	default:
		return
	}
	if _, err := os.Stat(path); err == nil {
		_, _ = fmt.Fprintf(e.stdout, "\nThe Python app's scheduled ingest is also installed (%s); it still runs the Python version.\n", path)
		_, _ = fmt.Fprintf(e.stdout, "Remove it with the Python app's `chatstrata schedule uninstall`, or: %s\n", remove)
	}
}
