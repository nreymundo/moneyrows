package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"modernc.org/sqlite"
)

func testMigrations(t *testing.T, extra map[string]string) fstest.MapFS {
	t.Helper()
	data, err := migrations.ReadFile("migrations/0001_schema_migrations.sql")
	checkErr(t, err)
	fsys := fstest.MapFS{"migrations/0001_schema_migrations.sql": {Data: data}}
	for name, content := range extra {
		fsys["migrations/"+name] = &fstest.MapFile{Data: []byte(content)}
	}
	return fsys
}

func expectHistory(t *testing.T, db *sql.DB, want int) {
	t.Helper()
	var n int
	checkErr(t, db.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&n))
	if n != want {
		t.Fatalf("history count = %d, want %d", n, want)
	}
}

func TestImportRefusesPendingMigrations(t *testing.T) {
	path := testPath(t)
	writer := sqlDB(t, "file:"+path)
	checkErr(t, checkWAL(t.Context(), writer, true))
	checkErr(t, migrateFS(t.Context(), writer, testMigrations(t, nil), true))
	checkErr(t, writer.Close())
	refuseUnchanged(t, OpenForImport, path, ErrInvalidHistory, path)
}

func TestOpenRejectsInvalidStorage(t *testing.T) {
	for name, tc := range map[string]struct {
		sql  string
		want error
	}{
		"history gap":     {`DELETE FROM schema_migrations WHERE version = 1`, ErrInvalidHistory},
		"newer schema":    {`INSERT INTO schema_migrations VALUES (99, 'abc', 1)`, ErrSchemaNewer},
		"checksum tamper": {`UPDATE schema_migrations SET checksum = 'tampered'`, ErrChecksumMismatch},
		"ctas replacement": {`ALTER TABLE schema_migrations RENAME TO old;
			CREATE TABLE schema_migrations AS SELECT * FROM old; DROP TABLE old`, ErrInvalidHistory},
		"empty history":       {`DELETE FROM schema_migrations`, ErrInvalidHistory},
		"missing table":       {`DROP TABLE schema_migrations`, ErrInvalidHistory},
		"incompatible schema": {`ALTER TABLE browser_sessions DROP COLUMN csrf_token`, ErrInvalidHistory},
		"nullable columns": {`ALTER TABLE schema_migrations RENAME TO old;
			CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, checksum TEXT, applied_at INTEGER) STRICT;
			INSERT INTO schema_migrations SELECT * FROM old; DROP TABLE old`, ErrInvalidHistory},
		"foreign key violation": {financialRecords + `; PRAGMA foreign_keys=OFF; DELETE FROM categories`, ErrIntegrityCheck},
		"quick_check violation": {financialRecords + `; PRAGMA ignore_check_constraints=ON; UPDATE transactions SET amount_cents=-1`, ErrIntegrityCheck},
	} {
		t.Run(name, func(t *testing.T) {
			path := testPath(t)
			db := openDB(t, Init, path)
			_, err := db.Writer().ExecContext(t.Context(), tc.sql)
			checkErr(t, err)
			checkErr(t, db.Close())
			refuse(t, Open, path, tc.want)
		})
	}
}

func TestOpenUpgradesFinancialRecords(t *testing.T) {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	checkErr(t, err)
	prefix := fstest.MapFS{}
	for i, name := range names[:len(names)-1] {
		data, err := migrations.ReadFile(name)
		checkErr(t, err)
		prefix[name] = &fstest.MapFile{Data: data}
		if i+1 < 4 {
			continue
		}
		t.Run(fmt.Sprintf("schema_%d", i+1), func(t *testing.T) {
			ctx, path := t.Context(), testPath(t)
			checkErr(t, os.WriteFile(path, nil, 0o600))
			writer := sqlDB(t, buildDSN(path, writerQuery))
			checkErr(t, checkWAL(ctx, writer, true))
			checkErr(t, migrateFS(ctx, writer, prefix, true))
			_, err := writer.ExecContext(ctx, financialRecords)
			checkErr(t, err)
			checkErr(t, writer.Close())

			db := openDB(t, Open, path)
			expectHistory(t, db.Reader(), len(names))
			var linked int
			checkErr(t, db.Reader().QueryRowContext(ctx, `SELECT count(*) FROM transactions t
				JOIN categories c ON c.id=t.category_id AND c.name='Food'
				JOIN counterparties p ON p.id=t.counterparty_id AND p.name='Shop'
				JOIN submissions s ON s.transaction_id=t.id AND s.submission_key=t.id
				WHERE (t.id=printf('%036d',3) AND t.deleted_at IS NULL)
				   OR (t.id=printf('%036d',4) AND t.deleted_at=2 AND t.transaction_type='refund' AND t.amount_cents=678)`).Scan(&linked))
			if linked != 2 {
				t.Fatalf("preserved %d linked records, want active expense and trashed refund", linked)
			}
			m, err := snapshotTotals(ctx, db.Reader(), time.Time{})
			checkErr(t, err)
			if m.Totals["expense"] != 12345 || m.Totals["refund"] != 0 {
				t.Fatalf("active totals after upgrade = %v, want expense 12345 only", m.Totals)
			}
		})
	}
}

func TestMigrateFSForward(t *testing.T) {
	ctx := t.Context()
	path := testPath(t)
	checkErr(t, os.WriteFile(path, nil, 0o600))
	writer := sqlDB(t, buildDSN(path, writerQuery))
	for name, tc := range map[string]struct {
		fsys fstest.MapFS
		want error
	}{
		"empty set":        {fstest.MapFS{}, ErrNoMigrations},
		"version gap":      {testMigrations(t, map[string]string{"0003_gap.sql": "SELECT 1;"}), ErrNonSequential},
		"unparseable name": {testMigrations(t, map[string]string{"abc.sql": "SELECT 1;"}), ErrNonSequential},
	} {
		t.Run(name, func(t *testing.T) {
			if err := migrateFS(ctx, writer, tc.fsys, true); !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
		})
	}
	const widgets = `CREATE TABLE widgets (id TEXT PRIMARY KEY, name TEXT NOT NULL) STRICT;
		INSERT INTO widgets (id, name) VALUES ('w1', 'first;second');`
	fsys := testMigrations(t, map[string]string{"0002_widgets.sql": widgets})
	set := func(name, content string) { fsys["migrations/"+name] = &fstest.MapFile{Data: []byte(content)} }
	checkErr(t, migrateFS(ctx, writer, fsys, true))
	set("0003_broken.sql", `CREATE TABLE broken (id TEXT PRIMARY KEY) STRICT;
		INSERT INTO broken (id) VALUES ('d'), ('d');`)
	if err := migrateFS(ctx, writer, fsys, false); !errors.Is(err, ErrMigrationFailed) {
		t.Fatalf("expected ErrMigrationFailed, got %v", err)
	}
	expectHistory(t, writer, 2)
	set("0003_broken.sql", `CREATE TABLE broken (id TEXT PRIMARY KEY) STRICT;`)
	checkErr(t, migrateFS(ctx, writer, fsys, false))
	expectHistory(t, writer, 3)
}

func TestMigrateFSCancellation(t *testing.T) {
	ctx := t.Context()
	cancelCtx, cancel := context.WithCancel(ctx)
	d := &sqlite.Driver{}
	checkErr(t, d.RegisterScalarFunction("cancel_migration", 0,
		func(_ *sqlite.FunctionContext, _ []driver.Value) (driver.Value, error) {
			cancel()
			return int64(1), nil
		}))
	driverName := fmt.Sprintf("sqlite-cancel-%d", atomic.AddUint64(&cancelSeq, 1))
	sql.Register(driverName, d)
	path := testPath(t)
	checkErr(t, os.WriteFile(path, nil, 0o600))
	raw, err := sql.Open(driverName, buildDSN(path, writerQuery))
	checkErr(t, err)
	t.Cleanup(func() { checkErr(t, raw.Close()) })
	fsys := testMigrations(t, map[string]string{"0002_slow.sql": `
		CREATE TABLE slow (id INTEGER PRIMARY KEY) STRICT;
		INSERT INTO slow (id) VALUES (cancel_migration());
		CREATE TABLE after_cancel (id INTEGER PRIMARY KEY) STRICT;`})
	if err := migrateFS(cancelCtx, raw, fsys, true); !errors.Is(err, ErrMigrationFailed) {
		t.Fatalf("expected ErrMigrationFailed, got %v", err)
	}
	if inUse := raw.Stats().InUse; inUse != 0 {
		t.Fatalf("migrateFS returned with %d connections in use", inUse)
	}
	expectHistory(t, raw, 1)
	checkErr(t, migrateFS(ctx, raw, fsys, false))
	expectHistory(t, raw, 2)
}

var cancelSeq uint64
