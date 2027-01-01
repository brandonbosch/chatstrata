package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/redact"
)

// A NUL is stored as a visible symbol, and redactions still apply whether
// they were recorded from the source text or from the stored one.
func TestIngestReplacesNULAfterRedaction(t *testing.T) {
	const original, stored = "a\x00secret", "a\u2400secret"
	span := func(text string) Redaction {
		sum := sha256.Sum256([]byte(text))
		start := strings.Index(text, "secret")
		return Redaction{Kind: TargetBlockText, InputSHA256: hex.EncodeToString(sum[:]),
			Spans: []redact.Span{{Start: start, End: len(text), RuleID: "r", Category: "X"}}}
	}
	for name, recorded := range map[string]string{"no redaction": "", "from source": original, "from stored": stored} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := openTestStore(t)
			conv := testConv(1)
			conv.Messages[0].Blocks[0].Text = model.Ptr(original)
			want := stored
			if recorded != "" {
				r := span(recorded)
				convID := conversationID("src", conv.SourceNativeID)
				r.ID = blockID(messageIDs(convID, []*string{conv.Messages[0].SourceNativeID})[0], 0)
				run := RedactionRun{ID: "run", CreatedAt: time.Unix(0, 0), Version: "v", Records: []Redaction{r}}
				if _, err := s.AddRedactionRun(ctx, run); err != nil {
					t.Fatal(err)
				}
				want = "a\u2400[REDACTED:X]"
			}
			if _, err := s.Ingest(ctx, "src", conv, nil); err != nil {
				t.Fatal(err)
			}
			var got string
			if err := s.conn.QueryRowContext(ctx, `SELECT text FROM content_blocks`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("stored %q, want %q", got, want)
			}
		})
	}
}
