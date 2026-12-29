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
)

const currentFingerprintVersion int64 = 1

var (
	ErrInvalidIdempotencyKey = errors.New("invalid idempotency key")
	ErrIdempotencyConflict   = errors.New("idempotency key already committed with different inputs")
)

type (
	CreateTransactionInput struct {
		IdempotencyKey, Currency, TransactionDate, CategoryID, CounterpartyName string
		Type                                                                    TransactionType
		AmountCents                                                             *int64
		Notes                                                                   *string
	}
	CreateTransactionResult struct {
		ID       string
		Replayed bool
	}
	normalizedTransaction struct {
		key, date, categoryID, cpDisplay, cpNorm, notes string
		txType                                          TransactionType
		group                                           CategoryGroup
		amountCents                                     int64
	}
)

func parseUUIDv4(raw string, allowUpper bool) (string, bool) {
	if len(raw) != 36 {
		return "", false
	}
	id, err := uuid.Parse(raw)
	return id.String(), err == nil && id.Version() == 4 && id.Variant() == uuid.RFC4122 && (allowUpper || raw == id.String())
}

func validateTransactionInput(in CreateTransactionInput) (normalizedTransaction, error) {
	key, ok := parseUUIDv4(in.IdempotencyKey, true)
	if !ok {
		return normalizedTransaction{}, ErrInvalidIdempotencyKey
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
	if req(in.AmountCents == nil, in.AmountCents != nil && (*in.AmountCents < 1 || *in.AmountCents > 999_999_999), "amount_cents", "out_of_range") {
		out.amountCents = *in.AmountCents
	}
	req(in.Currency == "", in.Currency != "EUR", "currency", "invalid_currency")
	if _, err := time.Parse("2006-01-02", in.TransactionDate); req(in.TransactionDate == "", err != nil, "transaction_date", "invalid_date") {
		req(false, in.TransactionDate < "1900-01-01" || in.TransactionDate > "2100-12-31", "transaction_date", "out_of_range")
	}
	_, validCat := parseUUIDv4(in.CategoryID, false)
	req(in.CategoryID == "", !validCat, "category_id", "invalid_category")
	if d, n, code := normalizeName(in.CounterpartyName); req(false, code != "", "counterparty_name", code) {
		out.cpDisplay, out.cpNorm = d, n
	}
	if in.Notes != nil {
		if req(false, !utf8.ValidString(*in.Notes) || strings.ContainsRune(*in.Notes, 0), "notes", "invalid_notes") &&
			req(false, utf8.RuneCountInString(*in.Notes) > 4000, "notes", "too_long") {
			out.notes = *in.Notes
		}
	}
	if len(errs) > 0 {
		return normalizedTransaction{}, &ValidationError{Errors: errs}
	}
	return out, nil
}

func submissionFingerprint(version int64, tx normalizedTransaction) ([32]byte, error) {
	if version != currentFingerprintVersion {
		return [32]byte{}, errors.New("unsupported submission fingerprint version")
	}
	var b []byte
	for _, f := range []string{"moneyrows.submission.v1", string(tx.txType), strconv.FormatInt(tx.amountCents, 10), "EUR", tx.date, tx.categoryID, "name", tx.cpNorm, tx.notes} {
		b = binary.BigEndian.AppendUint64(b, uint64(len(f)))
		b = append(b, f...)
	}
	return sha256.Sum256(b), nil
}

func (s *Service) CreateTransaction(ctx context.Context, input CreateTransactionInput) (CreateTransactionResult, error) {
	normTx, err := validateTransactionInput(input)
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

	if cat, catErr := q.GetCategoryForEntry(txCtx, normTx.categoryID); errors.Is(catErr, sql.ErrNoRows) || (catErr == nil && (cat.ArchivedAt.Valid || CategoryGroup(cat.CategoryGroup) != normTx.group)) {
		return CreateTransactionResult{}, &ValidationError{Errors: []FieldError{{Field: "category_id", Code: "invalid_category"}}}
	} else if catErr != nil {
		return fail(catErr)
	}

	nowMs := s.now().UnixMilli()
	cpID, err := q.GetCounterpartyByNormalizedName(txCtx, normTx.cpNorm)
	if errors.Is(err, sql.ErrNoRows) {
		var newCP uuid.UUID
		if newCP, err = uuid.NewRandom(); err == nil {
			cpID = newCP.String()
			err = q.CreateCounterparty(txCtx, cpID, normTx.cpDisplay, normTx.cpNorm, nowMs)
		}
	}
	txID, idErr := uuid.NewRandom()
	fp, fpErr := submissionFingerprint(currentFingerprintVersion, normTx)
	if err = errors.Join(err, idErr, fpErr); err == nil {
		err = q.CreateTransaction(txCtx, sqlcdb.CreateTransactionParams{
			ID: txID.String(), TransactionType: string(normTx.txType), AmountCents: normTx.amountCents,
			Currency: "EUR", TransactionDate: normTx.date, CounterpartyID: cpID,
			CategoryID: normTx.categoryID, Notes: normTx.notes, CreatedAt: nowMs, UpdatedAt: nowMs,
		})
	}
	if err == nil {
		err = q.CreateSubmission(txCtx, normTx.key, fp[:], currentFingerprintVersion, txID.String(), nowMs)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		return fail(err)
	}
	return CreateTransactionResult{ID: txID.String()}, nil
}
