package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// doctor counts conversations without current evidence, also in an archive
// this version hasn't migrated, and rebuild fills them in.
func TestDoctorReportsStaleEvidence(t *testing.T) {
	const message = "conversations have missing or outdated git evidence"
	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	if out := run(t, "doctor", "--db", db); strings.Contains(out, message) {
		t.Errorf("fresh archive reported:\n%s", out)
	}
	for _, sql := range []string{`DELETE FROM evidence_state`, `DROP TABLE evidence_state`} {
		s, err := store.Open(context.Background(), db)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Conn().ExecContext(context.Background(), sql)
		_ = s.Close()
		if err != nil {
			t.Fatal(err)
		}
		if out := run(t, "doctor", "--db", db); !strings.Contains(out, message) {
			t.Errorf("after %s, not reported:\n%s", sql, out)
		}
	}
	run(t, "rebuild", "--db", db)
	if out := run(t, "doctor", "--db", db); strings.Contains(out, message) {
		t.Errorf("reported after a rebuild:\n%s", out)
	}
}
