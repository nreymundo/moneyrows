package reports

import (
	"context"
	"database/sql"
	"errors"
	"math/big"
	"time"

	"github.com/nreymundo/moneyrows/internal/diagnostics"
	sqlcdb "github.com/nreymundo/moneyrows/internal/reports/internal/db"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

const (
	MaxSafeInt int64 = 9_007_199_254_740_991
	dbTimeout        = 5 * time.Second
)

type (
	RateUnavailableReason string
	HistoryState          string
)

const (
	ReasonZeroDenominator RateUnavailableReason = "zero_denominator"
	ReasonOverflow        RateUnavailableReason = "overflow"
	HistoryActive         HistoryState          = "active"
	HistoryEmpty          HistoryState          = "empty"
	HistoryFutureOnly     HistoryState          = "future_only"
)

var (
	ErrMonetaryOverflow               = errors.New("monetary aggregate exceeds safe integer limit")
	bigLimit, bigTenK, bigOne, bigTwo = big.NewInt(MaxSafeInt), big.NewInt(10_000), big.NewInt(1), big.NewInt(2)
)

type (
	TypeSums struct {
		Income, Expense, Refund, InvestmentContribution, InvestmentWithdrawal int64
	}
	PeriodMetrics struct {
		IncomeCents, NetExpensesCents, SavingsCents, NetInvestmentsCents, NetCashFlowCents int64
		SavingsRateBps                                                                     *int64
		SavingsRateUnavailableReason                                                       RateUnavailableReason
	}
	PeriodSummary struct {
		StartDate, EndDate string
		PeriodMetrics
	}
	MonthlyPoint struct {
		Month                                                               string
		Complete                                                            bool
		IncomeCents, NetExpensesCents, SavingsCents, CumulativeSavingsCents int64
	}
	MonthlySeries struct {
		CompleteMonthCount                          int
		AverageIncomeCents, AverageNetExpensesCents *int64
		Months                                      []MonthlyPoint
	}
	DashboardSummary struct {
		Today, Currency         string
		HistoryState            HistoryState
		MonthToDate, YearToDate PeriodSummary
		Monthly                 MonthlySeries
	}
	Service struct {
		reader  *sql.DB
		metrics *diagnostics.Metrics
	}
)

func NewService(reader *sql.DB, metrics *diagnostics.Metrics) *Service {
	return &Service{reader: reader, metrics: metrics}
}

func inSafeRange(v int64) bool { return v >= -MaxSafeInt && v <= MaxSafeInt }

func addSafe(dst *int64, delta int64) error {
	if !inSafeRange(*dst) || !inSafeRange(delta) || !inSafeRange(*dst+delta) {
		return ErrMonetaryOverflow
	}
	*dst += delta
	return nil
}

func ComputeMonthlyAverage(totalCents int64, completeMonths int) (*int64, error) {
	if completeMonths <= 0 {
		return nil, nil
	}
	if !inSafeRange(totalCents) {
		return nil, ErrMonetaryOverflow
	}
	n := int64(completeMonths)
	q, r := totalCents/n, totalCents%n
	if absR := max(r, -r); absR >= n-absR {
		if totalCents > 0 {
			q++
		} else {
			q--
		}
	}
	return &q, nil
}

func MonthComplete(year int, month time.Month, effectiveStart, effectiveEnd, today string) bool {
	first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	lastDay := first.AddDate(0, 1, -1).Format("2006-01-02")
	return first.Format("2006-01-02") >= effectiveStart && lastDay <= effectiveEnd && lastDay < today
}

func ComputeMonthlySeries(effectiveStart, effectiveEnd, today string, byMonth map[string]TypeSums) (MonthlySeries, error) {
	if effectiveStart == "" || effectiveEnd == "" || effectiveStart > effectiveEnd {
		return MonthlySeries{Months: []MonthlyPoint{}}, nil
	}
	startT, sErr := time.Parse("2006-01-02", effectiveStart)
	endT, eErr := time.Parse("2006-01-02", effectiveEnd)
	if err := errors.Join(sErr, eErr); err != nil {
		return MonthlySeries{}, err
	}
	var months []MonthlyPoint
	var cum, compInc, compExp int64
	completeCount := 0
	for cur := time.Date(startT.Year(), startT.Month(), 1, 0, 0, 0, 0, time.UTC); !cur.After(endT); cur = cur.AddDate(0, 1, 0) {
		ym := cur.Format("2006-01")
		m, err := ComputeSummary(byMonth[ym])
		if err = errors.Join(err, addSafe(&cum, m.SavingsCents)); err != nil {
			return MonthlySeries{}, err
		}
		complete := MonthComplete(cur.Year(), cur.Month(), effectiveStart, effectiveEnd, today)
		if complete {
			completeCount++
			if err := errors.Join(addSafe(&compInc, m.IncomeCents), addSafe(&compExp, m.NetExpensesCents)); err != nil {
				return MonthlySeries{}, err
			}
		}
		months = append(months, MonthlyPoint{ym, complete, m.IncomeCents, m.NetExpensesCents, m.SavingsCents, cum})
	}
	avgInc, iErr := ComputeMonthlyAverage(compInc, completeCount)
	avgExp, xErr := ComputeMonthlyAverage(compExp, completeCount)
	if err := errors.Join(iErr, xErr); err != nil {
		return MonthlySeries{}, err
	}
	return MonthlySeries{completeCount, avgInc, avgExp, months}, nil
}

func ComputeRateBps(numerator, denominator int64) (*int64, RateUnavailableReason) {
	if denominator == 0 {
		return nil, ReasonZeroDenominator
	}
	scaled := new(big.Int).Mul(big.NewInt(numerator), bigTenK)
	absDen := new(big.Int).Abs(big.NewInt(denominator))
	q, r := new(big.Int).QuoRem(new(big.Int).Abs(scaled), absDen, new(big.Int))
	if new(big.Int).Mul(r, bigTwo).Cmp(absDen) >= 0 {
		q.Add(q, bigOne)
	}
	if (numerator < 0) != (denominator < 0) && q.Sign() != 0 {
		q.Neg(q)
	}
	if new(big.Int).Abs(q).Cmp(bigLimit) > 0 {
		return nil, ReasonOverflow
	}
	v := q.Int64()
	return &v, ""
}

func ComputeSummary(sums TypeSums) (PeriodMetrics, error) {
	for _, raw := range []int64{sums.Income, sums.Expense, sums.Refund, sums.InvestmentContribution, sums.InvestmentWithdrawal} {
		if !inSafeRange(raw) {
			return PeriodMetrics{}, ErrMonetaryOverflow
		}
	}
	netExp := sums.Expense - sums.Refund
	if !inSafeRange(netExp) {
		return PeriodMetrics{}, ErrMonetaryOverflow
	}
	sav := sums.Income - netExp
	netInv := sums.InvestmentContribution - sums.InvestmentWithdrawal
	if !inSafeRange(sav) || !inSafeRange(netInv) {
		return PeriodMetrics{}, ErrMonetaryOverflow
	}
	cash := sav - netInv
	if !inSafeRange(cash) {
		return PeriodMetrics{}, ErrMonetaryOverflow
	}
	rate, reason := ComputeRateBps(sav, sums.Income)
	return PeriodMetrics{
		IncomeCents: sums.Income, NetExpensesCents: netExp, SavingsCents: sav,
		SavingsRateBps: rate, SavingsRateUnavailableReason: reason,
		NetInvestmentsCents: netInv, NetCashFlowCents: cash,
	}, nil
}

func addTypeSum(dst *TypeSums, txType transactions.TransactionType, cents int64) error {
	switch txType {
	case transactions.TypeIncome:
		return addSafe(&dst.Income, cents)
	case transactions.TypeExpense:
		return addSafe(&dst.Expense, cents)
	case transactions.TypeRefund:
		return addSafe(&dst.Refund, cents)
	case transactions.TypeInvestmentContribution:
		return addSafe(&dst.InvestmentContribution, cents)
	case transactions.TypeInvestmentWithdrawal:
		return addSafe(&dst.InvestmentWithdrawal, cents)
	default:
		return errors.New("unknown transaction type")
	}
}

func (s *Service) DashboardSummary(ctx context.Context, today string) (DashboardSummary, error) {
	code := "required"
	if today != "" {
		code = transactions.ValidateCalendarDate(today)
	}
	if code != "" {
		return DashboardSummary{}, &transactions.ValidationError{Errors: []transactions.FieldError{{Field: "today", Code: code}}}
	}
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation("get_dashboard_summary", start, sqlErr) }()
	fail := func(e error) (DashboardSummary, error) { sqlErr = e; return DashboardSummary{}, e }

	tx, err := s.reader.BeginTx(qCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)

	earliest, err := q.GetEarliestActiveDate(qCtx)
	if err != nil {
		return fail(err)
	}
	monthStart, yearStart := today[:7]+"-01", today[:4]+"-01-01"
	if earliest == "" || earliest > today {
		state := HistoryEmpty
		if earliest > today {
			state = HistoryFutureOnly
		}
		zero := PeriodMetrics{SavingsRateUnavailableReason: ReasonZeroDenominator}
		return DashboardSummary{
			Today: today, Currency: "EUR", HistoryState: state,
			MonthToDate: PeriodSummary{StartDate: monthStart, EndDate: today, PeriodMetrics: zero},
			YearToDate:  PeriodSummary{StartDate: yearStart, EndDate: today, PeriodMetrics: zero},
			Monthly:     MonthlySeries{Months: []MonthlyPoint{}},
		}, nil
	}

	rows, err := q.SumYearToDateByMonthAndType(qCtx, yearStart, today)
	if err != nil {
		return fail(err)
	}
	byMonth := map[string]TypeSums{}
	var ytdSums TypeSums
	for _, r := range rows {
		ms := byMonth[r.Month]
		txType := transactions.TransactionType(r.TransactionType)
		if err := errors.Join(addTypeSum(&ms, txType, r.TotalCents), addTypeSum(&ytdSums, txType, r.TotalCents)); err != nil {
			if errors.Is(err, ErrMonetaryOverflow) {
				return DashboardSummary{}, ErrMonetaryOverflow
			}
			return fail(err)
		}
		byMonth[r.Month] = ms
	}
	ytdStart := max(yearStart, earliest)
	mtd, mErr := ComputeSummary(byMonth[today[:7]])
	ytd, yErr := ComputeSummary(ytdSums)
	monthly, moErr := ComputeMonthlySeries(ytdStart, today, today, byMonth)
	if err := errors.Join(mErr, yErr, moErr); err != nil {
		return DashboardSummary{}, err
	}
	return DashboardSummary{
		Today: today, Currency: "EUR", HistoryState: HistoryActive,
		MonthToDate: PeriodSummary{StartDate: max(monthStart, earliest), EndDate: today, PeriodMetrics: mtd},
		YearToDate:  PeriodSummary{StartDate: ytdStart, EndDate: today, PeriodMetrics: ytd},
		Monthly:     monthly,
	}, nil
}
