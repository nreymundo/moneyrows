package transactions

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	sqlcdb "github.com/nreymundo/moneyrows/internal/transactions/internal/db"
	"github.com/nreymundo/moneyrows/internal/validate"
)

const (
	MaxAmountCents                  = 999_999_999
	currentFingerprintVersion int64 = 1
	DefaultPageSize           int   = 25
	MaxPageSize               int   = 100
	MaxPage                   int   = 1_000_000
)

type (
	SortBy  string
	SortDir string
)

const (
	SortByTransactionDate SortBy  = "transaction_date"
	SortByType            SortBy  = "type"
	SortByCounterparty    SortBy  = "counterparty"
	SortByCategory        SortBy  = "category"
	SortByAmountCents     SortBy  = "amount_cents"
	SortAsc               SortDir = "asc"
	SortDesc              SortDir = "desc"
)

func FormatRevisionETag(revision int64) string { return `"` + strconv.FormatInt(revision, 10) + `"` }

var (
	ErrInvalidIdempotencyKey   = errors.New("invalid idempotency key")
	ErrIdempotencyConflict     = errors.New("idempotency key already committed with different inputs")
	ErrConflictingCounterparty = errors.New("counterparty_id and counterparty_name are mutually exclusive")
	ErrTransactionTrashed      = errors.New("transaction is already in trash")
	ErrTransactionNotTrashed   = errors.New("transaction is not in trash")
)

type (
	CreateTransactionInput struct {
		IdempotencyKey, Currency, TransactionDate, CategoryID string
		Type                                                  TransactionType
		AmountCents                                           *int64
		CounterpartyID                                        *string
		CounterpartyName                                      *string
		Notes                                                 *string
	}
	UpdateTransactionInput struct {
		ID, IfMatch string
		CreateTransactionInput
	}
	CreateTransactionResult struct {
		ID       string
		Replayed bool
	}
	Counterparty struct {
		ID   string
		Name string
	}
	RecentCategoryIDs struct {
		Income     []string
		Expense    []string
		Investment []string
	}
	EntrySuggestions struct {
		RecentCounterpartyIDs []string
		Counterparties        []Counterparty
		RecentCategoryIDs     RecentCategoryIDs
	}
	ListTransactionsInput struct {
		Trash            bool
		DateFrom, DateTo string
		SortBy           SortBy
		SortDir          SortDir
		Page, PageSize   int
	}
	Transaction struct {
		ID, Currency, TransactionDate, CounterpartyID, CounterpartyName, CategoryID, CategoryName, Notes, ETag string
		Type                                                                                                   TransactionType
		CategoryGroup                                                                                          CategoryGroup
		CategoryArchived                                                                                       bool
		AmountCents                                                                                            int64
		CreatedAt, UpdatedAt                                                                                   time.Time
		DeletedAt                                                                                              *time.Time
	}
	TransactionList struct {
		Transactions   []Transaction
		Page, PageSize int
		TotalCount     int64
	}
	normalizedTransaction struct {
		key, date, categoryID, cpID, cpDisplay, cpNorm, notes string
		txType                                                TransactionType
		group                                                 CategoryGroup
		amountCents                                           int64
	}
)

func ValidateCalendarDate(raw string) string {
	if _, err := time.Parse("2006-01-02", raw); err != nil {
		return "invalid_date"
	}
	if raw < "1900-01-01" || raw > "2100-12-31" {
		return "out_of_range"
	}
	return ""
}

func ValidateNotes(notes string) string {
	if !utf8.ValidString(notes) || strings.ContainsRune(notes, 0) {
		return "invalid_notes"
	}
	if utf8.RuneCountInString(notes) > 4000 {
		return "too_long"
	}
	return ""
}

func validateTransactionInput(in CreateTransactionInput, requireKey bool) (normalizedTransaction, error) {
	key, ok := validate.ParseUUIDv4(in.IdempotencyKey, true)
	if requireKey && !ok {
		return normalizedTransaction{}, ErrInvalidIdempotencyKey
	}
	if in.CounterpartyID != nil && in.CounterpartyName != nil {
		return normalizedTransaction{}, ErrConflictingCounterparty
	}
	out := normalizedTransaction{key: key, date: in.TransactionDate, categoryID: in.CategoryID}
	var errs []FieldError
	req := func(empty, bad bool, field, code string) bool {
		if empty {
			errs = append(errs, FieldError{Field: field, Code: "required"})
		} else if bad {
			errs = append(errs, FieldError{Field: field, Code: code})
		}
		return !empty && !bad
	}

	if g, gErr := EligibleGroup(in.Type); req(in.Type == "", gErr != nil, "type", "invalid_type") {
		out.txType, out.group = in.Type, g
	}
	if req(in.AmountCents == nil, in.AmountCents != nil && (*in.AmountCents < 1 || *in.AmountCents > MaxAmountCents), "amount_cents", "out_of_range") {
		out.amountCents = *in.AmountCents
	}
	req(in.Currency == "", in.Currency != "EUR", "currency", "invalid_currency")
	dateCode := ValidateCalendarDate(in.TransactionDate)
	req(in.TransactionDate == "", dateCode != "", "transaction_date", dateCode)
	_, validCat := validate.ParseUUIDv4(in.CategoryID, false)
	req(in.CategoryID == "", !validCat, "category_id", "invalid_category")
	switch {
	case in.CounterpartyID != nil:
		_, validCP := validate.ParseUUIDv4(*in.CounterpartyID, false)
		if req(*in.CounterpartyID == "", !validCP, "counterparty_id", "invalid_counterparty") {
			out.cpID = *in.CounterpartyID
		}
	case in.CounterpartyName != nil:
		if d, n, code := NormalizeName(*in.CounterpartyName); req(false, code != "", "counterparty_name", code) {
			out.cpDisplay, out.cpNorm = d, n
		}
	default:
		req(true, false, "counterparty_name", "required")
	}
	if in.Notes != nil {
		if code := ValidateNotes(*in.Notes); req(false, code != "", "notes", code) {
			out.notes = *in.Notes
		}
	}
	if len(errs) > 0 {
		return normalizedTransaction{}, &ValidationError{Errors: errs}
	}
	return out, nil
}

func validateReferences(ctx context.Context, q *sqlcdb.Queries, normTx normalizedTransaction, retainedCatID string) ([]FieldError, error) {
	var errs []FieldError
	if cat, err := q.GetCategoryForEntry(ctx, normTx.categoryID); errors.Is(err, sql.ErrNoRows) ||
		(err == nil && (CategoryGroup(cat.CategoryGroup) != normTx.group || (cat.ArchivedAt.Valid && normTx.categoryID != retainedCatID))) {
		errs = append(errs, FieldError{Field: "category_id", Code: "invalid_category"})
	} else if err != nil {
		return nil, err
	}
	if normTx.cpID != "" {
		if _, err := q.GetCounterpartyByID(ctx, normTx.cpID); errors.Is(err, sql.ErrNoRows) {
			errs = append(errs, FieldError{Field: "counterparty_id", Code: "invalid_counterparty"})
		} else if err != nil {
			return nil, err
		}
	}
	return errs, nil
}

func resolveOrCreateCounterparty(ctx context.Context, q *sqlcdb.Queries, normTx normalizedTransaction, nowMs int64) (string, error) {
	if normTx.cpID != "" {
		return normTx.cpID, nil
	}
	cpID, err := q.GetCounterpartyByNormalizedName(ctx, normTx.cpNorm)
	if !errors.Is(err, sql.ErrNoRows) {
		return cpID, err
	}
	newCP, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	return newCP.String(), q.CreateCounterparty(ctx, newCP.String(), normTx.cpDisplay, normTx.cpNorm, nowMs)
}

func toTransaction(r sqlcdb.GetActiveTransactionByIDRow) Transaction {
	var del *time.Time
	if r.DeletedAt.Valid {
		t := time.UnixMilli(r.DeletedAt.Int64).UTC()
		del = &t
	}
	return Transaction{
		ID: r.ID, Type: TransactionType(r.TransactionType), AmountCents: r.AmountCents, Currency: r.Currency,
		TransactionDate: r.TransactionDate, CounterpartyID: r.CounterpartyID, CounterpartyName: r.CounterpartyName,
		CategoryID: r.CategoryID, CategoryName: r.CategoryName, CategoryGroup: CategoryGroup(r.CategoryGroup),
		CategoryArchived: r.CategoryArchivedAt.Valid, Notes: r.Notes, ETag: FormatRevisionETag(r.Revision),
		CreatedAt: time.UnixMilli(r.CreatedAt).UTC(), UpdatedAt: time.UnixMilli(r.UpdatedAt).UTC(), DeletedAt: del,
	}
}

func submissionFingerprint(version int64, tx normalizedTransaction) ([32]byte, error) {
	if version != currentFingerprintVersion {
		return [32]byte{}, errors.New("unsupported submission fingerprint version")
	}
	cpKind, cpValue := "name", tx.cpNorm
	if tx.cpID != "" {
		cpKind, cpValue = "id", tx.cpID
	}
	var b []byte
	for _, f := range []string{"moneyrows.submission.v1", string(tx.txType), strconv.FormatInt(tx.amountCents, 10), "EUR", tx.date, tx.categoryID, cpKind, cpValue, tx.notes} {
		b = binary.BigEndian.AppendUint64(b, uint64(len(f)))
		b = append(b, f...)
	}
	return sha256.Sum256(b), nil
}

func (s *Service) CreateTransaction(ctx context.Context, input CreateTransactionInput) (CreateTransactionResult, error) {
	normTx, err := validateTransactionInput(input, true)
	if err != nil {
		return CreateTransactionResult{}, err
	}
	txCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation("create_transaction", start, sqlErr) }()
	fail := func(e error) (CreateTransactionResult, error) { sqlErr = e; return CreateTransactionResult{}, e }

	tx, err := s.writer.BeginTx(txCtx, nil)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)

	if sub, subErr := q.GetSubmission(txCtx, normTx.key); subErr == nil {
		fp, fpErr := submissionFingerprint(sub.FingerprintVersion, normTx)
		if fpErr != nil {
			return fail(fpErr)
		}
		if subtle.ConstantTimeCompare(sub.Fingerprint, fp[:]) == 1 {
			return CreateTransactionResult{ID: sub.TransactionID, Replayed: true}, nil
		}
		return CreateTransactionResult{}, ErrIdempotencyConflict
	} else if !errors.Is(subErr, sql.ErrNoRows) {
		return fail(subErr)
	}

	dbErrs, err := validateReferences(txCtx, q, normTx, "")
	if err != nil {
		return fail(err)
	}
	if len(dbErrs) > 0 {
		return CreateTransactionResult{}, &ValidationError{Errors: dbErrs}
	}

	nowMs := s.now().UnixMilli()
	fp, err := submissionFingerprint(currentFingerprintVersion, normTx)
	if err != nil {
		return fail(err)
	}
	txID, err := insertTransaction(txCtx, q, normTx, nowMs)
	if err == nil {
		err = q.CreateSubmission(txCtx, normTx.key, fp[:], currentFingerprintVersion, txID, nowMs)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return fail(err)
	}
	return CreateTransactionResult{ID: txID}, nil
}

func insertTransaction(ctx context.Context, q *sqlcdb.Queries, normTx normalizedTransaction, createdAt int64) (string, error) {
	cpID, err := resolveOrCreateCounterparty(ctx, q, normTx, createdAt)
	if err != nil {
		return "", err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return "", err
	}
	return id.String(), q.CreateTransaction(ctx, sqlcdb.CreateTransactionParams{
		ID: id.String(), TransactionType: string(normTx.txType), AmountCents: normTx.amountCents,
		Currency: "EUR", TransactionDate: normTx.date, CounterpartyID: cpID,
		CategoryID: normTx.categoryID, Notes: normTx.notes, CreatedAt: createdAt, UpdatedAt: createdAt,
	})
}

func (s *Service) EntrySuggestions(ctx context.Context) (EntrySuggestions, error) {
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation("list_entry_suggestions", start, sqlErr) }()
	fail := func(e error) (EntrySuggestions, error) { sqlErr = e; return EntrySuggestions{}, e }

	tx, err := s.reader.BeginTx(qCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)

	recentIDs, err := q.ListRecentCounterparties(qCtx)
	if err != nil {
		return fail(err)
	}
	allRows, err := q.ListCounterparties(qCtx)
	if err != nil {
		return fail(err)
	}
	nonNil := func(ids []string) []string {
		if ids == nil {
			return []string{}
		}
		return ids
	}
	out := EntrySuggestions{
		RecentCounterpartyIDs: nonNil(recentIDs),
		Counterparties:        make([]Counterparty, len(allRows)),
	}
	for i, r := range allRows {
		out.Counterparties[i] = Counterparty{ID: r.ID, Name: r.Name}
	}
	for _, pair := range []struct {
		g   CategoryGroup
		dst *[]string
	}{
		{GroupIncome, &out.RecentCategoryIDs.Income},
		{GroupExpense, &out.RecentCategoryIDs.Expense},
		{GroupInvestment, &out.RecentCategoryIDs.Investment},
	} {
		ids, rErr := q.ListRecentCategoriesByGroup(qCtx, string(pair.g))
		if rErr != nil {
			return fail(rErr)
		}
		*pair.dst = nonNil(ids)
	}
	return out, nil
}

func validateListInput(in ListTransactionsInput) (ListTransactionsInput, error) {
	out := in
	if out.Trash && (out.DateFrom != "" || out.DateTo != "" || out.SortBy != "" || out.SortDir != "") {
		return ListTransactionsInput{}, ErrInvalidRequest
	}
	var errs []FieldError
	if !out.Trash {
		checkDate := func(val, field string) bool {
			if val == "" {
				return false
			}
			if code := ValidateCalendarDate(val); code != "" {
				errs = append(errs, FieldError{Field: field, Code: code})
				return false
			}
			return true
		}
		fromOK, toOK := checkDate(out.DateFrom, "date_from"), checkDate(out.DateTo, "date_to")
		if fromOK && toOK && out.DateFrom > out.DateTo {
			errs = append(errs, FieldError{Field: "date_to", Code: "invalid_range"})
		}
		switch out.SortBy {
		case "":
			out.SortBy = SortByTransactionDate
		case SortByTransactionDate, SortByType, SortByCounterparty, SortByCategory, SortByAmountCents:
		default:
			errs = append(errs, FieldError{Field: "sort_by", Code: "invalid_sort_by"})
		}
		if out.SortDir == "" {
			out.SortDir = SortDesc
		} else if out.SortDir != SortAsc && out.SortDir != SortDesc {
			errs = append(errs, FieldError{Field: "sort_dir", Code: "invalid_sort_dir"})
		}
	}
	if out.Page == 0 {
		out.Page = 1
	} else if out.Page < 1 || out.Page > MaxPage {
		errs = append(errs, FieldError{Field: "page", Code: "out_of_range"})
	}
	if out.PageSize == 0 {
		out.PageSize = DefaultPageSize
	} else if out.PageSize < 1 || out.PageSize > MaxPageSize {
		errs = append(errs, FieldError{Field: "page_size", Code: "out_of_range"})
	}
	if len(errs) > 0 {
		return ListTransactionsInput{}, &ValidationError{Errors: errs}
	}
	return out, nil
}

func (s *Service) ListTransactions(ctx context.Context, input ListTransactionsInput) (TransactionList, error) {
	norm, err := validateListInput(input)
	if err != nil {
		return TransactionList{}, err
	}
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	trashArg, op := int64(0), "list_transactions"
	if norm.Trash {
		trashArg, op = 1, "list_trashed_transactions"
	}
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation(op, start, sqlErr) }()
	fail := func(e error) (TransactionList, error) { sqlErr = e; return TransactionList{}, e }

	tx, err := s.reader.BeginTx(qCtx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)

	total, err := q.CountTransactions(qCtx, trashArg, norm.DateFrom, norm.DateTo)
	if err != nil {
		return fail(err)
	}
	rows, err := q.ListTransactions(qCtx, sqlcdb.ListTransactionsParams{
		Trash: trashArg, DateFrom: norm.DateFrom, DateTo: norm.DateTo,
		SortBy: string(norm.SortBy), SortDir: string(norm.SortDir),
		PageLimit: int64(norm.PageSize), PageOffset: int64(norm.Page-1) * int64(norm.PageSize),
	})
	if err != nil {
		return fail(err)
	}
	items := make([]Transaction, len(rows))
	for i, r := range rows {
		items[i] = toTransaction(sqlcdb.GetActiveTransactionByIDRow(r))
	}
	return TransactionList{Transactions: items, Page: norm.Page, PageSize: norm.PageSize, TotalCount: total}, nil
}

func (s *Service) GetTransaction(ctx context.Context, id string) (Transaction, error) {
	if _, ok := validate.ParseUUIDv4(id, false); !ok {
		return Transaction{}, ErrInvalidRequest
	}
	qCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	row, err := s.read.GetActiveTransactionByID(qCtx, id)
	s.metrics.ObserveSQLOperation("get_transaction", start, err)
	if errors.Is(err, sql.ErrNoRows) {
		return Transaction{}, ErrNotFound
	}
	if err != nil {
		return Transaction{}, err
	}
	return toTransaction(row), nil
}

func (s *Service) UpdateTransaction(ctx context.Context, input UpdateTransactionInput) (Transaction, error) {
	if _, ok := validate.ParseUUIDv4(input.ID, false); !ok {
		return Transaction{}, ErrInvalidRequest
	}
	normTx, err := validateTransactionInput(input.CreateTransactionInput, false)
	if err != nil {
		return Transaction{}, err
	}
	txCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation("update_transaction", start, sqlErr) }()
	fail := func(e error) (Transaction, error) { sqlErr = e; return Transaction{}, e }

	tx, err := s.writer.BeginTx(txCtx, nil)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)

	existing, err := q.GetActiveTransactionByID(txCtx, input.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return Transaction{}, ErrNotFound
	}
	if err != nil {
		return fail(err)
	}
	if input.IfMatch != FormatRevisionETag(existing.Revision) {
		return Transaction{}, ErrPreconditionFailed
	}

	dbErrs, err := validateReferences(txCtx, q, normTx, existing.CategoryID)
	if err != nil {
		return fail(err)
	}
	if len(dbErrs) > 0 {
		return Transaction{}, &ValidationError{Errors: dbErrs}
	}

	nowMs := s.now().UnixMilli()
	cpID, err := resolveOrCreateCounterparty(txCtx, q, normTx, nowMs)
	if err != nil {
		return fail(err)
	}
	if string(normTx.txType) == existing.TransactionType && normTx.amountCents == existing.AmountCents &&
		normTx.date == existing.TransactionDate && cpID == existing.CounterpartyID &&
		normTx.categoryID == existing.CategoryID && normTx.notes == existing.Notes {
		return toTransaction(existing), nil
	}
	n, err := q.UpdateTransaction(txCtx, sqlcdb.UpdateTransactionParams{
		TransactionType: string(normTx.txType), AmountCents: normTx.amountCents, TransactionDate: normTx.date,
		CounterpartyID: cpID, CategoryID: normTx.categoryID, Notes: normTx.notes,
		Revision: existing.Revision + 1, UpdatedAt: max(nowMs, existing.UpdatedAt+1), ID: existing.ID, ExpectedRevision: existing.Revision,
	})
	if err != nil {
		return fail(err)
	}
	if n != 1 {
		return Transaction{}, ErrPreconditionFailed
	}
	updated, err := q.GetActiveTransactionByID(txCtx, existing.ID)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return fail(err)
	}
	return toTransaction(updated), nil
}

type txTransition uint8

const (
	txOpTrash txTransition = iota
	txOpRestore
	txOpDelete
)

func (s *Service) TrashTransaction(ctx context.Context, id, ifMatch string) (string, error) {
	return s.transitionTransaction(ctx, id, ifMatch, txOpTrash)
}

func (s *Service) RestoreTransaction(ctx context.Context, id, ifMatch string) (string, error) {
	return s.transitionTransaction(ctx, id, ifMatch, txOpRestore)
}

func (s *Service) DeleteTransaction(ctx context.Context, id, ifMatch string) error {
	_, err := s.transitionTransaction(ctx, id, ifMatch, txOpDelete)
	return err
}

func (s *Service) transitionTransaction(ctx context.Context, id, ifMatch string, opKind txTransition) (string, error) {
	if _, ok := validate.ParseUUIDv4(id, false); !ok {
		return "", ErrInvalidRequest
	}
	txCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	op := [...]string{"trash_transaction", "restore_transaction", "delete_transaction"}[opKind]
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation(op, start, sqlErr) }()
	fail := func(e error) (string, error) { sqlErr = e; return "", e }

	tx, err := s.writer.BeginTx(txCtx, nil)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlcdb.New(tx)
	row, err := q.GetTransactionState(txCtx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return fail(err)
	}
	if ifMatch != FormatRevisionETag(row.Revision) {
		return "", ErrPreconditionFailed
	}
	if opKind == txOpTrash && row.DeletedAt.Valid {
		return "", ErrTransactionTrashed
	}
	if opKind != txOpTrash && !row.DeletedAt.Valid {
		return "", ErrTransactionNotTrashed
	}
	if opKind == txOpDelete {
		err = q.DeleteTrashedTransaction(txCtx, id)
	} else {
		var deletedAt sql.NullInt64
		if opKind == txOpTrash {
			deletedAt = sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}
		}
		err = q.SetTransactionDeletedAt(txCtx, deletedAt, id)
	}
	if err != nil {
		return fail(err)
	}
	if err = tx.Commit(); err != nil {
		return fail(err)
	}
	if opKind == txOpDelete {
		return "", nil
	}
	return FormatRevisionETag(row.Revision + 1), nil
}

func (s *Service) EmptyTrash(ctx context.Context) error {
	txCtx, cancel := context.WithTimeout(ctx, dbTimeout)
	defer cancel()
	start := time.Now()
	var sqlErr error
	defer func() { s.metrics.ObserveSQLOperation("empty_trash", start, sqlErr) }()
	fail := func(e error) error { sqlErr = e; return e }

	tx, err := s.writer.BeginTx(txCtx, nil)
	if err != nil {
		return fail(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err = sqlcdb.New(tx).EmptyTrash(txCtx); err != nil {
		return fail(err)
	}
	if err = tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}
