package importer

import (
	"context"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

type Reconciliation struct {
	Matched             bool
	Complete            bool
	Excluded            int
	Active, Trashed     int64
	DifferentRows       []int
	Original            map[string]CountAmount
	Expected, Persisted Breakdown
	AllTime             Period
	Months              map[string]Period
}

type Totals struct {
	IncomeCents, GrossExpensesCents, RefundsCents, NetExpensesCents int64
	SavingsCents, NetInvestmentsCents, NetCashFlowCents             int64
}

type Period struct {
	Matched                                                   bool
	AdjustedIncomeCents, AdjustedExpensesCents                int64
	ContributionsCents, ReimbursementsCents, WithdrawalsCents int64
	Expected, Reported                                        Totals
}

func (p *Period) add(sourceType string, tx transactions.HistoricalTransaction) {
	switch tx.Type {
	case transactions.TypeInvestmentContribution:
		p.ContributionsCents += tx.AmountCents
	case transactions.TypeInvestmentWithdrawal:
		p.WithdrawalsCents += tx.AmountCents
	case transactions.TypeRefund:
		p.ReimbursementsCents += tx.AmountCents
	}
	if strings.EqualFold(strings.TrimSpace(sourceType), "expense") {
		p.AdjustedExpensesCents += tx.AmountCents
	} else {
		p.AdjustedIncomeCents += tx.AmountCents
	}
}

func (p *Period) compare(m reports.PeriodMetrics) bool {
	cash := p.AdjustedIncomeCents - p.AdjustedExpensesCents
	gross := p.AdjustedExpensesCents - p.ContributionsCents
	p.Expected = Totals{
		IncomeCents:        p.AdjustedIncomeCents - p.ReimbursementsCents - p.WithdrawalsCents,
		GrossExpensesCents: gross, RefundsCents: p.ReimbursementsCents, NetExpensesCents: gross - p.ReimbursementsCents,
		SavingsCents:        cash + p.ContributionsCents - p.WithdrawalsCents,
		NetInvestmentsCents: p.ContributionsCents - p.WithdrawalsCents, NetCashFlowCents: cash,
	}
	p.Reported = Totals{m.IncomeCents, m.GrossExpensesCents, m.RefundsCents, m.NetExpensesCents,
		m.SavingsCents, m.NetInvestmentsCents, m.NetCashFlowCents}
	p.Matched = p.Expected == p.Reported
	return p.Matched
}

type CountAmount struct {
	Count          int
	AmountCents    int64
	UnknownAmounts int `json:",omitzero"`
}

func (v CountAmount) add(cents int64) CountAmount {
	v.Count++
	v.AmountCents += cents
	return v
}

type Breakdown struct {
	Count                int
	First, Last          string
	BySource, ByCategory map[string]CountAmount
	ByType               map[transactions.TransactionType]CountAmount
}

func (b *Breakdown) add(source string, tx transactions.HistoricalTransaction) {
	if b.Count == 0 {
		b.First = tx.Date
		b.BySource = make(map[string]CountAmount)
		b.ByCategory = make(map[string]CountAmount)
		b.ByType = make(map[transactions.TransactionType]CountAmount)
	}
	b.Count++
	b.First, b.Last = min(b.First, tx.Date), max(b.Last, tx.Date)
	category := string(tx.Group) + "/" + tx.Category
	b.BySource[source] = b.BySource[source].add(tx.AmountCents)
	b.ByCategory[category] = b.ByCategory[category].add(tx.AmountCents)
	b.ByType[tx.Type] = b.ByType[tx.Type].add(tx.AmountCents)
}

func expectation(s Source, d Decision, f Format, zone *time.Location) (transactions.HistoricalTransaction, bool) {
	date, dateErr := time.Parse(f.Date, s.Date)
	stamp, stampErr := time.ParseInLocation(f.Timestamp, s.Timestamp, zone)
	if stampErr != nil && d.Correction != nil {
		stamp, stampErr = time.Parse(time.RFC3339, s.Timestamp)
	}
	whole, decimal, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(s.Amount), ",", "."), ".")
	amount, amountErr := strconv.ParseInt(whole+(decimal + "00")[:2], 10, 64)
	name, key, _ := transactions.NormalizeName(s.Category)
	party, _, _ := transactions.NormalizeName(s.Counterparty)
	tx := transactions.HistoricalTransaction{
		CreatedAt: stamp.UTC().Format(time.RFC3339), Date: date.Format(time.DateOnly), Notes: s.Notes,
		Currency: "EUR", AmountCents: amount, Category: name, Counterparty: party,
		Type: transactions.TransactionType(strings.ToLower(strings.TrimSpace(s.Type))),
	}
	switch tx.Type {
	case transactions.TypeExpense:
		tx.Group = transactions.GroupExpense
		if key == "investments" {
			tx.Type, tx.Group, tx.Category = transactions.TypeInvestmentContribution, transactions.GroupInvestment, "Investments"
		}
	case transactions.TypeIncome:
		tx.Group = transactions.GroupIncome
		switch key {
		case "expense reimbursement":
			tx.Type, tx.Group, tx.Category = transactions.TypeRefund, transactions.GroupExpense, "Unclassified reimbursement"
		case "investments", "equity compensation":
			switch d.Proceeds {
			case "personal":
				tx.Type, tx.Group, tx.Category = transactions.TypeInvestmentWithdrawal, transactions.GroupInvestment, "Investments"
			case "employer":
				tx.Category = "Equity compensation"
			default:
				return tx, false
			}
		}
	default:
		return tx, false
	}
	return tx, dateErr == nil && stampErr == nil && amountErr == nil
}

func (r *Report) reconcile(ctx context.Context, service *transactions.Service, reporting *reports.Service) {
	c := r.Reconciliation
	zone, err := time.LoadLocation(r.Format.Zone)
	if err != nil {
		return
	}
	active, err := service.ListTransactions(ctx, transactions.ListTransactionsInput{PageSize: 1})
	if err != nil {
		return
	}
	trash, err := service.ListTransactions(ctx, transactions.ListTransactionsInput{Trash: true, PageSize: 1})
	if err != nil {
		return
	}
	c.Active, c.Trashed = active.TotalCount, trash.TotalCount
	c.Months = make(map[string]Period)
	c.Original = make(map[string]CountAmount)
	seen := make(map[string]bool)
	type reference struct{ name, id string }
	first := make(map[string]reference)
	resolve := func(group, name, id string) reference {
		_, key, _ := transactions.NormalizeName(name)
		key = group + "/" + key
		if _, ok := first[key]; !ok {
			first[key] = reference{name, id}
		}
		return first[key]
	}
	for i := range r.Rows {
		row := &r.Rows[i]
		source := strings.ToLower(strings.TrimSpace(row.Original.Type)) + "/" + row.Original.Category
		cents, known := row.originalAmount()
		original := c.Original[source].add(cents)
		if !known {
			original.UnknownAmounts++
		}
		if original.AmountCents > reports.MaxSafeInt || original.AmountCents < -reports.MaxSafeInt {
			return
		}
		c.Original[source] = original
		if row.Decision.Action == "exclude" {
			c.Excluded++
			continue
		}
		s := row.Original
		if row.Decision.Correction != nil {
			s = *row.Decision.Correction
		}
		want, ok := expectation(s, row.Decision, r.Format, zone)
		reviewed := want == row.Expected.HistoricalTransaction
		p, err := service.GetTransaction(ctx, row.Persisted.ID)
		if err != nil {
			c.DifferentRows = append(c.DifferentRows, row.Number)
			return
		}
		row.Persisted = &p
		category := resolve(string(want.Group), want.Category, p.CategoryID)
		party := resolve("counterparty", want.Counterparty, p.CounterpartyID)
		want.Category, want.Counterparty = category.name, party.name
		got := transactions.HistoricalTransaction{
			CreatedAt: p.CreatedAt.UTC().Format(time.RFC3339Nano), Date: p.TransactionDate, Notes: p.Notes,
			Currency: p.Currency, AmountCents: p.AmountCents, Category: p.CategoryName, Counterparty: p.CounterpartyName,
			Type: p.Type, Group: p.CategoryGroup,
		}
		if !ok || !reviewed || got != want || seen[p.ID] || p.CategoryArchived || !p.UpdatedAt.Equal(p.CreatedAt) ||
			p.CategoryID != category.id || p.CounterpartyID != party.id || p.ETag != transactions.FormatRevisionETag(1) {
			c.DifferentRows = append(c.DifferentRows, row.Number)
		}
		seen[p.ID] = true
		c.Expected.add(source, want)
		c.Persisted.add(source, got)
		c.AllTime.add(s.Type, want)
		if c.AllTime.AdjustedIncomeCents > reports.MaxSafeInt || c.AllTime.AdjustedExpensesCents > reports.MaxSafeInt {
			return
		}
		month := want.Date[:7]
		period := c.Months[month]
		period.add(s.Type, want)
		c.Months[month] = period
	}
	actual, err := reporting.PeriodReport(ctx, reports.PeriodReportInput{Period: reports.PeriodAllTime, Today: "1900-01-01"})
	if err != nil {
		return
	}
	balanced := c.AllTime.compare(actual.Totals)
	for _, point := range actual.Monthly.Months {
		period := c.Months[point.Month]
		if !period.compare(point.PeriodMetrics) {
			balanced = false
		}
		c.Months[point.Month] = period
	}
	c.Complete = true
	c.Matched = balanced && len(c.Months) == len(actual.Monthly.Months) &&
		actual.StartDate == c.Expected.First && actual.EndDate == c.Expected.Last &&
		len(c.DifferentRows) == 0 && c.Trashed == 0 && c.Active == int64(len(r.Rows)-c.Excluded) &&
		reflect.DeepEqual(c.Expected, c.Persisted)
}
