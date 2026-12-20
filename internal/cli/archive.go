package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/label"
	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/project"
	"github.com/brandonbosch/chatstrata/v2/internal/redact"
	"github.com/brandonbosch/chatstrata/v2/internal/redactions"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// archive is an open archive for writing: the observation log, which is the
// source of truth, and the DuckDB projection built from it.
type archive struct {
	store *store.Store
	log   *obslog.Log
	proj  *project.Projector
}

// logDir is where the observation log of a projection lives: next to it,
// named after it (chatstrata-go.duckdb -> chatstrata-go.log).
func logDir(dbPath string) string {
	return strings.TrimSuffix(dbPath, filepath.Ext(dbPath)) + ".log"
}

// openArchive opens the projection (taking DuckDB's write lock first, so two
// writers can't share a log) and its log, and applies any segments the
// projection hasn't seen yet.
func openArchive(e *env, db string) (*archive, error) {
	dbPath, err := store.ResolvePath(db)
	if err != nil {
		return nil, err
	}
	return openArchiveAt(e, dbPath, logDir(dbPath))
}

func openArchiveAt(e *env, dbPath, logPath string) (*archive, error) {
	a, err := openArchiveAtNoCatchUp(e, dbPath, logPath)
	if err != nil {
		return nil, err
	}
	if _, err := a.proj.CatchUp(e.ctx, false, e.stderr); err != nil {
		_ = a.Close()
		return nil, err
	}
	return a, nil
}

// openArchiveNoCatchUp opens the archive without indexing pending segments.
// The daemon collects first and runs one catch-up after the relay call, so
// local and synced segments are projected together.
func openArchiveNoCatchUp(e *env, db string) (*archive, error) {
	dbPath, err := store.ResolvePath(db)
	if err != nil {
		return nil, err
	}
	return openArchiveAtNoCatchUp(e, dbPath, logDir(dbPath))
}

func openArchiveAtNoCatchUp(e *env, dbPath, logPath string) (*archive, error) {
	s, err := store.Open(e.ctx, dbPath)
	if err != nil {
		if lockConflict(err) {
			return nil, fmt.Errorf("%w\nClose other DuckDB connections, including idle Python/notebook analysis sessions. Use `chatstrata query` or MCP for analysis; they close the archive after each request", err)
		}
		return nil, err
	}
	s.RawEvents = rawEventsEnabled(e)
	l, err := obslog.Open(logPath)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	proj, err := newProjector(s, l)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return &archive{store: s, log: l, proj: proj}, nil
}

func (a *archive) Close() error { return a.store.Close() }

// rawEventsEnabled reports whether this writer populates the projection's
// raw_events table (ADR 0011). It is off unless requested: the observation
// log already preserves the source bytes.
func rawEventsEnabled(e *env) bool {
	if e.rawEvents {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CHATSTRATA_RAW_EVENTS"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// lockConflict reports whether opening an archive failed because another
// process holds DuckDB's lock on it.
func lockConflict(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "conflicting lock")
}

func newProjector(s *store.Store, l *obslog.Log) (*project.Projector, error) {
	srcs := make(map[string]model.Source, len(sources))
	for name, src := range sources {
		srcs[name] = src
	}
	policy, err := redact.LoadPolicy("")
	if err != nil {
		return nil, err
	}
	engine, err := redact.NewEngine(policy)
	if err != nil {
		return nil, err
	}
	return &project.Projector{
		Store: s, Log: l, Sources: srcs, Redactor: engine,
		RedactOnCollect: policy.Collect,
		RedactionsDir:   redactions.Dir(s.Path),
		LabelsDir:       label.Dir(s.Path),
	}, nil
}
