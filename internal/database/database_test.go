package database

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type operation func(context.Context, string) (*DB, error)

func testPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "moneyrows.db")
}

func checkErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func openDB(t *testing.T, op operation, path string) *DB {
	t.Helper()
	db, err := op(t.Context(), path)
	checkErr(t, err)
	t.Cleanup(func() { checkErr(t, db.Close()) })
	return db
}

func refuse(t *testing.T, op operation, path string, want error) {
	t.Helper()
	db, err := op(t.Context(), path)
	if db != nil {
		checkErr(t, db.Close())
	}
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func refuseUnchanged(t *testing.T, op operation, path string, want error, file string) {
	t.Helper()
	before, err := os.ReadFile(file)
	checkErr(t, err)
	refuse(t, op, path, want)
	after, err := os.ReadFile(file)
	checkErr(t, err)
	if string(after) != string(before) {
		t.Fatal("file changed")
	}
}

func sqlDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", dsn)
	checkErr(t, err)
	t.Cleanup(func() { checkErr(t, db.Close()) })
	return db
}

func TestInitAndLockLifecycle(t *testing.T) {
	path := testPath(t)
	refuse(t, Open, path, ErrNotFound)
	db := openDB(t, Init, path)
	info, err := os.Stat(path)
	checkErr(t, err)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o, want 600", info.Mode().Perm())
	}
	for _, op := range []operation{Open, Init, Reset} {
		refuse(t, op, path, ErrLockContended)
	}
	checkErr(t, db.Close())
	refuse(t, Init, path, ErrExists)
}

func TestOpenRefusesUnsuitableStorage(t *testing.T) {
	stale := testPath(t)
	checkErr(t, os.WriteFile(stale+"-wal", []byte("keep"), 0o600))
	refuseUnchanged(t, Init, stale, ErrStaleSidecars, stale+"-wal")
	for _, content := range [][]byte{nil, []byte("not a SQLite database")} {
		path := testPath(t)
		checkErr(t, os.WriteFile(path, content, 0o600))
		refuseUnchanged(t, Open, path, ErrInvalidStorage, path)
	}
	foreign := testPath(t)
	raw := sqlDB(t, foreign)
	_, err := raw.Exec(`CREATE TABLE unrelated (id INTEGER PRIMARY KEY) STRICT`)
	checkErr(t, err)
	checkErr(t, raw.Close())
	refuseUnchanged(t, Open, foreign, ErrInvalidStorage, foreign)
	journaled := testPath(t)
	checkErr(t, openDB(t, Init, journaled).Close())
	checkErr(t, os.WriteFile(journaled+"-journal", []byte("keep"), 0o600))
	refuseUnchanged(t, Open, journaled, ErrStaleSidecars, journaled)
	refuse(t, Init, "relative.db", ErrInvalidPath)
	parent := filepath.Join(t.TempDir(), "parent")
	checkErr(t, os.Symlink(t.TempDir(), parent))
	refuse(t, Open, filepath.Join(parent, "db"), ErrInvalidPath)
}

func TestRefusesLinkedStorage(t *testing.T) {
	path := testPath(t)
	db := openDB(t, Init, path)
	checkErr(t, db.Close())
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		alias := filepath.Join(t.TempDir(), "alias.db")
		checkErr(t, link(path, alias))
		refuse(t, Open, alias, ErrInvalidStorage)
		checkErr(t, os.Remove(alias))
	}
	locked := testPath(t)
	checkErr(t, os.Symlink(path, locked+".lock"))
	refuseUnchanged(t, Init, locked, ErrInvalidStorage, path)
	checkErr(t, os.Symlink(path, path+"-journal"))
	refuseUnchanged(t, Reset, path, ErrInvalidStorage, path)
}

func TestCloseWithOutstandingHandles(t *testing.T) {
	path := testPath(t)
	db := openDB(t, Init, path)
	reader, err := db.Reader().Conn(t.Context())
	checkErr(t, err)
	tx, err := db.Writer().BeginTx(t.Context(), nil)
	checkErr(t, err)
	if err := db.Close(); !errors.Is(err, ErrConnectionsOpen) {
		t.Fatalf("Close error = %v, want ErrConnectionsOpen", err)
	}
	refuse(t, Open, path, ErrLockContended)
	checkErr(t, reader.Close())
	checkErr(t, tx.Rollback())
	checkErr(t, db.Close())
	checkErr(t, openDB(t, Open, path).Close())
}

func TestPragmasAndPools(t *testing.T) {
	db := openDB(t, Init, testPath(t))
	for pool, pragmas := range map[*sql.DB]map[string]string{
		db.Writer(): {"journal_mode": "wal", "synchronous": "2", "foreign_keys": "1", "busy_timeout": "5000"},
		db.Reader(): {"foreign_keys": "1", "busy_timeout": "5000", "query_only": "1"},
	} {
		for name, want := range pragmas {
			var got string
			checkErr(t, pool.QueryRowContext(t.Context(), `PRAGMA `+name).Scan(&got))
			if got != want {
				t.Errorf("PRAGMA %s = %q, want %q", name, got, want)
			}
		}
	}
	if db.Writer().Stats().MaxOpenConnections != 1 || db.Reader().Stats().MaxOpenConnections != 4 {
		t.Fatal("pool limits are not one writer and four readers")
	}
	if _, err := db.Reader().ExecContext(t.Context(), `INSERT INTO schema_migrations VALUES (99, 'x', 0)`); err == nil {
		t.Error("reader accepted a write")
	}
	if _, err := db.Writer().ExecContext(t.Context(), `INSERT INTO schema_migrations VALUES (2, 'abc', 'soon')`); err == nil {
		t.Error("STRICT history accepted a text applied_at")
	}
}

func TestContentionAndRecovery(t *testing.T) {
	path := testPath(t)
	db := openDB(t, Init, path)
	blocker := sqlDB(t, buildDSN(path, writerQuery))
	blockingTx, err := blocker.BeginTx(t.Context(), nil)
	checkErr(t, err)
	t.Cleanup(func() { _ = blockingTx.Rollback() })
	writeCtx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	started := time.Now()
	tx, err := db.Writer().BeginTx(writeCtx, nil)
	if err == nil {
		checkErr(t, tx.Rollback())
		t.Fatal("writer began despite the blocker")
	}
	if elapsed := time.Since(started); !IsBusy(err) || elapsed >= 8*time.Second {
		t.Fatalf("contended begin = %v after %s, want a busy error within the deadline", err, elapsed)
	}
	checkErr(t, blockingTx.Rollback())
	_, err = db.Writer().ExecContext(t.Context(), `INSERT INTO schema_migrations VALUES (2, 'abc', 1)`)
	checkErr(t, err)
}

func TestCanceledInitAndReadOnlyStorage(t *testing.T) {
	path := testPath(t)
	checkErr(t, os.WriteFile(path+".lock", []byte("keep"), 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	refuseUnchanged(t, func(_ context.Context, p string) (*DB, error) { return Init(ctx, p) },
		path, context.Canceled, path+".lock")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("canceled Init left a database")
	}
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permission bits")
	}
	readOnly := testPath(t)
	db := openDB(t, Init, readOnly)
	checkErr(t, db.Close())
	checkErr(t, os.Chmod(readOnly, 0o444))
	t.Cleanup(func() { checkErr(t, os.Chmod(readOnly, 0o600)) })
	refuseUnchanged(t, Open, readOnly, ErrInvalidStorage, readOnly)
	// Writable db and lock in a read-only directory: sidecar creation must still be refused.
	checkErr(t, os.Chmod(readOnly, 0o600))
	checkErr(t, os.Chmod(filepath.Dir(readOnly), 0o555))
	t.Cleanup(func() { checkErr(t, os.Chmod(filepath.Dir(readOnly), 0o755)) })
	refuseUnchanged(t, Open, readOnly, ErrInvalidStorage, readOnly)
}
