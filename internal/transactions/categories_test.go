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

func openTestService(t *testing.T) (*database.DB, *transactions.Service, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "moneyrows.db")
	db, err := database.Init(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	now := func() time.Time { return time.Date(2026, time.January, 15, 12, 0, 0, 0, time.UTC) }
	return db, transactions.NewService(db.Writer(), db.Reader(), now, diagnostics.NewMetrics()), path
}

func requireFieldErrors(t *testing.T, err error, want ...transactions.FieldError) {
	t.Helper()
	var vErr *transactions.ValidationError
	if !errors.As(err, &vErr) {
		t.Fatalf("err = %v, want ValidationError", err)
	}
	for _, fe := range want {
		if !slices.Contains(vErr.Errors, fe) {
			t.Fatalf("validation errors = %+v, missing %+v", vErr.Errors, fe)
		}
	}
}

func TestCategoriesNormalizationPersistenceConcurrencyAndEligibility(t *testing.T) {
	t.Parallel()
	db, svc, path := openTestService(t)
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
	if _, err := svc.CreateCategory(ctx, "  OLD   budget ", transactions.GroupExpense); !errors.Is(err, transactions.ErrArchivedCategoryExists) {
		t.Fatalf("archived conflict err = %v, want ErrArchivedCategoryExists", err)
	}
	_, err = svc.CreateCategory(ctx, "Old Budget", transactions.GroupIncome)
	must(err)

	categories := map[transactions.CategoryGroup]transactions.Category{
		transactions.GroupIncome:     incomeSame,
		transactions.GroupExpense:    created,
		transactions.GroupInvestment: investmentSame,
	}
	pairings := map[transactions.TransactionType]transactions.CategoryGroup{
		transactions.TypeIncome: transactions.GroupIncome, transactions.TypeExpense: transactions.GroupExpense,
		transactions.TypeRefund: transactions.GroupExpense, transactions.TypeInvestmentContribution: transactions.GroupInvestment,
		transactions.TypeInvestmentWithdrawal: transactions.GroupInvestment,
	}
	for txType, wantGroup := range pairings {
		for group, cat := range categories {
			got, err := svc.ValidateCategoryForType(ctx, cat.ID, txType)
			if group == wantGroup && (err != nil || got != cat) {
				t.Fatalf("ValidateCategoryForType(%q, %q) = %+v, %v", cat.Group, txType, got, err)
			}
			if group != wantGroup && !errors.Is(err, transactions.ErrInvalidCategory) {
				t.Fatalf("ValidateCategoryForType(%q, %q) err = %v, want ErrInvalidCategory", cat.Group, txType, err)
			}
		}
	}
	for _, id := range []string{archived.ID, uuid.NewString(), ""} {
		if _, err := svc.ValidateCategoryForType(ctx, id, transactions.TypeExpense); !errors.Is(err, transactions.ErrInvalidCategory) {
			t.Fatalf("ValidateCategoryForType(%q) err = %v, want ErrInvalidCategory", id, err)
		}
	}
	if _, err := svc.ValidateCategoryForType(ctx, created.ID, transactions.TransactionType("transfer")); !errors.Is(err, transactions.ErrInvalidTransactionType) {
		t.Fatalf("unknown type err = %v, want ErrInvalidTransactionType", err)
	}

	names := []string{"Groceries", " GROCERIES ", "groceries", "Groceries\t", "  Groceries", "gRoCeRiEs"}
	start := make(chan struct{})
	results := make(chan error, len(names))
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			<-start
			_, err := svc.CreateCategory(ctx, name, transactions.GroupExpense)
			results <- err
		}(n)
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
	if slices.Contains(listed, archived) || !slices.Contains(listed, created) || !slices.Contains(listed, incomeSame) || !slices.Contains(listed, investmentSame) {
		t.Fatalf("unexpected persisted list after reopen: %+v", listed)
	}
}

func TestCategoryBoundsAndValidation(t *testing.T) {
	t.Parallel()
	_, svc, _ := openTestService(t)
	ctx := t.Context()

	for _, blank := range []string{"", "   ", "\t\n\r\u0085\u00a0"} {
		_, err := svc.CreateCategory(ctx, blank, transactions.GroupExpense)
		requireFieldErrors(t, err, transactions.FieldError{Field: "name", Code: "required"})
	}
	for _, tc := range []struct {
		name  string
		group transactions.CategoryGroup
	}{
		{"  " + strings.Repeat("e\u0301", 200) + "  ", transactions.GroupIncome},
		{strings.Repeat("🍕", 200), transactions.GroupExpense},
		{strings.Repeat("ß", 200), transactions.GroupInvestment},
	} {
		cat, err := svc.CreateCategory(ctx, tc.name, tc.group)
		if err != nil || utf8.RuneCountInString(cat.Name) != 200 {
			t.Fatalf("200-rune create (%q) = %d runes, err=%v", tc.group, utf8.RuneCountInString(cat.Name), err)
		}
	}
	for _, tooLong := range []string{strings.Repeat("a", 201), strings.Repeat("e\u0301", 201), strings.Repeat("🍕", 201)} {
		_, err := svc.CreateCategory(ctx, tooLong, transactions.GroupExpense)
		requireFieldErrors(t, err, transactions.FieldError{Field: "name", Code: "too_long"})
	}
	_, err := svc.CreateCategory(ctx, "bad\x00name", transactions.GroupExpense)
	requireFieldErrors(t, err, transactions.FieldError{Field: "name", Code: "invalid_name"})
	_, err = svc.CreateCategory(ctx, "   ", transactions.CategoryGroup("other"))
	requireFieldErrors(t, err, transactions.FieldError{Field: "name", Code: "required"}, transactions.FieldError{Field: "group", Code: "invalid_group"})
	_, err = svc.CreateCategory(ctx, "Groceries", "")
	requireFieldErrors(t, err, transactions.FieldError{Field: "group", Code: "required"})
}
