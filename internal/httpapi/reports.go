package httpapi

import (
	"net/http"
	"net/url"

	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
	"github.com/nreymundo/moneyrows/internal/reports"
)

func toGeneratedPeriod(p reports.PeriodSummary) generated.DashboardPeriodSummary {
	out := generated.DashboardPeriodSummary{
		StartDate: p.StartDate, EndDate: p.EndDate, IncomeCents: p.IncomeCents,
		NetExpensesCents: p.NetExpensesCents, SavingsCents: p.SavingsCents, SavingsRateBps: p.SavingsRateBps,
		NetInvestmentsCents: p.NetInvestmentsCents, NetCashFlowCents: p.NetCashFlowCents,
	}
	if p.SavingsRateUnavailableReason != "" {
		r := generated.RateUnavailableReason(p.SavingsRateUnavailableReason)
		out.SavingsRateUnavailableReason = &r
	}
	return out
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
		CompleteMonthCount: m.CompleteMonthCount, AverageIncomeCents: m.AverageIncomeCents,
		AverageNetExpensesCents: m.AverageNetExpensesCents, Months: months,
	}
}

func (h *Handler) GetDashboard(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.Session(r); err != nil {
		writeProblem(w, err)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeProblem(w, errInvalidRequest)
		return
	}
	var today string
	for key, vals := range query {
		if key != "today" || len(vals) != 1 || vals[0] == "" {
			writeProblem(w, errInvalidRequest)
			return
		}
		today = vals[0]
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
