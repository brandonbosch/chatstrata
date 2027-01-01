package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// removeChanged deletes the stored rows of a conversation from the first one
// that differs from rows, and returns how many leading messages and raw
// events stay.
func (s *Store) removeChanged(ctx context.Context, source string, conv *model.Conversation, rows *convRows) (keep, keepEvents int, err error) {
	keep, stored, err := s.storedMessagePrefix(ctx, rows)
	if err != nil {
		return 0, 0, fmt.Errorf("compare messages: %w", err)
	}
	if keep < stored {
		const tail = `message_id IN (SELECT id FROM messages WHERE conversation_id = ? AND sequence_index >= ?)`
		for _, q := range []string{
			`DELETE FROM message_embeddings WHERE ` + tail,
			`DELETE FROM attachments WHERE ` + tail,
			`DELETE FROM content_blocks WHERE ` + tail,
			`DELETE FROM messages WHERE conversation_id = ? AND sequence_index >= ?`,
		} {
			if _, err := s.Exec(ctx, q, rows.convID, keep); err != nil {
				return 0, 0, fmt.Errorf("remove changed messages: %w", err)
			}
		}
	}
	// Without RawEvents, rows has none and any stored ones go (ADR 0011).
	if s.RawEvents {
		if keepEvents, err = s.storedEventPrefix(ctx, source, conv, rows); err != nil {
			return 0, 0, fmt.Errorf("compare raw events: %w", err)
		}
	}
	if _, err := s.Exec(ctx, `
		DELETE FROM raw_events WHERE source_id = ? AND source_native_conversation_id = ?
		AND coalesce(line_number >= ?, true)`, source, conv.SourceNativeID, keepEvents); err != nil {
		return 0, 0, fmt.Errorf("remove changed raw events: %w", err)
	}
	return keep, keepEvents, nil
}

// storedMessagePrefix returns how many leading messages (with their blocks)
// are stored exactly as rows would store them, and how many are stored.
func (s *Store) storedMessagePrefix(ctx context.Context, rows *convRows) (keep, stored int, err error) {
	q, err := s.conn.QueryContext(ctx, `
		SELECT m.sequence_index, m.id, m.source_native_id, m.parent_message_id,
		       m.role, m.model, m.created_at, m.metadata,
		       cb.id, cb.type, cb.text, cb.tool_name, cb.tool_use_id, cb.payload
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
		if matching = matching && stored < len(rows.messages) && cur.equal(&rows.messages[stored]); matching {
			keep++
		}
		stored++
		cur = nil
	}
	for q.Next() {
		var seq int
		var m messageRow
		var id, typ sql.NullString
		var b blockRow
		if err := q.Scan(&seq, &m.id, &m.nativeID, &m.parent, &m.role, &m.model, &m.createdAt, &m.metadata,
			&id, &typ, &b.text, &b.toolName, &b.toolUseID, &b.payload); err != nil {
			return 0, 0, err
		}
		if cur == nil || seq != stored {
			finish()
			if seq != stored { // a gap: nothing after it can be kept
				matching = false
				stored = seq
			}
			cur = &m
		}
		if id.Valid {
			b.id, b.typ = id.String, typ.String
			cur.blocks = append(cur.blocks, b)
		}
	}
	finish()
	return keep, stored, q.Err()
}

func (m *messageRow) equal(o *messageRow) bool {
	return m.id == o.id && m.nativeID == o.nativeID && m.parent == o.parent && m.role == o.role &&
		m.model == o.model && m.createdAt == o.createdAt && m.metadata == o.metadata &&
		slices.Equal(m.blocks, o.blocks)
}

// storedEventPrefix returns how many leading raw events are stored exactly as
// rows would store them.
func (s *Store) storedEventPrefix(ctx context.Context, source string, conv *model.Conversation, rows *convRows) (keep int, err error) {
	q, err := s.conn.QueryContext(ctx, `
		SELECT line_number, id, raw_path, payload FROM raw_events
		WHERE source_id = ? AND source_native_conversation_id = ?
		ORDER BY line_number`, source, conv.SourceNativeID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = q.Close() }()
	for q.Next() {
		var line sql.NullInt64
		var id string
		var path, payload sql.NullString
		if err := q.Scan(&line, &id, &path, &payload); err != nil {
			return 0, err
		}
		if !line.Valid || int(line.Int64) != keep || keep >= len(rows.events) ||
			id != rawEventID(rows.convID, keep) || path.String != conv.RawPath || payload.String != rows.events[keep] {
			break
		}
		keep++
	}
	return keep, q.Err()
}

// deleteConversation removes a conversation and everything under it.
func (s *Store) deleteConversation(ctx context.Context, source, nativeID, convID string) error {
	const inConversation = `message_id IN (SELECT id FROM messages WHERE conversation_id = ?)`
	for _, q := range []string{
		`DELETE FROM divergences WHERE conversation_id = ?`,
		`DELETE FROM evidence_state WHERE conversation_id = ?`,
		`DELETE FROM git_evidence WHERE conversation_id = ?`,
		`DELETE FROM check_runs WHERE conversation_id = ?`,
		`DELETE FROM message_embeddings WHERE ` + inConversation,
		`DELETE FROM attachments WHERE ` + inConversation,
		`DELETE FROM content_blocks WHERE ` + inConversation,
		`DELETE FROM messages WHERE conversation_id = ?`,
		`DELETE FROM conversations WHERE id = ?`,
	} {
		if _, err := s.Exec(ctx, q, convID); err != nil {
			return err
		}
	}
	_, err := s.Exec(ctx, `DELETE FROM raw_events WHERE source_id = ? AND source_native_conversation_id = ?`, source, nativeID)
	return err
}
