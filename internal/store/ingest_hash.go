package store

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/jsonwrite"
	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// hashVersion changes whenever the stored form of a conversation changes, so
// a new version re-ingests everything once.
const hashVersion = "go-2"

// contentHash identifies the stored form of a conversation.
//
// The non-raw fields are hashed as the JSON json.Marshal renders for a
// Conversation with RawEvents cleared, but written straight into the hash
// instead of allocating that whole JSON document. Raw events are hashed byte
// for byte: json.Marshal would compact them, and differently formatted copies
// of an event (original bytes versus a legacy re-serialization) must not
// count as the same stored conversation.
func contentHash(conv *model.Conversation) (string, error) {
	h := sha256.New()
	if _, err := h.Write([]byte(hashVersion + "\x00")); err != nil {
		return "", err
	}
	if err := writeConversationJSON(h, conv); err != nil {
		return "", fmt.Errorf("hash %s: %w", conv.SourceNativeID, err)
	}
	for _, raw := range conv.RawEvents {
		if _, err := h.Write([]byte{0}); err != nil {
			return "", err
		}
		if _, err := h.Write(raw); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeConversationJSON(w io.Writer, conv *model.Conversation) error {
	write := func(s string) error {
		_, err := io.WriteString(w, s)
		return err
	}
	if err := write(`{"SourceNativeID":`); err != nil {
		return err
	}
	if err := jsonwrite.WriteString(w, conv.SourceNativeID); err != nil {
		return err
	}
	if err := write(`,"Title":`); err != nil {
		return err
	}
	if err := writeNullableString(w, conv.Title); err != nil {
		return err
	}
	if err := write(`,"Project":`); err != nil {
		return err
	}
	if err := writeNullableString(w, conv.Project); err != nil {
		return err
	}
	if err := write(`,"StartedAt":`); err != nil {
		return err
	}
	if err := writeNullableTime(w, conv.StartedAt); err != nil {
		return err
	}
	if err := write(`,"EndedAt":`); err != nil {
		return err
	}
	if err := writeNullableTime(w, conv.EndedAt); err != nil {
		return err
	}
	if err := write(`,"Messages":`); err != nil {
		return err
	}
	if conv.Messages == nil {
		if err := write("null"); err != nil {
			return err
		}
	} else {
		if err := write("["); err != nil {
			return err
		}
		for i := range conv.Messages {
			if i > 0 {
				if err := write(","); err != nil {
					return err
				}
			}
			if err := writeMessageJSON(w, &conv.Messages[i]); err != nil {
				return err
			}
		}
		if err := write("]"); err != nil {
			return err
		}
	}
	if err := write(`,"RawPath":`); err != nil {
		return err
	}
	if err := jsonwrite.WriteString(w, conv.RawPath); err != nil {
		return err
	}
	if err := write(`,"Metadata":`); err != nil {
		return err
	}
	if err := jsonwrite.WriteValue(w, conv.Metadata); err != nil {
		return err
	}
	return write(`,"RawEvents":null}`)
}

func writeMessageJSON(w io.Writer, m *model.Message) error {
	write := func(s string) error {
		_, err := io.WriteString(w, s)
		return err
	}
	if err := write(`{"SourceNativeID":`); err != nil {
		return err
	}
	if err := writeNullableString(w, m.SourceNativeID); err != nil {
		return err
	}
	if err := write(`,"ParentSourceNativeID":`); err != nil {
		return err
	}
	if err := writeNullableString(w, m.ParentSourceNativeID); err != nil {
		return err
	}
	if err := write(`,"Role":`); err != nil {
		return err
	}
	if err := jsonwrite.WriteString(w, string(m.Role)); err != nil {
		return err
	}
	if err := write(`,"Model":`); err != nil {
		return err
	}
	if err := writeNullableString(w, m.Model); err != nil {
		return err
	}
	if err := write(`,"CreatedAt":`); err != nil {
		return err
	}
	if err := writeNullableTime(w, m.CreatedAt); err != nil {
		return err
	}
	if err := write(`,"Blocks":`); err != nil {
		return err
	}
	if m.Blocks == nil {
		if err := write("null"); err != nil {
			return err
		}
	} else {
		if err := write("["); err != nil {
			return err
		}
		for i := range m.Blocks {
			if i > 0 {
				if err := write(","); err != nil {
					return err
				}
			}
			if err := writeBlockJSON(w, &m.Blocks[i]); err != nil {
				return err
			}
		}
		if err := write("]"); err != nil {
			return err
		}
	}
	if err := write(`,"Metadata":`); err != nil {
		return err
	}
	if err := jsonwrite.WriteValue(w, m.Metadata); err != nil {
		return err
	}
	return write("}")
}

func writeBlockJSON(w io.Writer, b *model.Block) error {
	write := func(s string) error {
		_, err := io.WriteString(w, s)
		return err
	}
	if err := write(`{"Type":`); err != nil {
		return err
	}
	if err := jsonwrite.WriteString(w, string(b.Type)); err != nil {
		return err
	}
	if err := write(`,"Text":`); err != nil {
		return err
	}
	if err := writeNullableString(w, b.Text); err != nil {
		return err
	}
	if err := write(`,"ToolName":`); err != nil {
		return err
	}
	if err := writeNullableString(w, b.ToolName); err != nil {
		return err
	}
	if err := write(`,"ToolUseID":`); err != nil {
		return err
	}
	if err := writeNullableString(w, b.ToolUseID); err != nil {
		return err
	}
	if err := write(`,"Payload":`); err != nil {
		return err
	}
	if err := jsonwrite.WriteValue(w, b.Payload); err != nil {
		return err
	}
	return write("}")
}

func writeNullableString(w io.Writer, p *string) error {
	if p == nil {
		_, err := io.WriteString(w, "null")
		return err
	}
	return jsonwrite.WriteString(w, *p)
}

func writeNullableTime(w io.Writer, t *time.Time) error {
	if t == nil {
		_, err := io.WriteString(w, "null")
		return err
	}
	b, err := t.MarshalJSON()
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}
