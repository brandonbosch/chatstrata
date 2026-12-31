package golden

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/cli"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// TestLegacyObservations checks that the observations `import-legacy` of
// earlier versions wrote still project to the same archive as ingesting the
// sources, for every adapter. They are built from the golden output: each
// conversation's raw events, re-serialized one per line.
func TestLegacyObservations(t *testing.T) {
	for _, name := range []string{"claude_code", "codex_cli", "omp", "claude_export", "opencode", "hermes_agent"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(specDir, "expected", name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			var expected struct {
				Conversations []map[string]any `json:"conversations"`
			}
			if err := json.Unmarshal(raw, &expected); err != nil {
				t.Fatal(err)
			}

			db := filepath.Join(t.TempDir(), "chatstrata-go.sqlite")
			appendLegacy(t, store.LogDir(db), expected.Conversations)
			var stdout, stderr bytes.Buffer
			args := []string{"rebuild", "--db", db, "--raw-events"}
			if code := cli.Run(context.Background(), args, &stdout, &stderr); code != 0 {
				t.Fatalf("rebuild: exit %d\n%s%s", code, stdout.String(), stderr.String())
			}

			actual, err := Dump(context.Background(), db, nil)
			if err != nil {
				t.Fatal(err)
			}
			want := normalize(t, raw)
			if name == "opencode" {
				// The Python archive keeps OpenCode's session row only in the
				// conversations table, so a legacy import has no title.
				for _, c := range want.(map[string]any)["conversations"].([]any) {
					c.(map[string]any)["title"] = nil
				}
			}
			compare(t, want, normalize(t, mustMarshal(t, actual)))
		})
	}
}

// appendLegacy logs each conversation as import-legacy did.
func appendLegacy(t *testing.T, logDir string, convs []map[string]any) {
	t.Helper()
	l, err := obslog.Open(logDir)
	if err != nil {
		t.Fatal(err)
	}
	var out []*obslog.Observation
	for _, c := range convs {
		var content bytes.Buffer
		for _, ev := range c["raw_events"].([]any) {
			payload, err := json.Marshal(ev.(map[string]any)["payload"])
			if err != nil {
				t.Fatal(err)
			}
			content.Write(payload)
			content.WriteByte('\n')
		}
		rawPath, _ := c["raw_path"].(string)
		project, _ := c["project"].(string)
		out = append(out, &obslog.Observation{
			Source: c["source_id"].(string), Locator: c["source_native_id"].(string),
			Kind: obslog.Snapshot, Legacy: true, Path: rawPath, ProjectHint: project,
			Content: content.Bytes(),
		})
	}
	if _, err := l.Append(out); err != nil {
		t.Fatal(err)
	}
}
