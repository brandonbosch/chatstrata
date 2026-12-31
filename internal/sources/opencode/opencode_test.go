package opencode

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureDB(t *testing.T, relative string) string {
	t.Helper()
	script, err := os.ReadFile(relative)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "opencode.db")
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

func TestDiscoverV1IsLazyAndVersioned(t *testing.T) {
	path := fixtureDB(t, "../../../spec/golden/inputs/opencode/opencode.sql")
	handles, err := (Source{}).Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(handles) != 1 {
		t.Fatalf("discovered %d handles, want 1", len(handles))
	}
	h := handles[0]
	if h.Content != nil {
		t.Fatal("Discover serialized the session eagerly")
	}
	if h.Version == "" || h.Load == nil {
		t.Fatal("lazy handle is missing its version or loader")
	}
	content, err := h.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), `"session"`) || !strings.Contains(string(content), "msg_asst001") {
		t.Fatalf("loaded document is missing session rows: %s", content)
	}

	execDB(t, path, `UPDATE session SET title = 'A changed title' WHERE id = 'ses_test001'`)
	changed, err := (Source{}).Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	if changed[0].Version == h.Version {
		t.Fatal("changing the session row did not change the version")
	}

	execDB(t, path, `UPDATE part SET time_updated = time_updated + 1, data = '{"type":"text","text":"changed"}' WHERE id = 'prt_text001'`)
	updated, err := (Source{}).Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	if updated[0].Version == changed[0].Version {
		t.Fatal("updating a part row did not change the version")
	}
	if content, err := updated[0].Load(); err != nil || !strings.Contains(string(content), "changed") {
		t.Fatalf("updated part not loaded: %v %s", err, content)
	}
}

func TestDiscoverV2IsLazyAndVersioned(t *testing.T) {
	path := fixtureDB(t, "../../../spec/golden/inputs/opencode_v2/opencode.sql")
	handles, err := (Source{}).Discover(path)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, h := range handles {
		if h.SourceNativeID != "ses_eed07b19affeqL6wrtBlxM40fP" {
			continue
		}
		found = true
		if h.Content != nil || h.Version == "" || h.Load == nil {
			t.Fatal("v2 handle was not lazy/versioned")
		}
		content, err := h.Load()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(content), `"session_v2"`) {
			t.Fatalf("v2 document missing session_v2: %s", content)
		}
		execDB(t, path, `UPDATE session_message SET time_updated = time_updated + 1 WHERE session_id = 'ses_eed07b19affeqL6wrtBlxM40fP' AND seq = 5`)
		changed, err := (Source{}).Discover(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changed {
			if c.SourceNativeID == h.SourceNativeID && c.Version == h.Version {
				t.Fatal("updating a v2 message did not change the version")
			}
		}
	}
	if !found {
		t.Fatal("v2 session not discovered")
	}
}
