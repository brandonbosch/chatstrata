package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// Action says what Ingest did with a conversation.
type Action int

const (
	Unchanged Action = iota
	Inserted
	// Updated means the stored conversation was brought up to date in place.
	Updated
)

// EnsureSource registers a source, or refreshes its version and timestamp.
func (s *Store) EnsureSource(ctx context.Context, src model.Source) error {
	now := Now()
	_, err := s.Exec(ctx, `
		INSERT INTO sources (id, name, adapter_version, first_seen, last_ingested)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			adapter_version = excluded.adapter_version,
			last_ingested = excluded.last_ingested`,
		src.Name(), src.DisplayName(), src.Version(), now, now)
	if err != nil {
		return fmt.Errorf("register source %s: %w", src.Name(), err)
	}
	return nil
}

// Ingest stores a conversation, replacing any earlier version of it, in one
// transaction.
//
// An unchanged conversation (same content hash) only has its mtime refreshed.
// A changed one keeps the stored messages and raw events that are already
// exactly what it would write (the usual case: a transcript that grew), and
// rewrites only the rows after the first difference, so an active session
// doesn't rewrite its whole history, search index included, on every sync.
// Ids are deterministic, so the result is the same rows a fresh insert would
// write. Redactions are applied before anything is compared or written.
func (s *Store) Ingest(ctx context.Context, source string, conv *model.Conversation, mtime *float64) (action Action, err error) {
	hash, err := contentHash(conv)
	if err != nil {
		return Unchanged, err
	}
	err = s.Atomic(ctx, func() error {
		action, err = s.ingest(ctx, source, conv, hash, mtime)
		return err
	})
	if err != nil {
		return Unchanged, fmt.Errorf("store %s: %w", conv.SourceNativeID, err)
	}
	return action, nil
}

func (s *Store) ingest(ctx context.Context, source string, conv *model.Conversation, hash string, mtime *float64) (Action, error) {
	var existingID, storedHash sql.NullString
	err := s.conn.QueryRowContext(ctx, `
		SELECT id, content_hash FROM conversations
		WHERE source_id = ? AND source_native_id = ?`, source, conv.SourceNativeID).
		Scan(&existingID, &storedHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Unchanged, fmt.Errorf("look up: %w", err)
	}
	if existingID.Valid && storedHash.String == hash {
		_, err := s.Exec(ctx, `UPDATE conversations SET source_file_mtime = ?, raw_path = ? WHERE id = ?`,
			mtime, conv.RawPath, existingID.String)
		return Unchanged, err
	}

	rows, redacted, err := s.buildRows(ctx, conversationID(source, conv.SourceNativeID), conv)
	if err != nil {
		return Unchanged, err
	}
	metadata, err := json.Marshal(nonNil(conv.Metadata))
	if err != nil {
		return Unchanged, fmt.Errorf("encode metadata: %w", err)
	}

	action, keep, keepEvents := Inserted, 0, 0
	if existingID.Valid {
		action = Updated
		if keep, keepEvents, err = s.removeChanged(ctx, source, conv, rows); err != nil {
			return Unchanged, err
		}
		if _, err := s.Exec(ctx, `
			UPDATE conversations SET
				title = ?, project = ?, started_at = ?, ended_at = ?, message_count = ?,
				content_hash = ?, raw_path = ?, metadata = ?, source_file_mtime = ?
			WHERE id = ?`,
			rows.title, conv.Project, TimeOf(conv.StartedAt), TimeOf(conv.EndedAt), len(conv.Messages),
			hash, conv.RawPath, string(metadata), mtime, rows.convID); err != nil {
			return Unchanged, fmt.Errorf("update conversation: %w", err)
		}
	} else if _, err := s.Exec(ctx, `
		INSERT INTO conversations (
			id, source_id, source_native_id, title, project, started_at, ended_at,
			message_count, content_hash, raw_path, metadata, ingested_at, source_file_mtime
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rows.convID, source, conv.SourceNativeID, rows.title, conv.Project,
		TimeOf(conv.StartedAt), TimeOf(conv.EndedAt), len(conv.Messages), hash,
		conv.RawPath, string(metadata), Now(), mtime); err != nil {
		return Unchanged, fmt.Errorf("insert conversation: %w", err)
	}

	if err := s.insertRows(ctx, source, conv, rows, keep, keepEvents); err != nil {
		return Unchanged, err
	}
	s.Redacted += redacted
	return action, nil
}

// convRows are the rows of a conversation as they are stored. Comparing them
// with stored rows decides what an update keeps.
type convRows struct {
	convID   string
	title    sql.NullString
	messages []messageRow
	events   []string // nil unless the store writes raw events
}

type messageRow struct {
	id        string
	nativeID  sql.NullString
	parent    sql.NullString
	role      string
	model     sql.NullString
	createdAt sql.NullString // in the stored form
	metadata  sql.NullString
	blocks    []blockRow
}

type blockRow struct {
	id, typ            string
	text, toolName     sql.NullString
	toolUseID, payload sql.NullString
}

// nulSymbol stands in for a NUL character in stored text.
const nulSymbol = "\u2400"

// buildRows lays out the rows of conv, with the archive redactions applied,
// and counts the values they changed.
func (s *Store) buildRows(ctx context.Context, convID string, conv *model.Conversation) (*convRows, int, error) {
	nativeIDs := make([]*string, len(conv.Messages))
	for i, m := range conv.Messages {
		nativeIDs[i] = m.SourceNativeID
	}
	ids := messageIDs(convID, nativeIDs)
	// Parents resolve to messages in the same conversation only.
	byNative := make(map[string]string, len(ids))
	for i, native := range nativeIDs {
		if native != nil {
			if _, dup := byNative[*native]; !dup {
				byNative[*native] = ids[i]
			}
		}
	}

	redact, err := s.redactor(ctx)
	if err != nil {
		return nil, 0, err
	}
	redacted := 0
	overlay := func(kind, id string, v *sql.NullString) error {
		if !v.Valid {
			return nil
		}
		original := v.String
		if redact != nil {
			var err error
			if v.String, err = redact(kind, id, v.String); err != nil {
				return err
			}
		}
		// SQLite's length, substr and LIKE stop at a NUL, hiding the rest
		// from every query. Redactions recorded from the source text match
		// it before the replacement, ones from a later scan after it.
		changed := v.String != original
		if strings.ContainsRune(v.String, 0) {
			v.String = strings.ReplaceAll(v.String, "\x00", nulSymbol)
			if redact != nil {
				before := v.String
				var err error
				if v.String, err = redact(kind, id, v.String); err != nil {
					return err
				}
				changed = changed || v.String != before
			}
		}
		if changed {
			redacted++
		}
		return nil
	}

	r := &convRows{convID: convID, title: nullString(conv.Title), messages: make([]messageRow, len(conv.Messages))}
	if err := overlay(TargetConversationTitle, convID, &r.title); err != nil {
		return nil, 0, err
	}
	for i, m := range conv.Messages {
		row := &r.messages[i]
		row.id = ids[i]
		row.nativeID = nullString(m.SourceNativeID)
		if m.ParentSourceNativeID != nil {
			if id, ok := byNative[*m.ParentSourceNativeID]; ok {
				row.parent = sql.NullString{String: id, Valid: true}
			}
		}
		row.role = string(m.Role)
		row.model = nullString(m.Model)
		if t := TimeOf(m.CreatedAt); t.Valid {
			row.createdAt = sql.NullString{String: t.String(), Valid: true}
		}
		var err error
		if row.metadata, err = jsonText(m.Metadata, true); err != nil {
			return nil, 0, err
		}
		row.blocks = make([]blockRow, len(m.Blocks))
		for j, b := range m.Blocks {
			payload, err := jsonText(b.Payload, false)
			if err != nil {
				return nil, 0, err
			}
			br := &row.blocks[j]
			*br = blockRow{
				id: blockID(ids[i], j), typ: string(b.Type),
				text: nullString(b.Text), toolName: nullString(b.ToolName),
				toolUseID: nullString(b.ToolUseID), payload: payload,
			}
			if err := overlay(TargetBlockText, br.id, &br.text); err != nil {
				return nil, 0, err
			}
			if err := overlay(TargetBlockPayload, br.id, &br.payload); err != nil {
				return nil, 0, err
			}
		}
	}
	if !s.RawEvents {
		return r, redacted, nil
	}
	r.events = make([]string, len(conv.RawEvents))
	for line, raw := range conv.RawEvents {
		// Stored compacted, as json.Marshal renders it.
		b, err := json.Marshal(raw)
		if err != nil {
			return nil, 0, fmt.Errorf("encode raw event %d: %w", line, err)
		}
		v := sql.NullString{String: string(b), Valid: true}
		if err := overlay(TargetRawEventPayload, rawEventID(convID, line), &v); err != nil {
			return nil, 0, err
		}
		r.events[line] = v.String
	}
	return r, redacted, nil
}

// insertRows writes the messages from index fromMsg on, with their content
// blocks, and the raw events from line fromEvent on.
func (s *Store) insertRows(ctx context.Context, source string, conv *model.Conversation, rows *convRows, fromMsg, fromEvent int) error {
	for i := fromMsg; i < len(rows.messages); i++ {
		m := &rows.messages[i]
		if _, err := s.Exec(ctx, `
			INSERT INTO messages (id, conversation_id, source_native_id, parent_message_id, role, model, created_at, sequence_index, metadata)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.id, rows.convID, m.nativeID, m.parent, m.role, m.model, m.createdAt, i, m.metadata); err != nil {
			return fmt.Errorf("insert message %d: %w", i, err)
		}
		for j, b := range m.blocks {
			if _, err := s.Exec(ctx, `
				INSERT INTO content_blocks (id, message_id, block_index, type, text, tool_name, tool_use_id, payload)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				b.id, m.id, j, b.typ, b.text, b.toolName, b.toolUseID, b.payload); err != nil {
				return fmt.Errorf("insert block %d of message %d: %w", j, i, err)
			}
		}
	}
	now := Now()
	for line := fromEvent; line < len(rows.events); line++ {
		if _, err := s.Exec(ctx, `
			INSERT INTO raw_events (id, source_id, source_native_conversation_id, raw_path, line_number, payload, ingested_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			rawEventID(rows.convID, line), source, conv.SourceNativeID, conv.RawPath, line, rows.events[line], now); err != nil {
			return fmt.Errorf("insert raw event %d: %w", line, err)
		}
	}
	return nil
}

// jsonText encodes a JSON column value. An empty map is NULL unless keepEmpty
// is set (empty metadata is stored as {} but empty block payloads as NULL).
func jsonText(m map[string]any, keepEmpty bool) (sql.NullString, error) {
	if len(m) == 0 {
		if !keepEmpty {
			return sql.NullString{}, nil
		}
		return sql.NullString{String: "{}", Valid: true}, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("encode JSON column: %w", err)
	}
	return sql.NullString{String: string(b), Valid: true}, nil
}

func nonNil(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func nullString(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}
