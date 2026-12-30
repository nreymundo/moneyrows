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
	})
}
