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
	"syscall"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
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
	writerQuery    = "_busy_timeout=5000&_foreign_keys=on&_synchronous=FULL&_txlock=immediate&mode=rw"
	readerQuery    = "_busy_timeout=5000&_foreign_keys=on&_query_only=on&mode=ro"
	openExisting   = 0
	openInit       = 1
	openReset      = 2
)

var sqliteFileSuffixes = []string{"", "-wal", "-shm", "-journal"}

type DB struct {
	writer, reader *sql.DB
	lock           *os.File
}

func Open(ctx context.Context, path string) (*DB, error)  { return open(ctx, path, openExisting) }
func Init(ctx context.Context, path string) (*DB, error)  { return open(ctx, path, openInit) }
func Reset(ctx context.Context, path string) (*DB, error) { return open(ctx, path, openReset) }

func open(ctx context.Context, path string, mode int) (db *DB, err error) {
	parent := filepath.Dir(path)
	canonical, pathErr := filepath.EvalSymlinks(parent)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || pathErr != nil || canonical != parent {
		return nil, ErrInvalidPath
	}
	lock, err := os.OpenFile(lockPath(path), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, errors.Join(ErrInvalidStorage, err)
	}
	var writer, reader *sql.DB
	created := false
	defer func() {
		if err == nil {
			return
		}
		if writer != nil {
			err = errors.Join(err, writer.Close())
		}
		if reader != nil {
			err = errors.Join(err, reader.Close())
		}
		if created {
			err = errors.Join(err, removeFiles(path))
		}
		err = errors.Join(err, lock.Close())
	}()
	info, err := lock.Stat()
	if err != nil || !regularFile(info) {
		return nil, ErrInvalidStorage
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrLockContended
		}
		return nil, errors.Join(ErrInvalidStorage, err)
	}
	err = validateStorage(path, mode)
	if err == nil && mode == openReset {
		err = removeFiles(path)
	}
	if err == nil && mode != openExisting {
		file, createErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		err = createErr
		if errors.Is(err, os.ErrExist) {
			err = ErrExists
		}
		if err == nil {
			created = true
			err = file.Close()
		}
	}
	if err != nil {
		return nil, err
	}
	writer, err = openPool(ctx, path, false, maxWriterConns, "writer")
	if err == nil {
		err = prepareWriter(ctx, writer, mode != openExisting)
	}
	if err == nil {
		reader, err = openPool(ctx, path, true, maxReaderConns, "reader")
	}
	if err != nil {
		return nil, err
	}
	return &DB{writer: writer, reader: reader, lock: lock}, nil
}

func prepareWriter(ctx context.Context, writer *sql.DB, initialize bool) error {
	pragma := "PRAGMA journal_mode"
	if initialize {
		pragma += "=WAL"
	}
	var journal, synchronous string
	err := writer.QueryRowContext(ctx, pragma).Scan(&journal)
	if err == nil {
		err = writer.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&synchronous)
	}
	if err != nil {
		return classifyError(err, ErrInvalidStorage)
	}
	if journal != "wal" || synchronous != "2" {
		return fmt.Errorf("%w: journal_mode=%q synchronous=%s", ErrInvalidStorage, journal, synchronous)
	}
	err = migrateFS(ctx, writer, migrations, initialize)
	if err == nil {
		err = checkIntegrity(ctx, writer)
	}
	return err
}

func openPool(ctx context.Context, path string, readOnly bool, maxConns int, operation string) (db *sql.DB, err error) {
	db, err = sql.Open("sqlite", buildDSN(path, readOnly))
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", operation, classifyError(err, ErrInvalidStorage))
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	if err = db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("open %s: %w", operation, classifyError(errors.Join(err, db.Close()), ErrInvalidStorage))
	}
	return db, nil
}

func buildDSN(path string, readOnly bool) string {
	query := writerQuery
	if readOnly {
		query = readerQuery
	}
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String()
}

func classifyError(err, category error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || IsBusy(err) {
		return err
	}
	return errors.Join(category, err)
}

func IsBusy(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

func (db *DB) Writer() *sql.DB { return db.writer }
func (db *DB) Reader() *sql.DB { return db.reader }

// Close retains the lock while any physical connection remains outstanding.
func (db *DB) Close() error {
	err := errors.Join(db.writer.Close(), db.reader.Close())
	if open := db.writer.Stats().OpenConnections + db.reader.Stats().OpenConnections; open > 0 {
		return errors.Join(err, fmt.Errorf("%w: %d still open", ErrConnectionsOpen, open))
	}
	if db.lock != nil {
		err = errors.Join(err, db.lock.Close())
		db.lock = nil
	}
	return err
}

func regularFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Sys().(*syscall.Stat_t).Nlink == 1
}

func validateStorage(path string, mode int) error {
	for i, suffix := range sqliteFileSuffixes {
		info, err := os.Lstat(path + suffix)
		switch {
		case errors.Is(err, os.ErrNotExist) && i == 0 && mode == openExisting:
			return ErrNotFound
		case errors.Is(err, os.ErrNotExist):
			continue
		case err != nil:
			return err
		case !regularFile(info):
			return ErrInvalidStorage
		case mode == openInit && i == 0:
			return ErrExists
		case mode == openInit || mode == openExisting && suffix == "-journal":
			return ErrStaleSidecars
		case i == 0 && mode == openExisting && info.Size() == 0:
			return ErrInvalidStorage
		}
		file, err := os.OpenFile(path+suffix, os.O_RDWR, 0)
		if err != nil {
			return classifyError(err, ErrInvalidStorage)
		}
		if err := file.Close(); err != nil {
			return classifyError(err, ErrInvalidStorage)
		}
	}
	probe, err := os.CreateTemp(filepath.Dir(path), ".moneyrows-probe-*")
	if err != nil {
		return classifyError(err, ErrInvalidStorage)
	}
	name := probe.Name()
	return classifyError(errors.Join(probe.Close(), os.Remove(name)), ErrInvalidStorage)
}

func removeFiles(path string) (err error) {
	for _, suffix := range sqliteFileSuffixes {
		if removeErr := os.Remove(path + suffix); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}

func lockPath(path string) string { return filepath.Clean(path) + ".lock" }
