package cli

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/devsync"
	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/project"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func runDaemon(e *env, args []string) error {
	fs := newFlagSet(e, "daemon", "daemon [--interval 5m] [--db PATH] [--once] [--debug] [--profile-dir DIR] [--pprof ADDR] [--raw-events]")
	interval := fs.Duration("interval", 5*time.Minute, "Time between runs.")
	db := fs.String("db", "", "Override the database path.")
	once := fs.Bool("once", false, "Run one collect-and-sync cycle and exit.")
	debug := fs.Bool("debug", false, "Log per-phase memory and timings (also CHATSTRATA_DEBUG=1).")
	profileDir := fs.String("profile-dir", "", "Write a Go heap profile at each phase boundary, for memory debugging.")
	pprofAddr := fs.String("pprof", "", "Serve Go profiles on this address, e.g. 127.0.0.1:6060. Keep it on localhost.")
	memoryLimit := fs.String("memory-limit", "", "Cap DuckDB memory (e.g. 512MB); default is DuckDB's 80% of RAM.")
	rawEvents := fs.Bool("raw-events", false, "Store raw source events in the projection (default off; the observation log keeps them).")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	e.rawEvents = *rawEvents
	if *interval < 10*time.Second {
		return usageError{"--interval must be at least 10s"}
	}
	if *memoryLimit != "" {
		if err := os.Setenv(store.MemoryLimitEnv, *memoryLimit); err != nil {
			return err
		}
	}
	logger := log.New(e.stdout, "", log.LstdFlags)
	if *pprofAddr != "" {
		stop, err := serveProfiles(*pprofAddr, logger)
		if err != nil {
			return err
		}
		defer stop()
	}
	logger.Printf("chatstrata daemon: collecting and syncing every %s", *interval)
	debugOn := debugEnabled(*debug)
	for {
		// The archive is opened per run, so other commands can read it in
		// between.
		if err := daemonRun(e, *db, logger, debugOn, *profileDir); err != nil {
			if *once {
				return err
			}
			logger.Printf("run failed: %s", err)
			if fatalDatabaseError(err) {
				// DuckDB keeps the invalidated database for the life of the
				// process; let the service manager start a clean one.
				return err
			}
		}
		if *once {
			return nil
		}
		select {
		case <-e.ctx.Done():
			return nil
		case <-time.After(*interval):
		}
	}
}

// fatalDatabaseError reports a DuckDB failure that reusing this process cannot
// recover from.
func fatalDatabaseError(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database has been invalidated") || strings.Contains(msg, "fatal error")
}

// appendDaemonFlags adds the optional instrumentation flags to a daemon
// command line, so schedule install can bake them into a unit or plist.
func appendDaemonFlags(argv []string, debug bool, profileDir, memoryLimit string, rawEvents bool) ([]string, error) {
	if debug {
		argv = append(argv, "--debug")
	}
	if profileDir != "" {
		dir, err := filepath.Abs(profileDir)
		if err != nil {
			return nil, fmt.Errorf("resolve profile directory: %w", err)
		}
		argv = append(argv, "--profile-dir", dir)
	}
	if memoryLimit != "" {
		argv = append(argv, "--memory-limit", memoryLimit)
	}
	if rawEvents {
		argv = append(argv, "--raw-events")
	}
	return argv, nil
}

func daemonRun(e *env, db string, logger *log.Logger, debug bool, profileDir string) error {
	phase := func(name string, start time.Time, s *store.Store) {
		if !debug {
			return
		}
		logMemory(logger, e.ctx, name, start, s)
		writeHeapProfile(logger, profileDir, name)
	}
	runStart := time.Now()

	a, err := openArchiveNoCatchUp(e, db)
	if err != nil {
		return err
	}
	a.proj.DeferFTSRebuild = true
	closed := false
	// The run total is logged after the archive closes, so it shows what the
	// process keeps between cycles, not DuckDB's native memory.
	defer func() { phase("run", runStart, nil) }()
	defer func() {
		if !closed {
			_ = a.Close()
			closed = true
		}
	}()

	start := time.Now()
	phase("open", start, a.store)
	if debug {
		logger.Printf("debug: redact_on_collect=%t fts_embedded=%t", a.proj.RedactOnCollect, store.FTSEmbedded())
	}

	start = time.Now()
	err = collectInstalled(e, a, func(name string, err error) {
		logger.Printf("%s: %s", name, err)
	}, func(name string, c project.CollectResult) {
		if c.Logged > 0 {
			logger.Printf("%s: logged %d changed conversations", name, c.Logged)
		}
		if debug {
			logger.Printf("debug: collect %s: logged=%d unchanged=%d failed=%d", name, c.Logged, c.Unchanged, c.Failed)
			logMemory(logger, e.ctx, "collect "+name, time.Time{}, a.store)
			writeHeapProfile(logger, profileDir, "collect-"+name)
		}
	})
	if err != nil {
		return err
	}
	phase("collect", start, a.store)

	pending, err := a.proj.HasPendingSegments(e.ctx)
	if err != nil {
		return err
	}
	runProject := func(s *store.Store, proj *project.Projector) (project.Stats, error) {
		start := time.Now()
		stats, err := proj.CatchUp(e.ctx, false, e.stderr)
		if err != nil {
			return stats, err
		}
		phase("project", start, s)
		if debug {
			logger.Printf("debug: project: segments=%d stored=%d removed=%d redacted=%d labels=%d reindexed=%t fts_deferred=%t failed=%d",
				stats.Segments, stats.Stored, stats.Removed, stats.Redacted, stats.Labels, stats.Reindexed, stats.FTSDeferred, stats.Failed)
		}
		if stats.Stored > 0 {
			logger.Printf("archive: %d conversations updated", stats.Stored)
		}
		return stats, nil
	}

	space, err := devsync.Load(a.log.Root, a.log.Identity.Space)
	if errors.Is(err, devsync.ErrNotPaired) {
		_, err := runProject(a.store, a.proj)
		return err
	}
	if err != nil {
		if _, perr := runProject(a.store, a.proj); perr != nil {
			return perr
		}
		return err
	}
	// Sync only moves immutable log segments. A slow or unavailable relay
	// must not keep DuckDB's write lock and block local CLI/MCP reads.
	start = time.Now()
	if err := a.Close(); err != nil {
		return err
	}
	closed = true
	phase("close", start, nil)

	start = time.Now()
	res, syncErr := devsync.NewClient(space).Sync(e.ctx, a.log)
	phase("sync", start, nil)
	recordSync(e, a.log.Root, syncErr)
	if syncErr != nil {
		// The relay being away is normal: keep collecting, sync next time.
		logger.Print(syncFailure(a.log.Root, syncErr))
	}
	// Project local and synced segments together in one catch-up. If the
	// relay was away, still project anything local that changed.
	var stats project.Stats
	if pending || res.Downloaded > 0 {
		s, err := store.Open(e.ctx, a.store.Path)
		if err != nil {
			return err
		}
		s.RawEvents = rawEventsEnabled(e)
		defer func() { _ = s.Close() }()
		proj, err := newProjector(s, a.log)
		if err != nil {
			return err
		}
		proj.DeferFTSRebuild = true
		stats, err = runProject(s, proj)
		if err != nil {
			return err
		}
	}
	if syncErr == nil && res.Uploaded+res.Downloaded > 0 {
		logger.Printf("sync: uploaded %d, downloaded %d segments, %d conversations updated",
			res.Uploaded, res.Downloaded, stats.Stored+stats.Removed)
	}
	return nil
}

// collectInstalled logs what changed in every source installed on this
// machine, skipping sources that aren't installed or have nothing to collect
// (a source without a default location). A source that fails to discover is
// reported to skip and doesn't stop the others.
func collectInstalled(e *env, a *archive, skip func(string, error), done func(string, project.CollectResult)) error {
	names := make([]string, 0, len(sources))
	for name := range sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		src := sources[name]
		handles, err := src.Discover("")
		if errors.Is(err, model.ErrNotFound) {
			continue // not installed on this machine
		}
		if err != nil {
			skip(name, err)
			continue
		}
		if len(handles) == 0 {
			continue
		}
		if err := a.store.EnsureSource(e.ctx, src); err != nil {
			return err
		}
		collected, err := a.proj.Collect(e.ctx, src, handles, true, e.stderr)
		if err != nil {
			return err
		}
		done(name, collected)
	}
	return nil
}
