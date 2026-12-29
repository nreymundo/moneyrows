package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nreymundo/moneyrows/internal/database"
)

func TestRun(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "moneyrows.db")
	devDB := func(command string) error { return run(ctx, dir, "abc123def456", "/host/checkout", command) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, content string) {
		t.Helper()
		must(os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	write(".moneyrows-worktree", "abc123def456\n")
	write(".moneyrows-path", "/host/checkout\n")
	must(devDB("init"))
	must(devDB("init"))
	write(".moneyrows-worktree", "foreign\n")
	write(".moneyrows-path", "/foreign\n")
	write("moneyrows.db", "precious")
	if err := devDB("reset"); err == nil {
		t.Fatal("foreign markers must refuse reset")
	} else if got, err := os.ReadFile(path); err != nil || string(got) != "precious" {
		t.Fatalf("reset changed foreign storage: %q, %v", got, err)
	}
	write(".moneyrows-worktree", "abc123def456\n")
	write(".moneyrows-path", "/host/checkout\n")
	write("keep.txt", "abc123def456\n")
	must(devDB("reset"))
	for _, name := range []string{".moneyrows-worktree", ".moneyrows-path", "keep.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("reset removed %s", name)
		}
	}
	db, err := database.Open(ctx, path)
	must(err)
	for table, want := range map[string]int{"categories": 5, "counterparties": 4, "transactions": 7, "submissions": 7} {
		var n int
		must(db.Reader().QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n))
		if n != want {
			t.Fatalf("expected %d seeded rows in %s, got %d", want, table, n)
		}
	}
	var types, future int
	must(db.Reader().QueryRowContext(ctx, "SELECT count(DISTINCT transaction_type), sum(CASE WHEN transaction_date > '2026-01-10' THEN 1 ELSE 0 END) FROM transactions").Scan(&types, &future))
	if types != 5 || future < 1 {
		t.Fatalf("expected all 5 transaction types and at least 1 future date, got types=%d future=%d", types, future)
	}
	if err := devDB("reset"); !errors.Is(err, database.ErrLockContended) {
		t.Fatalf("held lock must refuse reset, got %v", err)
	}
	must(devDB("init"))
	must(db.Close())
	must(os.Remove(filepath.Join(dir, ".moneyrows-worktree")))
	must(os.Symlink(filepath.Join(dir, "keep.txt"), filepath.Join(dir, ".moneyrows-worktree")))
	if err := devDB("reset"); err == nil {
		t.Fatal("symlinked marker must be refused")
	}
}
