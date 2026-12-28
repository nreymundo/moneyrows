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
	write(".moneyrows-worktree", "foreign\n")
	write(".moneyrows-path", "/foreign\n")
	write("moneyrows.db", "precious")
	if err := run(ctx, dir, "abc123def456", "/host/checkout", "reset"); err == nil {
		t.Fatal("foreign markers must refuse reset")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "precious" {
		t.Fatalf("reset changed foreign storage: %q, %v", got, err)
	}
	write(".moneyrows-worktree", "abc123def456\n")
	write(".moneyrows-path", "/host/checkout\n")
	write("keep.txt", "abc123def456\n")
	// Reset replaces the corrupt database but preserves markers and keep.txt.
	if err := run(ctx, dir, "abc123def456", "/host/checkout", "reset"); err != nil {
		t.Fatalf("reset over corrupt storage: %v", err)
	}
	for _, name := range []string{".moneyrows-worktree", ".moneyrows-path", "keep.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("reset removed %s", name)
		}
	}
	db, err := database.Open(ctx, path)
	must(err)
	if err := run(ctx, dir, "abc123def456", "/host/checkout", "reset"); !errors.Is(err, database.ErrLockContended) {
		t.Fatalf("held lock must refuse reset, got %v", err)
	}
	if err := run(ctx, dir, "abc123def456", "/host/checkout", "init"); err != nil {
		t.Fatalf("init with held lock: %v", err)
	}
	must(db.Close())
	// The lock is released, so the symlink refusal below cannot be masked by
	// lock contention; only marker validation can refuse it.
	must(os.Remove(filepath.Join(dir, ".moneyrows-worktree")))
	must(os.Symlink(filepath.Join(dir, "keep.txt"), filepath.Join(dir, ".moneyrows-worktree")))
	if err := run(ctx, dir, "abc123def456", "/host/checkout", "reset"); err == nil {
		t.Fatal("symlinked marker must be refused")
	}
}
