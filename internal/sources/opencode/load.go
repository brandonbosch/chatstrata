package opencode

import (
	"context"
	"fmt"

	"github.com/brandonbosch/chatstrata/v2/internal/sources/srcutil"
)

// document is what the log holds for one session: its rows, as read.
type document struct {
	Session  srcutil.Row   `json:"session"`
	Messages []srcutil.Row `json:"messages"`
	Parts    []srcutil.Row `json:"parts"`
}

// loadV1 reads and serializes one 1.x session document.
func loadV1(ctx context.Context, path, id string) ([]byte, error) {
	db, err := srcutil.OpenSQLite(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	sessions, err := srcutil.QueryRows(ctx, db,
		"SELECT id, title, directory, time_created, time_updated FROM session WHERE id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("read session %s from %s: %w", id, path, err)
	}
	if len(sessions) == 0 {
		return nil, fmt.Errorf("session %s is no longer in %s", id, path)
	}
	doc := document{Session: sessions[0]}
	if doc.Messages, err = srcutil.QueryRows(ctx, db,
		"SELECT id, data, time_created FROM message WHERE session_id = ? ORDER BY time_created", id); err != nil {
		return nil, fmt.Errorf("read messages of %s: %w", id, err)
	}
	if doc.Parts, err = srcutil.QueryRows(ctx, db,
		"SELECT id, message_id, data, time_created FROM part WHERE session_id = ? ORDER BY time_created", id); err != nil {
		return nil, fmt.Errorf("read parts of %s: %w", id, err)
	}
	return marshalDocument(doc)
}

func loadV2(ctx context.Context, path, id string) ([]byte, error) {
	db, err := srcutil.OpenSQLite(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	sessions, err := srcutil.QueryRows(ctx, db, "SELECT * FROM session_v2 WHERE id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("read session %s from %s: %w", id, path, err)
	}
	if len(sessions) == 0 {
		return nil, fmt.Errorf("session %s is no longer in %s", id, path)
	}
	doc := documentV2{Session: sessions[0]}
	if doc.Messages, err = srcutil.QueryRows(ctx, db,
		"SELECT * FROM session_message WHERE session_id = ? ORDER BY seq", id); err != nil {
		return nil, fmt.Errorf("read messages of %s: %w", id, err)
	}
	return marshalDocumentV2(doc)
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
	dst = append(dst, `,"parts":`...)
	dst, err = srcutil.AppendRowArray(dst, doc.Parts)
	if err != nil {
		return nil, err
	}
	return append(dst, '}'), nil
}

func marshalDocumentV2(doc documentV2) ([]byte, error) {
	dst := []byte(`{"session_v2":`)
	var err error
	dst, err = doc.Session.AppendJSON(dst)
	if err != nil {
		return nil, err
	}
	dst = append(dst, `,"session_message":`...)
	dst, err = srcutil.AppendRowArray(dst, doc.Messages)
	if err != nil {
		return nil, err
	}
	return append(dst, '}'), nil
}
