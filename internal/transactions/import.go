package transactions

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	sqlcdb "github.com/nreymundo/moneyrows/internal/transactions/internal/db"
)

var ErrNonemptyDestination = errors.New("import requires an empty financial dataset")

type HistoricalTransaction struct {
	CreatedAt, Date, Counterparty, Category, Notes, Currency string
	AmountCents                                              int64
	Type                                                     TransactionType
	Group                                                    CategoryGroup
}

func (s *Service) ImportBatch(ctx context.Context, rows []HistoricalTransaction) ([]Transaction, error) {
	type categoryKey struct {
		group CategoryGroup
		name  string
	}
	type entry struct {
		tx        normalizedTransaction
		createdAt int64
	}
	categories := make(map[categoryKey]Category)
	entries := make([]entry, len(rows))
	for i, row := range rows {
		created, err := time.Parse(time.RFC3339, row.CreatedAt)
		display, normalized, code := NormalizeName(row.Category)
		if err != nil || created.UTC().Format(time.RFC3339) != row.CreatedAt || code != "" {
			return nil, ErrInvalidRequest
		}
		key := categoryKey{row.Group, normalized}
		cat, ok := categories[key]
		if !ok {
			id, err := uuid.NewRandom()
			if err != nil {
				return nil, err
			}
			cat = Category{ID: id.String(), Name: display, Group: row.Group}
			categories[key] = cat
		}
		norm, err := validateTransactionInput(CreateTransactionInput{
			TransactionDate: row.Date, Currency: row.Currency, AmountCents: &row.AmountCents,
			Type: row.Type, CategoryID: cat.ID, CounterpartyName: &row.Counterparty, Notes: &row.Notes,
		}, false)
		if err != nil {
			return nil, err
		}
		if norm.group != cat.Group {
			return nil, ErrInvalidRequest
		}
		entries[i] = entry{norm, created.UnixMilli()}
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)
	populated, err := q.HasFinancialData(ctx)
	if err != nil {
		return nil, err
	}
	if populated != 0 {
		return nil, ErrNonemptyDestination
	}
	for key, cat := range categories {
		if err := q.CreateCategory(ctx, cat.ID, string(cat.Group), cat.Name, key.name, s.now().UnixMilli()); err != nil {
			return nil, err
		}
	}
	saved := make([]Transaction, len(entries))
	for i, e := range entries {
		id, err := insertTransaction(ctx, q, e.tx, e.createdAt)
		if err != nil {
			return nil, err
		}
		row, err := q.GetActiveTransactionByID(ctx, id)
		if err != nil {
			return nil, err
		}
		saved[i] = toTransaction(row)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return saved, nil
}
