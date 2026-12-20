package store

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// dropRawEvents removes the projection copies of a conversation's raw events.
// The observation log still holds the source bytes (ADR 0011).
func (s *Store) dropRawEvents(ctx context.Context, source, nativeID string) error {
	if _, err := s.conn.ExecContext(ctx, `
		DELETE FROM raw_events WHERE source_id = ? AND source_native_conversation_id = ?`,
		source, nativeID); err != nil {
		return fmt.Errorf("remove raw events of %s: %w", nativeID, err)
	}
	return nil
}

func md5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

type storedBlock struct {
	id, typ             string
	textPresent         bool
	textMD5             string
	toolName, toolUseID sql.NullString
	payloadPresent      bool
	payloadMD5          string
}

type storedMessage struct {
	id        string
	nativeID  sql.NullString
	parent    sql.NullString
	role      string
	model     sql.NullString
	createdAt *time.Time
	metadata  sql.NullString
	blocks    []storedBlock
}

func (m *storedMessage) equal(o *messageRow) bool {
	if m.id != o.id || m.nativeID != o.nativeID || m.parent != o.parent || m.role != o.role ||
		m.model != o.model || m.metadata != o.metadata || len(m.blocks) != len(o.blocks) {
		return false
	}
	if (m.createdAt == nil) != (o.createdAt == nil) || m.createdAt != nil && !m.createdAt.Equal(*o.createdAt) {
		return false
	}
	for i := range m.blocks {
		b, exp := &m.blocks[i], &o.blocks[i]
		if b.id != exp.id || b.typ != exp.typ || b.textPresent != exp.text.Valid ||
			b.toolName != exp.toolName || b.toolUseID != exp.toolUseID || b.payloadPresent != exp.payload.Valid {
			return false
		}
		if b.textPresent && b.textMD5 != md5Hex([]byte(exp.text.String)) {
			return false
		}
		if b.payloadPresent && b.payloadMD5 != md5Hex([]byte(exp.payload.String)) {
			return false
		}
	}
	return true
}

// storedMessagePrefix returns how many leading messages (with their blocks)
// are stored exactly as rows would store them, and how many are stored. Large
// text and payload columns are compared by SQL md5 so stored content does not
// have to be copied into Go for the comparison.
func (s *Store) storedMessagePrefix(ctx context.Context, rows *convRows) (keep, stored int, err error) {
	q, err := s.conn.QueryContext(ctx, `
		SELECT m.sequence_index, m.id, m.source_native_id, m.parent_message_id,
		       m.role, m.model, m.created_at, m.metadata::VARCHAR,
		       cb.id, cb.type, cb.text IS NOT NULL, md5(cb.text),
		       cb.tool_name, cb.tool_use_id, cb.payload IS NOT NULL, md5(cb.payload::VARCHAR)
		FROM messages m
		LEFT JOIN content_blocks cb ON cb.message_id = m.id
		WHERE m.conversation_id = ?
		ORDER BY m.sequence_index, cb.block_index`, rows.convID)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = q.Close() }()

	matching := true
	var cur *storedMessage
	finish := func() {
		if cur == nil {
			return
		}
		if matching && stored < len(rows.messages) && cur.equal(&rows.messages[stored]) {
			keep++
		} else {
			matching = false
		}
		stored++
		cur = nil
	}
	for q.Next() {
		var seq int
		var m storedMessage
		var created sql.NullTime
		var blockID, blockType, textMD5, payloadMD5 sql.NullString
		var textPresent, payloadPresent bool
		var b storedBlock
		if err := q.Scan(&seq, &m.id, &m.nativeID, &m.parent, &m.role, &m.model, &created, &m.metadata,
			&blockID, &blockType, &textPresent, &textMD5, &b.toolName, &b.toolUseID,
			&payloadPresent, &payloadMD5); err != nil {
			return 0, 0, err
		}
		if cur == nil || seq != stored {
			finish()
			if seq != stored { // a gap: nothing after it can be kept
				matching = false
			}
			if created.Valid {
				t := created.Time.UTC()
				m.createdAt = &t
			}
			cur = &m
		}
		if blockID.Valid {
			b.id, b.typ = blockID.String, blockType.String
			b.textPresent, b.textMD5 = textPresent, textMD5.String
			b.payloadPresent, b.payloadMD5 = payloadPresent, payloadMD5.String
			cur.blocks = append(cur.blocks, b)
		}
	}
	finish()
	return keep, stored, q.Err()
}

// storedEventPrefix returns how many leading raw events are stored exactly as
// rows would store them, and how many are stored. Payloads are compared by
// SQL md5 so the stored raw JSON does not have to be copied into Go.
func (s *Store) storedEventPrefix(ctx context.Context, source string, conv *model.Conversation, rows *convRows) (keep, stored int, err error) {
	q, err := s.conn.QueryContext(ctx, `
		SELECT line_number, id, raw_path, payload IS NOT NULL, md5(payload::VARCHAR) FROM raw_events
		WHERE source_id = ? AND source_native_conversation_id = ?
		ORDER BY line_number`, source, conv.SourceNativeID)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = q.Close() }()
	matching := true
	for q.Next() {
		var line sql.NullInt64
		var id string
		var path sql.NullString
		var hasPayload bool
		var payloadMD5 sql.NullString
		if err := q.Scan(&line, &id, &path, &hasPayload, &payloadMD5); err != nil {
			return 0, 0, err
		}
		matching = matching && line.Valid && int(line.Int64) == stored && stored < len(conv.RawEvents) &&
			id == rawEventID(rows.convID, stored) && path.Valid && path.String == conv.RawPath && hasPayload
		if matching {
			// The driver stores a JSON column as json.Marshal renders it
			// (compacted), so compare with that rather than the original bytes.
			want, err := json.Marshal(conv.RawEvents[stored])
			if err != nil {
				return 0, 0, fmt.Errorf("encode raw event %d: %w", stored, err)
			}
			matching = payloadMD5.Valid && payloadMD5.String == md5Hex(want)
		}
		if matching {
			keep++
		}
		stored++
	}
	return keep, stored, q.Err()
}
