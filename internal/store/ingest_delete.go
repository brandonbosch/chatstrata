package store

import (
	"context"
	"fmt"
)

// deleteConversation removes a conversation and everything under it. Each
// statement runs in its own transaction: DuckDB checks foreign keys against
// committed data, so deleting children and parents in one transaction fails.
// If this is interrupted, the conversation row (and its stored mtime) is the
// last thing to go, so the next ingest re-parses it.
func (s *Store) deleteConversation(ctx context.Context, source, nativeID, convID string) error {
	const inConversation = `message_id IN (SELECT id FROM messages WHERE conversation_id = ?)`
	steps := []struct {
		sql  string
		args []any
	}{
		{`UPDATE conversations SET source_file_mtime = NULL, content_hash = NULL WHERE id = ?`, []any{convID}},
		{`DELETE FROM evidence_state WHERE conversation_id = ?`, []any{convID}},
		{`DELETE FROM git_evidence WHERE conversation_id = ?`, []any{convID}},
		{`DELETE FROM check_runs WHERE conversation_id = ?`, []any{convID}},
		{`DELETE FROM message_embeddings WHERE ` + inConversation, []any{convID}},
		{`DELETE FROM attachments WHERE ` + inConversation, []any{convID}},
		{`DELETE FROM content_blocks WHERE ` + inConversation, []any{convID}},
		{`DELETE FROM messages WHERE conversation_id = ?`, []any{convID}},
		{`DELETE FROM raw_events WHERE source_id = ? AND source_native_conversation_id = ?`, []any{source, nativeID}},
		{`DELETE FROM conversations WHERE id = ?`, []any{convID}},
	}
	for _, step := range steps {
		if _, err := s.conn.ExecContext(ctx, step.sql, step.args...); err != nil {
			return fmt.Errorf("remove old version of %s: %w", nativeID, err)
		}
	}
	return nil
}
