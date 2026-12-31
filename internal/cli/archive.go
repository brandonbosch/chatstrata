package cli

import (
	"os"
	"runtime/debug"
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
// source of truth, and the database built from it.
type archive struct {
	store *store.Store
	log   *obslog.Log
	proj  *project.Projector
}

// openArchive takes the writer lock, opens the database and its log, and
// applies any segments the database hasn't seen yet.
func openArchive(e *env, db string) (*archive, error) {
	a, err := openArchiveNoCatchUp(e, db)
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
// A database that doesn't exist although the log holds content, as after an
// upgrade from the DuckDB archive, is built from the log first.
func openArchiveNoCatchUp(e *env, db string) (*archive, error) {
	dbPath, err := store.ResolvePath(db)
	if err != nil {
		return nil, err
	}
	lock, err := lockArchive(e, dbPath)
	if err != nil {
		return nil, err
	}
	if err := ensureBuilt(e, lock); err != nil {
		lock.Release()
		return nil, err
	}
	s, err := store.OpenLocked(e.ctx, lock)
	if err != nil {
		return nil, err
	}
	s.RawEvents = rawEventsEnabled(e)
	l, err := obslog.Open(store.LogDir(dbPath))
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	proj, err := newProjector(s, l, dbPath)
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	return &archive{store: s, log: l, proj: proj}, nil
}

func lockArchive(e *env, dbPath string) (*store.Lock, error) {
	boundWriterHeap()
	wait := e.lockWait
	if wait == 0 {
		wait = store.DefaultLockWait
	}
	return store.AcquireLock(e.ctx, dbPath, wait)
}

// writerHeapTarget is where a writer starts collecting garbage harder. Without
// it, projecting very large conversations lets the heap double past 1.5 GB on
// machines that need that memory for other things. It is a soft limit: work
// that needs more still gets it.
const writerHeapTarget = 768 << 20

func boundWriterHeap() {
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(writerHeapTarget)
	}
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

// newProjector projects l into s, with the sidecars of the archive at dbPath,
// which s isn't when it is being built beside it.
func newProjector(s *store.Store, l *obslog.Log, dbPath string) (*project.Projector, error) {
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
		RedactionsDir:   redactions.Dir(dbPath),
		LabelsDir:       label.Dir(dbPath),
	}, nil
}
