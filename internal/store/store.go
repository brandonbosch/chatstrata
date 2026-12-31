// Package store owns the SQLite archive: opening it, applying the schema
// migrations, and writing parsed conversations (ADR 0016).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/store/migrations"
)

// Store is an open archive. It uses a single connection, because explicit
// transactions are tied to one.
type Store struct {
	DB   *sql.DB
	conn *sql.Conn
	Path string
	// RawEvents controls whether Ingest writes the projection's raw_events
	// table. The observation log preserves the source bytes; command-line
	// writers leave this off unless asked (ADR 0011).
	RawEvents bool
	// Redacted counts the values Ingest stored redacted.
	Redacted int

	lock  *Lock
	inTx  bool
	stmts map[string]*sql.Stmt
}

// DefaultPath returns the archive location. It is a different file from the
// retired Python archive (chatstrata.duckdb in the same directory).
// CHATSTRATA_GO_DB overrides it.
func DefaultPath() (string, error) {
	if env := os.Getenv("CHATSTRATA_GO_DB"); env != "" {
		return ResolvePath(env)
	}
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "chatstrata-go.sqlite"), nil
}

// DataDir matches platformdirs.user_data_dir("chatstrata") used by Python.
func DataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate home directory: %w", err)
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "chatstrata"), nil
	case "windows":
		if appData := os.Getenv("LOCALAPPDATA"); appData != "" {
			return filepath.Join(appData, "chatstrata"), nil
		}
		return filepath.Join(home, "AppData", "Local", "chatstrata"), nil
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		return filepath.Join(xdg, "chatstrata"), nil
	}
	return filepath.Join(home, ".local", "share", "chatstrata"), nil
}

// ResolvePath returns the --db override if given, else the default. A path
// that names a DuckDB archive of an earlier version, as installed schedules
// and environments still do, means the .sqlite file beside it, which shares
// its log, redactions and labels.
func ResolvePath(override string) (string, error) {
	if override == "" {
		return DefaultPath()
	}
	p := override
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand %s: %w", p, err)
		}
		p = filepath.Join(home, p[1:])
	}
	if ext := filepath.Ext(p); strings.EqualFold(ext, ".duckdb") {
		p = strings.TrimSuffix(p, ext) + ".sqlite"
	}
	return p, nil
}

// sibling is the file or directory beside the archive that shares its name.
func sibling(dbPath, ext string) string {
	return strings.TrimSuffix(dbPath, filepath.Ext(dbPath)) + ext
}

// LogDir is where the observation log of a projection lives: next to it,
// named after it (chatstrata-go.sqlite -> chatstrata-go.log).
func LogDir(dbPath string) string { return sibling(dbPath, ".log") }

// Open takes the writer lock, waiting DefaultLockWait for it, and opens the
// archive for writing, creating and migrating it as needed.
func Open(ctx context.Context, path string) (*Store, error) {
	lock, err := AcquireLock(ctx, path, DefaultLockWait)
	if err != nil {
		return nil, err
	}
	return OpenLocked(ctx, lock)
}

// OpenLocked opens the locked archive for writing. The store takes over the
// lock and releases it on Close, or now if opening fails.
func OpenLocked(ctx context.Context, lock *Lock) (*Store, error) {
	s, err := openWriter(ctx, lock.db, "synchronous=NORMAL", "cache_size=-32768")
	if err != nil {
		lock.Release()
		return nil, err
	}
	s.lock = lock
	return s, nil
}

// OpenBuild opens a new archive file that nothing else can see yet, to be
// installed with Install. It skips syncing to disk, which Install does once.
func OpenBuild(ctx context.Context, path string) (*Store, error) {
	return openWriter(ctx, path, "synchronous=OFF", "cache_size=-32768")
}

func openWriter(ctx context.Context, path string, pragmas ...string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create archive directory: %w", err)
	}
	// SQLite gives its -wal and -shm files the database's permissions.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := checkFile(path); err != nil {
		return nil, err
	}
	db, conn, err := connect(withWriterMemory(ctx), path, nil,
		append([]string{"busy_timeout=10000", "journal_mode=WAL", "foreign_keys=ON", "journal_size_limit=67108864"}, pragmas...)...)
	if err != nil {
		return nil, err
	}
	s := &Store{DB: db, conn: conn, Path: path, RawEvents: true, stmts: map[string]*sql.Stmt{}}
	if err := s.migrate(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the archive and releases the writer lock, if held.
func (s *Store) Close() error {
	if s.lock != nil {
		// Keeps the query planner's statistics roughly current; cheap when
		// nothing needs analyzing.
		_, _ = s.conn.ExecContext(context.Background(), "PRAGMA optimize")
	}
	for _, st := range s.stmts {
		_ = st.Close()
	}
	s.stmts = nil
	_ = s.conn.Close()
	err := s.DB.Close()
	if s.lock != nil {
		s.lock.Release()
		s.lock = nil
	}
	return err
}

// Conn returns the store's single connection.
func (s *Store) Conn() *sql.Conn { return s.conn }

// Atomic runs fn in one transaction. Calls inside fn join it. Readers see
// all of its changes or none, and a crash leaves none.
func (s *Store) Atomic(ctx context.Context, fn func() error) (err error) {
	if s.inTx {
		return fn()
	}
	if _, err := s.conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	s.inTx = true
	done := false
	defer func() {
		s.inTx = false
		if !done {
			// SQLite may have rolled back already; nothing to report then.
			_, _ = s.conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	if err := fn(); err != nil {
		return err
	}
	if _, err := s.conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	done = true
	return nil
}

// Exec runs a statement that is used often, preparing it once. It joins the
// transaction of an enclosing Atomic.
func (s *Store) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	st, ok := s.stmts[query]
	if !ok {
		var err error
		if st, err = s.conn.PrepareContext(ctx, query); err != nil {
			return nil, err
		}
		s.stmts[query] = st
	}
	return st.ExecContext(ctx, args...)
}

// ErrNewerSchema means a newer chatstrata wrote the archive.
var ErrNewerSchema = errors.New("archive was written by a newer chatstrata")

// SchemaVersion returns the archive's schema version, or 0 without a schema.
func (s *Store) SchemaVersion(ctx context.Context) int {
	var v string
	if err := s.conn.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&v); err != nil {
		return 0
	}
	n, _ := strconv.Atoi(v)
	return n
}

type migration struct {
	version int
	name    string
}

func allMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var all []migration
	for _, e := range entries {
		prefix, _, ok := strings.Cut(e.Name(), "_")
		v, err := strconv.Atoi(prefix)
		if !ok || err != nil {
			return nil, fmt.Errorf("migration %s: name must start with a number", e.Name())
		}
		all = append(all, migration{version: v, name: e.Name()})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].version < all[j].version })
	for i := 1; i < len(all); i++ {
		if all[i].version == all[i-1].version {
			return nil, fmt.Errorf("migrations %s and %s share version %d", all[i-1].name, all[i].name, all[i].version)
		}
	}
	return all, nil
}

func newerSchema(path string, have, known int) error {
	return fmt.Errorf("%w: %s has schema %d and this version knows %d; upgrade chatstrata (check `chatstrata version` and which binary the daemon runs)",
		ErrNewerSchema, path, have, known)
}

// migrate applies the embedded migrations the archive doesn't have, each in
// its own transaction with its version number.
func (s *Store) migrate(ctx context.Context) error {
	all, err := allMigrations()
	if err != nil {
		return err
	}
	current := s.SchemaVersion(ctx)
	if latest := all[len(all)-1].version; current > latest {
		return newerSchema(s.Path, current, latest)
	}
	for _, m := range all {
		if m.version <= current {
			continue
		}
		body, err := fs.ReadFile(migrations.FS, m.name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", m.name, err)
		}
		started := time.Now()
		err = s.Atomic(ctx, func() error {
			if _, err := s.conn.ExecContext(ctx, string(body)); err != nil {
				return err
			}
			_, err := s.conn.ExecContext(ctx,
				`INSERT OR REPLACE INTO meta (key, value) VALUES ('schema_version', ?)`, strconv.Itoa(m.version))
			return err
		})
		if err != nil {
			return fmt.Errorf("apply migration %s (after %s): %w", m.name, time.Since(started).Round(time.Millisecond), err)
		}
	}
	return nil
}
