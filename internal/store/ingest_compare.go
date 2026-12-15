package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// storedMessagePrefix returns how many leading messages (with their blocks)
// are stored exactly as rows would store them, and how many are stored.
func (s *Store) storedMessagePrefix(ctx context.Context, rows *convRows) (keep, stored int, err error) {
	q, err := s.conn.QueryContext(ctx, `
		SELECT m.sequence_index, m.id, m.source_native_id, m.parent_message_id,
		       m.role, m.model, m.created_at, m.metadata::VARCHAR,
		       cb.id, cb.type, cb.text, cb.tool_name, cb.tool_use_id, cb.payload::VARCHAR
		FROM messages m
		LEFT JOIN content_blocks cb ON cb.message_id = m.id
		WHERE m.conversation_id = ?
		ORDER BY m.sequence_index, cb.block_index`, rows.convID)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = q.Close() }()

	matching := true
	var cur *messageRow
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
		var m messageRow
		var created sql.NullTime
		var blockID, blockType sql.NullString
		var b blockRow
		if err := q.Scan(&seq, &m.id, &m.nativeID, &m.parent, &m.role, &m.model, &created, &m.metadata,
			&blockID, &blockType, &b.text, &b.toolName, &b.toolUseID, &b.payload); err != nil {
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
			cur.blocks = append(cur.blocks, b)
		}
	}
	finish()
	return keep, stored, q.Err()
}

// storedEventPrefix returns how many leading raw events are stored exactly as
// rows would store them, and how many are stored.
func (s *Store) storedEventPrefix(ctx context.Context, source string, conv *model.Conversation, rows *convRows) (keep, stored int, err error) {
	q, err := s.conn.QueryContext(ctx, `
		SELECT line_number, id, raw_path, payload::VARCHAR FROM raw_events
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
		var path, payload sql.NullString
		if err := q.Scan(&line, &id, &path, &payload); err != nil {
			return 0, 0, err
		}
		matching = matching && line.Valid && int(line.Int64) == stored && stored < len(conv.RawEvents) &&
			id == rawEventID(rows.convID, stored) && path.Valid && path.String == conv.RawPath && payload.Valid
		if matching {
			// The driver stores a JSON column as json.Marshal renders it
			// (compacted), so compare with that rather than the original bytes.
			want, err := json.Marshal(conv.RawEvents[stored])
			if err != nil {
				return 0, 0, fmt.Errorf("encode raw event %d: %w", stored, err)
			}
			matching = payload.String == string(want)
		}
		if matching {
			keep++
		}
		stored++
	}
	return keep, stored, q.Err()
}
