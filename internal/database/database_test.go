package database

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// testPath returns a fresh database path inside t.TempDir().
func testPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "moneyrows.db")
}

func TestOpenMissingDatabaseFails(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	_, err := Open(ctx, path)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("Open on missing database: expected ErrNotFound, got %v", err)
	}
	// Open must not create the file.
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("Open created the database file; normal startup must never create storage")
	}
}

func TestInitCreatesDatabase(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database file not created: %v", err)
	}

	// The schema_migrations table must exist and be STRICT.
	var createSQL string
	err = db.Writer().QueryRowContext(ctx,
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'`).
		Scan(&createSQL)
	if err != nil {
		t.Fatalf("schema_migrations table missing: %v", err)
	}
	if !strings.Contains(createSQL, "STRICT") {
		t.Fatalf("schema_migrations is not a STRICT table: %s", createSQL)
	}

	// Migration 0001 must be recorded in history.
	var version int
	var checksum string
	var appliedAt int64
	err = db.Writer().QueryRowContext(ctx,
		`SELECT version, checksum, applied_at FROM schema_migrations WHERE version = 1`).
		Scan(&version, &checksum, &appliedAt)
	if err != nil {
		t.Fatalf("migration 1 not recorded: %v", err)
	}
	if version != 1 {
		t.Fatalf("expected version 1, got %d", version)
	}
	if len(checksum) != 64 {
		t.Fatalf("expected 64-char hex SHA-256, got %q", checksum)
	}
	if appliedAt <= 0 {
		t.Fatalf("expected positive applied_at, got %d", appliedAt)
	}
}

func TestInitRefusesOverwrite(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("first Init: %v", err)
	}
	db.Close()

	_, err = Init(ctx, path)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("second Init: expected ErrExists, got %v", err)
	}
}

func TestOpenExistingDatabase(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	initDB, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	initDB.Close()

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	// History must survive the reopen.
	var count int
	if err := db.Writer().QueryRowContext(ctx,
		`SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("read history: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 migration in history, got %d", count)
	}
}

func TestExclusiveLockPreventsConcurrentOpen(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	// A second Open while the first holds the lock must fail.
	_, err = Open(ctx, path)
	if !errors.Is(err, ErrLockContended) {
		t.Fatalf("concurrent Open: expected ErrLockContended, got %v", err)
	}

	// A second Init must also fail on the lock, not on existence.
	_, err = Init(ctx, path)
	if !errors.Is(err, ErrLockContended) {
		t.Fatalf("concurrent Init: expected ErrLockContended, got %v", err)
	}
}

func TestLockReleasedAfterClose(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// After Close, a new Open must succeed.
	db2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	db2.Close()
}

func TestResetReinitializesKnownFilesAndPreservesOthers(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close initial database: %v", err)
	}
	unknown := filepath.Join(filepath.Dir(path), "keep.txt")
	if err := os.WriteFile(unknown, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write unrelated file: %v", err)
	}
	if err := os.WriteFile(path+"-journal", []byte("stale"), 0o600); err != nil {
		t.Fatalf("write stale journal: %v", err)
	}

	resetDB, err := Reset(ctx, path)
	if err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if err := resetDB.Close(); err != nil {
		t.Fatalf("close reset database: %v", err)
	}
	if got, err := os.ReadFile(unknown); err != nil || string(got) != "keep" {
		t.Fatalf("Reset did not preserve unrelated file: %q, %v", got, err)
	}
	if _, err := os.Stat(path + "-journal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Reset preserved a known stale journal: %v", err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open reset database: %v", err)
	}
	reopened.Close()
}

func TestResetRefusesContendedLockWithoutRemoval(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	if resetDB, err := Reset(ctx, path); !errors.Is(err, ErrLockContended) {
		if resetDB != nil {
			resetDB.Close()
		}
		t.Fatalf("Reset with held lock: expected ErrLockContended, got %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("contended Reset removed the database: %v", err)
	}
}

func TestWriterPragmas(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	assertPragmaString(t, ctx, db.Writer(), "journal_mode", "wal")
	assertPragmaInt(t, ctx, db.Writer(), "synchronous", 2) // FULL
	assertPragmaInt(t, ctx, db.Writer(), "foreign_keys", 1)
	assertPragmaInt(t, ctx, db.Writer(), "busy_timeout", 5000)
}

func TestReaderPragmas(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	assertPragmaInt(t, ctx, db.Reader(), "foreign_keys", 1)
	assertPragmaInt(t, ctx, db.Reader(), "busy_timeout", 5000)
	assertPragmaInt(t, ctx, db.Reader(), "query_only", 1)
}

func TestReaderIsReadOnly(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	// A write through the reader pool must fail.
	_, err = db.Reader().ExecContext(ctx,
		`INSERT INTO schema_migrations (version, checksum, applied_at) VALUES (99, 'x', 0)`)
	if err == nil {
		t.Fatal("write through reader pool succeeded; reader must be read-only")
	}
}

func TestPoolLimits(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	if got := db.Writer().Stats().MaxOpenConnections; got != maxWriterConns {
		t.Fatalf("writer MaxOpenConnections = %d, want %d", got, maxWriterConns)
	}
	if got := db.Reader().Stats().MaxOpenConnections; got != maxReaderConns {
		t.Fatalf("reader MaxOpenConnections = %d, want %d", got, maxReaderConns)
	}
}

func TestInitFailureRemovesFile(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)

	// Create a directory at the database path so SQLite cannot create the file.
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	_, err := Init(ctx, path)
	if err == nil {
		t.Fatal("Init into a directory path should fail")
	}
	// No regular database file should have been left behind.
	info, statErr := os.Stat(path)
	if statErr == nil && !info.IsDir() {
		t.Fatal("Init left a database file behind after failure")
	}
}

func TestOpenRejectsEmptyAndForeignStorage(t *testing.T) {
	ctx := context.Background()
	t.Run("empty", func(t *testing.T) {
		path := testPath(t)
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatalf("write empty file: %v", err)
		}
		if db, err := Open(ctx, path); err == nil {
			db.Close()
			t.Fatal("Open accepted an empty file without migration history")
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat empty file: %v", err)
		}
		if info.Size() != 0 {
			t.Fatalf("Open modified the empty file: size = %d", info.Size())
		}
	})

	t.Run("foreign SQLite", func(t *testing.T) {
		path := testPath(t)
		raw, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("open foreign database: %v", err)
		}
		if _, err := raw.Exec(`CREATE TABLE unrelated (id INTEGER PRIMARY KEY) STRICT`); err != nil {
			raw.Close()
			t.Fatalf("create foreign table: %v", err)
		}
		if err := raw.Close(); err != nil {
			t.Fatalf("close foreign database: %v", err)
		}

		if db, err := Open(ctx, path); err == nil {
			db.Close()
			t.Fatal("Open initialized a foreign SQLite database without history")
		}
		raw, err = sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("reopen foreign database: %v", err)
		}
		defer raw.Close()
		var count int
		if err := raw.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'schema_migrations'`).Scan(&count); err != nil {
			t.Fatalf("inspect foreign database: %v", err)
		}
		if count != 0 {
			t.Fatal("Open added Moneyrows history to a foreign database")
		}
	})
}

func TestOpenRejectsNonSQLiteStorage(t *testing.T) {
	path := testPath(t)
	if err := os.WriteFile(path, []byte("not a SQLite database"), 0o600); err != nil {
		t.Fatalf("write foreign file: %v", err)
	}
	if db, err := Open(context.Background(), path); !errors.Is(err, ErrInvalidStorage) {
		if db != nil {
			db.Close()
		}
		t.Fatalf("Open with non-SQLite storage: expected ErrInvalidStorage, got %v", err)
	}
}

func TestInitRejectsStaleSidecarsAndPreservesThem(t *testing.T) {
	path := testPath(t)
	sidecar := path + "-wal"
	const content = "preexisting sidecar"
	if err := os.WriteFile(sidecar, []byte(content), 0o600); err != nil {
		t.Fatalf("write sidecar: %v", err)
	}

	if db, err := Init(context.Background(), path); err == nil {
		db.Close()
		t.Fatal("Init accepted a stale WAL sidecar")
	}
	got, err := os.ReadFile(sidecar)
	if err != nil {
		t.Fatalf("read preserved sidecar: %v", err)
	}
	if string(got) != content {
		t.Fatalf("Init changed a preexisting sidecar: %q", got)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Init created a main database beside a stale sidecar: %v", err)
	}
}

func TestInitCreatesMode0600(t *testing.T) {
	path := testPath(t)
	db, err := Init(context.Background(), path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat database: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("database mode = %04o, want 0600", got)
	}
}

func TestStoragePathAliasesAreRejected(t *testing.T) {
	ctx := context.Background()
	t.Run("relative", func(t *testing.T) {
		if db, err := Init(ctx, "relative.db"); !errors.Is(err, ErrInvalidPath) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Init with relative path: expected ErrInvalidPath, got %v", err)
		}
	})

	t.Run("database symlink", func(t *testing.T) {
		target := testPath(t)
		db, err := Init(ctx, target)
		if err != nil {
			t.Fatalf("Init target: %v", err)
		}
		db.Close()
		alias := filepath.Join(t.TempDir(), "alias.db")
		if err := os.Symlink(target, alias); err != nil {
			t.Fatalf("symlink database: %v", err)
		}
		if db, err := Open(ctx, alias); !errors.Is(err, ErrInvalidStorage) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Open through symlink: expected ErrInvalidStorage, got %v", err)
		}
	})

	t.Run("database hardlink", func(t *testing.T) {
		target := testPath(t)
		db, err := Init(ctx, target)
		if err != nil {
			t.Fatalf("Init target: %v", err)
		}
		db.Close()
		alias := filepath.Join(t.TempDir(), "alias.db")
		if err := os.Link(target, alias); err != nil {
			t.Fatalf("hardlink database: %v", err)
		}
		if db, err := Open(ctx, alias); !errors.Is(err, ErrInvalidStorage) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Open through hardlink: expected ErrInvalidStorage, got %v", err)
		}
	})

	t.Run("parent symlink", func(t *testing.T) {
		targetDir := t.TempDir()
		target := filepath.Join(targetDir, "moneyrows.db")
		db, err := Init(ctx, target)
		if err != nil {
			t.Fatalf("Init target: %v", err)
		}
		db.Close()
		aliasDir := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(targetDir, aliasDir); err != nil {
			t.Fatalf("symlink parent: %v", err)
		}
		if db, err := Open(ctx, filepath.Join(aliasDir, "moneyrows.db")); err == nil {
			db.Close()
			t.Fatal("Open accepted a symlinked parent directory")
		}
	})

	t.Run("lock symlink", func(t *testing.T) {
		path := testPath(t)
		target := filepath.Join(t.TempDir(), "foreign-lock")
		if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
			t.Fatalf("write lock target: %v", err)
		}
		if err := os.Symlink(target, lockPath(path)); err != nil {
			t.Fatalf("symlink lock: %v", err)
		}
		if db, err := Init(ctx, path); !errors.Is(err, ErrInvalidStorage) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Init with symlinked lock: expected ErrInvalidStorage, got %v", err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "keep" {
			t.Fatalf("lock symlink target changed: %q, %v", got, err)
		}
	})
}

func TestCanceledInitCleansOnlyNewFilesUnderLock(t *testing.T) {
	path := testPath(t)
	lock := lockPath(path)
	if err := os.WriteFile(lock, []byte("keep-lock"), 0o600); err != nil {
		t.Fatalf("write preexisting lock: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if db, err := Init(ctx, path); err == nil {
		db.Close()
		t.Fatal("Init succeeded with a canceled context")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled Init left a new database: %v", err)
	}
	if got, err := os.ReadFile(lock); err != nil || string(got) != "keep-lock" {
		t.Fatalf("canceled Init removed or changed a preexisting lock: %q, %v", got, err)
	}
}

func TestWriterContentionIsBoundedAndRecoverable(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	blocker, err := sql.Open("sqlite", buildDSN(path, false))
	if err != nil {
		t.Fatalf("open blocker: %v", err)
	}
	defer blocker.Close()
	blocker.SetMaxOpenConns(1)
	if err := blocker.PingContext(ctx); err != nil {
		t.Fatalf("ping blocker: %v", err)
	}
	blockingTx, err := blocker.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin blocking immediate transaction: %v", err)
	}
	defer func() { _ = blockingTx.Rollback() }()

	writeCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	tx, err := db.Writer().BeginTx(writeCtx, nil)
	if err == nil {
		_ = tx.Rollback()
		t.Fatal("writer began while another connection held BEGIN IMMEDIATE")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("contended BeginTx was not bounded by its deadline: %s (error %v)", elapsed, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) && !IsBusy(err) {
		t.Fatalf("contention returned an unrecoverable error: %v", err)
	}

	busyDSN, err := url.Parse(buildDSN(path, false))
	if err != nil {
		t.Fatalf("parse busy DSN: %v", err)
	}
	query := busyDSN.Query()
	query.Set("_busy_timeout", "20")
	busyDSN.RawQuery = query.Encode()
	busyDB, err := sql.Open("sqlite", busyDSN.String())
	if err != nil {
		t.Fatalf("open busy classifier connection: %v", err)
	}
	defer busyDB.Close()
	busyCtx, cancelBusy := context.WithTimeout(ctx, time.Second)
	defer cancelBusy()
	busyTx, err := busyDB.BeginTx(busyCtx, nil)
	if err == nil {
		_ = busyTx.Rollback()
		t.Fatal("short-timeout connection began despite the immediate write lock")
	}
	if !IsBusy(err) {
		t.Fatalf("SQLite contention was not classified as busy: %v", err)
	}

	if err := blockingTx.Rollback(); err != nil {
		t.Fatalf("release blocker: %v", err)
	}
	if _, err := db.Writer().ExecContext(ctx,
		`INSERT INTO schema_migrations (version, checksum, applied_at) VALUES (2, 'abc', 1)`); err != nil {
		t.Fatalf("writer did not recover after contention ended: %v", err)
	}
}

func TestSchemaMigrationsEnforcesStrictConstraints(t *testing.T) {
	ctx := context.Background()
	db, err := Init(ctx, testPath(t))
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	statements := []string{
		`INSERT INTO schema_migrations (version, checksum, applied_at) VALUES ('one', 'abc', 1)`,
		`INSERT INTO schema_migrations (version, checksum, applied_at) VALUES (2, NULL, 1)`,
		`INSERT INTO schema_migrations (version, checksum, applied_at) VALUES (1, 'abc', 1)`,
	}
	for _, statement := range statements {
		if _, err := db.Writer().ExecContext(ctx, statement); err == nil {
			t.Fatalf("constraint-violating statement succeeded: %s", statement)
		}
	}
}

func TestCloseRefusesOutstandingWriterConn(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	conn, err := db.Writer().Conn(ctx)
	if err != nil {
		t.Fatalf("checkout writer connection: %v", err)
	}

	if err := db.Close(); !errors.Is(err, ErrConnectionsOpen) {
		t.Fatalf("Close with outstanding connection: expected ErrConnectionsOpen, got %v", err)
	}
	// The lock must still be held: a competing Open is refused.
	if other, err := Open(ctx, path); !errors.Is(err, ErrLockContended) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("Open while Close retained the lock: expected ErrLockContended, got %v", err)
	}
	// The outstanding connection still works; retaining the lock is what
	// prevents a second process from opening the same storage underneath it.
	if err := conn.PingContext(ctx); err != nil {
		t.Fatalf("outstanding connection ping: %v", err)
	}
	// Returning the connection and retrying Close releases the lock.
	if err := conn.Close(); err != nil {
		t.Fatalf("return connection: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after lock release: %v", err)
	}
	reopened.Close()
}

func TestCloseRefusesOutstandingReaderConn(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	conn, err := db.Reader().Conn(ctx)
	if err != nil {
		t.Fatalf("checkout reader connection: %v", err)
	}
	defer conn.Close()

	if err := db.Close(); !errors.Is(err, ErrConnectionsOpen) {
		t.Fatalf("Close with outstanding reader connection: expected ErrConnectionsOpen, got %v", err)
	}
	if other, err := Open(ctx, path); !errors.Is(err, ErrLockContended) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("Open while Close retained the lock: expected ErrLockContended, got %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("return connection: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
}

func TestCloseRefusesOutstandingTransaction(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	tx, err := db.Writer().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}

	if err := db.Close(); !errors.Is(err, ErrConnectionsOpen) {
		t.Fatalf("Close with outstanding transaction: expected ErrConnectionsOpen, got %v", err)
	}
	if other, err := Open(ctx, path); !errors.Is(err, ErrLockContended) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("Open while Close retained the lock: expected ErrLockContended, got %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open after lock release: %v", err)
	}
	reopened.Close()
}

func TestOpenRefusesNonWritableFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permission bits")
	}
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read database: %v", err)
	}
	// Writable directory, read-only database file: SQLite mode=rw would
	// silently fall back to read-only, so Open must prove writer capability.
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer func() { _ = os.Chmod(path, 0o600) }()

	if db, err := Open(ctx, path); !errors.Is(err, ErrInvalidStorage) {
		if db != nil {
			db.Close()
		}
		t.Fatalf("Open with read-only database file: expected ErrInvalidStorage, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read database after refusal: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("Open modified the read-only database file before refusing it")
	}
}

func TestOpenRefusesNonWritableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permission bits")
	}
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The lock file already exists, so lock acquisition succeeds; creating
	// WAL sidecars in the read-only directory must still be refused.
	if err := os.Chmod(filepath.Dir(path), 0o555); err != nil {
		t.Fatalf("chmod directory: %v", err)
	}
	defer func() { _ = os.Chmod(filepath.Dir(path), 0o755) }()

	if db, err := Open(ctx, path); !errors.Is(err, ErrInvalidStorage) {
		if db != nil {
			db.Close()
		}
		t.Fatalf("Open with read-only database directory: expected ErrInvalidStorage, got %v", err)
	}
}

func TestOpenRefusesRollbackJournalModeWithoutRewriting(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Convert the initialized database to rollback journal mode with a plain
	// connection, simulating a foreign tool rewriting the header.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	var mode string
	if err := raw.QueryRow(`PRAGMA journal_mode=DELETE`).Scan(&mode); err != nil {
		raw.Close()
		t.Fatalf("switch to delete mode: %v", err)
	}
	if mode != "delete" {
		raw.Close()
		t.Fatalf("journal mode = %q, want delete", mode)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read database: %v", err)
	}

	// Open must refuse the non-WAL database instead of silently rewriting
	// its header back to WAL or accepting a weaker durability mode.
	if db, err := Open(ctx, path); !errors.Is(err, ErrInvalidStorage) {
		if db != nil {
			db.Close()
		}
		t.Fatalf("Open with rollback journal mode: expected ErrInvalidStorage, got %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read database after refusal: %v", err)
	}
	if string(before) != string(after) {
		t.Fatal("Open rewrote the header of a database it refused")
	}
	raw, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("reopen raw: %v", err)
	}
	defer raw.Close()
	if err := raw.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("read journal mode after refusal: %v", err)
	}
	if mode != "delete" {
		t.Fatalf("journal mode after refusal = %q, want delete (header must be untouched)", mode)
	}
}

func TestOpenRefusesUnsuitableSidecars(t *testing.T) {
	ctx := context.Background()

	t.Run("symlinked WAL", func(t *testing.T) {
		path := testPath(t)
		db, err := Init(ctx, path)
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// The read-only reader connection closes last and cannot checkpoint
		// away the WAL sidecar, so remove leftover sidecars before planting
		// the foreign symlink.
		for _, suffix := range sqliteSidecarSuffixes {
			if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("remove leftover sidecar: %v", err)
			}
		}
		target := filepath.Join(t.TempDir(), "foreign-wal")
		if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
			t.Fatalf("write sidecar target: %v", err)
		}
		if err := os.Symlink(target, path+"-wal"); err != nil {
			t.Fatalf("symlink sidecar: %v", err)
		}
		if db, err := Open(ctx, path); !errors.Is(err, ErrInvalidStorage) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Open with symlinked WAL sidecar: expected ErrInvalidStorage, got %v", err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != "keep" {
			t.Fatalf("symlink target changed: %q, %v", got, err)
		}
	})

	t.Run("rollback journal present", func(t *testing.T) {
		path := testPath(t)
		db, err := Init(ctx, path)
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// A WAL database never creates a rollback journal; its presence means
		// a foreign tool opened the storage, and SQLite would recover it with
		// writes before any validation could run.
		if err := os.WriteFile(path+"-journal", []byte("foreign"), 0o600); err != nil {
			t.Fatalf("write journal: %v", err)
		}
		if db, err := Open(ctx, path); !errors.Is(err, ErrStaleSidecars) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Open with rollback journal present: expected ErrStaleSidecars, got %v", err)
		}
	})
}

func TestInitPersistsWalInDatabaseHeader(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// A plain connection without any journal DSN parameter must still see
	// WAL: initialization persists the mode in the header instead of relying
	// on every connection rewriting it.
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open raw: %v", err)
	}
	defer raw.Close()
	var mode string
	if err := raw.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("read journal mode: %v", err)
	}
	if mode != "wal" {
		t.Fatalf("journal mode = %q, want wal persisted in the header", mode)
	}
}

func TestOpenRefusesCopiedHistoryTable(t *testing.T) {
	ctx := context.Background()

	initAndClose := func(t *testing.T) string {
		t.Helper()
		path := testPath(t)
		db, err := Init(ctx, path)
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		return path
	}
	replaceHistory := func(t *testing.T, path, createSQL string) {
		t.Helper()
		raw, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatalf("open raw: %v", err)
		}
		defer raw.Close()
		if _, err := raw.Exec(`ALTER TABLE schema_migrations RENAME TO schema_migrations_original`); err != nil {
			t.Fatalf("rename history: %v", err)
		}
		if _, err := raw.Exec(createSQL); err != nil {
			t.Fatalf("create replacement history: %v", err)
		}
		if _, err := raw.Exec(`INSERT INTO schema_migrations SELECT version, checksum, applied_at FROM schema_migrations_original`); err != nil {
			t.Fatalf("copy history rows: %v", err)
		}
		if _, err := raw.Exec(`DROP TABLE schema_migrations_original`); err != nil {
			t.Fatalf("drop original history: %v", err)
		}
	}

	t.Run("CREATE TABLE AS copy", func(t *testing.T) {
		path := initAndClose(t)
		// Rows and column names survive the copy, but STRICT, the primary
		// key and NOT NULL constraints are lost.
		replaceHistory(t, path, `CREATE TABLE schema_migrations AS SELECT version, checksum, applied_at FROM schema_migrations_original`)
		if db, err := Open(ctx, path); !errors.Is(err, ErrInvalidHistory) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Open with copied history table: expected ErrInvalidHistory, got %v", err)
		}
	})

	t.Run("STRICT without required columns", func(t *testing.T) {
		path := initAndClose(t)
		replaceHistory(t, path, `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT,
			applied_at INTEGER
		) STRICT`)
		if db, err := Open(ctx, path); !errors.Is(err, ErrInvalidHistory) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Open with nullable history columns: expected ErrInvalidHistory, got %v", err)
		}
	})

	t.Run("STRICT without primary key", func(t *testing.T) {
		path := initAndClose(t)
		replaceHistory(t, path, `CREATE TABLE schema_migrations (
			version INTEGER,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT`)
		if db, err := Open(ctx, path); !errors.Is(err, ErrInvalidHistory) {
			if db != nil {
				db.Close()
			}
			t.Fatalf("Open with keyless history table: expected ErrInvalidHistory, got %v", err)
		}
	})
}

// assertPragmaString reads a string PRAGMA value and compares it.
func assertPragmaString(t *testing.T, ctx context.Context, db *sql.DB, name, want string) {
	t.Helper()
	var got string
	if err := db.QueryRowContext(ctx, `PRAGMA `+name).Scan(&got); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	if got != want {
		t.Fatalf("PRAGMA %s = %q, want %q", name, got, want)
	}
}

// assertPragmaInt reads an integer PRAGMA value and compares it.
func assertPragmaInt(t *testing.T, ctx context.Context, db *sql.DB, name string, want int) {
	t.Helper()
	var got int
	if err := db.QueryRowContext(ctx, `PRAGMA `+name).Scan(&got); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	if got != want {
		t.Fatalf("PRAGMA %s = %d, want %d", name, got, want)
	}
}
