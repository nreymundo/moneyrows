package reports_test

import (
	"errors"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

func i64(v int64) *int64 { return &v }

func TestComputeSummary(t *testing.T) {
	t.Parallel()
	const lim = reports.MaxSafeInt
	type M = reports.PeriodMetrics
	type S = reports.TypeSums
	cases := []struct {
		name    string
		in      S
		want    M
		wantErr error
	}{
		{"worked example", S{Income: 500_000, Expense: 200_000, InvestmentContribution: 200_000}, M{IncomeCents: 500_000, NetExpensesCents: 200_000, SavingsCents: 300_000, SavingsRateBps: i64(6_000), NetInvestmentsCents: 200_000, NetCashFlowCents: 100_000}, nil},
		{"refunds and withdrawals", S{Income: 300_000, Expense: 120_000, Refund: 30_000, InvestmentContribution: 50_000, InvestmentWithdrawal: 80_000}, M{IncomeCents: 300_000, NetExpensesCents: 90_000, SavingsCents: 210_000, SavingsRateBps: i64(7_000), NetInvestmentsCents: -30_000, NetCashFlowCents: 240_000}, nil},
		{"all zeros", S{}, M{SavingsRateUnavailableReason: reports.ReasonZeroDenominator}, nil},
		{"zero income", S{Expense: 10_000}, M{NetExpensesCents: 10_000, SavingsCents: -10_000, SavingsRateUnavailableReason: reports.ReasonZeroDenominator, NetCashFlowCents: -10_000}, nil},
		{"zero savings numeric zero rate", S{Income: 10_000, Expense: 10_000}, M{IncomeCents: 10_000, NetExpensesCents: 10_000, SavingsRateBps: i64(0)}, nil},
		{"negative rate", S{Income: 10_000, Expense: 25_000}, M{IncomeCents: 10_000, NetExpensesCents: 25_000, SavingsCents: -15_000, SavingsRateBps: i64(-15_000), NetCashFlowCents: -15_000}, nil},
		{"above 100 percent rate", S{Income: 10_000, Refund: 5_000}, M{IncomeCents: 10_000, NetExpensesCents: -5_000, SavingsCents: 15_000, SavingsRateBps: i64(15_000), NetCashFlowCents: 15_000}, nil},
		{"one third rounds down", S{Income: 3, Expense: 2}, M{IncomeCents: 3, NetExpensesCents: 2, SavingsCents: 1, SavingsRateBps: i64(3_333), NetCashFlowCents: 1}, nil},
		{"two thirds rounds up", S{Income: 3, Expense: 1}, M{IncomeCents: 3, NetExpensesCents: 1, SavingsCents: 2, SavingsRateBps: i64(6_667), NetCashFlowCents: 2}, nil},
		{"tie +0.5 away from zero", S{Income: 20_000, Expense: 19_999}, M{IncomeCents: 20_000, NetExpensesCents: 19_999, SavingsCents: 1, SavingsRateBps: i64(1), NetCashFlowCents: 1}, nil},
		{"tie -0.5 away from zero", S{Income: 20_000, Expense: 20_001}, M{IncomeCents: 20_000, NetExpensesCents: 20_001, SavingsCents: -1, SavingsRateBps: i64(-1), NetCashFlowCents: -1}, nil},
		{"positive limit intermediate exceeds int64", S{Income: lim}, M{IncomeCents: lim, SavingsCents: lim, SavingsRateBps: i64(10_000), NetCashFlowCents: lim}, nil},
		{"negative limit exact intermediate", S{Expense: lim, InvestmentWithdrawal: lim}, M{NetExpensesCents: lim, SavingsCents: -lim, SavingsRateUnavailableReason: reports.ReasonZeroDenominator, NetInvestmentsCents: -lim}, nil},
		{"exact percentage limit", S{Income: 10_000, Refund: lim - 10_000}, M{IncomeCents: 10_000, NetExpensesCents: -(lim - 10_000), SavingsCents: lim, SavingsRateBps: i64(lim), NetCashFlowCents: lim}, nil},
		{"positive percentage overflow", S{Income: 9_999, Refund: lim - 9_999}, M{IncomeCents: 9_999, NetExpensesCents: -(lim - 9_999), SavingsCents: lim, SavingsRateUnavailableReason: reports.ReasonOverflow, NetCashFlowCents: lim}, nil},
		{"negative percentage overflow", S{Income: 9_999, Expense: lim}, M{IncomeCents: 9_999, NetExpensesCents: lim, SavingsCents: -(lim - 9_999), SavingsRateUnavailableReason: reports.ReasonOverflow, NetCashFlowCents: -(lim - 9_999)}, nil},
		{"rounding pushes percentage over limit", S{Income: 9_993, Refund: 9_000_894_215_252_680}, M{IncomeCents: 9_993, NetExpensesCents: -9_000_894_215_252_680, SavingsCents: 9_000_894_215_262_673, SavingsRateUnavailableReason: reports.ReasonOverflow, NetCashFlowCents: 9_000_894_215_262_673}, nil},
		{"monetary overflow input", S{Income: lim + 1}, M{}, reports.ErrMonetaryOverflow},
		{"monetary overflow savings", S{Income: lim, Refund: 1}, M{}, reports.ErrMonetaryOverflow},
		{"monetary overflow cash flow positive", S{Income: lim, InvestmentWithdrawal: 1}, M{}, reports.ErrMonetaryOverflow},
		{"monetary overflow cash flow negative", S{Expense: lim, InvestmentContribution: 1}, M{}, reports.ErrMonetaryOverflow},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := reports.ComputeSummary(tc.in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if (got.SavingsRateBps == nil) != (tc.want.SavingsRateBps == nil) || (got.SavingsRateBps != nil && *got.SavingsRateBps != *tc.want.SavingsRateBps) {
				t.Fatalf("SavingsRateBps = %v, want %v", got.SavingsRateBps, tc.want.SavingsRateBps)
			}
			got.SavingsRateBps, tc.want.SavingsRateBps = nil, nil
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func FuzzComputeSummary(f *testing.F) {
	f.Add(int64(500_000), int64(200_000), int64(0), int64(200_000), int64(0))
	f.Add(int64(0), int64(10_000), int64(2_500), int64(0), int64(5_000))
	f.Add(reports.MaxSafeInt, int64(0), int64(1), int64(0), int64(0))
	f.Add(int64(9_993), int64(0), int64(9_000_894_215_252_680), int64(0), int64(0))

	const lim = reports.MaxSafeInt
	inLim := func(v int64) bool { return v >= -lim && v <= lim }
	f.Fuzz(func(t *testing.T, income, expense, refund, contrib, withdraw int64) {
		in := reports.TypeSums{Income: income, Expense: expense, Refund: refund, InvestmentContribution: contrib, InvestmentWithdrawal: withdraw}
		got, err := reports.ComputeSummary(in)
		if err != nil {
			if !errors.Is(err, reports.ErrMonetaryOverflow) {
				t.Fatalf("unexpected error: %v", err)
			}
			return
		}
		for _, v := range []int64{got.IncomeCents, got.NetExpensesCents, got.SavingsCents, got.NetInvestmentsCents, got.NetCashFlowCents} {
			if !inLim(v) {
				t.Fatalf("output out of limit: %d", v)
			}
		}
		if got.NetExpensesCents != expense-refund || got.SavingsCents+got.NetExpensesCents != got.IncomeCents || got.NetCashFlowCents+got.NetInvestmentsCents != got.SavingsCents {
			t.Fatalf("accounting identity violated: %+v", got)
		}
		neg, nErr := reports.ComputeSummary(reports.TypeSums{Income: -income, Expense: -expense, Refund: -refund, InvestmentContribution: -contrib, InvestmentWithdrawal: -withdraw})
		if nErr != nil || neg.SavingsCents != -got.SavingsCents || neg.NetCashFlowCents != -got.NetCashFlowCents || (neg.SavingsRateBps == nil) != (got.SavingsRateBps == nil) || (neg.SavingsRateBps != nil && *neg.SavingsRateBps != *got.SavingsRateBps) {
			t.Fatalf("sign symmetry violated: %+v vs %+v (%v)", got, neg, nErr)
		}
		if income == 0 {
			if got.SavingsRateBps != nil || got.SavingsRateUnavailableReason != reports.ReasonZeroDenominator {
				t.Fatalf("zero income rate = %v (%q)", got.SavingsRateBps, got.SavingsRateUnavailableReason)
			}
			return
		}
		if got.SavingsRateBps == nil {
			if got.SavingsRateUnavailableReason != reports.ReasonOverflow {
				t.Fatalf("unexpected unavailable reason %q", got.SavingsRateUnavailableReason)
			}
			return
		}
		if !inLim(*got.SavingsRateBps) || got.SavingsRateUnavailableReason != "" {
			t.Fatalf("bad rate %d (%q)", *got.SavingsRateBps, got.SavingsRateUnavailableReason)
		}
		lhs := new(big.Int).Mul(big.NewInt(*got.SavingsRateBps), big.NewInt(income))
		rhs := new(big.Int).Mul(big.NewInt(got.SavingsCents), big.NewInt(10_000))
		errX2 := new(big.Int).Mul(big.NewInt(2), new(big.Int).Abs(new(big.Int).Sub(lhs, rhs)))
		if errX2.Cmp(new(big.Int).Abs(big.NewInt(income))) > 0 {
			t.Fatalf("rounding error > 0.5 bps: %+v", got)
		}
	})
}

func TestDashboardSummarySQLite(t *testing.T) {
	t.Parallel()
	db, err := database.Init(t.Context(), filepath.Join(t.TempDir(), "moneyrows.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	metrics := diagnostics.NewMetrics()
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	txSvc := transactions.NewService(db.Writer(), db.Reader(), func() time.Time { return now }, metrics)
	repSvc := reports.NewService(db.Reader(), metrics)
	mkCat := func(name string, group transactions.CategoryGroup) string {
		t.Helper()
		c, e := txSvc.CreateCategory(t.Context(), name, group)
		if e != nil {
			t.Fatal(e)
		}
		return c.ID
	}
	addTx := func(txType transactions.TransactionType, cents int64, date, catID string) string {
		t.Helper()
		cp := "Synthetic Co"
		r, e := txSvc.CreateTransaction(t.Context(), transactions.CreateTransactionInput{
			IdempotencyKey: uuid.NewString(), Type: txType, AmountCents: &cents, Currency: "EUR",
			TransactionDate: date, CategoryID: catID, CounterpartyName: &cp,
		})
		if e != nil {
			t.Fatal(e)
		}
		return r.ID
	}

	for _, bad := range [][2]string{{"", "required"}, {"2026-02-29", "invalid_date"}, {"1899-12-31", "out_of_range"}, {"2101-01-01", "out_of_range"}} {
		_, err := repSvc.DashboardSummary(t.Context(), bad[0])
		var ve *transactions.ValidationError
		if !errors.As(err, &ve) || len(ve.Errors) != 1 || ve.Errors[0].Field != "today" || ve.Errors[0].Code != bad[1] {
			t.Fatalf("today=%q err=%v, want %s", bad[0], err, bad[1])
		}
	}
	if empty, err := repSvc.DashboardSummary(t.Context(), "2026-06-12"); err != nil || empty.HistoryState != reports.HistoryEmpty || empty.MonthToDate.StartDate != "2026-06-01" || empty.YearToDate.StartDate != "2026-01-01" || empty.MonthToDate.SavingsRateUnavailableReason != reports.ReasonZeroDenominator {
		t.Fatalf("empty = %+v, %v", empty, err)
	}
	for _, bound := range []string{"1900-01-01", "2100-12-31"} {
		if b, e := repSvc.DashboardSummary(t.Context(), bound); e != nil || b.Today != bound {
			t.Fatalf("bound %s = %+v, %v", bound, b, e)
		}
	}

	incCat, expCat := mkCat("Salary", transactions.GroupIncome), mkCat("Groceries", transactions.GroupExpense)
	archCat, invCat := mkCat("Retired", transactions.GroupExpense), mkCat("Index Fund", transactions.GroupInvestment)

	addTx(transactions.TypeExpense, 5_000, "2026-06-13", expCat)
	addTx(transactions.TypeIncome, 80_000, "2026-07-05", incCat)
	if fut, err := repSvc.DashboardSummary(t.Context(), "2026-06-12"); err != nil || fut.HistoryState != reports.HistoryFutureOnly || fut.MonthToDate.IncomeCents != 0 || fut.YearToDate.IncomeCents != 0 || len(fut.Monthly.Months) != 0 || fut.Monthly.AverageIncomeCents != nil {
		t.Fatalf("future-only = %+v, %v", fut, err)
	}

	priorID := addTx(transactions.TypeExpense, 4_000, "2025-11-10", expCat)
	if zero, err := repSvc.DashboardSummary(t.Context(), "2026-06-12"); err != nil || zero.HistoryState != reports.HistoryActive || zero.MonthToDate.IncomeCents != 0 || zero.YearToDate.NetExpensesCents != 0 || zero.MonthToDate.SavingsRateUnavailableReason != reports.ReasonZeroDenominator || len(zero.Monthly.Months) != 6 || zero.Monthly.CompleteMonthCount != 5 || zero.Monthly.AverageIncomeCents == nil || *zero.Monthly.AverageIncomeCents != 0 || zero.Monthly.AverageNetExpensesCents == nil || *zero.Monthly.AverageNetExpensesCents != 0 {
		t.Fatalf("prior zero = %+v, %v", zero, err)
	}

	addTx(transactions.TypeIncome, 100_000, "2026-03-17", incCat)
	addTx(transactions.TypeExpense, 30_000, "2026-03-18", archCat)
	addTx(transactions.TypeRefund, 10_000, "2026-03-19", expCat)
	addTx(transactions.TypeInvestmentWithdrawal, 5_000, "2026-03-20", invCat)
	if _, err := db.Writer().ExecContext(t.Context(), "UPDATE categories SET archived_at = ? WHERE id = ?", now.UnixMilli(), archCat); err != nil {
		t.Fatal(err)
	}
	addTx(transactions.TypeIncome, 500_000, "2026-06-01", incCat)
	addTx(transactions.TypeExpense, 200_000, "2026-06-12", expCat)
	addTx(transactions.TypeInvestmentContribution, 200_000, "2026-06-05", invCat)
	trashedID := addTx(transactions.TypeExpense, 99_900, "2026-06-06", expCat)
	if _, err := db.Writer().ExecContext(t.Context(), "UPDATE transactions SET deleted_at = ? WHERE id = ?", now.UnixMilli(), trashedID); err != nil {
		t.Fatal(err)
	}

	active, err := repSvc.DashboardSummary(t.Context(), "2026-06-12")
	if err != nil || active.HistoryState != reports.HistoryActive || active.Currency != "EUR" || active.Today != "2026-06-12" {
		t.Fatalf("active = %+v, %v", active, err)
	}
	if m := active.MonthToDate; m.StartDate != "2026-06-01" || m.EndDate != "2026-06-12" || m.IncomeCents != 500_000 || m.NetExpensesCents != 200_000 || m.SavingsCents != 300_000 || m.SavingsRateBps == nil || *m.SavingsRateBps != 6_000 || m.NetInvestmentsCents != 200_000 || m.NetCashFlowCents != 100_000 {
		t.Fatalf("MTD = %+v", m)
	}
	if y := active.YearToDate; y.StartDate != "2026-01-01" || y.EndDate != "2026-06-12" || y.IncomeCents != 600_000 || y.NetExpensesCents != 220_000 || y.SavingsCents != 380_000 || y.SavingsRateBps == nil || *y.SavingsRateBps != 6_333 || y.NetInvestmentsCents != 195_000 || y.NetCashFlowCents != 185_000 {
		t.Fatalf("YTD = %+v", y)
	}

	if _, err := db.Writer().ExecContext(t.Context(), "UPDATE transactions SET deleted_at = ? WHERE id = ?", now.UnixMilli(), priorID); err != nil {
		t.Fatal(err)
	}
	clipped, err := repSvc.DashboardSummary(t.Context(), "2026-06-12")
	if err != nil || clipped.YearToDate.StartDate != "2026-03-17" || clipped.MonthToDate.StartDate != "2026-06-01" ||
		len(clipped.Monthly.Months) != 4 || clipped.Monthly.Months[0].Complete || !clipped.Monthly.Months[1].Complete ||
		clipped.Monthly.Months[1].IncomeCents != 0 || !clipped.Monthly.Months[2].Complete || clipped.Monthly.Months[3].Complete ||
		clipped.Monthly.CompleteMonthCount != 2 || *clipped.Monthly.AverageIncomeCents != 0 || *clipped.Monthly.AverageNetExpensesCents != 0 ||
		clipped.Monthly.Months[3].CumulativeSavingsCents != clipped.YearToDate.SavingsCents {
		t.Fatalf("clipped = %+v, %v", clipped, err)
	}
	addTx(transactions.TypeRefund, 5_000, "2026-02-01", expCat)
	retro, err := repSvc.DashboardSummary(t.Context(), "2026-06-12")
	if err != nil || retro.YearToDate.StartDate != "2026-02-01" || retro.YearToDate.NetExpensesCents != 215_000 ||
		retro.YearToDate.SavingsCents != 385_000 || retro.YearToDate.NetCashFlowCents != 190_000 ||
		len(retro.Monthly.Months) != 5 || !retro.Monthly.Months[0].Complete || retro.Monthly.Months[0].NetExpensesCents != -5_000 ||
		retro.Monthly.CompleteMonthCount != 4 || *retro.Monthly.AverageIncomeCents != 25_000 ||
		*retro.Monthly.AverageNetExpensesCents != 3_750 || retro.Monthly.Months[4].CumulativeSavingsCents != 385_000 {
		t.Fatalf("retro = %+v, %v", retro, err)
	}
}

func TestComputeMonthlySeries(t *testing.T) {
	t.Parallel()
	const lim = reports.MaxSafeInt
	for _, tc := range []struct {
		total int64
		n     int
		want  *int64
	}{
		{2_001, 2, i64(1_001)}, {-2_001, 2, i64(-1_001)}, {0, 3, i64(0)},
		{1, 3, i64(0)}, {2, 3, i64(1)}, {-2, 3, i64(-1)}, {500, 0, nil},
	} {
		got, err := reports.ComputeMonthlyAverage(tc.total, tc.n)
		if err != nil || (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Fatalf("avg(%d,%d) = %v, %v; want %v", tc.total, tc.n, got, err, tc.want)
		}
	}
	if _, err := reports.ComputeMonthlyAverage(lim+1, 2); !errors.Is(err, reports.ErrMonetaryOverflow) {
		t.Fatalf("avg overflow err = %v", err)
	}
	got, err := reports.ComputeMonthlySeries("2026-03-17", "2026-06-30", "2026-07-01", map[string]reports.TypeSums{
		"2026-03": {Income: 100_000, Expense: 20_000},
		"2026-04": {Income: 2_001, Refund: 2_001},
		"2026-06": {Expense: 500},
	})
	if err != nil || len(got.Months) != 4 || got.CompleteMonthCount != 3 ||
		got.Months[0].Complete || !got.Months[1].Complete || !got.Months[2].Complete || !got.Months[3].Complete ||
		got.Months[1].NetExpensesCents != -2_001 || got.Months[2].IncomeCents != 0 ||
		got.Months[0].CumulativeSavingsCents != 80_000 || got.Months[3].CumulativeSavingsCents != 83_502 ||
		*got.AverageIncomeCents != 667 || *got.AverageNetExpensesCents != -500 {
		t.Fatalf("series = %+v, %v", got, err)
	}
	if janEnd, err := reports.ComputeMonthlySeries("2026-01-01", "2026-01-31", "2026-01-31", map[string]reports.TypeSums{"2026-01": {Expense: 1_500}}); err != nil ||
		len(janEnd.Months) != 1 || janEnd.Months[0].Complete || janEnd.CompleteMonthCount != 0 || janEnd.AverageIncomeCents != nil || janEnd.AverageNetExpensesCents != nil {
		t.Fatalf("jan month-end = %+v, %v", janEnd, err)
	}
	if _, err := reports.ComputeMonthlySeries("2026-01-01", "2026-02-15", "2026-02-15", map[string]reports.TypeSums{
		"2026-01": {Income: lim}, "2026-02": {Income: 1},
	}); !errors.Is(err, reports.ErrMonetaryOverflow) {
		t.Fatalf("cumulative overflow err = %v", err)
	}
}
