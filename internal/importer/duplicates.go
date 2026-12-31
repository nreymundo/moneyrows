package importer

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/nreymundo/moneyrows/internal/transactions"
)

type Duplicate struct {
	Corrected   bool
	Rows        []int
	Differences []string
}

type candidate struct {
	date         string
	kind         transactions.TransactionType
	amount       int64
	counterparty string
}

func (row *Row) values(corrected bool) (Transaction, Source) {
	if corrected && row.corrected != nil {
		return *row.corrected, *row.Decision.Correction
	}
	return row.source, row.Original
}

func groupKey(keys []string) string {
	slices.Sort(keys)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(keys, ","))))
}

func (r *Report) duplicates(corrected bool) {
	groups := make(map[candidate][]int)
	changes := make(map[string][]string)
	keys := make([]string, len(r.Rows))
	for i, row := range r.Rows {
		tx, values := row.values(corrected)
		keys[i] = row.Key
		if values != row.Original {
			keys[i] += fingerprint(values)
			if row.DuplicateGroup != "" {
				changes[row.DuplicateGroup] = append(changes[row.DuplicateGroup], keys[i])
			}
		}
		if tx.Date != "" && tx.AmountCents != 0 && tx.counterpartyKey != "" && (tx.Type == transactions.TypeExpense || tx.Type == transactions.TypeIncome) {
			k := candidate{tx.Date, tx.Type, tx.AmountCents, tx.counterpartyKey}
			groups[k] = append(groups[k], i)
		}
	}
	for _, indexes := range groups {
		if len(indexes) < 2 {
			continue
		}
		group := Duplicate{Corrected: corrected}
		var members []string
		_, first := r.Rows[indexes[0]].values(corrected)
		changed := false
		var timestamp, category, notes bool
		for _, i := range indexes {
			row := r.Rows[i]
			group.Rows = append(group.Rows, row.Number)
			_, values := row.values(corrected)
			changed = changed || keys[i] != row.Key
			members = append(members, keys[i])
			timestamp = timestamp || values.Timestamp != first.Timestamp
			category = category || values.Category != first.Category
			notes = notes || values.Notes != first.Notes
		}
		if corrected && !changed {
			continue
		}
		if timestamp {
			group.Differences = append(group.Differences, "Timestamp")
		}
		if category {
			group.Differences = append(group.Differences, "Category")
		}
		if notes {
			group.Differences = append(group.Differences, "Notes")
		}
		key := groupKey(members)
		for _, i := range indexes {
			row := &r.Rows[i]
			if !corrected {
				row.DuplicateGroup = key
			} else {
				row.CorrectedGroup = key
			}
		}
		r.Duplicates = append(r.Duplicates, group)
	}
	contexts := make(map[string]string)
	for original, keys := range changes {
		contexts[original] = ":" + groupKey(keys)
	}
	for i := range r.Rows {
		row := &r.Rows[i]
		row.CorrectedGroup += contexts[row.DuplicateGroup]
	}
	slices.SortFunc(r.Duplicates, func(a, b Duplicate) int { return a.Rows[0] - b.Rows[0] })
}
