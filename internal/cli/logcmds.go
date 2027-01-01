package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/project"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func runRebuild(e *env, args []string) error {
	fs := newFlagSet(e, "rebuild", "rebuild [--db PATH] [--raw-events]")
	db := fs.String("db", "", "Override the database path.")
	rawEvents := fs.Bool("raw-events", false, "Store raw source events in the rebuilt projection (default off).")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	e.rawEvents = *rawEvents
	dbPath, err := store.ResolvePath(*db)
	if err != nil {
		return err
	}
	logPath := store.LogDir(dbPath)
	if _, err := os.Stat(filepath.Join(logPath, "identity.json")); err != nil {
		return fmt.Errorf("no observation log at %s to rebuild from", logPath)
	}
	// Held for the whole rebuild, so nothing else writes the log or the
	// database that gets replaced.
	lock, err := lockArchive(e, dbPath)
	if err != nil {
		return fmt.Errorf("rebuild: %w", err)
	}
	defer lock.Release()
	_, _ = fmt.Fprintf(e.stdout, "Rebuilding %s from %s...\n", dbPath, logPath)
	return rebuildLocked(e, lock)
}

func rebuildLocked(e *env, lock *store.Lock) error {
	stats, err := buildArchive(e, lock)
	if err != nil {
		return fmt.Errorf("rebuild: %w", err)
	}
	_, _ = fmt.Fprintf(e.stdout, "Done. Segments: %d  Conversations: %d  Kept in log only (source not in the Go version yet): %d  Failed: %d  Redacted: %d  Labels: %d\n",
		stats.Segments, stats.Stored, stats.Unported, stats.Failed, stats.Redacted, stats.Labels)
	return nil
}

// ensureBuilt builds the database when it is missing and the log holds
// content. Opening an empty database instead would lose the record of what
// was already collected, and every conversation would be logged again.
func ensureBuilt(e *env, lock *store.Lock) error {
	dbPath := lock.Path()
	ok, err := store.Exists(dbPath)
	if err != nil || ok || !store.LogHasSegments(store.LogDir(dbPath)) {
		return err
	}
	_, _ = fmt.Fprintf(e.stderr, "Building %s from the observation log (the first run of this version, or the database was removed). This happens once.\n", dbPath)
	start := time.Now()
	stats, err := buildArchive(e, lock)
	if err != nil {
		return fmt.Errorf("build the archive database from %s: %w", store.LogDir(dbPath), err)
	}
	_, _ = fmt.Fprintf(e.stderr, "Built in %s: %d conversations, %d failed.\n",
		time.Since(start).Round(time.Second), stats.Stored, stats.Failed)
	return nil
}

// buildArchive builds a new database from the log beside the locked archive
// and installs it, so that a failure leaves the archive as it was.
func buildArchive(e *env, lock *store.Lock) (stats project.Stats, err error) {
	dbPath := lock.Path()
	tmp := dbPath + ".rebuild"
	store.RemoveBuild(tmp)
	s, err := store.OpenBuild(e.ctx, tmp)
	if err != nil {
		return stats, err
	}
	s.RawEvents = rawEventsEnabled(e)
	stats, err = func() (project.Stats, error) {
		l, err := obslog.Open(store.LogDir(dbPath))
		if err != nil {
			return stats, err
		}
		proj, err := newProjector(s, l, dbPath)
		if err != nil {
			return stats, err
		}
		proj.Progress = func(done, total int) {
			_, _ = fmt.Fprintf(e.stderr, "  %d of %d conversations\n", done, total)
		}
		built, err := proj.CatchUp(e.ctx, true, e.stderr)
		if err != nil {
			return built, err
		}
		return built, s.Analyze(e.ctx)
	}()
	if cerr := s.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		store.RemoveBuild(tmp)
		return stats, err
	}
	return stats, store.Install(e.ctx, lock, tmp)
}

func runImportLegacy(e *env, args []string) error {
	fs := newFlagSet(e, "import-legacy", "import-legacy")
	db := fs.String("db", "", "Ignored.")
	rawEvents := fs.Bool("raw-events", false, "Ignored.")
	_, err := parse(fs, args)
	if err != nil {
		return err
	}
	_, _ = *db, *rawEvents
	return usageError{"this version can't read DuckDB archives, so import-legacy was removed. Import the Python archive with chatstrata v2.1.1, then upgrade: what it imports is kept in the observation log and carries over"}
}
