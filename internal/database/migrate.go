package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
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

// migrateFS applies pending migrations; init skips history, open requires a valid prefix.
func migrateFS(ctx context.Context, writer *sql.DB, fsys fs.FS, initialize bool) error {
	names, err := fs.Glob(fsys, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	if len(names) == 0 {
		return ErrNoMigrations
	}
	scripts := make([][]byte, len(names))
	checksums := make([]string, len(names))
	for i, name := range names {
		if !strings.HasPrefix(name, fmt.Sprintf("migrations/%04d_", i+1)) {
			return fmt.Errorf("%w: %s", ErrNonSequential, name)
		}
		content, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		scripts[i] = content
		checksums[i] = fmt.Sprintf("%x", sha256.Sum256(content))
	}
	var applied []sqlcdb.SchemaMigration
	if !initialize {
		// Prove schema_migrations is still the STRICT table before trusting
		// history rows; a CTAS copy drops STRICT, PK and NOT NULL.
		var got string
		err = writer.QueryRowContext(ctx, `
			SELECT t."strict" || ':' || group_concat(i.name || ' ' || i.type || ' ' || i."notnull" || ' ' || i.pk, ';' ORDER BY i.cid)
			FROM pragma_table_list AS t, pragma_table_info('schema_migrations') AS i
			WHERE t.schema = 'main' AND t.name = 'schema_migrations'`).Scan(&got)
		if err != nil {
			return classifyError(err, ErrInvalidHistory)
		}
		const want = "1:version INTEGER 0 1;checksum TEXT 1 0;applied_at INTEGER 1 0"
		if got != want {
			return fmt.Errorf("%w: schema_migrations structure is %q", ErrInvalidHistory, got)
		}
		if applied, err = sqlcdb.New(writer).ListAppliedMigrations(ctx); err != nil {
			return classifyError(err, ErrInvalidHistory)
		}
		if len(applied) == 0 {
			return ErrInvalidHistory
		}
		if len(applied) > len(names) {
			return fmt.Errorf("%w: version %d", ErrSchemaNewer, applied[len(names)].Version)
		}
		for i, a := range applied {
			if a.Version != int64(i+1) || a.AppliedAt <= 0 {
				return fmt.Errorf("%w: expected version %d", ErrInvalidHistory, i+1)
			}
			if checksums[i] != a.Checksum {
				return fmt.Errorf("%w: version %d", ErrChecksumMismatch, a.Version)
			}
		}
	}
	for i := len(applied); i < len(names); i++ {
		if err := applyMigration(ctx, writer, int64(i+1), scripts[i], checksums[i]); err != nil {
			return fmt.Errorf("%w: version %d: %w", ErrMigrationFailed, i+1, err)
		}
	}
	return nil
}

// applyMigration runs the script and history insert in one immediate transaction.
// BeginTx uses WithoutCancel; the deferred rollback is synchronous, no dedicated conn needed.
func applyMigration(ctx context.Context, writer *sql.DB, version int64, script []byte, checksum string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := writer.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, string(script)); err != nil {
		return err
	}
	if err := sqlcdb.New(tx).RecordMigration(ctx, sqlcdb.RecordMigrationParams{
		Version: version, Checksum: checksum, AppliedAt: time.Now().UTC().UnixMilli(),
	}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func checkIntegrity(ctx context.Context, writer *sql.DB) error {
	var violation bool
	if err := writer.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pragma_foreign_key_check)`).Scan(&violation); err != nil {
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
		return fmt.Errorf("%w: quick_check: %s", ErrIntegrityCheck, result)
	}
	return nil
}
