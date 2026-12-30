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
	DashboardSummary struct {
		Today, Currency         string
		HistoryState            HistoryState
		MonthToDate, YearToDate PeriodSummary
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

func applyTypeSums(mtd, ytd *TypeSums, txType transactions.TransactionType, mtdCents, ytdCents int64) error {
	switch txType {
	case transactions.TypeIncome:
		mtd.Income, ytd.Income = mtdCents, ytdCents
	case transactions.TypeExpense:
		mtd.Expense, ytd.Expense = mtdCents, ytdCents
	case transactions.TypeRefund:
		mtd.Refund, ytd.Refund = mtdCents, ytdCents
	case transactions.TypeInvestmentContribution:
		mtd.InvestmentContribution, ytd.InvestmentContribution = mtdCents, ytdCents
	case transactions.TypeInvestmentWithdrawal:
		mtd.InvestmentWithdrawal, ytd.InvestmentWithdrawal = mtdCents, ytdCents
	default:
		return errors.New("unknown transaction type")
	}
	return nil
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
		}, nil
	}

	rows, err := q.SumDashboardByType(qCtx, monthStart, yearStart, today)
	if err != nil {
		return fail(err)
	}
	var mtdSums, ytdSums TypeSums
	for _, r := range rows {
		if err := applyTypeSums(&mtdSums, &ytdSums, transactions.TransactionType(r.TransactionType), r.MtdCents, r.YtdCents); err != nil {
			return fail(err)
		}
	}
	mtd, mErr := ComputeSummary(mtdSums)
	ytd, yErr := ComputeSummary(ytdSums)
	if err := errors.Join(mErr, yErr); err != nil {
		return DashboardSummary{}, err
	}
	return DashboardSummary{
		Today: today, Currency: "EUR", HistoryState: HistoryActive,
		MonthToDate: PeriodSummary{StartDate: max(monthStart, earliest), EndDate: today, PeriodMetrics: mtd},
		YearToDate:  PeriodSummary{StartDate: max(yearStart, earliest), EndDate: today, PeriodMetrics: ytd},
	}, nil
}
