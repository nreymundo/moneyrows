package transactions_test

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

func openTestService(t *testing.T) (*database.DB, *transactions.Service, string, *time.Time) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "moneyrows.db")
	db, err := database.Init(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := time.Date(2026, time.January, 15, 12, 0, 0, 0, time.UTC)
	return db, transactions.NewService(db.Writer(), db.Reader(), func() time.Time { return now }, diagnostics.NewMetrics()), path, &now
}

func requireFieldError(t *testing.T, err error, want transactions.FieldError) {
	t.Helper()
	var vErr *transactions.ValidationError
	if !errors.As(err, &vErr) || !slices.Contains(vErr.Errors, want) {
		t.Fatalf("err = %v, want validation error %+v", err, want)
	}
}

func TestCategoriesNormalizationPersistenceAndConcurrency(t *testing.T) {
	t.Parallel()
	db, svc, path, _ := openTestService(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	created, err := svc.CreateCategory(ctx, "  \tCafe\u0301\u00a0\n  Break  ", transactions.GroupExpense)
	must(err)
	parsedID, err := uuid.Parse(created.ID)
	if created.Name != "Café Break" || created.Group != transactions.GroupExpense ||
		err != nil || parsedID.Version() != 4 || parsedID.Variant() != uuid.RFC4122 || created.ID != strings.ToLower(created.ID) {
		t.Fatalf("unexpected created category: %+v", created)
	}
	for _, dup := range []string{" CAFÉ   BREAK ", "cafe\u0301\tbreak", "café break"} {
		if _, err := svc.CreateCategory(ctx, dup, transactions.GroupExpense); !errors.Is(err, transactions.ErrCategoryExists) {
			t.Fatalf("duplicate %q err = %v, want ErrCategoryExists", dup, err)
		}
	}
	for _, distinct := range []string{"Cafe Break", "Café Break!", "Café-Break", "Straße"} {
		cat, err := svc.CreateCategory(ctx, distinct, transactions.GroupExpense)
		must(err)
		if cat.ID == created.ID {
			t.Fatalf("distinct %q reused ID", distinct)
		}
	}
	if _, err := svc.CreateCategory(ctx, "STRASSE", transactions.GroupExpense); !errors.Is(err, transactions.ErrCategoryExists) {
		t.Fatalf("STRASSE conflict err = %v, want ErrCategoryExists", err)
	}

	incomeSame, err := svc.CreateCategory(ctx, "Café Break", transactions.GroupIncome)
	must(err)
	investmentSame, err := svc.CreateCategory(ctx, "Café Break", transactions.GroupInvestment)
	must(err)
	if incomeSame.ID == created.ID || investmentSame.ID == created.ID || incomeSame.ID == investmentSame.ID {
		t.Fatalf("cross-group categories did not get distinct IDs")
	}

	archived, err := svc.CreateCategory(ctx, "Old Budget", transactions.GroupExpense)
	must(err)
	_, err = db.Writer().ExecContext(ctx, "UPDATE categories SET archived_at = 1700000000000 WHERE id = ?", archived.ID)
	must(err)
	if _, err := svc.CreateCategory(ctx, "  OLD   budget ", transactions.GroupExpense); !errors.Is(err, transactions.ErrCategoryExists) {
		t.Fatalf("archived conflict err = %v, want ErrCategoryExists", err)
	}
	_, err = svc.CreateCategory(ctx, "Old Budget", transactions.GroupIncome)
	must(err)

	names := []string{"Groceries", " GROCERIES ", "groceries", "Groceries\t", "  Groceries", "gRoCeRiEs"}
	start := make(chan struct{})
	results := make(chan error, len(names))
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Go(func() {
			<-start
			_, err := svc.CreateCategory(ctx, n, transactions.GroupExpense)
			results <- err
		})
	}
	close(start)
	wg.Wait()
	close(results)
	var succeeded, conflicts int
	for err := range results {
		if err == nil {
			succeeded++
		} else if errors.Is(err, transactions.ErrCategoryExists) {
			conflicts++
		} else {
			t.Fatalf("unexpected concurrent error: %v", err)
		}
	}
	if succeeded != 1 || conflicts != len(names)-1 {
		t.Fatalf("concurrent create: succeeded=%d conflicts=%d", succeeded, conflicts)
	}

	must(db.Close())
	reopened, err := database.Open(ctx, path)
	must(err)
	t.Cleanup(func() { _ = reopened.Close() })
	listed, err := transactions.NewService(reopened.Writer(), reopened.Reader(), time.Now, diagnostics.NewMetrics()).ListActiveCategories(ctx)
	must(err)
	if !slices.Contains(listed, created) || !slices.Contains(listed, incomeSame) || !slices.Contains(listed, investmentSame) {
		t.Fatalf("persisted categories missing after reopen: %+v", listed)
	}
}

func TestCategoryBoundsAndEligibleGroup(t *testing.T) {
	t.Parallel()
	_, svc, _, _ := openTestService(t)
	ctx := t.Context()

	for _, blank := range []string{"", "\t\n\r\u0085\u00a0"} {
		_, err := svc.CreateCategory(ctx, blank, transactions.GroupExpense)
		requireFieldError(t, err, transactions.FieldError{Field: "name", Code: "required"})
	}
	for group, name := range map[transactions.CategoryGroup]string{
		transactions.GroupIncome:     "  " + strings.Repeat("e\u0301", 200) + "  ",
		transactions.GroupExpense:    strings.Repeat("🍕", 200),
		transactions.GroupInvestment: strings.Repeat("ß", 200),
	} {
		cat, err := svc.CreateCategory(ctx, name, group)
		if err != nil || utf8.RuneCountInString(cat.Name) != 200 {
			t.Fatalf("200-rune create (%q) = %d runes, err=%v", group, utf8.RuneCountInString(cat.Name), err)
		}
	}
	_, err := svc.CreateCategory(ctx, strings.Repeat("e\u0301", 201), transactions.GroupExpense)
	requireFieldError(t, err, transactions.FieldError{Field: "name", Code: "too_long"})
	_, err = svc.CreateCategory(ctx, "bad\x00name", transactions.GroupExpense)
	requireFieldError(t, err, transactions.FieldError{Field: "name", Code: "invalid_name"})
	_, err = svc.CreateCategory(ctx, "Groceries", "")
	requireFieldError(t, err, transactions.FieldError{Field: "group", Code: "required"})

	for txType, want := range map[transactions.TransactionType]transactions.CategoryGroup{
		transactions.TypeIncome: transactions.GroupIncome, transactions.TypeExpense: transactions.GroupExpense,
		transactions.TypeRefund: transactions.GroupExpense, transactions.TypeInvestmentContribution: transactions.GroupInvestment,
		transactions.TypeInvestmentWithdrawal: transactions.GroupInvestment,
	} {
		if got, err := transactions.EligibleGroup(txType); err != nil || got != want {
			t.Fatalf("EligibleGroup(%q) = %q, %v; want %q", txType, got, err, want)
		}
	}
	if _, err := transactions.EligibleGroup(transactions.TransactionType("transfer")); !errors.Is(err, transactions.ErrInvalidTransactionType) {
		t.Fatalf("unknown type err = %v, want ErrInvalidTransactionType", err)
	}
}
