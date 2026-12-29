package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/transactions"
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
	if info, err := os.Lstat(dataDir); err != nil || !info.IsDir() {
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
	fresh := false
	if command == "reset" {
		db, err = database.Reset(ctx, path)
		fresh = true
	} else {
		db, err = database.Open(ctx, path)
		if errors.Is(err, database.ErrNotFound) {
			db, err = database.Init(ctx, path)
			fresh = true
		} else if errors.Is(err, database.ErrLockContended) {
			if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return nil
			}
		}
	}
	if err != nil {
		return err
	}
	if fresh {
		err = seedSynthetic(ctx, db)
	}
	return errors.Join(err, db.Close())
}

func seedSynthetic(ctx context.Context, db *database.DB) error {
	svc := transactions.NewService(db.Writer(), db.Reader(), func() time.Time { return time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC) }, diagnostics.NewMetrics())
	exp, err := svc.CreateCategory(ctx, "Groceries", transactions.GroupExpense)
	if err != nil {
		return err
	}
	amt, cp, notes := int64(4285), "Corner Market", "Weekly vegetables"
	_, err = svc.CreateTransaction(ctx, transactions.CreateTransactionInput{
		IdempotencyKey: "00000000-0000-4000-8000-000000000001", Type: transactions.TypeExpense, AmountCents: &amt,
		Currency: "EUR", TransactionDate: "2026-01-10", CategoryID: exp.ID, CounterpartyName: &cp, Notes: &notes,
	})
	return err
}
