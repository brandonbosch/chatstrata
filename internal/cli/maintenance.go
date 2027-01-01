package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/diag"
	"github.com/brandonbosch/chatstrata/v2/internal/label"
	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/project"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func runStats(e *env, args []string) error {
	fs := newFlagSet(e, "stats", "stats [--db PATH]")
	db := fs.String("db", "", "Override the database path.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	s, err := openForReading(e, *db)
	if s == nil || err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	_, _ = fmt.Fprintf(e.stdout, "Database: %s\n\n", s.Path)
	rows, err := s.Conn().QueryContext(e.ctx, `
		SELECT s.id, s.name, COUNT(c.id) AS conversations,
		       MIN(c.started_at) AS earliest, MAX(c.ended_at) AS latest
		FROM sources s
		LEFT JOIN conversations c ON c.source_id = s.id
		GROUP BY s.id, s.name
		ORDER BY s.id`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	printed := false
	for rows.Next() {
		var id, name string
		var n int
		var earliest, latest store.Time
		if err := rows.Scan(&id, &name, &n, &earliest, &latest); err != nil {
			return err
		}
		if !printed {
			_, _ = fmt.Fprintln(e.stdout, "Sources:")
			printed = true
		}
		_, _ = fmt.Fprintf(e.stdout, "  %-20s %-25s %6d conversations  %s  to  %s\n",
			id, name, n, timeOrDash(earliest), timeOrDash(latest))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !printed {
		_, _ = fmt.Fprintln(e.stdout, "No data ingested yet. Try `chatstrata ingest claude_code`.")
		return nil
	}

	var conversations, messages, blocks, toolCalls int
	if err := s.Conn().QueryRowContext(e.ctx, `
		SELECT
			(SELECT COUNT(*) FROM conversations),
			(SELECT COUNT(*) FROM messages),
			(SELECT COUNT(*) FROM content_blocks),
			(SELECT COUNT(*) FROM content_blocks WHERE type = 'tool_use')`).
		Scan(&conversations, &messages, &blocks, &toolCalls); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(e.stdout, "\nTotals: conversations=%d, messages=%d, content_blocks=%d, tool_calls=%d\n",
		conversations, messages, blocks, toolCalls)
	return nil
}

func timeOrDash(t store.Time) string {
	if !t.Valid {
		return "-"
	}
	return t.String()
}

func runDoctor(e *env, args []string) error {
	fs := newFlagSet(e, "doctor", "doctor [--db PATH]")
	db := fs.String("db", "", "Override the database path.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	s, err := openForReading(e, *db)
	if s == nil || err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	issues := 0
	n, err := checkDatabase(e, s.Path)
	if err != nil {
		return err
	}
	issues += n
	if old, size, ok := duckdbArchive(s.Path); ok {
		_, _ = fmt.Fprintf(e.stdout, "  ℹ the old DuckDB archive is still there (%s, %s) and isn't used any more; once you're satisfied with this version, delete it: rm '%s'\n",
			old, diag.Bytes(uint64(size)), old)
	}
	// A source registered without anything ever collected for it (the
	// daemon tried it, nothing was there) isn't a problem; one with
	// observations but no conversations is.
	rows, err := s.Conn().QueryContext(e.ctx, `
		SELECT s.id FROM sources s
		LEFT JOIN conversations c ON c.source_id = s.id
		WHERE EXISTS (SELECT 1 FROM observations o WHERE o.source_id = s.id)
		GROUP BY s.id HAVING COUNT(c.id) = 0
		ORDER BY s.id`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(e.stdout, "  ⚠ source '%s' has no conversations\n", id)
		issues++
	}
	if err := rows.Err(); err != nil {
		return err
	}

	checks := []struct{ sql, message string }{
		{`SELECT COUNT(*) FROM conversations c
		  WHERE NOT EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id = c.id)`,
			"conversations have no messages"},
		{`SELECT COUNT(*) FROM messages m
		  WHERE NOT EXISTS (SELECT 1 FROM content_blocks cb WHERE cb.message_id = m.id)`,
			"messages have no content blocks"},
	}
	for _, c := range checks {
		var n int
		if err := s.Conn().QueryRowContext(e.ctx, c.sql).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			_, _ = fmt.Fprintf(e.stdout, "  ⚠ %d %s\n", n, c.message)
			issues++
		}
	}

	stale, err := s.StaleEvidence(e.ctx)
	if err != nil {
		return err
	}
	if stale > 0 {
		_, _ = fmt.Fprintf(e.stdout, "  ℹ %d conversations have missing or outdated git evidence; run `chatstrata rebuild` to fill it in\n", stale)
	}

	unsaved, err := s.CountPendingProjections(e.ctx)
	if err != nil {
		return err
	}
	if unsaved > 0 {
		_, _ = fmt.Fprintf(e.stdout, "  ⚠ %d conversations have logged content that isn't in the archive yet; the next collection retries them. If this doesn't clear, run `chatstrata rebuild`\n", unsaved)
		issues++
	}

	n, err = checkSources(e, s)
	if err != nil {
		return err
	}
	issues += n
	issues += checkSync(e, store.LogDir(s.Path))

	if issues == 0 {
		_, _ = fmt.Fprintln(e.stdout, "✓ All checks passed.")
	} else {
		_, _ = fmt.Fprintf(e.stdout, "\n%d issue(s) found.\n", issues)
	}
	return nil
}

// checkDatabase verifies the database file and compares the search index with
// the text, and returns the number of issues printed. It needs the writer
// lock: FTS5 reports false damage when checked while another process writes.
func checkDatabase(e *env, dbPath string) (int, error) {
	lock, err := store.AcquireLock(e.ctx, dbPath, 0)
	if errors.Is(err, store.ErrBusy) {
		_, _ = fmt.Fprintf(e.stdout, "  ℹ skipped the integrity check while the archive is being written; run `chatstrata doctor` again for it (%s)\n", err)
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	s, err := store.OpenLocked(e.ctx, lock)
	if err != nil {
		return 0, err
	}
	defer func() { _ = s.Close() }()
	if err := s.CheckIntegrity(e.ctx); err != nil {
		_, _ = fmt.Fprintf(e.stdout, "  ⚠ the database is damaged (%s); run `chatstrata rebuild`\n", err)
		return 1, nil
	}
	if err := s.CheckSearch(e.ctx); err != nil {
		_, _ = fmt.Fprintf(e.stdout, "  ⚠ the search index doesn't match the archive (%s); run `chatstrata reindex`\n", err)
		return 1, nil
	}
	return 0, nil
}

// duckdbArchive finds the database of an earlier version beside dbPath.
func duckdbArchive(dbPath string) (string, int64, bool) {
	old := strings.TrimSuffix(dbPath, filepath.Ext(dbPath)) + ".duckdb"
	fi, err := os.Stat(old)
	if err != nil || old == dbPath {
		return "", 0, false
	}
	return old, fi.Size(), true
}

func runReindex(e *env, args []string) error {
	fs := newFlagSet(e, "reindex", "reindex [--db PATH]")
	db := fs.String("db", "", "Override the database path.")
	install := fs.Bool("install-fts", false, "Ignored: full-text search is built in.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	if *install {
		noteIgnored(e, "--install-fts", "true")
	}
	a, err := openArchiveNoCatchUp(e, *db)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	_, _ = fmt.Fprintln(e.stdout, "Rebuilding the search index...")
	if err := a.store.RebuildSearch(e.ctx); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(e.stdout, "Done. Search index is up to date.")
	return nil
}

// recentWindow is how many recently collected conversations of a source
// checkSources looks at for ones that produced no messages.
const recentWindow = 20

// checkSources compares each source's default location on this machine with
// the archive, to catch a source whose storage format changed under its
// adapter: the daemon would otherwise drop new conversations without an
// error. It returns the number of issues printed.
func checkSources(e *env, s *store.Store) (int, error) {
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	issues := 0
	warn := func(format string, args ...any) {
		_, _ = fmt.Fprintf(e.stdout, "  ⚠ "+format+"\n", args...)
		issues++
	}
	for _, name := range names {
		src := sources[name]
		handles, err := src.Discover("")
		if errors.Is(err, model.ErrNotFound) {
			continue // not installed here
		}
		if err != nil {
			warn("source '%s': can't read it on this machine: %s", name, err)
			continue
		}
		if c, ok := src.(model.Checker); ok {
			problems, notes := c.Check("")
			for _, p := range problems {
				warn("source '%s': %s", name, p)
			}
			for _, n := range notes {
				_, _ = fmt.Fprintf(e.stdout, "  ℹ source '%s' %s\n", name, n)
			}
		}

		var archived int
		if err := s.Conn().QueryRowContext(e.ctx,
			`SELECT COUNT(*) FROM conversations WHERE source_id = ?`, name).Scan(&archived); err != nil {
			return issues, err
		}
		if len(handles) > 0 && archived == 0 {
			warn("source '%s': %d conversations on this machine, none in the archive (run `chatstrata ingest %s`, or start the daemon)",
				name, len(handles), name)
		}
		if archived > 0 {
			pending, err := project.PendingCollection(e.ctx, s, src, handles)
			if err != nil {
				warn("source '%s': can't check pending collection: %s", name, err)
			} else if pending > 0 {
				warn("source '%s': %d local conversations have uncollected changes; run `chatstrata ingest --auto`. If the daemon is running, check its logs", name, pending)
			}
		}

		// Most recently collected conversations that projected to nothing:
		// a few are normal (empty sessions), most of them means the adapter
		// no longer understands what the tool writes.
		var recent, empty int
		err = s.Conn().QueryRowContext(e.ctx, `
			WITH latest AS (
				SELECT locator, max(observed_at) AS seen FROM observations
				WHERE source_id = ? AND NOT legacy
				GROUP BY locator
				HAVING min(kind <> 'tombstone')
				ORDER BY seen DESC LIMIT ?)
			SELECT COUNT(*), COUNT(*) FILTER (WHERE NOT EXISTS (
				SELECT 1 FROM conversations c WHERE c.source_id = ? AND c.source_native_id = latest.locator))
			FROM latest`, name, recentWindow, name).Scan(&recent, &empty)
		if err != nil {
			return issues, err
		}
		if empty >= 3 && empty*2 >= recent {
			warn("source '%s': %d of the %d most recently collected conversations produced no messages; its format may have changed",
				name, empty, recent)
		}
	}
	return issues, nil
}

// runPaths shows where chatstrata keeps its files, like Python's `paths`,
// plus the observation log and sync files the Go version adds.
func runPaths(e *env, args []string) error {
	fs := newFlagSet(e, "paths", "paths [--db PATH]")
	db := fs.String("db", "", "Show paths for this database override.")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	dbPath, err := store.ResolvePath(*db)
	if err != nil {
		return err
	}
	dataDir, err := store.DataDir()
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(e.stdout, "Database:  %s\n", dbPath)
	_, _ = fmt.Fprintf(e.stdout, "Log:       %s  (source of truth; `chatstrata rebuild` recreates the database from it)\n", store.LogDir(dbPath))
	_, _ = fmt.Fprintf(e.stdout, "Lock:      %s  (held by whatever is writing)\n", store.LockPath(dbPath))
	_, _ = fmt.Fprintf(e.stdout, "Labels:    %s  (classifier runs; replayed on `chatstrata rebuild`)\n", label.Dir(dbPath))
	_, _ = fmt.Fprintf(e.stdout, "Data dir:  %s\n", dataDir)
	if old, size, ok := duckdbArchive(dbPath); ok {
		_, _ = fmt.Fprintf(e.stdout, "Unused:    %s  (%s, the DuckDB archive of an earlier version; safe to delete)\n", old, diag.Bytes(uint64(size)))
	}
	_, _ = fmt.Fprintln(e.stdout)
	_, _ = fmt.Fprintln(e.stdout, "Override the database with CHATSTRATA_GO_DB or per-command --db.")
	return nil
}
