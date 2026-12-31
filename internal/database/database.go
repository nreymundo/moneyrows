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

	sqlcdb "github.com/nreymundo/moneyrows/internal/database/internal/db"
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
	openImport     = 3
)

var sqliteFileSuffixes = []string{"", "-wal", "-shm", "-journal"}

type DB struct {
	writer, reader *sql.DB
	lock           *os.File
	maintenance    *os.File
}

func Open(ctx context.Context, path string) (*DB, error)  { return open(ctx, path, openExisting) }
func Init(ctx context.Context, path string) (*DB, error)  { return open(ctx, path, openInit) }
func Reset(ctx context.Context, path string) (*DB, error) { return open(ctx, path, openReset) }
func OpenForImport(ctx context.Context, path string) (*DB, error) {
	return open(ctx, path, openImport)
}

func canonicalPath(path string) bool {
	canonical, pathErr := filepath.EvalSymlinks(filepath.Dir(path))
	return filepath.IsAbs(path) && filepath.Clean(path) == path && pathErr == nil && canonical == filepath.Dir(path)
}

func lockFile(path string) (*os.File, error) {
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, errors.Join(ErrInvalidStorage, err)
	}
	if info, err := lock.Stat(); err != nil || !regularFile(info) {
		return nil, errors.Join(ErrInvalidStorage, lock.Close())
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errors.Join(ErrLockContended, lock.Close())
		}
		return nil, errors.Join(ErrInvalidStorage, err, lock.Close())
	}
	return lock, nil
}

func lockStorage(path string, liveBackup bool) (maintenance, primary *os.File, err error) {
	if !canonicalPath(path) {
		return nil, nil, ErrInvalidPath
	}
	maintenance, err = lockFile(path + ".maintenance")
	if err != nil {
		return nil, nil, err
	}
	primary, err = lockFile(path + ".lock")
	if liveBackup && errors.Is(err, ErrLockContended) {
		return maintenance, nil, nil
	}
	if err != nil {
		return nil, nil, errors.Join(err, maintenance.Close())
	}
	if liveBackup {
		return nil, nil, errors.Join(errors.New("live backup requires a running server"), primary.Close(), maintenance.Close())
	}
	return maintenance, primary, nil
}

func open(ctx context.Context, path string, mode int) (db *DB, err error) {
	maintenance, lock, err := lockStorage(path, false)
	if err != nil {
		return nil, err
	}
	var writer, reader *sql.DB
	created := false
	defer func() {
		if err == nil {
			return
		}
		for _, pool := range []*sql.DB{writer, reader} {
			if pool != nil {
				err = errors.Join(err, pool.Close())
			}
		}
		if created {
			err = errors.Join(err, removeFiles(path))
		}
		err = errors.Join(err, lock.Close())
		if maintenance != nil {
			err = errors.Join(err, maintenance.Close())
		}
	}()
	importing := mode == openImport
	if importing {
		mode = openExisting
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
	if writer, err = openPool(ctx, buildDSN(path, writerQuery), maxWriterConns); err != nil {
		return nil, err
	}
	if err = prepareWriter(ctx, writer, mode != openExisting, !importing); err != nil {
		return nil, err
	}
	if reader, err = openPool(ctx, buildDSN(path, readerQuery), maxReaderConns); err != nil {
		return nil, err
	}
	if mode == openExisting && !importing {
		err = maintenance.Close()
		maintenance = nil
		if err != nil {
			return nil, err
		}
	}
	return &DB{writer: writer, reader: reader, lock: lock, maintenance: maintenance}, nil
}

func checkWAL(ctx context.Context, db sqlcdb.DBTX, initialize bool) error {
	pragma := "PRAGMA journal_mode"
	if initialize {
		pragma += "=WAL"
	}
	var journal string
	if err := db.QueryRowContext(ctx, pragma).Scan(&journal); err != nil {
		return classifyError(err, ErrInvalidStorage)
	}
	if journal != "wal" {
		return ErrInvalidStorage
	}
	return nil
}

func prepareWriter(ctx context.Context, writer *sql.DB, initialize, apply bool) error {
	if err := checkWAL(ctx, writer, initialize); err != nil {
		return err
	}
	var synchronous string
	if err := writer.QueryRowContext(ctx, `PRAGMA synchronous`).Scan(&synchronous); err != nil {
		return classifyError(err, ErrInvalidStorage)
	}
	if synchronous != "2" {
		return ErrInvalidStorage
	}
	if err := processMigrations(ctx, writer, migrations, initialize, apply); err != nil {
		return err
	}
	return checkIntegrity(ctx, writer, "quick_check")
}

func openPool(ctx context.Context, dsn string, maxConns int) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, classifyError(err, ErrInvalidStorage)
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	if err := db.PingContext(ctx); err != nil {
		return nil, classifyError(errors.Join(err, db.Close()), ErrInvalidStorage)
	}
	return db, nil
}

func buildDSN(path, query string) string {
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

func (db *DB) Close() error {
	err := errors.Join(db.writer.Close(), db.reader.Close())
	if open := db.writer.Stats().OpenConnections + db.reader.Stats().OpenConnections; open > 0 {
		return errors.Join(err, fmt.Errorf("%w: %d still open", ErrConnectionsOpen, open))
	}
	if db.lock != nil {
		err = errors.Join(err, db.lock.Close())
		db.lock = nil
	}
	if db.maintenance != nil {
		err = errors.Join(err, db.maintenance.Close())
		db.maintenance = nil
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
	return classifyError(errors.Join(probe.Close(), os.Remove(probe.Name())), ErrInvalidStorage)
}

func removeFiles(path string) (err error) {
	for _, suffix := range sqliteFileSuffixes {
		if removeErr := os.Remove(path + suffix); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}
