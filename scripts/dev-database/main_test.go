package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/nreymundo/moneyrows/internal/database"
)

const (
	testWorktreeID = "abc123def456"
	testRoot       = "/host/checkout"
)

func writeTestMarkers(t *testing.T, dataDir, id, root string) {
	t.Helper()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatalf("mkdir data: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, ".moneyrows-worktree"), []byte(id+"\n"), 0o600); err != nil {
		t.Fatalf("write worktree marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, ".moneyrows-path"), []byte(root+"\n"), 0o600); err != nil {
		t.Fatalf("write path marker: %v", err)
	}
}

func TestRunRefusesMarkerMismatchWithoutRemoval(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "data")
	writeTestMarkers(t, dataDir, "foreign-id", "/foreign/root")
	path := filepath.Join(dataDir, "moneyrows.db")
	if err := os.WriteFile(path, []byte("precious"), 0o600); err != nil {
		t.Fatalf("write database sentinel: %v", err)
	}

	if err := run(ctx, dataDir, testWorktreeID, testRoot, "reset"); !errors.Is(err, errMarkerMismatch) {
		t.Fatalf("reset with foreign markers: expected errMarkerMismatch, got %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "precious" {
		t.Fatalf("marker mismatch changed storage: %q, %v", got, err)
	}
}

func TestRunRefusesSymlinkedMarker(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "data")
	writeTestMarkers(t, dataDir, testWorktreeID, testRoot)
	target := filepath.Join(t.TempDir(), "marker")
	if err := os.WriteFile(target, []byte(testWorktreeID+"\n"), 0o600); err != nil {
		t.Fatalf("write marker target: %v", err)
	}
	marker := filepath.Join(dataDir, ".moneyrows-worktree")
	if err := os.Remove(marker); err != nil {
		t.Fatalf("remove marker: %v", err)
	}
	if err := os.Symlink(target, marker); err != nil {
		t.Fatalf("symlink marker: %v", err)
	}

	if err := run(ctx, dataDir, testWorktreeID, testRoot, "reset"); !errors.Is(err, errInvalidMarker) {
		t.Fatalf("reset with symlinked marker: expected errInvalidMarker, got %v", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != testWorktreeID+"\n" {
		t.Fatalf("symlink target changed: %q, %v", got, err)
	}
}

func TestRunResetRefusesHeldLock(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "data")
	writeTestMarkers(t, dataDir, testWorktreeID, testRoot)
	path := filepath.Join(dataDir, "moneyrows.db")
	db, err := database.Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	if err := run(ctx, dataDir, testWorktreeID, testRoot, "reset"); !errors.Is(err, database.ErrLockContended) {
		t.Fatalf("reset with held lock: expected ErrLockContended, got %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("lock refusal removed database: %v", err)
	}
}

func TestRunResetPreservesMarkersAndUnknownFiles(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "data")
	writeTestMarkers(t, dataDir, testWorktreeID, testRoot)
	path := filepath.Join(dataDir, "moneyrows.db")
	db, err := database.Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close initial DB: %v", err)
	}
	unknown := filepath.Join(dataDir, "keep.txt")
	if err := os.WriteFile(unknown, []byte("keep"), 0o600); err != nil {
		t.Fatalf("write unknown file: %v", err)
	}

	if err := run(ctx, dataDir, testWorktreeID, testRoot, "reset"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	for _, name := range []string{".moneyrows-worktree", ".moneyrows-path", "keep.txt"} {
		if _, err := os.Stat(filepath.Join(dataDir, name)); err != nil {
			t.Fatalf("reset removed %s: %v", name, err)
		}
	}
	reopened, err := database.Open(ctx, path)
	if err != nil {
		t.Fatalf("open reset database: %v", err)
	}
	reopened.Close()
}

func TestRunInitSucceedsWhileServicesHoldLock(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "data")
	writeTestMarkers(t, dataDir, testWorktreeID, testRoot)
	path := filepath.Join(dataDir, "moneyrows.db")
	db, err := database.Init(ctx, path)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer db.Close()

	// Setup is idempotent while development services run: the lock holder
	// already initialized this storage and is using it.
	if err := run(ctx, dataDir, testWorktreeID, testRoot, "init"); err != nil {
		t.Fatalf("init while services hold the lock: %v", err)
	}
}

func TestRunInitFailsWhenLockHeldWithoutStorage(t *testing.T) {
	ctx := context.Background()
	dataDir := filepath.Join(t.TempDir(), "data")
	writeTestMarkers(t, dataDir, testWorktreeID, testRoot)
	lockFile, err := os.OpenFile(filepath.Join(dataDir, "moneyrows.db.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatalf("create lock file: %v", err)
	}
	defer lockFile.Close()
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("flock: %v", err)
	}

	// A held lock without initialized storage is not an idempotent setup:
	// something is initializing or holding foreign storage, so fail.
	if err := run(ctx, dataDir, testWorktreeID, testRoot, "init"); !errors.Is(err, database.ErrLockContended) {
		t.Fatalf("init with lock held and no storage: expected ErrLockContended, got %v", err)
	}
}
