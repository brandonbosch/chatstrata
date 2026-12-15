package hermes

import (
	"context"
	"fmt"

	"github.com/brandonbosch/chatstrata/v2/internal/sources/srcutil"
)

// document is what the log holds for one session: its rows, as read.
type document struct {
	Session  srcutil.Row   `json:"session"`
	Messages []srcutil.Row `json:"messages"`
}

func loadSession(ctx context.Context, path, id string) ([]byte, error) {
	db, err := srcutil.OpenSQLite(path)
	if err != nil {
		return nil, fmt.Errorf("the Hermes state database is not readable: %s (%w)", path, err)
	}
	defer func() { _ = db.Close() }()
	sessions, err := srcutil.QueryRows(ctx, db, "SELECT * FROM sessions WHERE id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("read session %s from %s: %w", id, path, err)
	}
	if len(sessions) == 0 {
		return nil, fmt.Errorf("session %s is no longer in %s", id, path)
	}
	doc := document{Session: sessions[0]}
	if doc.Messages, err = srcutil.QueryRows(ctx, db,
		"SELECT * FROM messages WHERE session_id = ? ORDER BY timestamp, id", id); err != nil {
		return nil, fmt.Errorf("read messages of %s from %s: %w", id, path, err)
	}
	return marshalDocument(doc)
}

func marshalDocument(doc document) ([]byte, error) {
	dst := []byte(`{"session":`)
	var err error
	dst, err = doc.Session.AppendJSON(dst)
	if err != nil {
		return nil, err
	}
	dst = append(dst, `,"messages":`...)
	dst, err = srcutil.AppendRowArray(dst, doc.Messages)
	if err != nil {
		return nil, err
	}
	return append(dst, '}'), nil
}
