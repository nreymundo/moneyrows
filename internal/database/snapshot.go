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
	Counts snapshotCounts   `json:"counts"`
	Totals map[string]int64 `json:"totals_cents"`
	Digest string           `json:"cutoff_and_database_sha256"`
}

type snapshotCounts struct {
	Migrations     int64 `json:"schema_migrations"`
	Sessions       int64 `json:"browser_sessions"`
	Attempts       int64 `json:"login_attempts"`
	Tokens         int64 `json:"automation_tokens"`
	Categories     int64 `json:"categories"`
	Counterparties int64 `json:"counterparties"`
	Submissions    int64 `json:"submissions"`
	Active         int64 `json:"active"`
	Trash          int64 `json:"trash"`
}

func (m snapshotMetadata) sameRecords(other snapshotMetadata) bool {
	return m.Counts == other.Counts && maps.Equal(m.Totals, other.Totals)
}

func snapshotTotals(ctx context.Context, db sqlcdb.DBTX, cutoff time.Time) (snapshotMetadata, error) {
	m := snapshotMetadata{Cutoff: cutoff, Totals: map[string]int64{
		"income": 0, "expense": 0, "refund": 0, "investment_contribution": 0, "investment_withdrawal": 0,
	}}
	if err := checkWAL(ctx, db, false); err != nil {
		return m, err
	}
	c := &m.Counts
	err := db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM schema_migrations), (SELECT count(*) FROM browser_sessions),
		(SELECT count(*) FROM login_attempts), (SELECT count(*) FROM automation_tokens),
		(SELECT count(*) FROM categories), (SELECT count(*) FROM counterparties),
		(SELECT count(*) FROM submissions), count(*) FILTER (WHERE deleted_at IS NULL),
		count(deleted_at) FROM transactions`).Scan(&c.Migrations, &c.Sessions, &c.Attempts,
		&c.Tokens, &c.Categories, &c.Counterparties, &c.Submissions, &c.Active, &c.Trash)
	if err != nil {
		return m, err
	}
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
	check := filepath.Join(dir, "check.db")
	actual, err := inspectSnapshot(ctx, dst, check, m.Cutoff)
	if err != nil {
		return err
	}
	if err := removeFiles(check); err != nil {
		return err
	}
	if !m.sameRecords(actual) {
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
	return errors.Join(syncPaths(dir, filepath.Dir(dir)), ctx.Err())
}

func syncPaths(paths ...string) error {
	for _, name := range paths {
		d, err := os.Open(name)
		if err != nil {
			return err
		}
		if err := errors.Join(d.Sync(), d.Close()); err != nil {
			return err
		}
	}
	return nil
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

func Restore(ctx context.Context, path, dir, dst string) (err error) {
	maintenance, lock, err := lockStorage(path, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close(), maintenance.Close()) }()
	if filepath.Dir(dst) == filepath.Dir(path) || filepath.Dir(dst) == dir {
		return ErrInvalidPath
	}
	targetMaintenance, targetLock, err := lockStorage(dst, false)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, targetLock.Close(), targetMaintenance.Close()) }()
	if err := validateStorage(dst, openInit); err != nil {
		return err
	}
	return stageSnapshot(ctx, dir, filepath.Dir(dst), dst)
}

func ValidateSnapshot(ctx context.Context, dir string) error {
	return stageSnapshot(ctx, dir, os.TempDir(), "")
}

func stageSnapshot(ctx context.Context, dir, scratch, dst string) (err error) {
	metadata := filepath.Join(dir, "metadata.json")
	if filepath.Clean(dir) != dir || !canonicalPath(metadata) || !filepath.IsAbs(scratch) {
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
	stage, err := os.MkdirTemp(scratch, ".moneyrows-validation-*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(stage)) }()
	copyPath := filepath.Join(stage, "check.db")
	actual, err := inspectSnapshot(ctx, filepath.Join(dir, "snapshot.db"), copyPath, expected.Cutoff)
	if err != nil {
		return err
	}
	got, err := json.Marshal(actual)
	if err != nil || !bytes.Equal(data, got) {
		return ErrIntegrityCheck
	}
	if dst == "" {
		return ctx.Err()
	}
	if err := revokeCredentials(ctx, copyPath); err != nil {
		return err
	}
	if err := standalone(copyPath); err != nil {
		return err
	}
	restored, err := checkSnapshot(ctx, copyPath, expected.Cutoff, true)
	if err != nil {
		return err
	}
	expected.Counts.Sessions, expected.Counts.Attempts = 0, 0
	if !expected.sameRecords(restored) {
		return ErrIntegrityCheck
	}
	if err := syncPaths(copyPath); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Link(copyPath, dst); err != nil {
		return err
	}
	if err := os.Remove(copyPath); err != nil {
		return err
	}
	return syncPaths(stage, scratch)
}

func revokeCredentials(ctx context.Context, path string) (err error) {
	db, err := openPool(ctx, buildDSN(path, writerQuery), 1)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	tx, err := db.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM browser_sessions;
		DELETE FROM login_attempts;
		UPDATE automation_tokens SET secret_hash=NULL, revoked_at=max(created_at, ?) WHERE revoked_at IS NULL`,
		time.Now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

func standalone(path string) error {
	if info, err := os.Lstat(path); err != nil || !regularFile(info) || info.Size() == 0 {
		return ErrInvalidStorage
	}
	for _, suffix := range sqliteFileSuffixes[1:] {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return ErrStaleSidecars
		}
	}
	return nil
}

func inspectSnapshot(ctx context.Context, path, copyPath string, cutoff time.Time) (actual snapshotMetadata, err error) {
	if err := standalone(path); err != nil {
		return actual, err
	}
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
	actual, err = checkSnapshot(ctx, copyPath, cutoff, false)
	actual.Digest = fmt.Sprintf("%x", h.Sum(nil))
	return actual, err
}

func checkSnapshot(ctx context.Context, path string, cutoff time.Time, restored bool) (actual snapshotMetadata, err error) {
	db, err := openPool(ctx, buildDSN(path, writerQuery+"&_query_only=on"), 1)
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
	if restored {
		var active bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM automation_tokens
			WHERE revoked_at IS NULL OR secret_hash IS NOT NULL)`).Scan(&active); err != nil {
			return actual, err
		}
		if active {
			return actual, ErrIntegrityCheck
		}
	}
	return snapshotTotals(ctx, db, cutoff)
}
