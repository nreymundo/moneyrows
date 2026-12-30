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
	now := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	svc := transactions.NewService(db.Writer(), db.Reader(), func() time.Time { return now }, diagnostics.NewMetrics())
	cats := map[string]string{}
	for _, c := range []struct {
		name  string
		group transactions.CategoryGroup
	}{
		{"Salary", transactions.GroupIncome},
		{"Equity compensation", transactions.GroupIncome},
		{"Groceries", transactions.GroupExpense},
		{"Business Trip", transactions.GroupExpense},
		{"Investments", transactions.GroupInvestment},
		{"Legacy Subscriptions", transactions.GroupExpense},
	} {
		created, err := svc.CreateCategory(ctx, c.name, c.group)
		if err != nil {
			return err
		}
		cats[c.name] = created.ID
	}
	var trashedID string
	for _, s := range []struct {
		key, date, cat, cp, notes string
		typ                       transactions.TransactionType
		cents                     int64
	}{
		{"00000000-0000-4000-8000-000000000001", "2026-01-10", "Groceries", "Corner Market", "Weekly vegetables", transactions.TypeExpense, 4285},
		{"00000000-0000-4000-8000-000000000002", "2026-01-25", "Salary", "Northwind GmbH", "January salary", transactions.TypeIncome, 500000},
		{"00000000-0000-4000-8000-000000000003", "2026-02-05", "Equity compensation", "Northwind GmbH", "Employer-granted share sale proceeds", transactions.TypeIncome, 150000},
		{"00000000-0000-4000-8000-000000000004", "2026-01-20", "Business Trip", "EuroRail", "Conference train ticket", transactions.TypeExpense, 32000},
		{"00000000-0000-4000-8000-000000000005", "2026-02-03", "Business Trip", "Northwind GmbH", "Partial employer reimbursement on receipt", transactions.TypeRefund, 16000},
		{"00000000-0000-4000-8000-000000000006", "2026-01-28", "Investments", "Broker Direct", "Monthly index allocation", transactions.TypeInvestmentContribution, 200000},
		{"00000000-0000-4000-8000-000000000007", "2027-01-15", "Investments", "Broker Direct", "Personally funded sale proceeds", transactions.TypeInvestmentWithdrawal, 45000},
		{"00000000-0000-4000-8000-000000000008", "2026-01-14", "Legacy Subscriptions", "Old Media Co", "Trashed record with archived category", transactions.TypeExpense, 999},
	} {
		amt, cp, notes := s.cents, s.cp, s.notes
		res, err := svc.CreateTransaction(ctx, transactions.CreateTransactionInput{
			IdempotencyKey: s.key, Type: s.typ, AmountCents: &amt, Currency: "EUR",
			TransactionDate: s.date, CategoryID: cats[s.cat], CounterpartyName: &cp, Notes: &notes,
		})
		if err != nil {
			return err
		}
		if s.cat == "Legacy Subscriptions" {
			trashedID = res.ID
		}
	}
	now = now.Add(24 * time.Hour)
	if _, err := db.Writer().ExecContext(ctx, "UPDATE categories SET archived_at = ? WHERE id = ?", now.UnixMilli(), cats["Legacy Subscriptions"]); err != nil {
		return err
	}
	now = now.Add(time.Hour)
	_, err := svc.TrashTransaction(ctx, trashedID, `"1"`)
	return err
}
