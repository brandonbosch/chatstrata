package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
)

// IndexedObservation is an observation's index row: everything but content.
type IndexedObservation struct {
	obslog.Observation
	Location obslog.Location
}

// IndexedSegments returns the segments catch-up has already read, so one
// query covers the whole log instead of one query per segment.
func (s *Store) IndexedSegments(ctx context.Context) (map[string]struct{}, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT segment FROM indexed_segments`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]struct{}{}
	for rows.Next() {
		var segment string
		if err := rows.Scan(&segment); err != nil {
			return nil, err
		}
		out[segment] = struct{}{}
	}
	return out, rows.Err()
}

// IndexSegment records a segment's observations and marks the segment read,
// in one transaction. Observations already indexed (the same device and
// sequence number delivered twice) are ignored. Conversations that gained
// observations are added to PendingProjections in the same transaction.
func (s *Store) IndexSegment(ctx context.Context, segment string, obs []IndexedObservation) error {
	return s.Atomic(ctx, func() error {
		seen := map[obslog.Key]bool{}
		for _, o := range obs {
			res, err := s.Exec(ctx, `
				INSERT OR IGNORE INTO observations (
					device_id, device_seq, source_id, scope, locator, kind, byte_offset, length,
					content_sha256, observed_at, path, project_hint, legacy, redacted, segment, position
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				o.Device, o.Seq, o.Source, o.Scope, o.Locator, string(o.Kind),
				o.Offset, o.Length, nullIfEmpty(o.SHA256), TimeOf(&o.ObservedAt), nullIfEmpty(o.Path),
				nullIfEmpty(o.ProjectHint), o.Legacy, o.Redacted, o.Location.Segment, o.Location.Position)
			if err != nil {
				return fmt.Errorf("index observation %s/%d: %w", o.Device, o.Seq, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("index observation %s/%d: %w", o.Device, o.Seq, err)
			}
			if n > 0 && !seen[o.Key()] {
				seen[o.Key()] = true
				if _, err := s.Exec(ctx, `
					INSERT OR IGNORE INTO pending_projections (source_id, scope, locator) VALUES (?, ?, ?)`,
					o.Source, o.Scope, o.Locator); err != nil {
					return fmt.Errorf("mark %s %s for projection: %w", o.Source, o.Locator, err)
				}
			}
		}
		_, err := s.Exec(ctx, `INSERT OR IGNORE INTO indexed_segments (segment) VALUES (?)`, segment)
		return err
	})
}

// ObservationsFor returns a conversation's indexed observations, ordered by
// device and sequence number.
func (s *Store) ObservationsFor(ctx context.Context, key obslog.Key) ([]IndexedObservation, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT device_id, device_seq, kind, byte_offset, length, content_sha256, observed_at,
		       path, project_hint, legacy, redacted, segment, position
		FROM observations
		WHERE source_id = ? AND scope = ? AND locator = ?
		ORDER BY device_id, device_seq`, key.Source, key.Scope, key.Locator)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []IndexedObservation
	for rows.Next() {
		o := IndexedObservation{}
		o.Source, o.Scope, o.Locator = key.Source, key.Scope, key.Locator
		var kind string
		var sha, path, hint sql.NullString
		var observed Time
		if err := rows.Scan(&o.Device, &o.Seq, &kind, &o.Offset, &o.Length, &sha, &observed,
			&path, &hint, &o.Legacy, &o.Redacted, &o.Location.Segment, &o.Location.Position); err != nil {
			return nil, err
		}
		o.Kind = obslog.Kind(kind)
		o.SHA256, o.Path, o.ProjectHint = sha.String, path.String, hint.String
		o.ObservedAt = observed.Time
		out = append(out, o)
	}
	return out, rows.Err()
}

// RedactedLocators lists the conversations of a source with at least one
// observation rewritten by `redact purge --hard`.
func (s *Store) RedactedLocators(ctx context.Context, source string) (map[obslog.Key]bool, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT DISTINCT scope, locator FROM observations
		WHERE source_id = ? AND redacted`, source)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[obslog.Key]bool{}
	for rows.Next() {
		k := obslog.Key{Source: source}
		if err := rows.Scan(&k.Scope, &k.Locator); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}

// HasLegacyObservation reports whether identical legacy content for a
// conversation was already imported, so re-running an import is harmless.
func (s *Store) HasLegacyObservation(ctx context.Context, key obslog.Key, sha string) (bool, error) {
	var n int
	err := s.conn.QueryRowContext(ctx, `
		SELECT count(*) FROM observations
		WHERE source_id = ? AND scope = ? AND locator = ? AND legacy AND content_sha256 = ?`,
		key.Source, key.Scope, key.Locator, sha).Scan(&n)
	return n > 0, err
}

// IsTombstoned reports whether any device deleted the conversation.
func (s *Store) IsTombstoned(ctx context.Context, key obslog.Key) (bool, error) {
	var n int
	err := s.conn.QueryRowContext(ctx, `
		SELECT count(*) FROM observations
		WHERE source_id = ? AND scope = ? AND locator = ? AND kind = 'tombstone'`,
		key.Source, key.Scope, key.Locator).Scan(&n)
	return n > 0, err
}

// CollectorState is what this device last logged for one conversation.
type CollectorState struct {
	Length  int64
	SHA256  string
	Mtime   *float64
	Version string
	// Tail is the collector's private record for reading only what a redacted
	// file gained (ADR 0013). Empty means the whole file must be read.
	Tail string
}

// CollectorStates returns this device's collector state for a source.
func (s *Store) CollectorStates(ctx context.Context, source string) (map[obslog.Key]CollectorState, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT scope, locator, length, content_sha256, mtime, version, tail_state FROM collector_state WHERE source_id = ?`, source)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[obslog.Key]CollectorState{}
	for rows.Next() {
		var key obslog.Key
		var st CollectorState
		var mtime sql.NullFloat64
		var version, tail sql.NullString
		key.Source = source
		if err := rows.Scan(&key.Scope, &key.Locator, &st.Length, &st.SHA256, &mtime, &version, &tail); err != nil {
			return nil, err
		}
		if mtime.Valid {
			st.Mtime = &mtime.Float64
		}
		st.Version, st.Tail = version.String, tail.String
		out[key] = st
	}
	return out, rows.Err()
}

// SetCollectorState records what this device has logged for a conversation.
func (s *Store) SetCollectorState(ctx context.Context, key obslog.Key, st CollectorState) error {
	_, err := s.Exec(ctx, `
		INSERT OR REPLACE INTO collector_state (source_id, scope, locator, length, content_sha256, mtime, version, tail_state)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, key.Source, key.Scope, key.Locator, st.Length, st.SHA256, st.Mtime, st.Version, nullIfEmpty(st.Tail))
	return err
}

// Divergence is one branch of a conversation that devices saw differently.
type Divergence struct {
	ForkAfter     *string
	BranchMessage string
	Devices       []string
}

// ReplaceDivergences sets the divergence rows of a conversation.
func (s *Store) ReplaceDivergences(ctx context.Context, source, nativeID string, divs []Divergence) error {
	convID := conversationID(source, nativeID)
	return s.Atomic(ctx, func() error {
		if _, err := s.Exec(ctx, `DELETE FROM divergences WHERE conversation_id = ?`, convID); err != nil {
			return err
		}
		for _, d := range divs {
			devices := append([]string(nil), d.Devices...)
			sort.Strings(devices)
			b, err := json.Marshal(devices)
			if err != nil {
				return err
			}
			if _, err := s.Exec(ctx, `
				INSERT INTO divergences (conversation_id, fork_after, branch_message, devices)
				VALUES (?, ?, ?, ?)`, convID, d.ForkAfter, d.BranchMessage, string(b)); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoveConversation deletes a conversation from the projection, as a
// tombstone requires. Its observations stay in the log.
func (s *Store) RemoveConversation(ctx context.Context, source, nativeID string) (removed bool, err error) {
	err = s.Atomic(ctx, func() error {
		var id string
		err := s.conn.QueryRowContext(ctx,
			`SELECT id FROM conversations WHERE source_id = ? AND source_native_id = ?`, source, nativeID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		removed = true
		return s.deleteConversation(ctx, source, nativeID, id)
	})
	return removed && err == nil, err
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// TombstonedLocators returns the conversations of a source that were deleted
// from the archive, which the collector must not record again.
func (s *Store) TombstonedLocators(ctx context.Context, source string) (map[obslog.Key]bool, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT DISTINCT scope, locator FROM observations WHERE source_id = ? AND kind = 'tombstone'`, source)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[obslog.Key]bool{}
	for rows.Next() {
		k := obslog.Key{Source: source}
		if err := rows.Scan(&k.Scope, &k.Locator); err != nil {
			return nil, err
		}
		out[k] = true
	}
	return out, rows.Err()
}
