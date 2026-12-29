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
	for _, table := range []string{"categories", "counterparties", "transactions", "submissions"} {
		var n int
		must(db.Reader().QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&n))
		if n != 1 {
			t.Fatalf("expected 1 seeded row in %s, got %d", table, n)
		}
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
