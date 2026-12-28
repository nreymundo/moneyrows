package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"modernc.org/sqlite"
)

// testMigrations builds an in-memory migration set for tests. Each entry is
// a filename and its SQL content.
func testMigrations(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, content := range files {
		fsys["migrations/"+name] = &fstest.MapFile{Data: []byte(content)}
	}
	return fsys
}

// openRawWriter opens a bare SQLite connection for migration tests, without
// the DB wrapper, so tests control the migration set.
func openRawWriter(t *testing.T, path string) *sql.DB {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("create database file: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close database file: %v", err)
	}
	db, err := sql.Open("sqlite", buildDSN(path, false))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		t.Fatalf("ping: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestMigrationFreshDatabaseAppliesInOrder(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_widgets.sql": `CREATE TABLE widgets (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL
		) STRICT;`,
	})

	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Both migrations must be recorded in order.
	rows, err := writer.QueryContext(ctx,
		`SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatalf("read history: %v", err)
	}
	defer rows.Close()
	var versions []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan: %v", err)
		}
		versions = append(versions, v)
	}
	if len(versions) != 2 || versions[0] != 1 || versions[1] != 2 {
		t.Fatalf("expected versions [1 2], got %v", versions)
	}

	// The widgets table must exist.
	exists, err := tableExists(ctx, writer, "widgets")
	if err != nil || !exists {
		t.Fatalf("widgets table missing: exists=%v err=%v", exists, err)
	}
}

func TestMigrationChecksumMismatchFails(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	original := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
	})
	if err := migrateFS(ctx, writer, original, true); err != nil {
		t.Fatalf("first migrate: %v", err)
	}

	// Same version, different content: the checksum must not match.
	tampered := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL,
			extra TEXT
		) STRICT;`,
	})
	err := migrateFS(ctx, writer, tampered, true)
	if !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch, got %v", err)
	}
}

func TestMigrationNewerSchemaFails(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	// Apply versions 1 and 2.
	v2 := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_widgets.sql": `CREATE TABLE widgets (id TEXT PRIMARY KEY) STRICT;`,
	})
	if err := migrateFS(ctx, writer, v2, true); err != nil {
		t.Fatalf("migrate v2: %v", err)
	}

	// Now try with only version 1 embedded: the database is newer.
	v1 := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
	})
	err := migrateFS(ctx, writer, v1, true)
	if !errors.Is(err, ErrSchemaNewer) {
		t.Fatalf("expected ErrSchemaNewer, got %v", err)
	}
}

func TestMigrationNonSequentialFails(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0003_gap.sql": `CREATE TABLE gap (id TEXT PRIMARY KEY) STRICT;`,
	})
	err := migrateFS(ctx, writer, fsys, true)
	if !errors.Is(err, ErrNonSequential) {
		t.Fatalf("expected ErrNonSequential, got %v", err)
	}
}

func TestMigrationFailureRollsBackAtomically(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_broken.sql": `CREATE TABLE broken (id TEXT PRIMARY KEY) STRICT;
			INSERT INTO broken (id) VALUES ('duplicate'), ('duplicate');`,
	})
	err := migrateFS(ctx, writer, fsys, true)
	if !errors.Is(err, ErrMigrationFailed) {
		t.Fatalf("expected ErrMigrationFailed, got %v", err)
	}

	// Migration 1 must remain committed; migration 2 must leave no trace.
	var count int
	if err := writer.QueryRowContext(ctx,
		`SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("read history: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 committed migration, got %d", count)
	}
	exists, err := tableExists(ctx, writer, "broken")
	if err != nil {
		t.Fatalf("check broken table: %v", err)
	}
	if exists {
		t.Fatal("broken table exists; migration 2 should have rolled back")
	}
}

var cancellationDriverSequence uint64

func TestMigrationInterruptionLeavesNoPartialHistory(t *testing.T) {
	ctx := context.Background()
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var called atomic.Bool
	sqliteDriver := &sqlite.Driver{}
	if err := sqliteDriver.RegisterScalarFunction("cancel_migration", 0,
		func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
			called.Store(true)
			cancel()
			return int64(1), nil
		}); err != nil {
		t.Fatalf("register cancellation function: %v", err)
	}
	driverName := fmt.Sprintf("sqlite-cancel-%d", atomic.AddUint64(&cancellationDriverSequence, 1))
	sql.Register(driverName, sqliteDriver)
	path := testPath(t)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("create database file: %v", err)
	}
	file.Close()
	writer, err := sql.Open(driverName, buildDSN(path, false))
	if err != nil {
		t.Fatalf("open cancellation database: %v", err)
	}
	defer writer.Close()
	writer.SetMaxOpenConns(1)
	if err := writer.PingContext(ctx); err != nil {
		t.Fatalf("ping cancellation database: %v", err)
	}

	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_slow.sql": `
			CREATE TABLE slow (id INTEGER PRIMARY KEY) STRICT;
			INSERT INTO slow (id) VALUES (cancel_migration());
			CREATE TABLE after_cancel (id INTEGER PRIMARY KEY) STRICT;
		`,
	})
	onlyV1 := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
	})
	if err := migrateFS(cancelCtx, writer, onlyV1, true); err != nil {
		t.Fatalf("migrate v1: %v", err)
	}
	if err := migrateFS(cancelCtx, writer, fsys, true); !errors.Is(err, ErrMigrationFailed) {
		t.Fatalf("expected interrupted migration failure, got %v", err)
	}
	if !called.Load() {
		t.Fatal("migration was canceled before its SQL executed")
	}

	var count int
	if err := writer.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("read history: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 migration after interruption, got %d", count)
	}
	for _, table := range []string{"slow", "after_cancel"} {
		exists, err := tableExists(ctx, writer, table)
		if err != nil {
			t.Fatalf("check %s table: %v", table, err)
		}
		if exists {
			t.Fatalf("%s exists; interrupted migration should have rolled back", table)
		}
	}

	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("re-run migrate: %v", err)
	}
	if err := writer.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("read history after retry: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 migrations after re-run, got %d", count)
	}
}

func TestMigrationIdempotentRestart(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
	})

	// First run applies migration 1.
	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	// Second run with the same set must be a no-op.
	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("second migrate: %v", err)
	}

	var count int
	if err := writer.QueryRowContext(ctx,
		`SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("read history: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 migration after re-run, got %d", count)
	}
}

func TestIntegrityCheckDetectsForeignKeyViolation(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	// Create a schema with a foreign key, then violate it with foreign_keys
	// temporarily off (simulating a corrupted database).
	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_parent_child.sql": `
			CREATE TABLE parent (id TEXT PRIMARY KEY) STRICT;
			CREATE TABLE child (
				id TEXT PRIMARY KEY,
				parent_id TEXT NOT NULL REFERENCES parent(id)
			) STRICT;
		`,
	})
	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Insert an orphaned child row with foreign_keys off to simulate corruption.
	if _, err := writer.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatalf("disable fk: %v", err)
	}
	if _, err := writer.ExecContext(ctx,
		`INSERT INTO child (id, parent_id) VALUES ('c1', 'nonexistent')`); err != nil {
		t.Fatalf("insert orphan: %v", err)
	}
	if _, err := writer.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("enable fk: %v", err)
	}

	err := checkIntegrity(ctx, writer)
	if !errors.Is(err, ErrIntegrityCheck) {
		t.Fatalf("expected ErrIntegrityCheck, got %v", err)
	}
}

func TestIntegrityCheckPassesOnCleanDatabase(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	writer := openRawWriter(t, path)

	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
	})
	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := checkIntegrity(ctx, writer); err != nil {
		t.Fatalf("integrity check on clean database: %v", err)
	}
}

func TestMigrationExistingPrefixAppliesPending(t *testing.T) {
	ctx := context.Background()
	writer := openRawWriter(t, testPath(t))
	v1 := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
	})
	if err := migrateFS(ctx, writer, v1, true); err != nil {
		t.Fatalf("initialize v1: %v", err)
	}
	v2 := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_widgets.sql": `CREATE TABLE widgets (id TEXT PRIMARY KEY) STRICT;`,
	})
	if err := migrateFS(ctx, writer, v2, false); err != nil {
		t.Fatalf("open existing prefix with pending migration: %v", err)
	}
	var count int
	if err := writer.QueryRowContext(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("read history: %v", err)
	}
	if count != 2 {
		t.Fatalf("history count = %d, want 2", count)
	}
}

func TestMigrationHistoryGapFails(t *testing.T) {
	ctx := context.Background()
	writer := openRawWriter(t, testPath(t))
	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_widgets.sql": `CREATE TABLE IF NOT EXISTS widgets (id TEXT PRIMARY KEY) STRICT;`,
		"0003_gadgets.sql": `CREATE TABLE IF NOT EXISTS gadgets (id TEXT PRIMARY KEY) STRICT;`,
	})
	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("initial migrate: %v", err)
	}
	if _, err := writer.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version = 2`); err != nil {
		t.Fatalf("create history gap: %v", err)
	}

	if err := migrateFS(ctx, writer, fsys, false); !errors.Is(err, ErrInvalidHistory) {
		t.Fatalf("migrate with history gap: expected ErrInvalidHistory, got %v", err)
	}
}

func TestMigrationExecutesFullSQLScript(t *testing.T) {
	ctx := context.Background()
	writer := openRawWriter(t, testPath(t))
	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at INTEGER NOT NULL
		) STRICT;`,
		"0002_messages.sql": `
			CREATE TABLE messages (id INTEGER PRIMARY KEY, body TEXT NOT NULL) STRICT;
			INSERT INTO messages (body) VALUES ('first;second');
		`,
	})
	if err := migrateFS(ctx, writer, fsys, true); err != nil {
		t.Fatalf("migrate full script: %v", err)
	}
	var body string
	if err := writer.QueryRowContext(ctx, `SELECT body FROM messages WHERE id = 1`).Scan(&body); err != nil {
		t.Fatalf("read migrated message: %v", err)
	}
	if body != "first;second" {
		t.Fatalf("migrated body = %q, want %q", body, "first;second")
	}
}

func TestOpenFailsRealQuickCheck(t *testing.T) {
	ctx := context.Background()
	path := testPath(t)
	db, err := Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if _, err := db.Writer().ExecContext(ctx, `
		CREATE TABLE widgets (id INTEGER PRIMARY KEY, value TEXT NOT NULL) STRICT;
		WITH RECURSIVE c(x) AS (
			VALUES(1) UNION ALL SELECT x+1 FROM c WHERE x<200
		)
		INSERT INTO widgets SELECT x, printf('%0100d', x) FROM c;
	`); err != nil {
		db.Close()
		t.Fatalf("create widget pages: %v", err)
	}
	var pageSize int
	if err := db.Writer().QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil {
		db.Close()
		t.Fatalf("read page size: %v", err)
	}
	var page int
	if err := db.Writer().QueryRowContext(ctx, `SELECT max(pageno) FROM dbstat WHERE name = 'widgets'`).Scan(&page); err != nil {
		db.Close()
		t.Fatalf("locate widget page: %v", err)
	}
	if _, err := db.Writer().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		db.Close()
		t.Fatalf("checkpoint: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close before corruption: %v", err)
	}

	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open for corruption: %v", err)
	}
	corruption := make([]byte, pageSize)
	for i := range corruption {
		corruption[i] = 0xff
	}
	if _, err := file.WriteAt(corruption, int64(page-1)*int64(pageSize)); err != nil {
		file.Close()
		t.Fatalf("corrupt data page: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close corrupted file: %v", err)
	}

	db, err = Open(ctx, path)
	if db != nil {
		db.Close()
	}
	if !errors.Is(err, ErrIntegrityCheck) || !strings.Contains(err.Error(), "quick_check") {
		t.Fatalf("Open with corrupted data page: expected quick_check ErrIntegrityCheck, got %v", err)
	}
}

func TestChecksumIsSHA256OfContent(t *testing.T) {
	content := `CREATE TABLE schema_migrations (
		version INTEGER PRIMARY KEY,
		checksum TEXT NOT NULL,
		applied_at INTEGER NOT NULL
	) STRICT;`
	fsys := testMigrations(map[string]string{
		"0001_schema_migrations.sql": content,
	})
	embedded, err := loadMigrations(fsys)
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	if len(embedded) != 1 {
		t.Fatalf("expected 1 migration, got %d", len(embedded))
	}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	if embedded[0].checksum != want {
		t.Fatalf("checksum = %q, want %q", embedded[0].checksum, want)
	}
}

func TestLoadMigrationsRejectsBadFilename(t *testing.T) {
	// No underscore separator at all.
	fsys := testMigrations(map[string]string{
		"oversion.sql": `SELECT 1;`,
	})
	_, err := loadMigrations(fsys)
	if err == nil || !strings.Contains(err.Error(), "NNNN_name") {
		t.Fatalf("expected filename format error, got %v", err)
	}

	// Non-numeric version prefix.
	fsys = testMigrations(map[string]string{
		"abc_name.sql": `SELECT 1;`,
	})
	_, err = loadMigrations(fsys)
	if err == nil || !strings.Contains(err.Error(), "invalid version") {
		t.Fatalf("expected invalid version error, got %v", err)
	}
}

func TestLoadMigrationsDistinguishesEmptySetFromGap(t *testing.T) {
	// A migrations directory without any SQL files is a packaging failure,
	// not a version gap in an otherwise present set.
	fsys := testMigrations(map[string]string{
		"README.txt": `no migrations here`,
	})
	if _, err := loadMigrations(fsys); !errors.Is(err, ErrNoMigrations) {
		t.Fatalf("expected ErrNoMigrations for an empty embedded set, got %v", err)
	}
}
