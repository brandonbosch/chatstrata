package cli

import (
	"context"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func cliRawEventCount(t *testing.T, db string) int {
	t.Helper()
	s, err := store.OpenReadOnly(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var n int
	if err := s.Conn().QueryRowContext(context.Background(), `SELECT count(*) FROM raw_events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRawEventsDefaultOffOptInAndRebuild(t *testing.T) {
	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	if got := cliRawEventCount(t, db); got != 0 {
		t.Fatalf("default ingest stored %d raw events, want 0", got)
	}

	root2, db2 := fixture(t)
	run(t, "ingest", "claude_code", "--path", root2, "--db", db2, "--raw-events")
	if got := cliRawEventCount(t, db2); got == 0 {
		t.Fatal("ingest --raw-events stored no raw events")
	}
	run(t, "rebuild", "--db", db2)
	if got := cliRawEventCount(t, db2); got != 0 {
		t.Fatalf("rebuild kept %d raw events, want 0", got)
	}
}
