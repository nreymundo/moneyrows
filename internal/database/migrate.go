package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	sqlcdb "github.com/nreymundo/moneyrows/internal/database/internal/db"
)

var (
	ErrSchemaNewer      = errors.New("database schema is newer than this binary")
	ErrChecksumMismatch = errors.New("migration checksum mismatch")
	ErrNonSequential    = errors.New("migration versions are not sequential")
	ErrNoMigrations     = errors.New("no embedded migrations found")
	ErrInvalidHistory   = errors.New("invalid migration history")
	ErrMigrationFailed  = errors.New("migration failed")
	ErrIntegrityCheck   = errors.New("database integrity check failed")
)

//go:embed all:migrations
var migrations embed.FS

type migration struct {
	version  int64
	sql      string
	checksum string
}

func migrate(ctx context.Context, writer *sql.DB) error {
	return migrateFS(ctx, writer, migrations, true)
}

func migrateExisting(ctx context.Context, writer *sql.DB) error {
	return migrateFS(ctx, writer, migrations, false)
}

// migrateFS verifies the embedded set and the applied prefix. Initialization
// may create the first history row; normal opening requires a non-empty prefix.
func migrateFS(ctx context.Context, writer *sql.DB, fsys fs.FS, initialize bool) error {
	embedded, err := loadMigrations(fsys)
	if err != nil {
		return err
	}
	exists, err := tableExists(ctx, writer, "schema_migrations")
	if err != nil {
		return classifyError(err, ErrInvalidStorage)
	}
	var applied []sqlcdb.SchemaMigration
	if exists {
		if err := validateHistoryStructure(ctx, writer); err != nil {
			return err
		}
		applied, err = sqlcdb.New(writer).ListAppliedMigrations(ctx)
		if err != nil {
			return classifyError(err, ErrInvalidHistory)
		}
	} else if !initialize {
		return ErrInvalidHistory
	}
	if !initialize && len(applied) == 0 {
		return ErrInvalidHistory
	}
	if err := verifyHistory(embedded, applied); err != nil {
		return err
	}
	for i, m := range embedded {
		if i < len(applied) {
			continue
		}
		if err := applyMigration(ctx, writer, m); err != nil {
			return err
		}
	}
	return nil
}

func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read migrations directory: %w", err)
	}
	var out []migration
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		version, err := parseMigrationFilename(entry.Name())
		if err != nil {
			return nil, err
		}
		content, err := fs.ReadFile(fsys, "migrations/"+entry.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", entry.Name(), err)
		}
		sum := sha256.Sum256(content)
		out = append(out, migration{version: version, sql: string(content), checksum: fmt.Sprintf("%x", sum)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].version < out[j].version })
	if len(out) == 0 {
		return nil, ErrNoMigrations
	}
	for i, m := range out {
		if m.version != int64(i+1) {
			return nil, fmt.Errorf("%w: found version %d at position %d", ErrNonSequential, m.version, i+1)
		}
	}
	return out, nil
}

func parseMigrationFilename(filename string) (int64, error) {
	rest := strings.TrimSuffix(filename, ".sql")
	versionText, name, found := strings.Cut(rest, "_")
	if !found || name == "" {
		return 0, fmt.Errorf("migration filename %q lacks NNNN_name format", filename)
	}
	version, err := strconv.ParseInt(versionText, 10, 64)
	if err != nil || version < 1 {
		return 0, fmt.Errorf("migration filename %q has invalid version %q", filename, versionText)
	}
	return version, nil
}

func tableExists(ctx context.Context, db *sql.DB, name string) (bool, error) {
	var count int
	err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name,
	).Scan(&count)
	return count > 0, err
}

// validateHistoryStructure proves schema_migrations is still the STRICT table
// the migrations created, with its primary key and required columns intact,
// before any history row is trusted. A plain CREATE TABLE AS copy preserves
// rows and column names but drops STRICT, the primary key and NOT NULL.
func validateHistoryStructure(ctx context.Context, writer *sql.DB) error {
	var strict int
	if err := writer.QueryRowContext(ctx,
		`SELECT "strict" FROM pragma_table_list WHERE schema = 'main' AND name = 'schema_migrations'`).
		Scan(&strict); err != nil {
		return classifyError(err, ErrInvalidHistory)
	}
	if strict != 1 {
		return fmt.Errorf("%w: schema_migrations is not a STRICT table", ErrInvalidHistory)
	}

	rows, err := writer.QueryContext(ctx, `PRAGMA table_info(schema_migrations)`)
	if err != nil {
		return classifyError(err, ErrInvalidHistory)
	}
	defer rows.Close()
	type column struct {
		name    string
		typ     string
		notNull int
		pk      int
	}
	var columns []column
	for rows.Next() {
		var cid int
		var c column
		var dflt sql.NullString
		if err := rows.Scan(&cid, &c.name, &c.typ, &c.notNull, &dflt, &c.pk); err != nil {
			return classifyError(err, ErrInvalidHistory)
		}
		columns = append(columns, c)
	}
	if err := rows.Err(); err != nil {
		return classifyError(err, ErrInvalidHistory)
	}

	expected := []column{
		{name: "version", typ: "INTEGER", pk: 1},
		{name: "checksum", typ: "TEXT", notNull: 1},
		{name: "applied_at", typ: "INTEGER", notNull: 1},
	}
	if len(columns) != len(expected) {
		return fmt.Errorf("%w: schema_migrations has %d columns, want %d", ErrInvalidHistory, len(columns), len(expected))
	}
	for i, want := range expected {
		got := columns[i]
		if got.name != want.name || !strings.EqualFold(got.typ, want.typ) ||
			got.notNull != want.notNull || (got.pk > 0) != (want.pk > 0) {
			return fmt.Errorf("%w: schema_migrations column %d is %+v, want %+v", ErrInvalidHistory, i, got, want)
		}
	}
	return nil
}

func verifyHistory(embedded []migration, applied []sqlcdb.SchemaMigration) error {
	for i, a := range applied {
		expected := int64(i + 1)
		if a.Version != expected || a.AppliedAt <= 0 {
			return fmt.Errorf("%w: expected version %d", ErrInvalidHistory, expected)
		}
	}
	if len(applied) > len(embedded) {
		return fmt.Errorf("%w: version %d", ErrSchemaNewer, applied[len(embedded)].Version)
	}
	for i, a := range applied {
		if embedded[i].checksum != a.Checksum {
			return fmt.Errorf("%w: version %d", ErrChecksumMismatch, a.Version)
		}
	}
	return nil
}

// applyMigration executes the complete script and its history insert in one
// immediate transaction. The writer DSN selects BEGIN IMMEDIATE.
func applyMigration(ctx context.Context, writer *sql.DB, m migration) error {
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("%w: version %d: begin: %w", ErrMigrationFailed, m.version, err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		return fmt.Errorf("%w: version %d: %w", ErrMigrationFailed, m.version, err)
	}
	if err := sqlcdb.New(tx).RecordMigration(ctx, sqlcdb.RecordMigrationParams{
		Version:   m.version,
		Checksum:  m.checksum,
		AppliedAt: time.Now().UTC().UnixMilli(),
	}); err != nil {
		return fmt.Errorf("%w: version %d: record history: %w", ErrMigrationFailed, m.version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: version %d: commit: %w", ErrMigrationFailed, m.version, err)
	}
	return nil
}

func checkIntegrity(ctx context.Context, writer *sql.DB) error {
	rows, err := writer.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("%w: foreign_key_check: %w", ErrIntegrityCheck, err)
	}
	violation := rows.Next()
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("%w: foreign_key_check: %w", ErrIntegrityCheck, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("%w: foreign_key_check: %w", ErrIntegrityCheck, err)
	}
	if violation {
		return ErrIntegrityCheck
	}

	var result string
	if err := writer.QueryRowContext(ctx, `PRAGMA quick_check`).Scan(&result); err != nil {
		return fmt.Errorf("%w: quick_check: %w", ErrIntegrityCheck, err)
	}
	if result != "ok" {
		return fmt.Errorf("%w: quick_check", ErrIntegrityCheck)
	}
	return nil
}
