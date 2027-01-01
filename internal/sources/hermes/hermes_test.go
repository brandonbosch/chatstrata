package hermes

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

func fixtureDB(t *testing.T) string {
	t.Helper()
	script, err := os.ReadFile("../../../spec/golden/inputs/hermes_agent/state.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.db")
	db, err := sql.Open("sqlite3", "file:"+path+"?_pragma=foreign_keys(0)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), string(script)); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func execDB(t *testing.T, path, query string) {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+path+"?_pragma=foreign_keys(0)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), query); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func findHandle(handles []model.Handle, id string) model.Handle {
	for _, h := range handles {
		if h.SourceNativeID == id {
			return h
		}
	}
	return model.Handle{}
}

func TestDiscoverIsLazyAndVersioned(t *testing.T) {
	path := fixtureDB(t)
	handles, err := (Source{}).Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(handles) != 2 {
		t.Fatalf("discovered %d handles, want 2", len(handles))
	}
	h := findHandle(handles, "sess_1")
	if h.Load == nil {
		t.Fatal("sess_1 not discovered")
	}
	if h.Content != nil || h.Version == "" {
		t.Fatal("handle was not lazy/versioned")
	}
	content, err := h.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "Fix the login bug") || !strings.Contains(string(content), "sess_1") {
		t.Fatalf("loaded document is missing session rows: %s", content)
	}

	execDB(t, path, `UPDATE messages SET active = 0 WHERE id = 3`)
	changed, err := (Source{}).Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	if findHandle(changed, "sess_1").Version == h.Version {
		t.Fatal("changing a message flag did not change the version")
	}

	execDB(t, path, `INSERT INTO messages (session_id, role, content, timestamp) VALUES ('sess_1', 'user', 'another message', 1005.0)`)
	added, err := (Source{}).Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	if findHandle(added, "sess_1").Version == findHandle(changed, "sess_1").Version {
		t.Fatal("adding a message did not change the version")
	}
}
