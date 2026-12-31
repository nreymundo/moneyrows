package database

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackupAndRestoreFencing(t *testing.T) {
	ctx, path, dir := t.Context(), testPath(t), testPath(t)
	init := openDB(t, Init, path)
	dst := testPath(t)
	if err := Restore(ctx, path, dir, dst); !errors.Is(err, ErrLockContended) {
		t.Fatalf("restore during initialization: %v", err)
	}
	if err := Backup(ctx, path, dir, true); !errors.Is(err, ErrLockContended) {
		t.Fatalf("live backup during initialization: %v", err)
	}
	checkErr(t, init.Close())
	serving := openDB(t, Open, path)
	if err := Restore(ctx, path, dir, dst); !errors.Is(err, ErrLockContended) {
		t.Fatalf("restore while serving: %v", err)
	}
	if err := Backup(ctx, path, dir, false); !errors.Is(err, ErrLockContended) {
		t.Fatalf("stopped backup while serving: %v", err)
	}
	checkErr(t, serving.Close())
	if err := Backup(ctx, path, dir, true); err == nil {
		t.Fatal("live backup without serving process")
	}
	checkErr(t, Backup(ctx, path, dir, false))
	maintenance, err := lockFile(path + ".maintenance")
	checkErr(t, err)
	if err := Restore(ctx, path, dir, dst); !errors.Is(err, ErrLockContended) {
		t.Fatalf("restore while snapshot retains maintenance lock: %v", err)
	}
	checkErr(t, maintenance.Close())
	checkErr(t, os.WriteFile(dst+"-shm", []byte("stale"), 0o600))
	if err := Restore(ctx, path, dir, dst); !errors.Is(err, ErrStaleSidecars) {
		t.Fatalf("restore over shared memory: %v", err)
	}
	if err := Backup(ctx, path, dir, false); !errors.Is(err, os.ErrExist) {
		t.Fatalf("reused destination: %v", err)
	}
	checkErr(t, os.WriteFile(filepath.Join(dir, "snapshot.db-wal"), []byte("stale"), 0o600))
	if err := ValidateSnapshot(ctx, dir); !errors.Is(err, ErrStaleSidecars) {
		t.Fatalf("non-standalone snapshot: %v", err)
	}
}

func TestRestoreRefusesIncompleteOrIncompatibleSnapshot(t *testing.T) {
	ctx, path, dir, dst := t.Context(), testPath(t), testPath(t), testPath(t)
	checkErr(t, openDB(t, Init, path).Close())
	checkErr(t, Backup(ctx, path, dir, false))
	refuse := func(ctx context.Context, want error) {
		t.Helper()
		if err := Restore(ctx, path, dir, dst); !errors.Is(err, want) {
			t.Fatalf("restore: %v, want %v", err, want)
		}
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("failed restore published a database")
		}
	}
	interrupted, cancel := context.WithCancel(ctx)
	cancel()
	refuse(interrupted, context.Canceled)
	metadata := filepath.Join(dir, "metadata.json")
	data, err := os.ReadFile(metadata)
	checkErr(t, err)
	for _, field := range []string{`"browser_sessions":`, `"expense":`} {
		checkErr(t, os.WriteFile(metadata, bytes.Replace(data, []byte(field+"0"), []byte(field+"1"), 1), 0o600))
		refuse(ctx, ErrIntegrityCheck)
	}
	checkErr(t, os.WriteFile(metadata, data, 0o600))
	raw := sqlDB(t, buildDSN(filepath.Join(dir, "snapshot.db"), writerQuery))
	_, err = raw.Exec(`DELETE FROM schema_migrations WHERE version=5`)
	checkErr(t, err)
	checkErr(t, raw.Close())
	refuse(ctx, ErrInvalidHistory)
}

func TestBackupRefusesIncompatibleStorageWithoutMigration(t *testing.T) {
	ctx, path, dir := t.Context(), testPath(t), testPath(t)
	db := openDB(t, Init, path)
	_, err := db.Writer().Exec(`DELETE FROM schema_migrations WHERE version=5`)
	checkErr(t, err)
	checkErr(t, db.Close())
	if err := Backup(ctx, path, dir, false); !errors.Is(err, ErrInvalidHistory) {
		t.Fatalf("pending migration: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed backup left output")
	}
	raw := sqlDB(t, buildDSN(path, readerQuery))
	expectHistory(t, raw, 4)
	checkErr(t, raw.Close())
	checkErr(t, openDB(t, Reset, path).Close())
	raw = sqlDB(t, buildDSN(path, writerQuery))
	_, err = raw.Exec(`PRAGMA journal_mode=DELETE`)
	checkErr(t, err)
	checkErr(t, raw.Close())
	if err := Backup(ctx, path, dir, false); !errors.Is(err, ErrInvalidStorage) {
		t.Fatalf("source incompatible with startup: %v", err)
	}
}

const financialRecords = `
		INSERT INTO categories VALUES (printf('%036d',1),'expense','Food','food',1,1,NULL);
		INSERT INTO counterparties VALUES (printf('%036d',2),'Shop','shop',1,1);
		INSERT INTO transactions VALUES
			(printf('%036d',3),'expense',12345,'EUR','2026-01-01',printf('%036d',2),printf('%036d',1),'',1,1,1,NULL),
			(printf('%036d',4),'refund',678,'EUR','2026-01-01',printf('%036d',2),printf('%036d',1),'',2,1,1,2);
		INSERT INTO submissions SELECT id, zeroblob(32), 1, id, 1 FROM transactions`

func TestLiveBackup(t *testing.T) {
	ctx, path := t.Context(), testPath(t)
	checkErr(t, openDB(t, Init, path).Close())
	db := openDB(t, Open, path)
	_, err := db.Writer().ExecContext(ctx, `
		PRAGMA wal_autocheckpoint=0;
		PRAGMA wal_checkpoint(TRUNCATE);
		INSERT INTO browser_sessions VALUES ('session','issuer','subject','csrf',1,1);
		INSERT INTO login_attempts VALUES ('state','browser','nonce','verifier','/',1);
		INSERT INTO automation_tokens VALUES (printf('%036d',1),'token','hash','issuer','subject',1,NULL);`+financialRecords)
	checkErr(t, err)
	main := sqlDB(t, buildDSN(path, readerQuery+"&immutable=1"))
	var n int
	checkErr(t, main.QueryRow(`SELECT count(*) FROM transactions`).Scan(&n))
	if n != 0 {
		t.Fatal("fixture already checkpointed")
	}
	dir := filepath.Join(t.TempDir(), "live ?#")
	ready, stop, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		for i := 1; ; i++ {
			_, err := db.Writer().ExecContext(ctx, `UPDATE transactions SET notes=?, amount_cents=CASE
				WHEN deleted_at IS NULL THEN 12345+? ELSE 678-? END`, i, i%2, i%2)
			if i == 1 {
				close(ready)
			}
			if err != nil {
				done <- err
				return
			}
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
		}
	}()
	<-ready
	before := time.Now()
	err = Backup(ctx, path, dir, true)
	after := time.Now()
	close(stop)
	checkErr(t, <-done)
	checkErr(t, err)
	checkErr(t, db.Close())
	checkErr(t, os.Remove(path))
	checkErr(t, ValidateSnapshot(ctx, dir))
	data, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	checkErr(t, err)
	var metadata struct {
		Cutoff time.Time      `json:"cutoff"`
		Counts map[string]int `json:"counts"`
		Totals map[string]int `json:"totals_cents"`
	}
	checkErr(t, json.Unmarshal(data, &metadata))
	if metadata.Cutoff.Location() != time.UTC || metadata.Cutoff.Before(before) || metadata.Cutoff.After(after) {
		t.Fatal("invalid UTC data cutoff")
	}
	for key, want := range map[string]int{
		"browser_sessions": 1, "login_attempts": 1, "automation_tokens": 1, "categories": 1,
		"counterparties": 1, "active": 1, "trash": 1, "submissions": 2, "schema_migrations": 5,
	} {
		if metadata.Counts[key] != want {
			t.Errorf("%s count = %d, want %d", key, metadata.Counts[key], want)
		}
	}
	copyDB := sqlDB(t, buildDSN(filepath.Join(dir, "snapshot.db"), readerQuery+"&immutable=1"))
	var expense int
	checkErr(t, copyDB.QueryRow(`SELECT sum(amount_cents), max(amount_cents) FROM transactions
		HAVING count(DISTINCT notes)=1 AND min(notes)<>''`).Scan(&n, &expense))
	if n != 13023 {
		t.Fatalf("snapshot sum including trash = %d", n)
	}
	if metadata.Totals["expense"] != expense || metadata.Totals["refund"] != 0 || len(metadata.Totals) != 5 {
		t.Fatalf("active totals = %v, want expense %d only", metadata.Totals, expense)
	}
	dst := testPath(t)
	affected := []string{path, path + "-wal"}
	for _, file := range affected {
		checkErr(t, os.WriteFile(file, []byte("damaged"), 0o600))
	}
	checkErr(t, Restore(ctx, path, dir, dst))
	for _, file := range affected {
		data, err := os.ReadFile(file)
		checkErr(t, err)
		if string(data) != "damaged" {
			t.Fatal("affected storage changed")
		}
	}
	restored := openDB(t, Open, dst)
	checkErr(t, restored.Reader().QueryRow(`SELECT sum(amount_cents) FROM transactions
		JOIN categories ON categories.id=category_id JOIN counterparties ON counterparties.id=counterparty_id
		JOIN submissions ON transaction_id=transactions.id
		HAVING count(deleted_at)=1 AND sum(amount_cents) FILTER (WHERE deleted_at IS NULL)=?`, expense).Scan(&n))
	if n != 13023 {
		t.Fatal("restored transactions differ")
	}
	checkErr(t, restored.Reader().QueryRow(`SELECT count(*) FROM automation_tokens
		WHERE secret_hash IS NULL AND revoked_at IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM browser_sessions) AND NOT EXISTS (SELECT 1 FROM login_attempts)`).Scan(&n))
	if n != 1 {
		t.Fatal("credentials survived recovery or token metadata lost")
	}
}
