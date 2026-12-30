package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyEngineIsBoundedAndLocked(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ env, want string }{{"", "953.6 MiB"}, {"200MB", "190.7 MiB"}} {
		t.Setenv(MemoryLimitEnv, tc.env)
		path := filepath.Join(t.TempDir(), "a.duckdb")
		w, err := Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		s, err := OpenReadOnly(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		var limit, tmp string
		var threads int
		if err := s.Conn().QueryRowContext(ctx, `SELECT current_setting('memory_limit'), current_setting('threads'), current_setting('temp_directory')`).Scan(&limit, &threads, &tmp); err != nil {
			t.Fatal(err)
		}
		if limit != tc.want || threads != readThreads || !strings.HasPrefix(tmp, path+".tmp-") {
			t.Errorf("env %q: limit %s, threads %d, temp %s", tc.env, limit, threads, tmp)
		}
		if _, err := s.Conn().ExecContext(ctx, "SET memory_limit = '8GB'"); err == nil {
			t.Error("a query could raise the memory limit")
		}
		// Larger than the limit, so it only finishes by spilling.
		if tc.env != "" {
			var n int
			if err := s.Conn().QueryRowContext(ctx, `SELECT count(*) FROM (SELECT i, repeat(md5(i::VARCHAR), 8) t FROM range(2000000) r(i) ORDER BY t)`).Scan(&n); err != nil || n != 2000000 {
				t.Errorf("sort larger than memory: %d, %v", n, err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if left, _ := filepath.Glob(path + ".tmp*"); len(left) > 0 {
			t.Errorf("spill files left behind: %v", left)
		}
	}
}
