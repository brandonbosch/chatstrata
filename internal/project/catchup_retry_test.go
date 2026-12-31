package project

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
)

// hookedSource calls hook before parsing, to interrupt a catch-up partway.
type hookedSource struct {
	model.Source
	hook func(locator string) error
}

func (h hookedSource) Parse(handle model.Handle, content []byte) (*model.Conversation, error) {
	if err := h.hook(handle.SourceNativeID); err != nil {
		return nil, err
	}
	return h.Source.Parse(handle, content)
}

// retryProjector returns a projector with conversations "a" and "b" logged but
// not yet caught up.
func retryProjector(t *testing.T) *Projector {
	t.Helper()
	l, err := obslog.Open(filepath.Join(t.TempDir(), "archive.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, locator := range []string{"a", "b"} {
		if _, err := l.Append([]*obslog.Observation{{
			Source: "claude_code", Locator: locator, Kind: obslog.Append, Content: []byte(evidenceCommit),
		}}); err != nil {
			t.Fatal(err)
		}
	}
	return evidenceProjector(t, l)
}

func withHook(hook func(string) error) map[string]model.Source {
	return map[string]model.Source{"claude_code": hookedSource{ported["claude_code"], hook}}
}

func wantRetry(t *testing.T, p *Projector, wantPending, wantStored int) {
	t.Helper()
	ctx := context.Background()
	if n, err := p.Store.CountPendingProjections(ctx); err != nil || n != wantPending {
		t.Fatalf("pending = %d, %v; want %d", n, err, wantPending)
	}
	if pending, err := p.HasPending(ctx); err != nil || !pending {
		t.Fatalf("HasPending = %v, %v; want true", pending, err)
	}
	p.Sources = ported
	var errs bytes.Buffer
	stats, err := p.CatchUp(ctx, false, &errs)
	if err != nil || stats.Failed != 0 || stats.Stored != wantStored {
		t.Fatalf("retry: %+v, %v, %s; want %d stored", stats, err, errs.String(), wantStored)
	}
	var messages int
	if err := p.Store.Conn().QueryRowContext(ctx, `SELECT count(*) FROM messages`).Scan(&messages); err != nil || messages != 2 {
		t.Fatalf("messages = %d, %v; want 2", messages, err)
	}
	if pending, err := p.HasPending(ctx); err != nil || pending {
		t.Fatalf("HasPending after retry = %v, %v; want false", pending, err)
	}
}

func TestCatchUpRetriesFailedConversation(t *testing.T) {
	p := retryProjector(t)
	p.Sources = withHook(func(locator string) error {
		if locator == "a" {
			return errors.New("out of memory")
		}
		return nil
	})
	// It is reported on every run, not only the first.
	for run, stored := range []int{1, 0} {
		var errs bytes.Buffer
		stats, err := p.CatchUp(context.Background(), false, &errs)
		if err != nil || stats.Failed != 1 || stats.Stored != stored || !strings.Contains(errs.String(), "out of memory") {
			t.Fatalf("run %d: %+v, %v, %q", run, stats, err, errs.String())
		}
	}
	wantRetry(t, p, 1, 1)
}

func TestCatchUpResumesAfterInterruption(t *testing.T) {
	p := retryProjector(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.Sources = withHook(func(string) error { cancel(); return nil })
	if _, err := p.CatchUp(ctx, false, &bytes.Buffer{}); err == nil {
		t.Fatal("interrupted catch-up succeeded")
	}
	wantRetry(t, p, 2, 2)
}

// A conversation projected before its redactions are replayed isn't finished.
func TestCatchUpKeepsPendingUntilOverlayApplied(t *testing.T) {
	p := retryProjector(t)
	notADir := filepath.Join(t.TempDir(), "redactions")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p.RedactionsDir = notADir
	if _, err := p.CatchUp(context.Background(), false, &bytes.Buffer{}); err == nil {
		t.Fatal("catch-up succeeded without its redaction overlay")
	}
	p.RedactionsDir = ""
	wantRetry(t, p, 2, 0)
}
