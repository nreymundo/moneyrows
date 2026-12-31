package importer

import (
	"slices"
	"strings"

	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

type Decision struct {
	Action, Reason, Proceeds, Evidence string
	Correction                         *Source
}

type Impact struct {
	IncomeCents, NetExpensesCents, SavingsCents, NetInvestmentsCents, NetCashFlowCents int64
}

func (row *Row) resolve(ordinary []string) {
	original, findings := row.source, row.Findings
	row.Expected = original
	if issue := classify(&row.Expected, Decision{}, ordinary); issue != "" {
		row.Findings = append(slices.Clone(findings), issue)
	}
	d := row.Decision
	correctionIssues := row.Issues
	row.Issues = row.Findings
	if d != (Decision{}) {
		if strings.TrimSpace(d.Reason) == "" {
			row.Issues = append(row.Issues, "decision requires reason")
			return
		}
		switch d.Action {
		case "exclude":
			if d.Correction != nil || d.Proceeds != "" || d.Evidence != "" {
				row.Issues = append(row.Issues, "conflicting exclusion")
				return
			}
			row.Expected, row.Issues = Transaction{}, nil
		case "keep":
			row.Expected, row.Issues = original, findings
			if row.corrected != nil {
				row.Expected, row.Issues = *row.corrected, correctionIssues
				if original.isSale() && !row.Expected.isSale() {
					row.Issues = append(row.Issues, "cannot bypass investment verification")
				}
			}
			if issue := classify(&row.Expected, d, ordinary); issue != "" {
				row.Issues = append(row.Issues, issue)
			}
		default:
			row.Issues = append(row.Issues, "choose keep or exclude")
		}
	}
}

func (tx Transaction) isSale() bool {
	return tx.Type == transactions.TypeIncome && (tx.categoryKey == "investments" || tx.categoryKey == "equity compensation")
}

func classify(tx *Transaction, d Decision, ordinary []string) string {
	if !tx.isSale() && (d.Proceeds != "" || d.Evidence != "") {
		return "unexpected proceeds decision"
	}
	switch tx.categoryKey {
	case "investments", "equity compensation":
		switch {
		case tx.Type == transactions.TypeExpense && tx.categoryKey == "investments":
			tx.Type, tx.Category = transactions.TypeInvestmentContribution, "Investments"
		case !tx.isSale():
			return "unclear investment classification"
		case strings.TrimSpace(d.Evidence) == "":
			return "verify investment proceeds with evidence"
		case d.Proceeds == "employer":
			tx.Category = "Equity compensation"
		case d.Proceeds == "personal":
			tx.Type, tx.Category = transactions.TypeInvestmentWithdrawal, "Investments"
		default:
			return "classify investment proceeds"
		}
	case "expense reimbursement":
		if tx.Type == transactions.TypeIncome {
			tx.Type, tx.Category = transactions.TypeRefund, "Unclassified reimbursement"
		} else {
			return "unclear reimbursement"
		}
	case "transfer", "transfers", "loan", "loans", "debt", "debts", "dividend", "dividends", "interest", "reimbursement", "reimbursements":
		return "unclear classification"
	default:
		if d.Action != "keep" && !slices.Contains(ordinary, string(tx.Type)+"/"+tx.Category) {
			return "unverified source assignment"
		}
	}
	tx.Group, _ = transactions.EligibleGroup(tx.Type)
	return ""
}

func (row *Row) originalAmount() (int64, bool) {
	raw, negative := strings.CutPrefix(strings.TrimSpace(row.Original.Amount), "-")
	cents, ok := exactCents(raw)
	if !ok || cents > reports.MaxSafeInt {
		return 0, false
	}
	if negative {
		cents = -cents
	}
	return cents, true
}

func (row *Row) impact() *Impact {
	amount, ok := row.originalAmount()
	if !ok {
		return nil
	}
	var delta reports.TypeSums
	switch row.source.Type {
	case transactions.TypeIncome:
		delta.Income = -amount
	case transactions.TypeExpense:
		delta.Expense = -amount
	default:
		return nil
	}
	after := row.Expected
	switch after.Type {
	case transactions.TypeIncome:
		delta.Income += after.AmountCents
	case transactions.TypeExpense:
		delta.Expense += after.AmountCents
	case transactions.TypeRefund:
		delta.Refund = after.AmountCents
	case transactions.TypeInvestmentContribution:
		delta.InvestmentContribution = after.AmountCents
	case transactions.TypeInvestmentWithdrawal:
		delta.InvestmentWithdrawal = after.AmountCents
	}
	m, err := reports.ComputeSummary(delta)
	if err != nil {
		return nil
	}
	return &Impact{m.IncomeCents, m.NetExpensesCents, m.SavingsCents, m.NetInvestmentsCents, m.NetCashFlowCents}
}
