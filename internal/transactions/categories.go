package transactions

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"strconv"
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
	ReferenceKind   string
	Category        struct {
		ID    string
		Name  string
		Group CategoryGroup
	}
	ManagedReference struct {
		ID, Name, ETag string
		Group          CategoryGroup
		ArchivedAt     *time.Time
		InUse          bool
	}
	ReferenceDirectories struct{ Categories, Counterparties []ManagedReference }
	UpdateReferenceInput struct {
		Name     *string
		Archived *bool
	}
	CategoryConflictError struct {
		Archived   bool
		CategoryID string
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

const KindCategories, KindCounterparties ReferenceKind = "categories", "counterparties"

func (e *ValidationError) Error() string { return "validation failed" }

func (e *CategoryConflictError) Error() string { return "category name conflict" }
func (e *CategoryConflictError) Is(t error) bool {
	return t == ErrCategoryExists || (e.Archived && t == ErrCategoryArchived)
}

var (
	ErrCategoryExists         = errors.New("category already exists in group")
	ErrCategoryArchived       = errors.New("archived category already exists in group")
	ErrCategoryInUse          = errors.New("category is referenced by transactions")
	ErrCounterpartyExists     = errors.New("counterparty already exists")
	ErrCounterpartyInUse      = errors.New("counterparty is referenced by transactions")
	ErrNotFound               = errors.New("resource not found")
	ErrPreconditionFailed     = errors.New("stale revision")
	ErrInvalidRequest         = errors.New("invalid reference request")
	ErrInvalidTransactionType = errors.New("invalid transaction type")
)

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

func normalizeName(raw string) (string, string, string) {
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

func formatETag(kind ReferenceKind, id string, rev int64) string {
	sum := sha256.Sum256([]byte(string(kind) + ":" + id + ":" + strconv.FormatInt(rev, 10)))
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

func isSQLiteCode(err error, code int) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code() == code
}

func mapManagedRef(r sqlcdb.ListManagedReferencesRow) ManagedReference {
	out := ManagedReference{ID: r.ID, Name: r.Name, Group: CategoryGroup(r.CategoryGroup), ETag: formatETag(ReferenceKind(r.Kind), r.ID, r.Revision), InUse: r.InUse != 0}
	if r.ArchivedAt.Valid {
		t := time.UnixMilli(r.ArchivedAt.Int64).UTC()
		out.ArchivedAt = &t
	}
	return out
}

func metricErr(err error) error {
	if errors.Is(err, ErrCategoryExists) || errors.Is(err, ErrCategoryInUse) || errors.Is(err, ErrCounterpartyExists) || errors.Is(err, ErrCounterpartyInUse) {
		return nil
	}
	return err
}

func catUniqueErr(ctx context.Context, q *sqlcdb.Queries, group, normName string) error {
	if ex, err := q.GetCategoryByGroupAndNormalizedName(ctx, group, normName); errors.Is(err, sql.ErrNoRows) {
		return ErrCategoryExists
	} else if err != nil {
		return err
	} else {
		return &CategoryConflictError{Archived: ex.ArchivedAt.Valid, CategoryID: ex.ID}
	}
}

type Service struct {
	writer  *sql.DB
	reader  *sql.DB
	read    *sqlcdb.Queries
	now     func() time.Time
	metrics *diagnostics.Metrics
}

func NewService(writer, reader *sql.DB, now func() time.Time, metrics *diagnostics.Metrics) *Service {
	return &Service{writer: writer, reader: reader, read: sqlcdb.New(reader), now: now, metrics: metrics}
}

func (s *Service) ListActiveCategories(ctx context.Context) ([]Category, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	rows, err := s.read.ListActiveCategories(qCtx)
	s.metrics.ObserveSQLOperation("list_active_categories", start, err)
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
	display, normalized, nameCode := normalizeName(name)
	var errs []FieldError
	if nameCode != "" {
		errs = append(errs, FieldError{Field: "name", Code: nameCode})
	}
	if group == "" {
		errs = append(errs, FieldError{Field: "group", Code: "required"})
	} else if group != GroupIncome && group != GroupExpense && group != GroupInvestment {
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
		s.metrics.ObserveSQLOperation("create_category", start, err)
		return Category{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)
	err = q.CreateCategory(txCtx, id.String(), string(group), display, normalized, s.now().UnixMilli())
	if isSQLiteCode(err, sqlite3.SQLITE_CONSTRAINT_UNIQUE) {
		err = catUniqueErr(txCtx, q, string(group), normalized)
		s.metrics.ObserveSQLOperation("create_category", start, metricErr(err))
		return Category{}, err
	}
	if err == nil {
		err = tx.Commit()
	}
	s.metrics.ObserveSQLOperation("create_category", start, err)
	if err != nil {
		return Category{}, err
	}
	return Category{ID: id.String(), Name: display, Group: group}, nil
}

func (s *Service) ListReferences(ctx context.Context) (ReferenceDirectories, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	rows, err := s.read.ListManagedReferences(qCtx, "")
	s.metrics.ObserveSQLOperation("list_references", start, err)
	out := ReferenceDirectories{Categories: []ManagedReference{}, Counterparties: []ManagedReference{}}
	for _, r := range rows {
		if r.Kind == string(KindCategories) {
			out.Categories = append(out.Categories, mapManagedRef(r))
		} else {
			out.Counterparties = append(out.Counterparties, mapManagedRef(r))
		}
	}
	return out, err
}

func (s *Service) refTx(ctx context.Context, verb string, kind ReferenceKind, id, ifMatch string, fn func(context.Context, *sqlcdb.Queries, sqlcdb.ListManagedReferencesRow) (bool, error)) error {
	if _, ok := parseUUIDv4(id, false); !ok || (kind != KindCategories && kind != KindCounterparties) {
		return ErrInvalidRequest
	}
	op := verb + "_category"
	if kind == KindCounterparties {
		op = verb + "_counterparty"
	}
	txCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation(op, start, sqlErr) }()
	tx, err := s.writer.BeginTx(txCtx, nil)
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		q := sqlcdb.New(tx)
		var rows []sqlcdb.ListManagedReferencesRow
		if rows, err = q.ListManagedReferences(txCtx, id); err == nil {
			for _, r := range rows {
				if r.Kind != string(kind) {
					continue
				}
				if formatETag(kind, id, r.Revision) != ifMatch {
					return ErrPreconditionFailed
				}
				if commit, fnErr := fn(txCtx, q, r); fnErr != nil {
					sqlErr = metricErr(fnErr)
					return fnErr
				} else if commit {
					sqlErr = tx.Commit()
				}
				return sqlErr
			}
			return ErrNotFound
		}
	}
	sqlErr = err
	return err
}

func (s *Service) UpdateReference(ctx context.Context, kind ReferenceKind, id, ifMatch string, in UpdateReferenceInput) (ManagedReference, error) {
	if (in.Name == nil && in.Archived == nil) || (kind == KindCounterparties && (in.Archived != nil || in.Name == nil)) {
		return ManagedReference{}, ErrInvalidRequest
	}
	var display, normalized, code string
	if in.Name != nil {
		if display, normalized, code = normalizeName(*in.Name); code != "" {
			return ManagedReference{}, &ValidationError{Errors: []FieldError{{Field: "name", Code: code}}}
		}
	}
	var out ManagedReference
	err := s.refTx(ctx, "update", kind, id, ifMatch, func(txCtx context.Context, q *sqlcdb.Queries, r sqlcdb.ListManagedReferencesRow) (bool, error) {
		n, norm, arch := r.Name, r.NormalizedName, r.ArchivedAt
		if in.Name != nil {
			n, norm = display, normalized
		}
		if in.Archived != nil && *in.Archived != r.ArchivedAt.Valid {
			arch = sql.NullInt64{Int64: s.now().UnixMilli(), Valid: *in.Archived}
		}
		if n == r.Name && arch == r.ArchivedAt {
			out = mapManagedRef(r)
			return false, nil
		}
		var uErr error
		if kind == KindCategories {
			uErr = q.UpdateCategory(txCtx, n, norm, arch, id)
		} else {
			uErr = q.UpdateCounterparty(txCtx, n, norm, id)
		}
		if isSQLiteCode(uErr, sqlite3.SQLITE_CONSTRAINT_UNIQUE) {
			if kind == KindCounterparties {
				return false, ErrCounterpartyExists
			}
			return false, catUniqueErr(txCtx, q, r.CategoryGroup, norm)
		} else if uErr != nil {
			return false, uErr
		}
		r.Name, r.ArchivedAt, r.Revision = n, arch, r.Revision+1
		out = mapManagedRef(r)
		return true, nil
	})
	return out, err
}

func (s *Service) DeleteReference(ctx context.Context, kind ReferenceKind, id, ifMatch string) error {
	inUse := map[ReferenceKind]error{KindCategories: ErrCategoryInUse, KindCounterparties: ErrCounterpartyInUse}[kind]
	return s.refTx(ctx, "delete", kind, id, ifMatch, func(txCtx context.Context, q *sqlcdb.Queries, r sqlcdb.ListManagedReferencesRow) (bool, error) {
		if r.InUse != 0 {
			return false, inUse
		}
		del := q.DeleteCategory
		if kind == KindCounterparties {
			del = q.DeleteCounterparty
		}
		if err := del(txCtx, id); isSQLiteCode(err, sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY) {
			return false, inUse
		} else {
			return err == nil, err
		}
	})
}
