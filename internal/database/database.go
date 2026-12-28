// Package database owns SQLite connections, the exclusive storage lock and the
// embedded migration history for Moneyrows.
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound        = errors.New("database file not found")
	ErrExists          = errors.New("database file already exists")
	ErrLockContended   = errors.New("database lock held by another process")
	ErrInvalidPath     = errors.New("database path must be absolute and canonical")
	ErrInvalidStorage  = errors.New("unsupported database storage")
	ErrStaleSidecars   = errors.New("stale SQLite sidecar files exist")
	ErrConnectionsOpen = errors.New("database connections still open")
)

const (
	maxWriterConns = 1
	maxReaderConns = 4
	busyTimeoutMS  = 5000
)

// sqliteSidecarSuffixes lists the SQLite sidecar files that live adjacent to
// the database file.
var sqliteSidecarSuffixes = []string{"-wal", "-shm", "-journal"}

// sqliteFileSuffixes lists the database file itself followed by its sidecars.
var sqliteFileSuffixes = []string{"", "-wal", "-shm", "-journal"}

// DB holds both connection pools and the exclusive lock. The lock is released
// only after every connection has closed.
type DB struct {
	writer *sql.DB
	reader *sql.DB
	lock   *fileLock
}

// Open opens an existing initialized database. It never bootstraps storage:
// the file must be a non-empty regular SQLite database with a valid, non-empty
// migration history prefix. Pending embedded migrations may then be applied.
func Open(ctx context.Context, path string) (*DB, error) {
	if err := validatePath(path); err != nil {
		return nil, err
	}
	lock, err := acquireLock(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.Join(ErrNotFound, lock.Release())
	}
	if err != nil {
		return nil, errors.Join(fmt.Errorf("inspect database: %w", err), lock.Release())
	}
	if err := validateRegularFile(info); err != nil {
		return nil, errors.Join(err, lock.Release())
	}
	if info.Size() == 0 {
		return nil, errors.Join(ErrInvalidStorage, lock.Release())
	}
	if err := validateWritableStorage(path); err != nil {
		return nil, errors.Join(err, lock.Release())
	}
	if err := validateExistingSidecars(path); err != nil {
		return nil, errors.Join(err, lock.Release())
	}

	db, err := openWithLock(ctx, path, lock, false)
	if err != nil {
		return nil, errors.Join(err, lock.Release())
	}
	return db, nil
}

// Init exclusively creates a new mode-0600 database and applies every embedded
// migration. Existing databases and stale sidecars are never overwritten or
// removed. Files created by a failed initialization are removed while the same
// exclusive lock is still held.
func Init(ctx context.Context, path string) (*DB, error) {
	if err := validatePath(path); err != nil {
		return nil, err
	}
	lock, err := acquireLock(path)
	if err != nil {
		return nil, err
	}
	db, err := initLocked(ctx, path, lock)
	if err != nil {
		return nil, errors.Join(err, lock.Release())
	}
	return db, nil
}

// Reset replaces known SQLite files using one lock across removal and
// initialization. It is intended only for the marker-validating dev helper.
func Reset(ctx context.Context, path string) (*DB, error) {
	if err := validatePath(path); err != nil {
		return nil, err
	}
	lock, err := acquireLock(path)
	if err != nil {
		return nil, err
	}
	db, err := resetLocked(ctx, path, lock)
	if err != nil {
		return nil, errors.Join(err, lock.Release())
	}
	return db, nil
}

func resetLocked(ctx context.Context, path string, lock *fileLock) (*DB, error) {
	for _, suffix := range sqliteFileSuffixes {
		info, err := os.Lstat(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("inspect reset file: %w", err)
		}
		if err := validateRegularFile(info); err != nil {
			return nil, err
		}
	}
	for _, suffix := range sqliteFileSuffixes {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("remove reset file: %w", err)
		}
	}
	return initLocked(ctx, path, lock)
}

// initLocked requires the caller's held lock and never releases it.
func initLocked(ctx context.Context, path string, lock *fileLock) (*DB, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if err := validateRegularFile(info); err != nil {
			return nil, err
		}
		return nil, ErrExists
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect database: %w", err)
	}
	for _, suffix := range sqliteSidecarSuffixes {
		if _, err := os.Lstat(path + suffix); err == nil {
			return nil, ErrStaleSidecars
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect SQLite sidecar: %w", err)
		}
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, ErrExists
		}
		return nil, fmt.Errorf("create database: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, errors.Join(fmt.Errorf("close new database: %w", err), removeCreatedFiles(path))
	}
	db, err := openWithLock(ctx, path, lock, true)
	if err != nil {
		return nil, errors.Join(err, removeCreatedFiles(path))
	}
	return db, nil
}

// openWithLock opens the writer, proves its durability mode, validates or
// initializes its history, runs integrity checks, and only then opens the
// read-only pool.
func openWithLock(ctx context.Context, path string, lock *fileLock, initialize bool) (*DB, error) {
	writer, err := openPool(ctx, path, false, maxWriterConns)
	if err != nil {
		return nil, fmt.Errorf("open writer: %w", classifyError(err, ErrInvalidStorage))
	}
	if initialize {
		err = enableWAL(ctx, writer)
	} else {
		err = verifyWriterSafety(ctx, writer)
	}
	if err == nil {
		if initialize {
			err = migrate(ctx, writer)
		} else {
			err = migrateExisting(ctx, writer)
		}
	}
	if err == nil {
		err = checkIntegrity(ctx, writer)
	}
	if err != nil {
		writer.Close()
		return nil, err
	}
	reader, err := openPool(ctx, path, true, maxReaderConns)
	if err != nil {
		writer.Close()
		return nil, fmt.Errorf("open reader: %w", classifyError(err, ErrInvalidStorage))
	}
	return &DB{writer: writer, reader: reader, lock: lock}, nil
}

// enableWAL switches a freshly created database to WAL journal mode and then
// proves the writer connection keeps FULL synchronous. Initialization owns
// the new file, so writing its header here is intended.
func enableWAL(ctx context.Context, writer *sql.DB) error {
	var mode string
	if err := writer.QueryRowContext(ctx, `PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		return fmt.Errorf("%w: set WAL journal mode: %v", ErrInvalidStorage, err)
	}
	if mode != "wal" {
		return fmt.Errorf("%w: journal mode is %q, want wal", ErrInvalidStorage, mode)
	}
	return verifyWriterSafety(ctx, writer)
}

// verifyWriterSafety proves the writer connection runs WAL with FULL
// synchronous before any operation. Opening an existing database never
// rewrites its header and never silently accepts a weaker durability mode.
func verifyWriterSafety(ctx context.Context, writer *sql.DB) error {
	var mode string
	if err := writer.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		return classifyError(err, ErrInvalidStorage)
	}
	if mode != "wal" {
		return fmt.Errorf("%w: journal mode is %q, want wal", ErrInvalidStorage, mode)
	}
	var synchronous int
	if err := writer.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&synchronous); err != nil {
		return classifyError(err, ErrInvalidStorage)
	}
	if synchronous != 2 { // FULL
		return fmt.Errorf("%w: synchronous is %d, want FULL", ErrInvalidStorage, synchronous)
	}
	return nil
}

func openPool(ctx context.Context, path string, readOnly bool, maxConns int) (*sql.DB, error) {
	db, err := sql.Open("sqlite", buildDSN(path, readOnly))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func buildDSN(path string, readOnly bool) string {
	u := &url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Set("_foreign_keys", "on")
	q.Set("_busy_timeout", fmt.Sprintf("%d", busyTimeoutMS))
	if readOnly {
		q.Set("mode", "ro")
		q.Set("_query_only", "on")
	} else {
		// No journal mode parameter: opening must never rewrite the database
		// header. Initialization sets WAL explicitly; opening verifies it.
		q.Set("mode", "rw")
		q.Set("_synchronous", "FULL")
		q.Set("_txlock", "immediate")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func (db *DB) Writer() *sql.DB { return db.writer }
func (db *DB) Reader() *sql.DB { return db.reader }

// Close closes both pools and releases the exclusive lock only once every
// physical connection has closed. sql.DB.Close leaves outstanding Conn and
// Tx handles open, so while any connection remains Close returns
// ErrConnectionsOpen and retains the lock: a competing process must not open
// the storage underneath a live connection. Callers return outstanding
// handles and retry Close; process shutdown fails closed with the lock held.
func (db *DB) Close() error {
	var errs []error
	if err := db.writer.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close writer: %w", err))
	}
	if err := db.reader.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close reader: %w", err))
	}
	open := db.writer.Stats().OpenConnections + db.reader.Stats().OpenConnections
	if open > 0 {
		errs = append(errs, fmt.Errorf("%w: %d still open", ErrConnectionsOpen, open))
		return errors.Join(errs...)
	}
	if err := db.lock.Release(); err != nil {
		errs = append(errs, fmt.Errorf("release lock: %w", err))
	}
	return errors.Join(errs...)
}

func validatePath(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return ErrInvalidPath
	}
	current := string(filepath.Separator)
	parent := filepath.Dir(path)
	for _, component := range strings.Split(strings.TrimPrefix(parent, string(filepath.Separator)), string(filepath.Separator)) {
		if component == "" {
			continue
		}
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidStorage, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return ErrInvalidPath
		}
		if !info.IsDir() {
			return ErrInvalidStorage
		}
	}
	return nil
}

func validateRegularFile(info os.FileInfo) error {
	if !info.Mode().IsRegular() {
		return ErrInvalidStorage
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if ok && stat.Nlink != 1 {
		return ErrInvalidStorage
	}
	return nil
}

// validateWritableStorage proves the process can actually write the database
// and create its sidecars before SQLite opens the file. SQLite's mode=rw
// silently falls back to read-only on write-protected files, which would let
// a read-only database serve traffic as if it were durable.
func validateWritableStorage(path string) error {
	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("%w: database file is not writable: %v", ErrInvalidStorage, err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("%w: close database file probe: %v", ErrInvalidStorage, err)
	}
	probe, err := os.CreateTemp(filepath.Dir(path), ".moneyrows-write-probe-*")
	if err != nil {
		return fmt.Errorf("%w: database directory is not writable: %v", ErrInvalidStorage, err)
	}
	probeName := probe.Name()
	if err := probe.Close(); err != nil {
		os.Remove(probeName)
		return fmt.Errorf("%w: close directory probe: %v", ErrInvalidStorage, err)
	}
	if err := os.Remove(probeName); err != nil {
		return fmt.Errorf("%w: remove directory probe: %v", ErrInvalidStorage, err)
	}
	return nil
}

// validateExistingSidecars refuses sidecar files that could redirect or
// block writes: symbolic links, non-regular or hardlinked files, and files
// the process cannot write. A present rollback journal is always refused: a
// WAL database never creates one, and SQLite would recover it with writes
// before any validation could run.
func validateExistingSidecars(path string) error {
	for _, suffix := range sqliteSidecarSuffixes {
		sidecar := path + suffix
		info, err := os.Lstat(sidecar)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect SQLite sidecar: %w", err)
		}
		if suffix == "-journal" {
			return ErrStaleSidecars
		}
		if err := validateRegularFile(info); err != nil {
			return err
		}
		file, err := os.OpenFile(sidecar, os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("%w: sidecar %s is not writable: %v", ErrInvalidStorage, suffix, err)
		}
		if err := file.Close(); err != nil {
			return fmt.Errorf("%w: close sidecar %s: %v", ErrInvalidStorage, suffix, err)
		}
	}
	return nil
}

// removeCreatedFiles removes only files that Init verified absent before its
// exclusive creation. The caller must still hold the storage lock.
func removeCreatedFiles(path string) error {
	var errs []error
	for _, suffix := range sqliteFileSuffixes {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func lockPath(path string) string {
	return filepath.Clean(path) + ".lock"
}
