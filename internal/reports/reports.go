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
	"github.com/nreymundo/moneyrows/internal/validate"
)

const (
	MaxSafeInt int64 = 9_007_199_254_740_991
	dbTimeout        = 5 * time.Second
)

type (
	RateUnavailableReason string
	HistoryState          string
	ReportPeriod          string
	ReportState           string
)

const (
	ReasonZeroDenominator RateUnavailableReason = "zero_denominator"
	ReasonOverflow        RateUnavailableReason = "overflow"
	HistoryActive         HistoryState          = "active"
	HistoryEmpty          HistoryState          = "empty"
	HistoryFutureOnly     HistoryState          = "future_only"
	PeriodThisMonth       ReportPeriod          = "this_month"
	PeriodLastMonth       ReportPeriod          = "last_month"
	PeriodLast3Months     ReportPeriod          = "last_3_months"
	PeriodLast6Months     ReportPeriod          = "last_6_months"
	PeriodLast12Months    ReportPeriod          = "last_12_months"
	PeriodYearToDate      ReportPeriod          = "year_to_date"
	PeriodLastYear        ReportPeriod          = "last_year"
	PeriodAllTime         ReportPeriod          = "all_time"
	PeriodCustom          ReportPeriod          = "custom"
	ReportActive          ReportState           = "active"
	ReportEmpty           ReportState           = "empty"
	ReportNoOverlap       ReportState           = "no_overlap"
)

var (
	ErrMonetaryOverflow               = errors.New("monetary aggregate exceeds safe integer limit")
	bigLimit, bigTenK, bigOne, bigTwo = big.NewInt(MaxSafeInt), big.NewInt(10_000), big.NewInt(1), big.NewInt(2)
)

type (
	TypeSums struct {
		Income, Expense, Refund, InvestmentContribution, InvestmentWithdrawal int64
		IncomeCount, ExpenseCount, RefundCount                                int64
	}
	PeriodMetrics struct {
		IncomeCents, GrossExpensesCents, RefundsCents, NetExpensesCents, SavingsCents, NetInvestmentsCents, NetCashFlowCents int64
		SavingsRateBps, NetExpensesRateBps                                                                                   *int64
		SavingsRateUnavailableReason, NetExpensesRateUnavailableReason                                                       RateUnavailableReason
	}
	PeriodAverages struct {
		IncomeCents, GrossExpensesCents, RefundsCents, NetExpensesCents, SavingsCents, NetInvestmentsCents, NetCashFlowCents *int64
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
		CompleteMonthCount int
		Averages           PeriodAverages
		Months             []MonthlyPoint
	}
	DashboardSummary struct {
		Today, Currency         string
		HistoryState            HistoryState
		MonthToDate, YearToDate PeriodSummary
		Monthly                 MonthlySeries
	}
	PeriodReportInput struct {
		Today, StartDate, EndDate string
		Period                    ReportPeriod
		CategoryID                string
	}
	ReportCategory struct {
		ID, Name, Group        string
		Archived               bool
		Count, TotalCents      int64
		AverageCents, ShareBps *int64
	}
	CategoryActivity struct {
		AmountCents, GrossExpensesCents, RefundsCents int64
		ExpenseCount, RefundCount                     int64
	}
	CategoryTrend struct {
		Total        CategoryActivity
		AverageCents *int64
		Months       []CategoryActivity
	}
	PeriodReport struct {
		Today, Currency, StartDate, EndDate string
		Period                              ReportPeriod
		State                               ReportState
		Totals                              PeriodMetrics
		Monthly                             MonthlySeries
		Categories                          []ReportCategory
		Category                            *CategoryTrend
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

var precedingMonths = map[ReportPeriod]int{
	PeriodLastMonth: 1, PeriodLast3Months: 3, PeriodLast6Months: 6, PeriodLast12Months: 12,
}

func ResolvePeriodRange(today string, period ReportPeriod, customStart, customEnd, earliest, latest string) (string, string, bool) {
	if earliest == "" || latest == "" {
		return "", "", false
	}
	horizon := max(today, latest)
	if period == PeriodAllTime {
		return earliest, horizon, true
	}
	t, err := time.Parse("2006-01-02", today)
	if err != nil {
		return "", "", false
	}
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	reqStart, reqEnd := "", ""
	if n, ok := precedingMonths[period]; ok {
		reqStart, reqEnd = first.AddDate(0, -n, 0).Format("2006-01-02"), first.AddDate(0, 0, -1).Format("2006-01-02")
	} else if period == PeriodThisMonth {
		reqStart, reqEnd = first.Format("2006-01-02"), first.AddDate(0, 1, -1).Format("2006-01-02")
	} else if period == PeriodYearToDate {
		reqStart, reqEnd = today[:4]+"-01-01", today
	} else if period == PeriodLastYear {
		y := t.Year() - 1
		reqStart, reqEnd = time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02"), time.Date(y, 12, 31, 0, 0, 0, 0, time.UTC).Format("2006-01-02")
	} else if period == PeriodCustom {
		reqStart, reqEnd = customStart, customEnd
	}
	if reqStart == "" || reqEnd == "" {
		return "", "", false
	}
	if start, end := max(reqStart, earliest), min(reqEnd, horizon); start <= end {
		return start, end, true
	}
	return "", "", false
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
	var cum int64
	var comp TypeSums
	completeCount := 0
	for cur := time.Date(startT.Year(), startT.Month(), 1, 0, 0, 0, 0, time.UTC); !cur.After(endT); cur = cur.AddDate(0, 1, 0) {
		ym := cur.Format("2006-01")
		raw := byMonth[ym]
		m, err := ComputeSummary(raw)
		if err = errors.Join(err, addSafe(&cum, m.SavingsCents)); err != nil {
			return MonthlySeries{}, err
		}
		complete := MonthComplete(cur.Year(), cur.Month(), effectiveStart, effectiveEnd, today)
		if complete {
			completeCount++
			if err := errors.Join(
				addSafe(&comp.Income, raw.Income), addSafe(&comp.Expense, raw.Expense),
				addSafe(&comp.Refund, raw.Refund), addSafe(&comp.InvestmentContribution, raw.InvestmentContribution),
				addSafe(&comp.InvestmentWithdrawal, raw.InvestmentWithdrawal),
			); err != nil {
				return MonthlySeries{}, err
			}
		}
		months = append(months, MonthlyPoint{ym, complete, m.IncomeCents, m.NetExpensesCents, m.SavingsCents, cum})
	}
	if completeCount == 0 {
		return MonthlySeries{Months: months}, nil
	}
	cm, err := ComputeSummary(comp)
	if err != nil {
		return MonthlySeries{}, err
	}
	var avg PeriodAverages
	avgVals := [7]int64{cm.IncomeCents, cm.GrossExpensesCents, cm.RefundsCents, cm.NetExpensesCents, cm.SavingsCents, cm.NetInvestmentsCents, cm.NetCashFlowCents}
	avgDsts := [7]**int64{&avg.IncomeCents, &avg.GrossExpensesCents, &avg.RefundsCents, &avg.NetExpensesCents, &avg.SavingsCents, &avg.NetInvestmentsCents, &avg.NetCashFlowCents}
	for i, val := range avgVals {
		v, e := ComputeMonthlyAverage(val, completeCount)
		if e != nil {
			return MonthlySeries{}, e
		}
		*avgDsts[i] = v
	}
	return MonthlySeries{completeCount, avg, months}, nil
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
	netExp := sums.netExpenses()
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
	expRate, expReason := ComputeRateBps(netExp, sums.Income)
	return PeriodMetrics{
		IncomeCents: sums.Income, GrossExpensesCents: sums.Expense, RefundsCents: sums.Refund,
		NetExpensesCents: netExp, SavingsCents: sav,
		SavingsRateBps: rate, SavingsRateUnavailableReason: reason,
		NetExpensesRateBps: expRate, NetExpensesRateUnavailableReason: expReason,
		NetInvestmentsCents: netInv, NetCashFlowCents: cash,
	}, nil
}

func (s TypeSums) netExpenses() int64 { return s.Expense - s.Refund }

func (s TypeSums) categoryAmount() int64 { return s.Income + s.netExpenses() }

func addTypeSum(dst *TypeSums, row sqlcdb.SumByMonthAndTypeRow) error {
	cents := row.TotalCents
	switch transactions.TransactionType(row.TransactionType) {
	case transactions.TypeIncome:
		dst.IncomeCount += row.TransactionCount
		return addSafe(&dst.Income, cents)
	case transactions.TypeExpense:
		dst.ExpenseCount += row.TransactionCount
		return addSafe(&dst.Expense, cents)
	case transactions.TypeRefund:
		dst.RefundCount += row.TransactionCount
		return addSafe(&dst.Refund, cents)
	case transactions.TypeInvestmentContribution:
		return addSafe(&dst.InvestmentContribution, cents)
	case transactions.TypeInvestmentWithdrawal:
		return addSafe(&dst.InvestmentWithdrawal, cents)
	default:
		return errors.New("unknown transaction type")
	}
}

func aggregateMonthRows(rows []sqlcdb.SumByMonthAndTypeRow) (map[string]TypeSums, TypeSums, error) {
	byMonth := make(map[string]TypeSums, len(rows))
	var total TypeSums
	for _, r := range rows {
		ms := byMonth[r.Month]
		if err := errors.Join(addTypeSum(&ms, r), addTypeSum(&total, r)); err != nil {
			return nil, TypeSums{}, err
		}
		byMonth[r.Month] = ms
	}
	return byMonth, total, nil
}

func validDateField(field, value string, errs *[]transactions.FieldError) bool {
	code := "required"
	if value != "" {
		code = transactions.ValidateCalendarDate(value)
	}
	if code != "" {
		*errs = append(*errs, transactions.FieldError{Field: field, Code: code})
	}
	return code == ""
}

type snapshot struct {
	bounds       sqlcdb.GetActiveDateBoundsRow
	active       bool
	byMonth      map[string]TypeSums
	total        TypeSums
	categories   []ReportCategory
	categoryRows map[string][]sqlcdb.SumByMonthAndTypeRow
}

func (s *Service) readSnapshot(ctx context.Context, op string, includeCategories bool, rangeFor func(sqlcdb.GetActiveDateBoundsRow) (string, string, bool)) (data snapshot, err error) {
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	defer func() {
		sqlErr := err
		if errors.Is(err, ErrMonetaryOverflow) {
			sqlErr = nil
		}
		s.metrics.ObserveSQLOperation(op, start, sqlErr)
	}()
	tx, err := s.reader.BeginTx(qCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)
	if data.bounds, err = q.GetActiveDateBounds(qCtx); err != nil {
		return
	}
	var byCategory int64
	if includeCategories {
		byCategory = 1
		cats, e := q.ListReportCategories(qCtx)
		if e != nil {
			return data, e
		}
		for _, c := range cats {
			data.categories = append(data.categories, ReportCategory{ID: c.ID, Name: c.Name, Group: c.CategoryGroup, Archived: c.ArchivedAt.Valid})
		}
	}
	qStart, qEnd, active := rangeFor(data.bounds)
	if !active {
		return
	}
	data.active = true
	rows, err := q.SumByMonthAndType(qCtx, byCategory, qStart, qEnd)
	if err != nil {
		return
	}
	data.byMonth, data.total, err = aggregateMonthRows(rows)
	if err == nil && includeCategories {
		data.categoryRows = make(map[string][]sqlcdb.SumByMonthAndTypeRow)
		for _, row := range rows {
			data.categoryRows[row.CategoryKey] = append(data.categoryRows[row.CategoryKey], row)
		}
	}
	return
}

func (s *Service) DashboardSummary(ctx context.Context, today string) (DashboardSummary, error) {
	var errs []transactions.FieldError
	if !validDateField("today", today, &errs) {
		return DashboardSummary{}, &transactions.ValidationError{Errors: errs}
	}
	monthStart, yearStart := today[:7]+"-01", today[:4]+"-01-01"
	data, err := s.readSnapshot(ctx, "get_dashboard_summary", false, func(b sqlcdb.GetActiveDateBoundsRow) (string, string, bool) {
		if b.EarliestDate == "" || b.EarliestDate > today {
			return "", "", false
		}
		return yearStart, today, true
	})
	if err != nil {
		return DashboardSummary{}, err
	}
	earliest := data.bounds.EarliestDate
	if !data.active {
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
	ytdStart := max(yearStart, earliest)
	mtd, mErr := ComputeSummary(data.byMonth[today[:7]])
	ytd, yErr := ComputeSummary(data.total)
	monthly, moErr := ComputeMonthlySeries(ytdStart, today, today, data.byMonth)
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

func validateReportInput(in PeriodReportInput) error {
	if in.Period != PeriodCustom && (in.StartDate != "" || in.EndDate != "") {
		return transactions.ErrInvalidRequest
	}
	var errs []transactions.FieldError
	validDateField("today", in.Today, &errs)
	if _, ok := validate.ParseUUIDv4(in.CategoryID, false); in.CategoryID != "" && !ok {
		errs = append(errs, transactions.FieldError{Field: "category_id", Code: "invalid_category"})
	}
	if in.Period == "" {
		errs = append(errs, transactions.FieldError{Field: "period", Code: "required"})
	} else if _, ok := precedingMonths[in.Period]; !ok && in.Period != PeriodThisMonth && in.Period != PeriodYearToDate && in.Period != PeriodLastYear && in.Period != PeriodAllTime && in.Period != PeriodCustom {
		errs = append(errs, transactions.FieldError{Field: "period", Code: "invalid_period"})
	}
	if in.Period == PeriodCustom {
		sOK, eOK := validDateField("start_date", in.StartDate, &errs), validDateField("end_date", in.EndDate, &errs)
		if sOK && eOK && in.StartDate > in.EndDate {
			errs = append(errs, transactions.FieldError{Field: "end_date", Code: "invalid_range"})
		}
	}
	if len(errs) > 0 {
		return &transactions.ValidationError{Errors: errs}
	}
	return nil
}

func (s *Service) PeriodReport(ctx context.Context, in PeriodReportInput) (PeriodReport, error) {
	if err := validateReportInput(in); err != nil {
		return PeriodReport{}, err
	}
	var effStart, effEnd string
	data, err := s.readSnapshot(ctx, "get_period_report", true, func(b sqlcdb.GetActiveDateBoundsRow) (string, string, bool) {
		var ok bool
		effStart, effEnd, ok = ResolvePeriodRange(in.Today, in.Period, in.StartDate, in.EndDate, b.EarliestDate, b.LatestDate)
		return effStart, effEnd, ok
	})
	if err != nil {
		return PeriodReport{}, err
	}
	out := PeriodReport{Today: in.Today, Currency: "EUR", Period: in.Period, State: ReportEmpty, Totals: PeriodMetrics{SavingsRateUnavailableReason: ReasonZeroDenominator, NetExpensesRateUnavailableReason: ReasonZeroDenominator}, Monthly: MonthlySeries{Months: []MonthlyPoint{}}}
	out.Categories = data.categories
	if !data.active {
		if data.bounds.EarliestDate != "" {
			out.State = ReportNoOverlap
		}
		return out, nil
	}
	totals, tErr := ComputeSummary(data.total)
	monthly, mErr := ComputeMonthlySeries(effStart, effEnd, in.Today, data.byMonth)
	if err := errors.Join(tErr, mErr); err != nil {
		return PeriodReport{}, err
	}
	out.State, out.StartDate, out.EndDate, out.Totals, out.Monthly = ReportActive, effStart, effEnd, totals, monthly
	err = out.categoryResults(data.categoryRows, in.CategoryID)
	return out, err
}

func (r *PeriodReport) categoryResults(rows map[string][]sqlcdb.SumByMonthAndTypeRow, selected string) error {
	complete := make(map[string]bool, r.Monthly.CompleteMonthCount)
	for _, m := range r.Monthly.Months {
		complete[m.Month] = m.Complete
	}
	positive := make(map[string]int64)
	for i := range r.Categories {
		c := &r.Categories[i]
		byMonth, total, err := aggregateMonthRows(rows[c.ID])
		if err != nil {
			return err
		}
		c.Count = total.IncomeCount + total.ExpenseCount + total.RefundCount
		c.TotalCents = total.categoryAmount()
		positive[c.Group] += max(c.TotalCents, 0)
		var subtotal int64
		for month, sums := range byMonth {
			if complete[month] {
				if err := addSafe(&subtotal, sums.categoryAmount()); err != nil {
					return err
				}
			}
		}
		c.AverageCents, err = ComputeMonthlyAverage(subtotal, r.Monthly.CompleteMonthCount)
		if err != nil {
			return err
		}
		if c.ID == selected {
			r.Category = categoryTrend(byMonth, total, r.Monthly.Months, c.AverageCents)
		}
	}
	for i, c := range r.Categories {
		if c.TotalCents >= 0 {
			r.Categories[i].ShareBps, _ = ComputeRateBps(c.TotalCents, positive[c.Group])
		}
	}
	return nil
}

func categoryTrend(byMonth map[string]TypeSums, total TypeSums, months []MonthlyPoint, average *int64) *CategoryTrend {
	activity := func(s TypeSums) CategoryActivity {
		return CategoryActivity{AmountCents: s.categoryAmount(), GrossExpensesCents: s.Expense,
			RefundsCents: s.Refund, ExpenseCount: s.ExpenseCount, RefundCount: s.RefundCount}
	}
	out := &CategoryTrend{Total: activity(total), AverageCents: average, Months: make([]CategoryActivity, len(months))}
	for i, month := range months {
		out.Months[i] = activity(byMonth[month.Month])
	}
	return out
}
