package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

func TestContentHashMatchesJSONMarshal(t *testing.T) {
	start := time.Date(2026, 3, 4, 5, 6, 7, 12345000, time.UTC)
	end := start.Add(time.Hour)
	zone := time.FixedZone("plus2", 2*60*60)
	created := start.In(zone)
	empty := ""

	conv := &model.Conversation{
		SourceNativeID: "conv-\"x\" <&>",
		Title:          model.Ptr("title <tag> & \"quote\"\n"),
		Project:        &empty,
		StartedAt:      &start,
		EndedAt:        &end,
		RawPath:        "/tmp/a\nb.jsonl",
		Metadata: map[string]any{
			"z": "last", "a": []any{json.Number("12345678901234567890"), true, nil, "<&>"},
			"m": map[string]any{"k": "v\u2028\x01"},
		},
		Messages: []model.Message{
			{
				SourceNativeID: model.Ptr("m1"),
				Role:           model.RoleUser,
				CreatedAt:      &created,
				Blocks: []model.Block{
					{Type: model.BlockText, Text: model.Ptr("hello <world> & \"friends\"\n\x00"), ToolName: model.Ptr("t"), ToolUseID: model.Ptr("")},
					{Type: model.BlockToolUse, Payload: map[string]any{"b": 2, "a": []any{"x"}}},
				},
				Metadata: map[string]any{},
			},
			{
				Role:   model.RoleAssistant,
				Blocks: nil,
			},
		},
		RawEvents: []json.RawMessage{
			json.RawMessage(`{"b": 2, "a": [1]}`),
			json.RawMessage(`{"n": 1}`),
		},
	}

	got, err := contentHash(conv)
	if err != nil {
		t.Fatal(err)
	}

	shallow := *conv
	shallow.RawEvents = nil
	b, err := json.Marshal(&shallow)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	_, _ = h.Write([]byte(hashVersion + "\x00"))
	_, _ = h.Write(b)
	for _, raw := range conv.RawEvents {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(raw)
	}
	want := hex.EncodeToString(h.Sum(nil))
	if got != want {
		t.Fatalf("contentHash = %s, reference = %s\nreference JSON: %s", got, want, b)
	}

	noMessages := *conv
	noMessages.Messages = nil
	got, err = contentHash(&noMessages)
	if err != nil {
		t.Fatal(err)
	}
	shallow = noMessages
	shallow.RawEvents = nil
	b, err = json.Marshal(&shallow)
	if err != nil {
		t.Fatal(err)
	}
	h = sha256.New()
	_, _ = h.Write([]byte(hashVersion + "\x00"))
	_, _ = h.Write(b)
	for _, raw := range noMessages.RawEvents {
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(raw)
	}
	if want := hex.EncodeToString(h.Sum(nil)); got != want {
		t.Fatalf("nil Messages contentHash = %s, reference = %s", got, want)
	}
}
