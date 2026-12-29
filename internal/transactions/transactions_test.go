package transactions_test

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/nreymundo/moneyrows/internal/transactions"
)

type (
	txIn    = transactions.CreateTransactionInput
	txMut   = func(*txIn)
	concOut struct {
		amt int64
		res transactions.CreateTransactionResult
		err error
	}
)

func sp(s string) *string { return &s }
func ip(v int64) *int64   { return &v }

func TestCreateTransactionAtomicityReplayAndBounds(t *testing.T) {
	t.Parallel()
	db, svc, _ := openTestService(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	scalar := func(q string, args ...any) (n int64) {
		must(db.Writer().QueryRowContext(ctx, q, args...).Scan(&n))
		return n
	}
	mkCat := func(name string, g transactions.CategoryGroup) transactions.Category {
		c, err := svc.CreateCategory(ctx, name, g)
		must(err)
		return c
	}
	expCat, incCat, archCat := mkCat("Groceries", transactions.GroupExpense), mkCat("Salary", transactions.GroupIncome), mkCat("Old Food", transactions.GroupExpense)
	_, err := db.Writer().ExecContext(ctx, "UPDATE categories SET archived_at=1700000000000 WHERE id=?", archCat.ID)
	must(err)

	key1 := uuid.NewString()
	mk := func(mut ...txMut) txIn {
		in := txIn{IdempotencyKey: uuid.NewString(), Type: transactions.TypeExpense, AmountCents: ip(1250), Currency: "EUR", TransactionDate: "2026-01-15", CategoryID: expCat.ID, CounterpartyName: "  Cafe\u0301\t Shop  "}
		for _, m := range mut {
			m(&in)
		}
		return in
	}
	withKey := func(k string) txMut { return func(i *txIn) { i.IdempotencyKey = k } }

	for _, badCat := range []string{uuid.NewString(), archCat.ID, incCat.ID, "not-a-uuid"} {
		_, err := svc.CreateTransaction(ctx, mk(withKey(key1), func(i *txIn) { i.CategoryID, i.CounterpartyName = badCat, "No Persist" }))
		requireFieldError(t, err, transactions.FieldError{Field: "category_id", Code: "invalid_category"})
	}
	_, err = db.Writer().ExecContext(ctx, "CREATE TRIGGER fail_sub BEFORE INSERT ON submissions BEGIN SELECT RAISE(ABORT, 'inject_fail'); END")
	must(err)
	if _, err := svc.CreateTransaction(ctx, mk(withKey(key1))); err == nil {
		t.Fatal("expected submission insert failure to roll back")
	}
	_, err = db.Writer().ExecContext(ctx, "DROP TRIGGER fail_sub")
	must(err)
	if scalar("SELECT (SELECT count(*) FROM counterparties)+(SELECT count(*) FROM transactions)+(SELECT count(*) FROM submissions)") != 0 {
		t.Fatal("failed writes left partial data or consumed key")
	}

	res1, err := svc.CreateTransaction(ctx, mk(withKey(strings.ToUpper(key1))))
	must(err)
	if id, pErr := uuid.Parse(res1.ID); res1.Replayed || pErr != nil || id.Version() != 4 || id.Variant() != uuid.RFC4122 || res1.ID != id.String() {
		t.Fatalf("created = %+v", res1)
	}
	var cpID, cpName string
	var txRev, cpRev, cAt, uAt, fpVer int64
	var dAt *int64
	var fp []byte
	must(db.Writer().QueryRowContext(ctx, "SELECT t.counterparty_id,c.name,t.revision,c.revision,t.created_at,t.updated_at,t.deleted_at,s.fingerprint,s.fingerprint_version FROM transactions t JOIN counterparties c ON c.id=t.counterparty_id JOIN submissions s ON s.transaction_id=t.id WHERE t.id=?", res1.ID).Scan(&cpID, &cpName, &txRev, &cpRev, &cAt, &uAt, &dAt, &fp, &fpVer))
	if cpName != "Café Shop" || txRev != 1 || cpRev != 1 || cAt != uAt || dAt != nil || len(fp) != 32 || fpVer != 1 {
		t.Fatalf("stored mismatch: %q %d/%d %d/%d %v %d %d", cpName, txRev, cpRev, cAt, uAt, dAt, len(fp), fpVer)
	}

	if r, err := svc.CreateTransaction(ctx, mk(withKey(key1), func(i *txIn) { i.CounterpartyName, i.Notes = " CAFÉ   SHOP ", sp("") })); err != nil || !r.Replayed || r.ID != res1.ID {
		t.Fatalf("replay = %+v, %v", r, err)
	}
	if _, err := svc.CreateTransaction(ctx, mk(withKey(key1), func(i *txIn) { i.Notes = sp(" ") })); !errors.Is(err, transactions.ErrIdempotencyConflict) {
		t.Fatalf("notes conflict err = %v", err)
	}

	res2, err := svc.CreateTransaction(ctx, mk())
	must(err)
	if res2.Replayed || res2.ID == res1.ID || scalar("SELECT count(*) FROM counterparties") != 1 {
		t.Fatalf("distinct purchase mismatch: %+v", res2)
	}

	for _, s := range [][2]string{{"UPDATE categories SET name='Food',normalized_name='food',archived_at=1700000000000 WHERE id=?", expCat.ID}, {"UPDATE counterparties SET name='Renamed',normalized_name='renamed' WHERE id=?", cpID}, {"DELETE FROM transactions WHERE id=?", res1.ID}} {
		_, err = db.Writer().ExecContext(ctx, s[0], s[1])
		must(err)
	}
	if r, err := svc.CreateTransaction(ctx, mk(withKey(key1))); err != nil || !r.Replayed || r.ID != res1.ID || scalar("SELECT count(*) FROM transactions WHERE id=?", res1.ID) != 0 {
		t.Fatalf("replay after delete = %+v, %v", r, err)
	}
	if _, err := svc.CreateTransaction(ctx, mk(withKey(key1), func(i *txIn) { i.AmountCents = ip(9999) })); !errors.Is(err, transactions.ErrIdempotencyConflict) {
		t.Fatalf("conflict after delete err = %v", err)
	}

	freshCat, concKey, start := mkCat("Fresh", transactions.GroupExpense), uuid.NewString(), make(chan struct{})
	useFresh := func(i *txIn) { i.CategoryID = freshCat.ID }
	var out [6]concOut
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() {
			<-start
			amt, k, cp := int64(500), concKey, "  Corner   Market "
			if i >= 4 {
				amt = 600
			} else if i%2 == 1 {
				k, cp = strings.ToUpper(concKey), "corner market"
			}
			r, e := svc.CreateTransaction(ctx, mk(useFresh, withKey(k), func(in *txIn) { in.AmountCents, in.CounterpartyName = ip(amt), cp }))
			out[i] = concOut{amt, r, e}
		})
	}
	close(start)
	wg.Wait()
	var created, replayed, conflicts int
	var firstID string
	var winAmt int64
	for _, o := range out {
		if o.err == nil && !o.res.Replayed {
			created, firstID, winAmt = created+1, o.res.ID, o.amt
		}
	}
	for _, o := range out {
		if o.amt == winAmt && o.err == nil && o.res.Replayed && o.res.ID == firstID {
			replayed++
		} else if o.amt != winAmt && errors.Is(o.err, transactions.ErrIdempotencyConflict) {
			conflicts++
		}
	}
	if created != 1 || (winAmt == 500 && (replayed != 3 || conflicts != 2)) || (winAmt == 600 && (replayed != 1 || conflicts != 4)) {
		t.Fatalf("concurrent win=%d: %d/%d/%d", winAmt, created, replayed, conflicts)
	}

	for _, k := range []string{"", "not-a-uuid", strings.ReplaceAll(uuid.NewString(), "-", ""), "11111111-1111-1111-8111-111111111111", "11111111-1111-4111-0111-111111111111", "11111111-1111-4111-c111-111111111111"} {
		if _, err := svc.CreateTransaction(ctx, mk(useFresh, withKey(k))); !errors.Is(err, transactions.ErrInvalidIdempotencyKey) {
			t.Fatalf("bad key %q err = %v", k, err)
		}
	}
	for _, m := range []txMut{
		func(i *txIn) {
			i.AmountCents, i.TransactionDate, i.Notes = ip(1), "1900-01-01", sp(strings.Repeat("🍕", 4000))
		},
		func(i *txIn) {
			i.AmountCents, i.TransactionDate, i.CounterpartyName = ip(999_999_999), "2100-12-31", strings.Repeat("🍕", 200)
		},
	} {
		_, err := svc.CreateTransaction(ctx, mk(useFresh, m))
		must(err)
	}
	for _, tc := range []struct {
		f, c string
		m    txMut
	}{
		{"type", "invalid_type", func(i *txIn) { i.Type = transactions.TransactionType("transfer") }},
		{"amount_cents", "out_of_range", func(i *txIn) { i.AmountCents = ip(0) }},
		{"amount_cents", "out_of_range", func(i *txIn) { i.AmountCents = ip(1_000_000_000) }},
		{"transaction_date", "out_of_range", func(i *txIn) { i.TransactionDate = "1899-12-31" }},
		{"transaction_date", "out_of_range", func(i *txIn) { i.TransactionDate = "2101-01-01" }},
		{"transaction_date", "invalid_date", func(i *txIn) { i.TransactionDate = "1900-02-29" }},
		{"counterparty_name", "too_long", func(i *txIn) { i.CounterpartyName = strings.Repeat("e\u0301", 201) }},
		{"notes", "too_long", func(i *txIn) { i.Notes = sp(strings.Repeat("🍕", 4001)) }},
		{"notes", "invalid_notes", func(i *txIn) { i.Notes = sp("bad\x00note") }},
	} {
		_, err := svc.CreateTransaction(ctx, mk(useFresh, tc.m))
		requireFieldError(t, err, transactions.FieldError{Field: tc.f, Code: tc.c})
	}
	_, err = svc.CreateTransaction(ctx, txIn{IdempotencyKey: uuid.NewString()})
	var vErr *transactions.ValidationError
	for _, want := range []string{"type", "amount_cents", "currency", "transaction_date", "category_id", "counterparty_name"} {
		if !errors.As(err, &vErr) || !slices.Contains(vErr.Errors, transactions.FieldError{Field: want, Code: "required"}) {
			t.Fatalf("missing required %s in %v", want, err)
		}
	}

	cats := map[transactions.CategoryGroup]transactions.Category{
		transactions.GroupIncome:     mkCat("Equity compensation", transactions.GroupIncome),
		transactions.GroupExpense:    mkCat("Business Trip", transactions.GroupExpense),
		transactions.GroupInvestment: mkCat("Investments", transactions.GroupInvestment),
	}
	multi := []struct {
		typ, conflict transactions.TransactionType
		g             transactions.CategoryGroup
		date, cp, id  string
		cents         int64
	}{
		{transactions.TypeIncome, transactions.TypeExpense, transactions.GroupIncome, "2026-02-05", "Northwind GmbH", "", 150000},
		{transactions.TypeExpense, transactions.TypeRefund, transactions.GroupExpense, "2026-01-20", "EuroRail", "", 32000},
		{transactions.TypeRefund, transactions.TypeExpense, transactions.GroupExpense, "2026-02-03", "Northwind GmbH", "", 16000},
		{transactions.TypeInvestmentContribution, transactions.TypeInvestmentWithdrawal, transactions.GroupInvestment, "2026-01-28", "Broker Direct", "", 200000},
		{transactions.TypeInvestmentWithdrawal, transactions.TypeInvestmentContribution, transactions.GroupInvestment, "2027-06-15", "Broker Direct", "", 45000},
	}
	for i := range multi {
		tc := &multi[i]
		in := txIn{IdempotencyKey: uuid.NewString(), Type: tc.typ, AmountCents: ip(tc.cents), Currency: "EUR", TransactionDate: tc.date, CategoryID: cats[tc.g].ID, CounterpartyName: tc.cp}
		res, err := svc.CreateTransaction(ctx, in)
		must(err)
		if res.Replayed {
			t.Fatalf("%s unexpectedly replayed", tc.typ)
		}
		tc.id = res.ID
		if r, err := svc.CreateTransaction(ctx, in); err != nil || !r.Replayed || r.ID != res.ID {
			t.Fatalf("%s replay = %+v, %v", tc.typ, r, err)
		}
		in.Type = tc.conflict
		if _, err := svc.CreateTransaction(ctx, in); !errors.Is(err, transactions.ErrIdempotencyConflict) {
			t.Fatalf("%s type-change conflict err = %v", tc.typ, err)
		}
	}
	for _, tc := range multi {
		var gotType, gotCur, gotDate, gotCat, gotCP string
		var gotCents int64
		must(db.Reader().QueryRowContext(ctx, "SELECT t.transaction_type,t.amount_cents,t.currency,t.transaction_date,t.category_id,c.name FROM transactions t JOIN counterparties c ON c.id=t.counterparty_id WHERE t.id=? AND t.deleted_at IS NULL", tc.id).Scan(&gotType, &gotCents, &gotCur, &gotDate, &gotCat, &gotCP))
		if gotType != string(tc.typ) || gotCents != tc.cents || gotCur != "EUR" || gotDate != tc.date || gotCat != cats[tc.g].ID || gotCP != tc.cp {
			t.Fatalf("%s stored = %q %d %q %q %q %q", tc.typ, gotType, gotCents, gotCur, gotDate, gotCat, gotCP)
		}
	}
}
