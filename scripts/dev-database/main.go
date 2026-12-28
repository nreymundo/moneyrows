// Command dev-database initializes or resets marker-owned development storage.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nreymundo/moneyrows/internal/database"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: dev-database init|reset")
		os.Exit(2)
	}
	if err := run(context.Background(), "/data", os.Getenv("WORKTREE_ID"), os.Getenv("WORKTREE_ROOT"), os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dataDir, worktreeID, worktreeRoot, command string) error {
	if (command != "init" && command != "reset") || worktreeID == "" || worktreeRoot == "" {
		return errors.New("expected init or reset with worktree identity")
	}
	// Markers must be regular files, never symlinks, matching this worktree.
	if info, err := os.Lstat(dataDir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid storage markers")
	}
	for name, expected := range map[string]string{".moneyrows-worktree": worktreeID, ".moneyrows-path": worktreeRoot} {
		marker := filepath.Join(dataDir, name)
		info, err := os.Lstat(marker)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("invalid storage markers")
		}
		content, err := os.ReadFile(marker)
		if err != nil || string(content) != expected && string(content) != expected+"\n" {
			return errors.New("storage markers do not match this worktree")
		}
	}
	path := filepath.Join(dataDir, "moneyrows.db")
	var db *database.DB
	var err error
	if command == "reset" {
		db, err = database.Reset(ctx, path)
	} else {
		db, err = database.Open(ctx, path)
		if errors.Is(err, database.ErrNotFound) {
			db, err = database.Init(ctx, path)
		} else if errors.Is(err, database.ErrLockContended) {
			// Initialized storage held by a live lock holder is left in use.
			if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return nil
			}
		}
	}
	if err != nil {
		return err
	}
	return db.Close()
}
