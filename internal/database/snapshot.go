package database

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"time"

	sqlcdb "github.com/nreymundo/moneyrows/internal/database/internal/db"
	"modernc.org/sqlite"
)

type snapshotMetadata struct {
	Cutoff time.Time        `json:"cutoff"`
	Counts json.RawMessage  `json:"counts"`
	Totals map[string]int64 `json:"totals_cents"`
	Digest string           `json:"cutoff_and_database_sha256"`
}

func snapshotTotals(ctx context.Context, db sqlcdb.DBTX, cutoff time.Time) (snapshotMetadata, error) {
	m := snapshotMetadata{Cutoff: cutoff, Totals: map[string]int64{
		"income": 0, "expense": 0, "refund": 0, "investment_contribution": 0, "investment_withdrawal": 0,
	}}
	if err := checkWAL(ctx, db, false); err != nil {
		return m, err
	}
	var counts string
	err := db.QueryRowContext(ctx, `SELECT json_object(
		'schema_migrations', (SELECT count(*) FROM schema_migrations),
		'browser_sessions', (SELECT count(*) FROM browser_sessions),
		'login_attempts', (SELECT count(*) FROM login_attempts),
		'automation_tokens', (SELECT count(*) FROM automation_tokens),
		'categories', (SELECT count(*) FROM categories),
		'counterparties', (SELECT count(*) FROM counterparties),
		'submissions', (SELECT count(*) FROM submissions),
		'active', count(*) FILTER (WHERE deleted_at IS NULL),
		'trash', count(deleted_at)) FROM transactions`).Scan(&counts)
	if err != nil {
		return m, err
	}
	m.Counts = json.RawMessage(counts)
	rows, err := db.QueryContext(ctx, `SELECT transaction_type, sum(amount_cents)
		FROM transactions WHERE deleted_at IS NULL GROUP BY transaction_type`)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		var total int64
		if err := rows.Scan(&kind, &total); err != nil {
			return m, err
		}
		if total > 9_007_199_254_740_991 {
			return m, ErrIntegrityCheck
		}
		m.Totals[kind] = total
	}
	return m, rows.Err()
}

func Backup(ctx context.Context, path, dir string, live bool) (err error) {
	if !canonicalPath(dir) {
		return ErrInvalidPath
	}
	for _, suffix := range sqliteFileSuffixes {
		if dir == path+suffix {
			return ErrInvalidPath
		}
	}
	maintenance, lock, err := lockStorage(path, live)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, maintenance.Close()) }()
	if lock != nil {
		defer func() { err = errors.Join(err, lock.Close()) }()
	}
	if err = validateStorage(path, openExisting); err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0o700); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	dst := filepath.Join(dir, "snapshot.db")
	if err = os.WriteFile(dst, nil, 0o600); err != nil {
		return err
	}
	var m snapshotMetadata
	if err = copySnapshot(ctx, path, dst, &m); err != nil {
		return err
	}
	actual, err := inspectSnapshot(ctx, dst, dir, m.Cutoff)
	if err != nil {
		return err
	}
	if !bytes.Equal(m.Counts, actual.Counts) || !maps.Equal(m.Totals, actual.Totals) {
		return ErrIntegrityCheck
	}
	staging := filepath.Join(dir, "metadata.tmp")
	file, err := os.OpenFile(staging, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	data, err := json.Marshal(actual)
	if err == nil {
		_, err = file.Write(data)
	}
	if err = errors.Join(err, file.Sync(), file.Close(), ctx.Err()); err != nil {
		return err
	}
	if err = os.Rename(staging, filepath.Join(dir, "metadata.json")); err != nil {
		return err
	}
	for _, name := range []string{dir, filepath.Dir(dir)} {
		d, err := os.Open(name)
		if err != nil {
			return err
		}
		if err := errors.Join(d.Sync(), d.Close()); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func copySnapshot(ctx context.Context, path, dst string, m *snapshotMetadata) (err error) {
	reader, err := openPool(ctx, buildDSN(path, readerQuery), 1)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, reader.Close()) }()
	conn, err := reader.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	tx, err := conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, tx.Rollback()) }()
	*m, err = snapshotTotals(ctx, tx, time.Now().UTC())
	if err != nil {
		return err
	}
	return conn.Raw(func(raw any) error {
		backup, err := raw.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		}).NewBackup(buildDSN(dst, writerQuery))
		if err != nil {
			return err
		}
		for {
			if err := ctx.Err(); err != nil {
				return errors.Join(err, backup.Finish())
			}
			more, err := backup.Step(128)
			if err != nil {
				return errors.Join(err, backup.Finish())
			}
			if !more {
				destination, err := backup.Commit()
				if err != nil {
					return err
				}
				return destination.Close()
			}
		}
	})
}

func ValidateSnapshot(ctx context.Context, dir string) error {
	metadata := filepath.Join(dir, "metadata.json")
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || !canonicalPath(metadata) {
		return ErrInvalidPath
	}
	if info, err := os.Lstat(metadata); err != nil || !regularFile(info) || info.Size() > 4096 {
		return ErrInvalidStorage
	}
	data, err := os.ReadFile(metadata)
	if err != nil {
		return err
	}
	var expected snapshotMetadata
	if err := json.Unmarshal(data, &expected); err != nil || expected.Cutoff.IsZero() || expected.Cutoff.Location() != time.UTC {
		return ErrIntegrityCheck
	}
	actual, err := inspectSnapshot(ctx, filepath.Join(dir, "snapshot.db"), os.TempDir(), expected.Cutoff)
	if err != nil {
		return err
	}
	got, err := json.Marshal(actual)
	if err != nil || !bytes.Equal(data, got) {
		return ErrIntegrityCheck
	}
	return ctx.Err()
}

func inspectSnapshot(ctx context.Context, path, scratch string, cutoff time.Time) (actual snapshotMetadata, err error) {
	if !filepath.IsAbs(scratch) {
		return actual, ErrInvalidPath
	}
	if info, err := os.Lstat(path); err != nil || !regularFile(info) || info.Size() == 0 {
		return actual, ErrInvalidStorage
	}
	for _, suffix := range sqliteFileSuffixes[1:] {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return actual, ErrStaleSidecars
		}
	}
	dir, err := os.MkdirTemp(scratch, ".moneyrows-validation-*")
	if err != nil {
		return actual, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	copyPath := filepath.Join(dir, "check.db")
	source, err := os.Open(path)
	if err != nil {
		return actual, err
	}
	copyFile, err := os.OpenFile(copyPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return actual, errors.Join(err, source.Close())
	}
	h := sha256.New()
	h.Write(cutoff.AppendFormat(nil, time.RFC3339Nano))
	_, err = io.Copy(io.MultiWriter(copyFile, h), source)
	if err = errors.Join(err, source.Close(), copyFile.Close(), ctx.Err()); err != nil {
		return actual, err
	}
	db, err := openPool(ctx, buildDSN(copyPath, writerQuery+"&_query_only=on"), 1)
	if err != nil {
		return actual, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err = processMigrations(ctx, db, migrations, false, false); err != nil {
		return actual, err
	}
	if err = checkIntegrity(ctx, db, "integrity_check"); err != nil {
		return actual, err
	}
	actual, err = snapshotTotals(ctx, db, cutoff)
	if err != nil {
		return actual, err
	}
	actual.Digest = fmt.Sprintf("%x", h.Sum(nil))
	return actual, ctx.Err()
}
