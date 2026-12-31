package httpapi

import (
	"net/http"
	"net/url"

	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
	"github.com/nreymundo/moneyrows/internal/reports"
)

func toGeneratedPeriod(p reports.PeriodSummary) generated.DashboardPeriodSummary {
	return generated.DashboardPeriodSummary{
		StartDate: p.StartDate, EndDate: p.EndDate, IncomeCents: p.IncomeCents,
		NetExpensesCents: p.NetExpensesCents, SavingsCents: p.SavingsCents, SavingsRateBps: p.SavingsRateBps,
		SavingsRateUnavailableReason: optReason(p.SavingsRateUnavailableReason),
		NetInvestmentsCents:          p.NetInvestmentsCents, NetCashFlowCents: p.NetCashFlowCents,
	}
}

func toGeneratedMonthly(m reports.MonthlySeries) generated.DashboardMonthlySeries {
	months := make([]generated.DashboardMonth, len(m.Months))
	for i, pt := range m.Months {
		months[i] = generated.DashboardMonth{
			Month: pt.Month, Complete: pt.Complete, IncomeCents: pt.IncomeCents,
			NetExpensesCents: pt.NetExpensesCents, SavingsCents: pt.SavingsCents,
			CumulativeSavingsCents: pt.CumulativeSavingsCents,
		}
	}
	return generated.DashboardMonthlySeries{
		CompleteMonthCount: m.CompleteMonthCount, AverageIncomeCents: m.Averages.IncomeCents,
		AverageNetExpensesCents: m.Averages.NetExpensesCents, Months: months,
	}
}

func optReason(r reports.RateUnavailableReason) *generated.RateUnavailableReason {
	if r == "" {
		return nil
	}
	v := generated.RateUnavailableReason(r)
	return &v
}

func (h *Handler) parseReportQuery(r *http.Request, fields map[string]*string) error {
	if _, err := h.auth.Session(r); err != nil {
		return err
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return errInvalidRequest
	}
	for key, vals := range query {
		dst := fields[key]
		if dst == nil || len(vals) != 1 || vals[0] == "" {
			return errInvalidRequest
		}
		*dst = vals[0]
	}
	return nil
}

func toGeneratedActivity(a reports.CategoryActivity) generated.CategoryActivity {
	return generated.CategoryActivity{
		AmountCents: a.AmountCents, GrossExpensesCents: a.GrossExpensesCents, RefundsCents: a.RefundsCents,
		ExpenseCount: a.ExpenseCount, RefundCount: a.RefundCount,
	}
}

func (h *Handler) GetReport(w http.ResponseWriter, r *http.Request) {
	in, period := reports.PeriodReportInput{}, ""
	if err := h.parseReportQuery(r, map[string]*string{"today": &in.Today, "period": &period, "start_date": &in.StartDate, "end_date": &in.EndDate, "category_id": &in.CategoryID}); err != nil {
		writeProblem(w, err)
		return
	}
	in.Period = reports.ReportPeriod(period)
	rep, err := h.reports.PeriodReport(r.Context(), in)
	if err != nil {
		writeProblem(w, err)
		return
	}
	var startPtr, endPtr *string
	if rep.StartDate != "" {
		startPtr, endPtr = &rep.StartDate, &rep.EndDate
	}
	a, t := rep.Monthly.Averages, rep.Totals
	categories := make([]generated.ReportCategory, len(rep.Categories))
	for i, c := range rep.Categories {
		categories[i] = generated.ReportCategory{
			Id: c.ID, Name: c.Name, Group: generated.ReportCategoryGroup(c.Group), Archived: c.Archived,
			TotalCents: c.TotalCents, AverageCents: c.AverageCents, ShareBps: c.ShareBps, Count: c.Count,
		}
	}
	var category *generated.CategoryTrend
	if c := rep.Category; c != nil {
		months := make([]generated.CategoryActivity, len(c.Months))
		for i, m := range c.Months {
			months[i] = toGeneratedActivity(m)
		}
		category = &generated.CategoryTrend{AverageCents: c.AverageCents, Months: months, Total: toGeneratedActivity(c.Total)}
	}
	writeJSON(w, http.StatusOK, generated.PeriodReport{
		Categories: categories, Category: category,
		Today: rep.Today, Currency: generated.PeriodReportCurrency(rep.Currency), Period: generated.ReportPeriod(rep.Period),
		State: generated.ReportState(rep.State), StartDate: startPtr, EndDate: endPtr,
		Totals: generated.ReportTotals{
			IncomeCents: t.IncomeCents, GrossExpensesCents: t.GrossExpensesCents, RefundsCents: t.RefundsCents, NetExpensesCents: t.NetExpensesCents,
			SavingsCents: t.SavingsCents, NetInvestmentsCents: t.NetInvestmentsCents, NetCashFlowCents: t.NetCashFlowCents,
			SavingsRateBps: t.SavingsRateBps, SavingsRateUnavailableReason: optReason(t.SavingsRateUnavailableReason),
			NetExpensesRateBps: t.NetExpensesRateBps, NetExpensesRateUnavailableReason: optReason(t.NetExpensesRateUnavailableReason),
		},
		Averages: generated.ReportAverages{
			CompleteMonthCount: rep.Monthly.CompleteMonthCount, IncomeCents: a.IncomeCents, GrossExpensesCents: a.GrossExpensesCents,
			RefundsCents: a.RefundsCents, NetExpensesCents: a.NetExpensesCents, SavingsCents: a.SavingsCents,
			NetInvestmentsCents: a.NetInvestmentsCents, NetCashFlowCents: a.NetCashFlowCents,
		},
		Months: toGeneratedMonthly(rep.Monthly).Months,
	})
}

func (h *Handler) GetDashboard(w http.ResponseWriter, r *http.Request) {
	var today string
	if err := h.parseReportQuery(r, map[string]*string{"today": &today}); err != nil {
		writeProblem(w, err)
		return
	}
	summary, err := h.reports.DashboardSummary(r.Context(), today)
	if err != nil {
		writeProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, generated.DashboardSummary{
		Today: summary.Today, Currency: generated.DashboardSummaryCurrency(summary.Currency),
		HistoryState: generated.DashboardHistoryState(summary.HistoryState),
		MonthToDate:  toGeneratedPeriod(summary.MonthToDate), YearToDate: toGeneratedPeriod(summary.YearToDate),
		Monthly: toGeneratedMonthly(summary.Monthly),
	})
}
