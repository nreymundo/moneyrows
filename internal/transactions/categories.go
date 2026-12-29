package transactions

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nreymundo/moneyrows/internal/diagnostics"
	sqlcdb "github.com/nreymundo/moneyrows/internal/transactions/internal/db"
)

const (
	maxCategoryNameRunes = 200
	dbTimeout            = 5 * time.Second
)

type (
	CategoryGroup   string
	TransactionType string
	Category        struct {
		ID    string
		Name  string
		Group CategoryGroup
	}
	FieldError      struct{ Field, Code string }
	ValidationError struct{ Errors []FieldError }
)

const (
	GroupIncome                CategoryGroup   = "income"
	GroupExpense               CategoryGroup   = "expense"
	GroupInvestment            CategoryGroup   = "investment"
	TypeIncome                 TransactionType = "income"
	TypeExpense                TransactionType = "expense"
	TypeRefund                 TransactionType = "refund"
	TypeInvestmentContribution TransactionType = "investment_contribution"
	TypeInvestmentWithdrawal   TransactionType = "investment_withdrawal"
)

func (e *ValidationError) Error() string { return "validation failed" }

var (
	ErrCategoryExists         = errors.New("category already exists in group")
	ErrArchivedCategoryExists = errors.New("archived category already exists in group")
	ErrInvalidCategory        = errors.New("invalid category")
	ErrInvalidTransactionType = errors.New("invalid transaction type")
)

func ValidCategoryGroup(g CategoryGroup) bool {
	return g == GroupIncome || g == GroupExpense || g == GroupInvestment
}

func EligibleGroup(t TransactionType) (CategoryGroup, error) {
	switch t {
	case TypeIncome:
		return GroupIncome, nil
	case TypeExpense, TypeRefund:
		return GroupExpense, nil
	case TypeInvestmentContribution, TypeInvestmentWithdrawal:
		return GroupInvestment, nil
	default:
		return "", ErrInvalidTransactionType
	}
}

func normalizeCategoryName(raw string) (string, string, string) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", "", "invalid_name"
	}
	display := norm.NFC.String(strings.Join(strings.Fields(raw), " "))
	if display == "" {
		return "", "", "required"
	}
	if utf8.RuneCountInString(display) > maxCategoryNameRunes {
		return "", "", "too_long"
	}
	return display, norm.NFC.String(cases.Fold().String(display)), ""
}

type Service struct {
	writer  *sql.DB
	read    *sqlcdb.Queries
	now     func() time.Time
	metrics *diagnostics.Metrics
}

func NewService(writer, reader *sql.DB, now func() time.Time, metrics *diagnostics.Metrics) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{writer: writer, read: sqlcdb.New(reader), now: now, metrics: metrics}
}

func (s *Service) observeSQL(op string, start time.Time, err error) {
	if s.metrics != nil {
		s.metrics.ObserveSQLOperation(op, start, err)
	}
}

func (s *Service) ListActiveCategories(ctx context.Context) ([]Category, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	rows, err := s.read.ListActiveCategories(qCtx)
	s.observeSQL("list_active_categories", start, err)
	if err != nil {
		return nil, err
	}
	out := make([]Category, len(rows))
	for i, r := range rows {
		out[i] = Category{ID: r.ID, Name: r.Name, Group: CategoryGroup(r.CategoryGroup)}
	}
	return out, nil
}

func (s *Service) CreateCategory(ctx context.Context, name string, group CategoryGroup) (Category, error) {
	display, normalized, nameCode := normalizeCategoryName(name)
	var errs []FieldError
	if nameCode != "" {
		errs = append(errs, FieldError{Field: "name", Code: nameCode})
	}
	if group == "" {
		errs = append(errs, FieldError{Field: "group", Code: "required"})
	} else if !ValidCategoryGroup(group) {
		errs = append(errs, FieldError{Field: "group", Code: "invalid_group"})
	}
	if len(errs) > 0 {
		return Category{}, &ValidationError{Errors: errs}
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return Category{}, err
	}
	txCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	tx, err := s.writer.BeginTx(txCtx, nil)
	if err != nil {
		s.observeSQL("create_category", start, err)
		return Category{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)
	err = q.CreateCategory(txCtx, id.String(), string(group), display, normalized, s.now().UnixMilli())
	if isUniqueConstraint(err) {
		archivedAt, lookupErr := q.GetCategoryArchivedAt(txCtx, string(group), normalized)
		s.observeSQL("create_category", start, lookupErr)
		if lookupErr != nil {
			return Category{}, lookupErr
		}
		if archivedAt.Valid {
			return Category{}, ErrArchivedCategoryExists
		}
		return Category{}, ErrCategoryExists
	}
	if err == nil {
		err = tx.Commit()
	}
	s.observeSQL("create_category", start, err)
	if err != nil {
		return Category{}, err
	}
	return Category{ID: id.String(), Name: display, Group: group}, nil
}

func (s *Service) ValidateCategoryForType(ctx context.Context, categoryID string, txType TransactionType) (Category, error) {
	wantGroup, err := EligibleGroup(txType)
	if err != nil {
		return Category{}, err
	}
	if categoryID == "" {
		return Category{}, ErrInvalidCategory
	}
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	row, err := s.read.GetCategoryByID(qCtx, categoryID)
	s.observeSQL("get_category_by_id", start, err)
	if errors.Is(err, sql.ErrNoRows) {
		return Category{}, ErrInvalidCategory
	}
	if err != nil {
		return Category{}, err
	}
	if row.ArchivedAt.Valid || CategoryGroup(row.CategoryGroup) != wantGroup {
		return Category{}, ErrInvalidCategory
	}
	return Category{ID: row.ID, Name: row.Name, Group: CategoryGroup(row.CategoryGroup)}, nil
}

func isUniqueConstraint(err error) bool {
	var sqliteErr *sqlite.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE
}
