// Command dev-database initializes or resets only marker-owned development
// storage. It is separate from the production executable.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nreymundo/moneyrows/internal/database"
)

var (
	errMarkerMismatch  = errors.New("development storage markers do not match this worktree")
	errInvalidMarker   = errors.New("development storage markers are missing or unsafe")
	errInvalidCommand  = errors.New("expected init or reset")
	errMissingIdentity = errors.New("worktree identity is required")
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: dev-database init|reset")
		os.Exit(2)
	}
	if err := run(context.Background(), "/data", os.Getenv("WORKTREE_ID"), os.Getenv("WORKTREE_ROOT"), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, actionableMessage(err))
		os.Exit(1)
	}
}

func run(ctx context.Context, dataDir, worktreeID, worktreeRoot, command string) error {
	if command != "init" && command != "reset" {
		return errInvalidCommand
	}
	if worktreeID == "" || worktreeRoot == "" {
		return errMissingIdentity
	}
	if err := validateMarkers(dataDir, worktreeID, worktreeRoot); err != nil {
		return err
	}
	path := filepath.Join(dataDir, "moneyrows.db")
	var db *database.DB
	var err error
	if command == "reset" {
		db, err = database.Reset(ctx, path)
	} else {
		db, err = database.Open(ctx, path)
		switch {
		case errors.Is(err, database.ErrNotFound):
			db, err = database.Init(ctx, path)
			if errors.Is(err, database.ErrExists) {
				db, err = database.Open(ctx, path)
			}
		case errors.Is(err, database.ErrLockContended) && storageInUse(path):
			// Setup is idempotent while development services run: the lock
			// holder already initialized this storage and is using it.
			return nil
		}
	}
	if err != nil {
		return err
	}
	return db.Close()
}

// storageInUse reports whether path is an existing non-empty regular file,
// meaning another process holds the storage lock on initialized storage.
// Symlinks and empty files do not count.
func storageInUse(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func validateMarkers(dataDir, worktreeID, worktreeRoot string) error {
	info, err := os.Lstat(dataDir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errInvalidMarker
	}
	markers := []struct {
		name     string
		expected string
	}{
		{".moneyrows-worktree", worktreeID},
		{".moneyrows-path", worktreeRoot},
	}
	for _, marker := range markers {
		path := filepath.Join(dataDir, marker.name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return errInvalidMarker
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return errInvalidMarker
		}
		if string(content) != marker.expected && string(content) != marker.expected+"\n" {
			return errMarkerMismatch
		}
	}
	return nil
}

func actionableMessage(err error) string {
	switch {
	case errors.Is(err, errMarkerMismatch):
		return "development storage belongs to a different worktree; preserve it and run make setup for this checkout"
	case errors.Is(err, errInvalidMarker):
		return "development storage markers are missing or unsafe; run make setup without replacing foreign storage"
	case errors.Is(err, database.ErrLockContended):
		return "database lock is held; stop development services before resetting storage"
	case errors.Is(err, errInvalidCommand):
		return "expected init or reset"
	case errors.Is(err, errMissingIdentity):
		return "worktree identity is missing; run this command through make setup"
	default:
		return "development database operation failed; verify initialized compatible storage and retry"
	}
}
