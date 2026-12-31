package reports_test

import (
	"errors"
	"math/big"
	"path/filepath"
	"reflect"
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
		{"worked example", S{Income: 500_000, Expense: 200_000, InvestmentContribution: 200_000}, M{IncomeCents: 500_000, GrossExpensesCents: 200_000, NetExpensesCents: 200_000, SavingsCents: 300_000, SavingsRateBps: i64(6_000), NetExpensesRateBps: i64(4_000), NetInvestmentsCents: 200_000, NetCashFlowCents: 100_000}, nil},
		{"refunds and withdrawals", S{Income: 300_000, Expense: 120_000, Refund: 30_000, InvestmentContribution: 50_000, InvestmentWithdrawal: 80_000}, M{IncomeCents: 300_000, GrossExpensesCents: 120_000, RefundsCents: 30_000, NetExpensesCents: 90_000, SavingsCents: 210_000, SavingsRateBps: i64(7_000), NetExpensesRateBps: i64(3_000), NetInvestmentsCents: -30_000, NetCashFlowCents: 240_000}, nil},
		{"all zeros", S{}, M{SavingsRateUnavailableReason: reports.ReasonZeroDenominator, NetExpensesRateUnavailableReason: reports.ReasonZeroDenominator}, nil},
		{"zero income", S{Expense: 10_000}, M{GrossExpensesCents: 10_000, NetExpensesCents: 10_000, SavingsCents: -10_000, SavingsRateUnavailableReason: reports.ReasonZeroDenominator, NetExpensesRateUnavailableReason: reports.ReasonZeroDenominator, NetCashFlowCents: -10_000}, nil},
		{"zero savings numeric zero rate", S{Income: 10_000, Expense: 10_000}, M{IncomeCents: 10_000, GrossExpensesCents: 10_000, NetExpensesCents: 10_000, SavingsRateBps: i64(0), NetExpensesRateBps: i64(10_000)}, nil},
		{"negative rate", S{Income: 10_000, Expense: 25_000}, M{IncomeCents: 10_000, GrossExpensesCents: 25_000, NetExpensesCents: 25_000, SavingsCents: -15_000, SavingsRateBps: i64(-15_000), NetExpensesRateBps: i64(25_000), NetCashFlowCents: -15_000}, nil},
		{"above 100 percent rate", S{Income: 10_000, Refund: 5_000}, M{IncomeCents: 10_000, RefundsCents: 5_000, NetExpensesCents: -5_000, SavingsCents: 15_000, SavingsRateBps: i64(15_000), NetExpensesRateBps: i64(-5_000), NetCashFlowCents: 15_000}, nil},
		{"one third rounds down", S{Income: 3, Expense: 2}, M{IncomeCents: 3, GrossExpensesCents: 2, NetExpensesCents: 2, SavingsCents: 1, SavingsRateBps: i64(3_333), NetExpensesRateBps: i64(6_667), NetCashFlowCents: 1}, nil},
		{"two thirds rounds up", S{Income: 3, Expense: 1}, M{IncomeCents: 3, GrossExpensesCents: 1, NetExpensesCents: 1, SavingsCents: 2, SavingsRateBps: i64(6_667), NetExpensesRateBps: i64(3_333), NetCashFlowCents: 2}, nil},
		{"tie +0.5 away from zero", S{Income: 20_000, Expense: 19_999}, M{IncomeCents: 20_000, GrossExpensesCents: 19_999, NetExpensesCents: 19_999, SavingsCents: 1, SavingsRateBps: i64(1), NetExpensesRateBps: i64(10_000), NetCashFlowCents: 1}, nil},
		{"tie -0.5 away from zero", S{Income: 20_000, Expense: 20_001}, M{IncomeCents: 20_000, GrossExpensesCents: 20_001, NetExpensesCents: 20_001, SavingsCents: -1, SavingsRateBps: i64(-1), NetExpensesRateBps: i64(10_001), NetCashFlowCents: -1}, nil},
		{"positive limit intermediate exceeds int64", S{Income: lim}, M{IncomeCents: lim, SavingsCents: lim, SavingsRateBps: i64(10_000), NetExpensesRateBps: i64(0), NetCashFlowCents: lim}, nil},
		{"negative limit exact intermediate", S{Expense: lim, InvestmentWithdrawal: lim}, M{GrossExpensesCents: lim, NetExpensesCents: lim, SavingsCents: -lim, SavingsRateUnavailableReason: reports.ReasonZeroDenominator, NetExpensesRateUnavailableReason: reports.ReasonZeroDenominator, NetInvestmentsCents: -lim}, nil},
		{"exact percentage limit", S{Income: 10_000, Refund: lim - 10_000}, M{IncomeCents: 10_000, RefundsCents: lim - 10_000, NetExpensesCents: -(lim - 10_000), SavingsCents: lim, SavingsRateBps: i64(lim), NetExpensesRateBps: i64(-(lim - 10_000)), NetCashFlowCents: lim}, nil},
		{"only savings rate overflows", S{Income: 9_999, Refund: 9_006_298_534_815_517}, M{IncomeCents: 9_999, RefundsCents: 9_006_298_534_815_517, NetExpensesCents: -9_006_298_534_815_517, SavingsCents: 9_006_298_534_825_516, SavingsRateUnavailableReason: reports.ReasonOverflow, NetExpensesRateBps: i64(-lim), NetCashFlowCents: 9_006_298_534_825_516}, nil},
		{"positive percentage overflow", S{Income: 9_999, Refund: lim - 9_999}, M{IncomeCents: 9_999, RefundsCents: lim - 9_999, NetExpensesCents: -(lim - 9_999), SavingsCents: lim, SavingsRateUnavailableReason: reports.ReasonOverflow, NetExpensesRateUnavailableReason: reports.ReasonOverflow, NetCashFlowCents: lim}, nil},
		{"negative percentage overflow", S{Income: 9_999, Expense: lim}, M{IncomeCents: 9_999, GrossExpensesCents: lim, NetExpensesCents: lim, SavingsCents: -(lim - 9_999), SavingsRateUnavailableReason: reports.ReasonOverflow, NetExpensesRateUnavailableReason: reports.ReasonOverflow, NetCashFlowCents: -(lim - 9_999)}, nil},
		{"rounding pushes percentage over limit", S{Income: 9_993, Refund: 9_000_894_215_252_680}, M{IncomeCents: 9_993, RefundsCents: 9_000_894_215_252_680, NetExpensesCents: -9_000_894_215_252_680, SavingsCents: 9_000_894_215_262_673, SavingsRateUnavailableReason: reports.ReasonOverflow, NetExpensesRateBps: i64(-9_007_199_254_730_992), NetCashFlowCents: 9_000_894_215_262_673}, nil},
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
			if !reflect.DeepEqual(got, tc.want) {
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
	var pve *transactions.ValidationError
	if _, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "bad", Period: reports.PeriodCustom, StartDate: "2026-06-30", EndDate: "2026-01-01"}); !errors.As(e, &pve) || len(pve.Errors) != 2 || pve.Errors[1].Code != "invalid_range" {
		t.Fatalf("grouped validation = %v", e)
	}
	if r, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "2026-06-12", Period: reports.PeriodAllTime}); e != nil || r.State != reports.ReportEmpty || r.StartDate != "" || r.Totals.NetExpensesRateUnavailableReason != reports.ReasonZeroDenominator || r.Monthly.Averages.IncomeCents != nil {
		t.Fatalf("empty report = %+v, %v", r, e)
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
	if fut, err := repSvc.DashboardSummary(t.Context(), "2026-06-12"); err != nil || fut.HistoryState != reports.HistoryFutureOnly || fut.MonthToDate.IncomeCents != 0 || fut.YearToDate.IncomeCents != 0 || len(fut.Monthly.Months) != 0 || fut.Monthly.Averages.IncomeCents != nil {
		t.Fatalf("future-only = %+v, %v", fut, err)
	}
	if r, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "2026-06-12", Period: reports.PeriodThisMonth}); e != nil || r.StartDate != "2026-06-13" || r.EndDate != "2026-06-30" || r.Totals.GrossExpensesCents != 5_000 || r.Monthly.CompleteMonthCount != 0 {
		t.Fatalf("this_month future = %+v, %v", r, e)
	}
	if r, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "2026-06-12", Period: reports.PeriodAllTime}); e != nil || r.StartDate != "2026-06-13" || r.EndDate != "2026-07-05" || r.Totals.IncomeCents != 80_000 || len(r.Monthly.Months) != 2 {
		t.Fatalf("all_time future = %+v, %v", r, e)
	}
	if r, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "2026-06-12", Period: reports.PeriodYearToDate}); e != nil || r.State != reports.ReportNoOverlap || len(r.Monthly.Months) != 0 {
		t.Fatalf("ytd no_overlap = %+v, %v", r, e)
	}

	priorID := addTx(transactions.TypeExpense, 4_000, "2025-11-10", expCat)
	if zero, err := repSvc.DashboardSummary(t.Context(), "2026-06-12"); err != nil || zero.HistoryState != reports.HistoryActive || zero.MonthToDate.IncomeCents != 0 || zero.YearToDate.NetExpensesCents != 0 || zero.MonthToDate.SavingsRateUnavailableReason != reports.ReasonZeroDenominator || len(zero.Monthly.Months) != 6 || zero.Monthly.CompleteMonthCount != 5 || zero.Monthly.Averages.IncomeCents == nil || *zero.Monthly.Averages.IncomeCents != 0 || zero.Monthly.Averages.NetExpensesCents == nil || *zero.Monthly.Averages.NetExpensesCents != 0 {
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
		clipped.Monthly.CompleteMonthCount != 2 || *clipped.Monthly.Averages.IncomeCents != 0 || *clipped.Monthly.Averages.NetExpensesCents != 0 ||
		clipped.Monthly.Months[3].CumulativeSavingsCents != clipped.YearToDate.SavingsCents {
		t.Fatalf("clipped = %+v, %v", clipped, err)
	}
	if jj, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "2026-07-10", Period: reports.PeriodCustom, StartDate: "2026-01-01", EndDate: "2026-06-30"}); e != nil ||
		jj.StartDate != "2026-03-17" || jj.EndDate != "2026-06-30" || jj.Totals.IncomeCents != 600_000 || jj.Totals.GrossExpensesCents != 235_000 || jj.Totals.RefundsCents != 10_000 || jj.Totals.NetExpensesCents != 225_000 ||
		jj.Totals.SavingsCents != 375_000 || jj.Totals.NetInvestmentsCents != 195_000 || jj.Totals.NetCashFlowCents != 180_000 || *jj.Totals.SavingsRateBps != 6_250 || *jj.Totals.NetExpensesRateBps != 3_750 ||
		len(jj.Monthly.Months) != 4 || jj.Monthly.Months[0].Complete || !jj.Monthly.Months[1].Complete || !jj.Monthly.Months[3].Complete || jj.Monthly.CompleteMonthCount != 3 ||
		*jj.Monthly.Averages.IncomeCents != 166_667 || *jj.Monthly.Averages.GrossExpensesCents != 68_333 || *jj.Monthly.Averages.RefundsCents != 0 ||
		*jj.Monthly.Averages.NetExpensesCents != 68_333 || *jj.Monthly.Averages.SavingsCents != 98_333 || *jj.Monthly.Averages.NetInvestmentsCents != 66_667 || *jj.Monthly.Averages.NetCashFlowCents != 31_667 {
		t.Fatalf("jan-jun report = %+v, %v", jj, e)
	}
	r, err := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{
		Today: "2026-07-10", Period: reports.PeriodYearToDate, CategoryID: expCat,
	})
	if err != nil || r.Category == nil {
		t.Fatalf("selected expense: %+v, %v", r, err)
	}
	c := r.Category
	if c.Total.AmountCents != 195_000 || c.Total.ExpenseCount != 2 || c.Total.RefundCount != 1 ||
		c.AverageCents == nil || *c.AverageCents != 68_333 || len(c.Months) != 5 ||
		c.Months[0].AmountCents != -10_000 || c.Months[0].RefundsCents != 10_000 ||
		c.Months[1].AmountCents != 0 || c.Months[3].GrossExpensesCents != 205_000 || c.Months[3].ExpenseCount != 2 {
		t.Fatalf("category totals and receipt months: %+v", c)
	}
	addTx(transactions.TypeRefund, 5_000, "2026-02-01", expCat)
	retro, err := repSvc.DashboardSummary(t.Context(), "2026-06-12")
	if err != nil || retro.YearToDate.StartDate != "2026-02-01" || retro.YearToDate.NetExpensesCents != 215_000 ||
		retro.YearToDate.SavingsCents != 385_000 || retro.YearToDate.NetCashFlowCents != 190_000 ||
		len(retro.Monthly.Months) != 5 || !retro.Monthly.Months[0].Complete || retro.Monthly.Months[0].NetExpensesCents != -5_000 ||
		retro.Monthly.CompleteMonthCount != 4 || *retro.Monthly.Averages.IncomeCents != 25_000 ||
		*retro.Monthly.Averages.NetExpensesCents != 3_750 || retro.Monthly.Months[4].CumulativeSavingsCents != 385_000 {
		t.Fatalf("retro = %+v, %v", retro, err)
	}
	if _, err := db.Writer().ExecContext(t.Context(), "UPDATE transactions SET deleted_at = NULL WHERE id = ?", trashedID); err != nil {
		t.Fatal(err)
	}
	if r, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "2026-07-10", Period: reports.PeriodLast3Months}); e != nil || r.StartDate != "2026-04-01" || r.Totals.GrossExpensesCents != 304_900 || r.Monthly.Months[2].CumulativeSavingsCents != 195_100 {
		t.Fatalf("restored last3 = %+v, %v", r, e)
	}
	addTx(transactions.TypeIncome, 100, "1900-01-01", incCat)
	addTx(transactions.TypeExpense, 50, "2100-12-31", expCat)
	if r, e := repSvc.PeriodReport(t.Context(), reports.PeriodReportInput{Today: "2026-07-10", Period: reports.PeriodCustom, StartDate: "1900-01-01", EndDate: "2100-12-31"}); e != nil || len(r.Monthly.Months) != 2412 {
		t.Fatalf("long range = %d, %v", len(r.Monthly.Months), e)
	}
	cancelled := mkCat("Cancelled", transactions.GroupExpense)
	addTx(transactions.TypeExpense, 101, "2026-03-19", cancelled)
	addTx(transactions.TypeRefund, 101, "2026-04-02", cancelled)
	books, travel := mkCat("Books", transactions.GroupExpense), mkCat("Travel", transactions.GroupExpense)
	for _, id := range []string{books, travel} {
		addTx(transactions.TypeExpense, 30_000, "2026-04-01", id)
	}
	in := reports.PeriodReportInput{Today: "2026-06-12", Period: reports.PeriodCustom, StartDate: "2026-03-17", EndDate: "2026-05-31"}
	r, err = repSvc.PeriodReport(t.Context(), in)
	want := []reports.ReportCategory{
		{ID: books, Name: "Books", Group: "expense", Count: 1, TotalCents: 30_000, AverageCents: i64(15_000), ShareBps: i64(3333)},
		{ID: cancelled, Name: "Cancelled", Group: "expense", Count: 2, AverageCents: i64(-51), ShareBps: i64(0)},
		{ID: expCat, Name: "Groceries", Group: "expense", Count: 1, TotalCents: -10_000, AverageCents: i64(0)},
		{ID: archCat, Name: "Retired", Group: "expense", Archived: true, Count: 1, TotalCents: 30_000, AverageCents: i64(0), ShareBps: i64(3333)},
		{ID: travel, Name: "Travel", Group: "expense", Count: 1, TotalCents: 30_000, AverageCents: i64(15_000), ShareBps: i64(3333)},
		{ID: incCat, Name: "Salary", Group: "income", Count: 1, TotalCents: 100_000, AverageCents: i64(0), ShareBps: i64(10_000)},
	}
	if err != nil || !reflect.DeepEqual(r.Categories, want) {
		t.Fatalf("category breakdown = %+v, %v", r.Categories, err)
	}
	in.StartDate, in.EndDate = "2026-03-19", "2026-03-19"
	addTx(transactions.TypeRefund, 101, in.StartDate, cancelled)
	r, err = repSvc.PeriodReport(t.Context(), in)
	if err != nil || len(r.Categories) != len(want) {
		t.Fatalf("inactive categories = %+v, %v", r.Categories, err)
	}
	for _, c := range r.Categories {
		if c.ShareBps != nil || c.AverageCents != nil {
			t.Errorf("no positive categories or complete months: %+v", c)
		}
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
		*got.Averages.IncomeCents != 667 || *got.Averages.NetExpensesCents != -500 {
		t.Fatalf("series = %+v, %v", got, err)
	}
	if janEnd, err := reports.ComputeMonthlySeries("2026-01-01", "2026-01-31", "2026-01-31", map[string]reports.TypeSums{"2026-01": {Expense: 1_500}}); err != nil ||
		len(janEnd.Months) != 1 || janEnd.Months[0].Complete || janEnd.CompleteMonthCount != 0 || janEnd.Averages.IncomeCents != nil || janEnd.Averages.NetExpensesCents != nil {
		t.Fatalf("jan month-end = %+v, %v", janEnd, err)
	}
	if _, err := reports.ComputeMonthlySeries("2026-01-01", "2026-02-15", "2026-02-15", map[string]reports.TypeSums{
		"2026-01": {Income: lim}, "2026-02": {Income: 1},
	}); !errors.Is(err, reports.ErrMonetaryOverflow) {
		t.Fatalf("cumulative overflow err = %v", err)
	}
	twoMo, err := reports.ComputeMonthlySeries("2026-01-15", "2026-04-20", "2026-05-01", map[string]reports.TypeSums{
		"2026-01": {Income: 99_999}, "2026-02": {Income: 2_001, Expense: 1_001, Refund: 2_001, InvestmentContribution: 2_001, InvestmentWithdrawal: 4_002},
		"2026-03": {}, "2026-04": {Expense: 50_000},
	})
	if err != nil || twoMo.CompleteMonthCount != 2 || *twoMo.Averages.IncomeCents != 1_001 || *twoMo.Averages.GrossExpensesCents != 501 ||
		*twoMo.Averages.RefundsCents != 1_001 || *twoMo.Averages.NetExpensesCents != -500 || *twoMo.Averages.SavingsCents != 1_501 ||
		*twoMo.Averages.NetInvestmentsCents != -1_001 || *twoMo.Averages.NetCashFlowCents != 2_501 {
		t.Fatalf("twoMo averages = %+v, %v", twoMo.Averages, err)
	}
}

func TestResolvePeriodRange(t *testing.T) {
	t.Parallel()
	cases := []struct {
		today, earliest, latest, start, end, wantStart, wantEnd string
		period                                                  reports.ReportPeriod
		wantOK                                                  bool
	}{
		{"2024-02-15", "2024-01-01", "2024-02-29", "", "", "2024-02-01", "2024-02-29", reports.PeriodThisMonth, true},
		{"2024-03-31", "2024-01-01", "2024-03-31", "", "", "2024-02-01", "2024-02-29", reports.PeriodLastMonth, true},
		{"2026-03-10", "2025-01-01", "2026-03-10", "", "", "2025-09-01", "2026-02-28", reports.PeriodLast6Months, true},
		{"2026-03-10", "2024-01-01", "2026-03-10", "", "", "2025-03-01", "2026-02-28", reports.PeriodLast12Months, true},
		{"2026-06-12", "2025-01-01", "2026-07-05", "", "", "2026-01-01", "2026-06-12", reports.PeriodYearToDate, true},
		{"2026-06-12", "2024-01-01", "2026-06-12", "", "", "2025-01-01", "2025-12-31", reports.PeriodLastYear, true},
		{"2026-06-12", "2026-03-17", "2026-04-01", "", "", "2026-03-17", "2026-06-12", reports.PeriodAllTime, true},
		{"2026-06-12", "2026-03-17", "2026-06-12", "2026-01-01", "2026-02-28", "", "", reports.PeriodCustom, false},
		{"1900-01-15", "1900-01-01", "1900-01-15", "", "", "", "", reports.PeriodLastMonth, false},
	}
	for _, tc := range cases {
		if s, e, ok := reports.ResolvePeriodRange(tc.today, tc.period, tc.start, tc.end, tc.earliest, tc.latest); ok != tc.wantOK || s != tc.wantStart || e != tc.wantEnd {
			t.Errorf("%s/%s: got (%q,%q,%v), want (%q,%q,%v)", tc.today, tc.period, s, e, ok, tc.wantStart, tc.wantEnd, tc.wantOK)
		}
	}
}
