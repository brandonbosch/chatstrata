package cli

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/devsync"
	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/project"
)

func runDaemon(e *env, args []string) error {
	fs := newFlagSet(e, "daemon", "daemon [--interval 5m] [--db PATH] [--once] [--debug] [--profile-dir DIR] [--pprof ADDR] [--raw-events]")
	interval := fs.Duration("interval", 5*time.Minute, "Time between runs.")
	db := fs.String("db", "", "Override the database path.")
	once := fs.Bool("once", false, "Run one collect-and-sync cycle and exit.")
	debug := fs.Bool("debug", false, "Log per-phase memory and timings (also CHATSTRATA_DEBUG=1).")
	profileDir := fs.String("profile-dir", "", "Write a Go heap profile at each phase boundary, for memory debugging.")
	pprofAddr := fs.String("pprof", "", "Serve Go profiles on this address during each run, e.g. 127.0.0.1:6060. Keep it on localhost.")
	memoryLimit := fs.String("memory-limit", "", "Ignored; installed schedules may still pass it.")
	rawEvents := fs.Bool("raw-events", false, "Store raw source events in the projection (default off; the observation log keeps them).")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	noteIgnored(e, "--memory-limit", *memoryLimit)
	if *interval < 10*time.Second {
		return usageError{"--interval must be at least 10s"}
	}
	ctx, finish := stopOnTerminate(e.ctx)
	defer finish()
	logger := log.New(e.stdout, "", log.LstdFlags)

	if !*once {
		var child []string
		if *db != "" {
			child = append(child, "--db", *db)
		}
		if *pprofAddr != "" {
			child = append(child, "--pprof", *pprofAddr)
		}
		child, err := appendDaemonFlags(child, *debug, *profileDir, *rawEvents)
		if err != nil {
			return err
		}
		logger.Printf("chatstrata daemon: collecting and syncing every %s", *interval)
		return superviseDaemon(ctx, e, logger, *interval, child)
	}

	e.ctx = ctx
	e.rawEvents = *rawEvents
	if *pprofAddr != "" {
		stop, err := serveProfiles(*pprofAddr, logger)
		if err != nil {
			return err
		}
		defer stop()
	}
	return daemonRun(e, *db, logger, debugEnabled(*debug), *profileDir)
}

// appendDaemonFlags adds the optional flags to a daemon command line, for
// schedule install to bake into a unit or plist and for the daemon to pass to
// each run.
func appendDaemonFlags(argv []string, debug bool, profileDir string, rawEvents bool) ([]string, error) {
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
	if rawEvents {
		argv = append(argv, "--raw-events")
	}
	return argv, nil
}

// daemonLockWait is how long a cycle waits for another writer, such as a
// manual ingest.
const daemonLockWait = time.Minute

func daemonRun(e *env, db string, logger *log.Logger, debug bool, profileDir string) error {
	phase := func(name string, start time.Time) {
		if !debug {
			return
		}
		logMemory(logger, name, start)
		writeHeapProfile(logger, profileDir, name)
	}
	runStart := time.Now()
	// Logged after the archive closes, so it shows what the process still
	// holds without it.
	defer func() { phase("run", runStart) }()

	e.lockWait = daemonLockWait
	a, err := openArchiveNoCatchUp(e, db)
	if err != nil {
		return err
	}
	defer func() { _ = a.Close() }()
	a.proj.Progress = func(done, total int) {
		logger.Printf("projected %d of %d conversations", done, total)
	}
	phase("open", runStart)
	if debug {
		logger.Printf("debug: redact_on_collect=%t", a.proj.RedactOnCollect)
	}

	start := time.Now()
	err = collectInstalled(e, a, func(name string, err error) {
		logger.Printf("%s: %s", name, err)
	}, func(name string, c project.CollectResult) {
		if c.Logged > 0 {
			logger.Printf("%s: logged %d changed conversations", name, c.Logged)
		}
		if debug {
			logger.Printf("debug: collect %s: logged=%d unchanged=%d failed=%d", name, c.Logged, c.Unchanged, c.Failed)
			phase("collect "+name, time.Time{})
		}
	})
	if err != nil {
		return err
	}
	phase("collect", start)

	updated := 0
	catchUp := func() error {
		start := time.Now()
		stats, err := a.proj.CatchUp(e.ctx, false, e.stderr)
		if err != nil {
			return err
		}
		phase("project", start)
		if debug {
			logger.Printf("debug: project: segments=%d stored=%d removed=%d redacted=%d labels=%d failed=%d",
				stats.Segments, stats.Stored, stats.Removed, stats.Redacted, stats.Labels, stats.Failed)
		}
		if stats.Stored > 0 {
			logger.Printf("archive: %d conversations updated", stats.Stored)
		}
		updated = stats.Stored + stats.Removed
		return nil
	}
	// Local content first, so a slow relay doesn't delay it. Readers aren't
	// blocked while the relay is being waited for.
	if err := catchUp(); err != nil {
		return err
	}
	space, err := devsync.Load(a.log.Root, a.log.Identity.Space)
	if errors.Is(err, devsync.ErrNotPaired) {
		return nil
	}
	if err != nil {
		return err
	}
	start = time.Now()
	res, syncErr := devsync.NewClient(space).Sync(e.ctx, a.log)
	phase("sync", start)
	recordSync(e, a.log.Root, syncErr)
	if syncErr != nil {
		// The relay being away is normal: keep collecting, sync next time.
		logger.Print(syncFailure(a.log.Root, syncErr))
	}
	updated = 0
	if res.Downloaded > 0 {
		if err := catchUp(); err != nil {
			return err
		}
	}
	if syncErr == nil && res.Uploaded+res.Downloaded > 0 {
		logger.Printf("sync: uploaded %d, downloaded %d segments, %d conversations updated",
			res.Uploaded, res.Downloaded, updated)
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
