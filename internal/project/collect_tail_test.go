package project

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/redact"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// snapshotSource is a file source that is logged as snapshots, like omp. Each
// line becomes a message.
type snapshotSource struct{ appendSource }

func (snapshotSource) AppendOnly() bool { return false }
func (snapshotSource) Parse(h model.Handle, content []byte) (*model.Conversation, error) {
	conv := &model.Conversation{SourceNativeID: h.SourceNativeID, RawPath: h.Path, Metadata: map[string]any{}}
	for i, line := range bytes.Split(bytes.TrimSpace(content), []byte("\n")) {
		var ev struct{ Text string }
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, err
		}
		id := fmt.Sprintf("m%d", i)
		conv.Messages = append(conv.Messages, model.Message{SourceNativeID: &id, Role: model.RoleUser,
			Blocks: []model.Block{{Type: "text", Text: &ev.Text}}})
	}
	return conv, nil
}

func testEngine(t *testing.T, usernames ...string) *redact.Engine {
	t.Helper()
	policy := redact.DefaultPolicy()
	policy.DisableLocalUsername = true
	policy.Usernames = usernames
	engine, err := redact.NewEngine(policy)
	if err != nil {
		t.Fatal(err)
	}
	return engine
}

func appendFile(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// archivedTexts projects everything pending and returns the message texts.
func archivedTexts(t *testing.T, p *Projector) string {
	t.Helper()
	ctx := context.Background()
	if stats, err := p.CatchUp(ctx, false, io.Discard); err != nil || stats.Failed > 0 {
		t.Fatalf("catch up: %+v, %v", stats, err)
	}
	var texts string
	if err := p.Store.Conn().QueryRowContext(ctx, `
		SELECT coalesce(string_agg(cb.text, '|' ORDER BY m.sequence_index), '')
		FROM content_blocks cb JOIN messages m ON m.id = cb.message_id`).Scan(&texts); err != nil {
		t.Fatal(err)
	}
	return texts
}

func TestSnapshotSourceLogsOnlyGrowth(t *testing.T) {
	for _, redacting := range []bool{false, true} {
		t.Run(fmt.Sprintf("redact=%t", redacting), func(t *testing.T) {
			ctx := context.Background()
			p := collectProjector(t)
			src := snapshotSource{}
			p.Sources = map[string]model.Source{"test": src}
			if redacting {
				p.Redactor, p.RedactOnCollect = testEngine(t), true
			}
			path := filepath.Join(t.TempDir(), "s.jsonl")
			h := []model.Handle{{SourceNativeID: "s1", Path: path}}
			collect := func() {
				t.Helper()
				if res, err := p.Collect(ctx, src, h, true, io.Discard); err != nil || res.Logged != 1 {
					t.Fatalf("collect: %+v, %v", res, err)
				}
			}
			appendFile(t, path, `{"text":"one"}`+"\n")
			collect()
			appendFile(t, path, `{"text":"two bob@example.com"}`+"\n")
			collect()
			appendFile(t, path, `{"text":"three"}`+"\n"+`{"text":"unfin`)
			collect()

			obs := allObservations(t, p.Log)
			if len(obs) != 3 || obs[0].Kind != obslog.Snapshot || obs[0].FormatVersion != 1 {
				t.Fatalf("observations = %+v", obs)
			}
			for _, o := range obs[1:] {
				if o.Kind != obslog.Append || o.Base == "" || o.FormatVersion != 2 {
					t.Errorf("growth logged as %s, format %d", o.Kind, o.FormatVersion)
				}
			}
			if leaked := strings.Contains(string(obs[1].Content), "bob@"); leaked == redacting {
				t.Errorf("redact=%t but logged %q", redacting, obs[1].Content)
			}
			got := strings.Split(archivedTexts(t, p), "|")
			if len(got) != 3 || got[0] != "one" || got[2] != "three" {
				t.Fatalf("archived %q", got)
			}

			// An in-place rewrite replaces everything logged before it.
			if err := os.WriteFile(path, []byte(`{"text":"ONE"}`+"\n"+`{"text":"2"}`+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			collect()
			if got := archivedTexts(t, p); got != "ONE|2" {
				t.Errorf("after a rewrite the archive holds %q", got)
			}
		})
	}
}

func TestRedactedTailIsUsedOnlyWhenItIsSafe(t *testing.T) {
	src := appendSource{}
	key := obslog.Key{Source: "test", Locator: "c1"}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	h := model.Handle{SourceNativeID: "c1", Path: path}
	engine := testEngine(t)
	appendFile(t, path, `{"text":"alice@example.com zanzibar"}`+"\n")
	first := observe(src, h, key, store.CollectorState{}, false, true, engine, true)
	if first.err != nil || first.state.Tail == "" {
		t.Fatalf("first = %+v", first)
	}
	if strings.Contains(first.state.Tail, "alice") {
		t.Error("collector state holds content")
	}
	appendFile(t, path, `{"text":"zanzibar bob@example.com"}`+"\n")

	tail, ok := redactedTail(src, h, key, first.state, 1, engine, tailPolicy(engine, h))
	if !ok || tail.err != nil || strings.Contains(string(tail.obs.Content), "bob@") {
		t.Fatalf("tail = %+v ok=%t", tail, ok)
	}
	// The shortcut must log exactly what reading the whole file would.
	slowState := first.state
	slowState.Tail = ""
	slow := observe(src, h, key, slowState, true, true, engine, true)
	if slow.obs.Kind != obslog.Append || !bytes.Equal(slow.obs.Content, tail.obs.Content) ||
		slow.state.SHA256 != tail.state.SHA256 || slow.state.Tail != tail.state.Tail || slow.state.Length != tail.state.Length {
		t.Errorf("tail and whole-file collection disagree:\n%+v\n%+v", tail.state, slow.state)
	}

	// A new policy must reach the part that was already logged.
	changed := observe(src, h, key, first.state, true, true, testEngine(t, "zanzibar"), true)
	if changed.err != nil || changed.obs.Kind != obslog.Snapshot || strings.Contains(string(changed.obs.Content), "zanzibar") {
		t.Errorf("after a policy change: %+v", changed)
	}
}

func TestDamagedSegmentDoesNotStopCatchUp(t *testing.T) {
	ctx := context.Background()
	p := collectProjector(t)
	src := snapshotSource{}
	p.Sources = map[string]model.Source{"test": src}
	var segments []string
	for _, id := range []string{"a", "b"} {
		locs, err := p.Log.Append([]*obslog.Observation{{Source: "test", Locator: id, Kind: obslog.Snapshot, Content: []byte(`{"text":"` + id + `"}`)}})
		if err != nil {
			t.Fatal(err)
		}
		segments = append(segments, filepath.Join(p.Log.Root, locs[0].Segment))
	}
	good, err := os.ReadFile(segments[0])
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Clone(good)
	bad[len(bad)-1] ^= 0xff
	if err := os.WriteFile(segments[0], bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CatchUp(ctx, true, io.Discard); err == nil {
		t.Error("a rebuild accepted a damaged segment")
	}
	var errs bytes.Buffer
	stats, err := p.CatchUp(ctx, false, &errs)
	if err != nil || stats.Failed != 1 || stats.Stored != 1 || !strings.Contains(errs.String(), "damaged segment") {
		t.Fatalf("catch up: %+v, %v, %q", stats, err, errs.String())
	}
	if err := os.WriteFile(segments[0], good, 0o600); err != nil {
		t.Fatal(err)
	}
	if stats, err := p.CatchUp(ctx, false, io.Discard); err != nil || stats.Stored != 1 {
		t.Errorf("after repair: %+v, %v", stats, err)
	}
}
