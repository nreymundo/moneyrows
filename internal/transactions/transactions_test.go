package transactions_test

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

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

func txTestHelpers(t *testing.T, svc *transactions.Service) (func(error), func(string, transactions.CategoryGroup) transactions.Category) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	mkCat := func(name string, g transactions.CategoryGroup) transactions.Category {
		t.Helper()
		c, err := svc.CreateCategory(t.Context(), name, g)
		must(err)
		return c
	}
	return must, mkCat
}

func TestCreateTransactionAtomicityReplayAndBounds(t *testing.T) {
	t.Parallel()
	db, svc, _, _ := openTestService(t)
	ctx := t.Context()
	must, mkCat := txTestHelpers(t, svc)
	scalar := func(q string, args ...any) (n int64) {
		must(db.Writer().QueryRowContext(ctx, q, args...).Scan(&n))
		return n
	}
	expCat, incCat, archCat := mkCat("Groceries", transactions.GroupExpense), mkCat("Salary", transactions.GroupIncome), mkCat("Old Food", transactions.GroupExpense)
	_, err := db.Writer().ExecContext(ctx, "UPDATE categories SET archived_at=1700000000000 WHERE id=?", archCat.ID)
	must(err)

	key1 := uuid.NewString()
	mk := func(mut ...txMut) txIn {
		in := txIn{IdempotencyKey: uuid.NewString(), Type: transactions.TypeExpense, AmountCents: ip(1250), Currency: "EUR", TransactionDate: "2026-01-15", CategoryID: expCat.ID, CounterpartyName: sp("  Cafe\u0301\t Shop  ")}
		for _, m := range mut {
			m(&in)
		}
		return in
	}
	withKey := func(k string) txMut { return func(i *txIn) { i.IdempotencyKey = k } }

	for _, badCat := range []string{uuid.NewString(), archCat.ID, incCat.ID, "not-a-uuid"} {
		_, err := svc.CreateTransaction(ctx, mk(withKey(key1), func(i *txIn) { i.CategoryID, i.CounterpartyName = badCat, sp("No Persist") }))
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

	if r, err := svc.CreateTransaction(ctx, mk(withKey(key1), func(i *txIn) { i.CounterpartyName, i.Notes = sp(" CAFÉ   SHOP "), sp("") })); err != nil || !r.Replayed || r.ID != res1.ID {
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

	for _, s := range [][2]string{{"UPDATE categories SET name='Food',normalized_name='food',archived_at=1700000000000 WHERE id=?", expCat.ID}, {"UPDATE counterparties SET name='Renamed',normalized_name='renamed' WHERE id=?", cpID}} {
		_, err = db.Writer().ExecContext(ctx, s[0], s[1])
		must(err)
	}
	etag1, err := svc.TrashTransaction(ctx, res1.ID, `"1"`)
	must(err)
	if r, err := svc.CreateTransaction(ctx, mk(withKey(key1))); err != nil || !r.Replayed || r.ID != res1.ID || scalar("SELECT count(*) FROM transactions WHERE id=? AND deleted_at IS NOT NULL", res1.ID) != 1 {
		t.Fatalf("replay after trash = %+v, %v", r, err)
	}
	if _, err := svc.GetTransaction(ctx, res1.ID); !errors.Is(err, transactions.ErrNotFound) {
		t.Fatalf("replay resurrected trashed transaction: %v", err)
	}
	must(svc.DeleteTransaction(ctx, res1.ID, etag1))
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
			r, e := svc.CreateTransaction(ctx, mk(useFresh, withKey(k), func(in *txIn) { in.AmountCents, in.CounterpartyName = ip(amt), sp(cp) }))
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
			i.AmountCents, i.TransactionDate, i.CounterpartyName = ip(999_999_999), "2100-12-31", sp(strings.Repeat("🍕", 200))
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
		{"counterparty_name", "too_long", func(i *txIn) { i.CounterpartyName = sp(strings.Repeat("e\u0301", 201)) }},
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
		in := txIn{IdempotencyKey: uuid.NewString(), Type: tc.typ, AmountCents: ip(tc.cents), Currency: "EUR", TransactionDate: tc.date, CategoryID: cats[tc.g].ID, CounterpartyName: sp(tc.cp)}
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

	var euroID string
	must(db.Reader().QueryRowContext(ctx, "SELECT id FROM counterparties WHERE name='EuroRail'").Scan(&euroID))
	useExp := func(i *txIn) {
		i.CategoryID, i.AmountCents, i.TransactionDate = cats[transactions.GroupExpense].ID, ip(2500), "2026-02-10"
	}
	byID := func(id string, mut ...txMut) txIn {
		return mk(append([]txMut{useExp, func(i *txIn) { i.CounterpartyName, i.CounterpartyID = nil, sp(id) }}, mut...)...)
	}
	byName := func(name string, mut ...txMut) txIn {
		return mk(append([]txMut{useExp, func(i *txIn) { i.CounterpartyName = sp(name) }}, mut...)...)
	}
	idKey := uuid.NewString()
	_, err = svc.CreateTransaction(ctx, byID(uuid.NewString(), withKey(idKey), func(i *txIn) { i.CategoryID = uuid.NewString() }))
	requireFieldError(t, err, transactions.FieldError{Field: "category_id", Code: "invalid_category"})
	requireFieldError(t, err, transactions.FieldError{Field: "counterparty_id", Code: "invalid_counterparty"})
	for _, badID := range []string{"not-a-uuid", strings.ToUpper(euroID), uuid.NewString()} {
		_, err = svc.CreateTransaction(ctx, byID(badID, withKey(idKey)))
		requireFieldError(t, err, transactions.FieldError{Field: "counterparty_id", Code: "invalid_counterparty"})
	}
	_, err = svc.CreateTransaction(ctx, byID("", withKey(idKey)))
	requireFieldError(t, err, transactions.FieldError{Field: "counterparty_id", Code: "required"})
	for _, both := range [][2]string{{euroID, "EuroRail"}, {euroID, ""}, {"", "EuroRail"}} {
		_, err = svc.CreateTransaction(ctx, byID(both[0], withKey(idKey), func(i *txIn) { i.CounterpartyName = sp(both[1]) }))
		if !errors.Is(err, transactions.ErrConflictingCounterparty) {
			t.Fatalf("both %v err = %v", both, err)
		}
	}

	idRes, err := svc.CreateTransaction(ctx, byID(euroID, withKey(idKey)))
	must(err)
	if idRes.Replayed {
		t.Fatalf("unexpected replay for id save: %+v", idRes)
	}
	_, err = db.Writer().ExecContext(ctx, "UPDATE counterparties SET name='EuroRail Express', normalized_name='eurorail express' WHERE id=?", euroID)
	must(err)
	renamedRes, err := svc.CreateTransaction(ctx, byID(euroID))
	must(err)
	var renamedGot string
	must(db.Reader().QueryRowContext(ctx, "SELECT c.name FROM transactions t JOIN counterparties c ON c.id=t.counterparty_id WHERE t.id=?", renamedRes.ID).Scan(&renamedGot))
	if renamedGot != "EuroRail Express" {
		t.Fatalf("renamed counterparty = %q, want EuroRail Express", renamedGot)
	}
	for _, name := range []string{"EuroRail", "EuroRail Express"} {
		if _, err := svc.CreateTransaction(ctx, byName(name, withKey(idKey))); !errors.Is(err, transactions.ErrIdempotencyConflict) {
			t.Fatalf("name replay %q against id commit err = %v", name, err)
		}
	}
	idTrashTag, err := svc.TrashTransaction(ctx, idRes.ID, `"1"`)
	must(err)
	must(svc.DeleteTransaction(ctx, idRes.ID, idTrashTag))
	if r, err := svc.CreateTransaction(ctx, byID(euroID, withKey(idKey))); err != nil || !r.Replayed || r.ID != idRes.ID {
		t.Fatalf("id replay after rename+delete = %+v, %v", r, err)
	}
	nameKey := uuid.NewString()
	nameRes, err := svc.CreateTransaction(ctx, byName("EuroRail Express", withKey(nameKey)))
	must(err)
	if _, err := svc.CreateTransaction(ctx, byID(euroID, withKey(nameKey))); !errors.Is(err, transactions.ErrIdempotencyConflict) || nameRes.Replayed {
		t.Fatalf("id replay against name commit err = %v, res = %+v", err, nameRes)
	}
}

func TestEntrySuggestionsRankingAndExclusions(t *testing.T) {
	t.Parallel()
	db, svc, _, now := openTestService(t)
	ctx := t.Context()
	must, mkCat := txTestHelpers(t, svc)
	record := func(atSec int64, typ transactions.TransactionType, date, catID, cp string) string {
		*now = time.Unix(atSec, 0).UTC()
		res, err := svc.CreateTransaction(ctx, txIn{
			IdempotencyKey: uuid.NewString(), Type: typ, AmountCents: ip(1000), Currency: "EUR",
			TransactionDate: date, CategoryID: catID, CounterpartyName: sp(cp),
		})
		must(err)
		return res.ID
	}

	empty, err := svc.EntrySuggestions(ctx)
	must(err)
	if len(empty.RecentCounterpartyIDs) != 0 || len(empty.Counterparties) != 0 ||
		len(empty.RecentCategoryIDs.Income) != 0 || len(empty.RecentCategoryIDs.Expense) != 0 || len(empty.RecentCategoryIDs.Investment) != 0 {
		t.Fatalf("expected empty suggestions, got %+v", empty)
	}

	expCats := []transactions.Category{
		mkCat("Dining", transactions.GroupExpense),
		mkCat("Groceries", transactions.GroupExpense),
		mkCat("Health", transactions.GroupExpense),
		mkCat("Travel", transactions.GroupExpense),
		mkCat("Utilities", transactions.GroupExpense),
		mkCat("Books", transactions.GroupExpense),
		mkCat("Archived Food", transactions.GroupExpense),
		mkCat("Unused Expense", transactions.GroupExpense),
	}
	incCat := mkCat("Salary", transactions.GroupIncome)
	invCat := mkCat("Index Fund", transactions.GroupInvestment)

	record(100, transactions.TypeExpense, "2026-01-10", expCats[5].ID, "Old Shop")
	record(150, transactions.TypeExpense, "2099-12-31", expCats[0].ID, "Future Merchant")
	record(200, transactions.TypeRefund, "2026-01-06", expCats[1].ID, "Alpha Refunds")
	record(250, transactions.TypeExpense, "2026-01-04", expCats[6].ID, "Archived Cat Shop")
	record(300, transactions.TypeInvestmentContribution, "2026-01-07", invCat.ID, "Broker Beta")
	record(350, transactions.TypeIncome, "2026-01-05", incCat.ID, "Zeta Payroll")
	record(400, transactions.TypeInvestmentWithdrawal, "2026-01-08", invCat.ID, "Broker Alpha")
	record(400, transactions.TypeExpense, "2026-01-03", expCats[4].ID, "Alpha Refunds")
	record(400, transactions.TypeExpense, "2026-01-09", expCats[2].ID, "Corner Market")
	record(500, transactions.TypeRefund, "2026-01-02", expCats[3].ID, "Corner Market")
	record(550, transactions.TypeExpense, "2026-01-04", expCats[6].ID, "Old Shop")
	trashedID := record(900, transactions.TypeExpense, "2026-01-12", expCats[5].ID, "Trashed Only")
	trashedLatestCP := record(950, transactions.TypeExpense, "2026-01-12", expCats[0].ID, "Future Merchant")
	_, err = db.Writer().ExecContext(ctx, "UPDATE transactions SET deleted_at=999000 WHERE id IN (?,?)", trashedID, trashedLatestCP)
	must(err)
	_, err = db.Writer().ExecContext(ctx, "UPDATE categories SET archived_at=999000 WHERE id=?", expCats[6].ID)
	must(err)

	got, err := svc.EntrySuggestions(ctx)
	must(err)

	cpByID := make(map[string]string, len(got.Counterparties))
	dirNames := make([]string, len(got.Counterparties))
	for i, c := range got.Counterparties {
		cpByID[c.ID], dirNames[i] = c.Name, c.Name
	}
	recentCPNames := make([]string, len(got.RecentCounterpartyIDs))
	for i, id := range got.RecentCounterpartyIDs {
		recentCPNames[i] = cpByID[id]
	}
	wantRecentCP := []string{"Old Shop", "Corner Market", "Alpha Refunds", "Broker Alpha", "Zeta Payroll"}
	if !slices.Equal(recentCPNames, wantRecentCP) {
		t.Fatalf("recent counterparties = %v, want %v", recentCPNames, wantRecentCP)
	}
	wantRecentExp := []string{expCats[3].ID, expCats[2].ID, expCats[4].ID, expCats[1].ID, expCats[0].ID}
	if !slices.Equal(got.RecentCategoryIDs.Expense, wantRecentExp) ||
		!slices.Equal(got.RecentCategoryIDs.Income, []string{incCat.ID}) ||
		!slices.Equal(got.RecentCategoryIDs.Investment, []string{invCat.ID}) {
		t.Fatalf("recent category IDs = %+v", got.RecentCategoryIDs)
	}
	wantDir := []string{"Alpha Refunds", "Archived Cat Shop", "Broker Alpha", "Broker Beta", "Corner Market", "Future Merchant", "Old Shop", "Trashed Only", "Zeta Payroll"}
	if !slices.Equal(dirNames, wantDir) {
		t.Fatalf("counterparties directory = %v, want %v", dirNames, wantDir)
	}
}

func TestListTransactionsOrderingPaginationFiltersAndValidation(t *testing.T) {
	t.Parallel()
	db, svc, _, now := openTestService(t)
	ctx := t.Context()
	must, mkCat := txTestHelpers(t, svc)
	list := func(in transactions.ListTransactionsInput) transactions.TransactionList {
		t.Helper()
		res, err := svc.ListTransactions(ctx, in)
		must(err)
		return res
	}
	if empty := list(transactions.ListTransactionsInput{}); len(empty.Transactions) != 0 || empty.TotalCount != 0 || empty.Page != 1 || empty.PageSize != 25 {
		t.Fatalf("empty list = %+v", empty)
	}

	expCat, archCat, incCat, invCat := mkCat("Groceries", transactions.GroupExpense), mkCat("Archived Travel", transactions.GroupExpense), mkCat("Salary", transactions.GroupIncome), mkCat("Index Fund", transactions.GroupInvestment)
	record := func(atMs int64, typ transactions.TransactionType, date, catID, cp string, cents int64, notes string) string {
		*now = time.UnixMilli(atMs).UTC()
		res, err := svc.CreateTransaction(ctx, txIn{IdempotencyKey: uuid.NewString(), Type: typ, AmountCents: ip(cents), Currency: "EUR", TransactionDate: date, CategoryID: catID, CounterpartyName: sp(cp), Notes: sp(notes)})
		must(err)
		return res.ID
	}
	oldID := record(1_000, transactions.TypeExpense, "1900-01-01", archCat.ID, "Old Store", 100, "Historical note")
	tieA := record(2_000, transactions.TypeExpense, "2026-01-15", expCat.ID, "Beta Shop", 2000, "")
	tieB := record(2_000, transactions.TypeRefund, "2026-01-15", expCat.ID, "Alpha Shop", 500, "Partial refund")
	tieC := record(2_000, transactions.TypeIncome, "2026-01-15", incCat.ID, "Zeta Corp", 50000, "")
	tieLater := record(3_000, transactions.TypeInvestmentContribution, "2026-01-15", invCat.ID, "Broker One", 15000, "")
	futureID := record(4_000, transactions.TypeInvestmentWithdrawal, "2100-12-31", invCat.ID, "Broker One", 999_999_999, "")
	trashedID := record(5_000, transactions.TypeExpense, "2026-01-15", expCat.ID, "Hidden Shop", 777, "")
	for _, s := range [][2]string{
		{"UPDATE transactions SET deleted_at = 9000 WHERE id = ?", trashedID},
		{"UPDATE categories SET archived_at = 8000 WHERE id = ?", archCat.ID},
		{"UPDATE counterparties SET name = 'Old Store Renamed', normalized_name = 'old store renamed' WHERE name = ?", "Old Store"},
	} {
		_, err := db.Writer().ExecContext(ctx, s[0], s[1])
		must(err)
	}

	sameInstant := []string{tieA, tieB, tieC}
	slices.Sort(sameInstant)
	wantDefault := append([]string{futureID, tieLater}, append(sameInstant, oldID)...)
	var traversed []string
	for page := 1; page <= 4; page++ {
		res := list(transactions.ListTransactionsInput{Page: page, PageSize: 2})
		if res.TotalCount != 6 || res.Page != page || res.PageSize != 2 {
			t.Fatalf("page %d meta = %+v", page, res)
		}
		for _, tx := range res.Transactions {
			traversed = append(traversed, tx.ID)
		}
	}
	if !slices.Equal(traversed, wantDefault) {
		t.Fatalf("traversed IDs = %v, want %v", traversed, wantDefault)
	}
	if r := list(transactions.ListTransactionsInput{DateFrom: "2026-01-15", DateTo: "2026-01-15"}); r.TotalCount != 4 || len(r.Transactions) != 4 {
		t.Fatalf("single day = %+v", r)
	}
	gotOld := list(transactions.ListTransactionsInput{DateFrom: "1900-01-01", DateTo: "1900-01-01"}).Transactions[0]
	if gotOld.ID != oldID || !gotOld.CategoryArchived || gotOld.CategoryName != "Archived Travel" || gotOld.CounterpartyName != "Old Store Renamed" ||
		gotOld.Notes != "Historical note" || gotOld.ETag != `"1"` || !gotOld.CreatedAt.Equal(time.UnixMilli(1_000).UTC()) || !gotOld.UpdatedAt.Equal(gotOld.CreatedAt) {
		t.Fatalf("old item = %+v", gotOld)
	}
	_, err := db.Writer().ExecContext(ctx, "UPDATE transactions SET revision = 2 WHERE id = ?", oldID)
	must(err)
	if rev2 := list(transactions.ListTransactionsInput{DateTo: "1900-01-01"}).Transactions[0]; rev2.ETag != `"2"` || !rev2.UpdatedAt.Equal(gotOld.UpdatedAt) {
		t.Fatalf("revision ETag independence failed: %+v", rev2)
	}
	if noMatch := list(transactions.ListTransactionsInput{DateFrom: "2020-01-01", DateTo: "2020-12-31"}); noMatch.TotalCount != 0 || len(noMatch.Transactions) != 0 {
		t.Fatalf("empty range = %+v", noMatch)
	}
	byAmt := list(transactions.ListTransactionsInput{SortBy: transactions.SortByAmountCents, SortDir: transactions.SortAsc})
	gotAmts := make([]int64, len(byAmt.Transactions))
	for i, tx := range byAmt.Transactions {
		gotAmts[i] = tx.AmountCents
	}
	if !slices.Equal(gotAmts, []int64{100, 500, 2000, 15000, 50000, 999_999_999}) {
		t.Fatalf("amount asc = %v", gotAmts)
	}
	if byCP := list(transactions.ListTransactionsInput{SortBy: transactions.SortByCounterparty, SortDir: transactions.SortAsc}).Transactions; byCP[0].CounterpartyName != "Alpha Shop" || byCP[len(byCP)-1].CounterpartyName != "Zeta Corp" {
		t.Fatalf("counterparty asc = %+v", byCP)
	}
	if byDate := list(transactions.ListTransactionsInput{SortBy: transactions.SortByTransactionDate, SortDir: transactions.SortAsc}).Transactions; byDate[0].ID != oldID || byDate[len(byDate)-1].ID != futureID {
		t.Fatalf("date asc = %+v", byDate)
	}
	for _, tc := range []struct {
		in   transactions.ListTransactionsInput
		f, c string
	}{
		{transactions.ListTransactionsInput{DateFrom: "2026-02-29"}, "date_from", "invalid_date"},
		{transactions.ListTransactionsInput{DateFrom: "1899-12-31"}, "date_from", "out_of_range"},
		{transactions.ListTransactionsInput{DateTo: "2101-01-01"}, "date_to", "out_of_range"},
		{transactions.ListTransactionsInput{DateFrom: "2026-02-01", DateTo: "2026-01-01"}, "date_to", "invalid_range"},
		{transactions.ListTransactionsInput{SortBy: transactions.SortBy("notes")}, "sort_by", "invalid_sort_by"},
		{transactions.ListTransactionsInput{SortDir: transactions.SortDir("up")}, "sort_dir", "invalid_sort_dir"},
		{transactions.ListTransactionsInput{Page: -1}, "page", "out_of_range"},
		{transactions.ListTransactionsInput{Page: 1_000_001}, "page", "out_of_range"},
		{transactions.ListTransactionsInput{PageSize: -1}, "page_size", "out_of_range"},
		{transactions.ListTransactionsInput{PageSize: 101}, "page_size", "out_of_range"},
	} {
		_, err := svc.ListTransactions(ctx, tc.in)
		requireFieldError(t, err, transactions.FieldError{Field: tc.f, Code: tc.c})
	}
	*now = time.UnixMilli(20_000).UTC()
	for _, id := range []string{oldID, tieA, tieB, tieC, tieLater} {
		etag := `"1"`
		if id == oldID {
			etag = `"2"`
		}
		_, err := svc.TrashTransaction(ctx, id, etag)
		must(err)
	}
	*now = time.UnixMilli(30_000).UTC()
	_, err = svc.TrashTransaction(ctx, futureID, `"1"`)
	must(err)
	wantTrash := append([]string{futureID, tieLater}, append(sameInstant, oldID, trashedID)...)
	var gotTrash []string
	for page := 1; page <= 4; page++ {
		res := list(transactions.ListTransactionsInput{Trash: true, Page: page, PageSize: 2})
		if res.TotalCount != 7 || res.Page != page || res.PageSize != 2 {
			t.Fatalf("trash page %d meta = %+v", page, res)
		}
		for _, tx := range res.Transactions {
			if tx.DeletedAt == nil || (tx.ID == oldID && !tx.CategoryArchived) {
				t.Fatalf("bad trash item = %+v", tx)
			}
			gotTrash = append(gotTrash, tx.ID)
		}
	}
	if !slices.Equal(gotTrash, wantTrash) {
		t.Fatalf("trash order = %v, want %v", gotTrash, wantTrash)
	}
}

func TestTrashRaceAndEntryRecency(t *testing.T) {
	t.Parallel()
	db, svc, _, now := openTestService(t)
	ctx := t.Context()
	must, mkCat := txTestHelpers(t, svc)

	t0 := time.Date(2026, time.January, 15, 10, 0, 0, 0, time.UTC)
	*now = t0
	cat := mkCat("Groceries", transactions.GroupExpense)
	created, err := svc.CreateTransaction(ctx, txIn{
		IdempotencyKey: uuid.NewString(), Type: transactions.TypeExpense, AmountCents: ip(2450),
		Currency: "EUR", TransactionDate: "2026-01-15", CategoryID: cat.ID, CounterpartyName: sp("Corner Market"),
	})
	must(err)

	t1 := t0.Add(2 * time.Hour)
	*now = t1
	var tags [2]string
	var errs [2]error
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range tags {
		wg.Go(func() { <-start; tags[i], errs[i] = svc.TrashTransaction(ctx, created.ID, `"1"`) })
	}
	close(start)
	wg.Wait()
	var okCount, staleCount int
	var trashedETag string
	for i := range tags {
		if errs[i] == nil {
			okCount++
			trashedETag = tags[i]
		} else if errors.Is(errs[i], transactions.ErrPreconditionFailed) {
			staleCount++
		}
	}
	if okCount != 1 || staleCount != 1 || trashedETag != `"2"` {
		t.Fatalf("concurrent trash ok=%d stale=%d etag=%q errs=%v", okCount, staleCount, trashedETag, errs)
	}

	sug, err := svc.EntrySuggestions(ctx)
	must(err)
	if len(sug.RecentCounterpartyIDs) != 0 || len(sug.RecentCategoryIDs.Expense) != 0 {
		t.Fatalf("trashed leaked into recent choices: %+v", sug)
	}
	cpID := sug.Counterparties[0].ID
	_, err = db.Writer().ExecContext(ctx, "UPDATE categories SET archived_at = 1768478400000 WHERE id = ?", cat.ID)
	must(err)

	*now = t1.Add(3 * time.Hour)
	restoredTag, err := svc.RestoreTransaction(ctx, created.ID, `"2"`)
	must(err)
	if restoredTag != `"3"` {
		t.Fatalf("restored etag = %q, want \"3\"", restoredTag)
	}
	sugAfter, err := svc.EntrySuggestions(ctx)
	must(err)
	if !slices.Equal(sugAfter.RecentCounterpartyIDs, []string{cpID}) || len(sugAfter.RecentCategoryIDs.Expense) != 0 {
		t.Fatalf("suggestions after restore with archived category = %+v", sugAfter)
	}

	trashTag2, err := svc.TrashTransaction(ctx, created.ID, `"3"`)
	must(err)
	var delErrs [2]error
	delStart := make(chan struct{})
	var delWg sync.WaitGroup
	for i := range delErrs {
		delWg.Go(func() { <-delStart; delErrs[i] = svc.DeleteTransaction(ctx, created.ID, trashTag2) })
	}
	close(delStart)
	delWg.Wait()
	if (delErrs[0] == nil) == (delErrs[1] == nil) || (!errors.Is(delErrs[0], transactions.ErrNotFound) && !errors.Is(delErrs[1], transactions.ErrNotFound)) {
		t.Fatalf("concurrent delete errs = %v", delErrs)
	}
	refs, err := svc.ListReferences(ctx)
	must(err)
	if len(refs.Categories) != 1 || refs.Categories[0].ID != cat.ID || refs.Categories[0].InUse || len(refs.Counterparties) != 1 || refs.Counterparties[0].ID != cpID || refs.Counterparties[0].InUse {
		t.Fatalf("refs after permanent delete = %+v", refs)
	}
}

func TestUpdateTransactionAtomicityAndLifecycle(t *testing.T) {
	t.Parallel()
	db, svc, _, now := openTestService(t)
	ctx := t.Context()
	must, mkCat := txTestHelpers(t, svc)
	exec := func(q string, args ...any) { _, err := db.Writer().ExecContext(ctx, q, args...); must(err) }

	expCat, archCat, incCat := mkCat("Groceries", transactions.GroupExpense), mkCat("Old Dining", transactions.GroupExpense), mkCat("Salary", transactions.GroupIncome)
	*now = time.Date(2026, time.January, 10, 8, 0, 0, 0, time.UTC)
	created1, err := svc.CreateTransaction(ctx, txIn{IdempotencyKey: uuid.NewString(), Type: transactions.TypeExpense, AmountCents: ip(4500), Currency: "EUR", TransactionDate: "1900-01-01", CategoryID: archCat.ID, CounterpartyName: sp("Café One"), Notes: sp("Original note")})
	must(err)
	created2, err := svc.CreateTransaction(ctx, txIn{IdempotencyKey: uuid.NewString(), Type: transactions.TypeExpense, AmountCents: ip(1200), Currency: "EUR", TransactionDate: "2026-01-10", CategoryID: expCat.ID, CounterpartyName: sp("Café One")})
	must(err)
	exec("UPDATE categories SET archived_at = 1700000000000 WHERE id = ?", archCat.ID)

	got, err := svc.GetTransaction(ctx, created1.ID)
	must(err)
	origCreated := got.CreatedAt
	base := func() transactions.UpdateTransactionInput {
		return transactions.UpdateTransactionInput{ID: created1.ID, IfMatch: got.ETag, CreateTransactionInput: txIn{Type: got.Type, AmountCents: ip(got.AmountCents), Currency: "EUR", TransactionDate: got.TransactionDate, CategoryID: got.CategoryID, CounterpartyID: sp(got.CounterpartyID), Notes: sp(got.Notes)}}
	}

	*now = origCreated.Add(time.Hour)
	in := base()
	in.CounterpartyID, in.CounterpartyName = nil, sp(" CAFÉ   ONE ")
	if same, err := svc.UpdateTransaction(ctx, in); err != nil || same.ETag != `"1"` || !same.UpdatedAt.Equal(origCreated) || same.CounterpartyID != got.CounterpartyID {
		t.Fatalf("unchanged save = %+v, %v", same, err)
	}

	badType := base()
	badType.Type, badType.CounterpartyID, badType.CounterpartyName = transactions.TypeIncome, nil, sp("Never Created")
	_, err = svc.UpdateTransaction(ctx, badType)
	requireFieldError(t, err, transactions.FieldError{Field: "category_id", Code: "invalid_category"})

	exec("CREATE TRIGGER fail_tx_upd BEFORE UPDATE ON transactions BEGIN SELECT RAISE(ABORT, 'inject_fail'); END")
	rb := base()
	rb.CounterpartyID, rb.CounterpartyName = nil, sp("Rollback CP")
	if _, err := svc.UpdateTransaction(ctx, rb); err == nil {
		t.Fatal("expected injected update failure")
	}
	exec("DROP TRIGGER fail_tx_upd")
	var cpCount int64
	if must(db.Reader().QueryRowContext(ctx, "SELECT count(*) FROM counterparties").Scan(&cpCount)); cpCount != 1 {
		t.Fatalf("failed validation or rollback persisted a counterparty: %d", cpCount)
	}

	ret := base()
	ret.Type = transactions.TypeRefund
	if got, err = svc.UpdateTransaction(ctx, ret); err != nil || got.Type != transactions.TypeRefund || got.CategoryID != archCat.ID || !got.CategoryArchived || got.ETag != `"2"` || !got.CreatedAt.Equal(origCreated) || !got.UpdatedAt.Equal(*now) {
		t.Fatalf("retained archived refund = %+v, %v", got, err)
	}

	full := base()
	full.Type, full.AmountCents, full.TransactionDate, full.CategoryID, full.CounterpartyID, full.CounterpartyName, full.Notes = transactions.TypeIncome, ip(999_999_999), "2100-12-31", incCat.ID, nil, sp("  Broker\tDirect  "), nil
	prevUpd := got.UpdatedAt
	if got, err = svc.UpdateTransaction(ctx, full); err != nil || got.Type != transactions.TypeIncome || got.AmountCents != 999_999_999 || got.TransactionDate != "2100-12-31" || got.CategoryArchived || got.CounterpartyName != "Broker Direct" || got.Notes != "" || got.ETag != `"3"` || !got.CreatedAt.Equal(origCreated) || !got.UpdatedAt.After(prevUpd) {
		t.Fatalf("same-ms full edit = %+v, %v", got, err)
	}
	if other, err := svc.GetTransaction(ctx, created2.ID); err != nil || other.CounterpartyName != "Café One" || other.ETag != `"1"` {
		t.Fatalf("sibling mutated: %+v, %v", other, err)
	}
}

func TestEmptyTrashAtomicityActiveProtectionAndAssociations(t *testing.T) {
	t.Parallel()
	db, svc, _, _ := openTestService(t)
	ctx := t.Context()
	must, mkCat := txTestHelpers(t, svc)
	exec := func(q string, args ...any) { _, err := db.Writer().ExecContext(ctx, q, args...); must(err) }

	sharedCat := mkCat("Groceries", transactions.GroupExpense)
	trashOnlyCat := mkCat("Old Dining", transactions.GroupExpense)
	mk := func(key, catID, cp string, cents int64) txIn {
		return txIn{IdempotencyKey: key, Type: transactions.TypeExpense, AmountCents: ip(cents), Currency: "EUR", TransactionDate: "2026-01-15", CategoryID: catID, CounterpartyName: sp(cp)}
	}
	actRes, err := svc.CreateTransaction(ctx, mk(uuid.NewString(), sharedCat.ID, "Shared Shop", 1000))
	must(err)
	k1, k2 := uuid.NewString(), uuid.NewString()
	in1, in2 := mk(k1, sharedCat.ID, "Shared Shop", 2000), mk(k2, trashOnlyCat.ID, "Trash Only Shop", 3000)
	t1, err := svc.CreateTransaction(ctx, in1)
	must(err)
	t2, err := svc.CreateTransaction(ctx, in2)
	must(err)
	exec("UPDATE categories SET archived_at = 1700000000000 WHERE id = ?", trashOnlyCat.ID)
	_, err = svc.TrashTransaction(ctx, t1.ID, `"1"`)
	must(err)
	_, err = svc.TrashTransaction(ctx, t2.ID, `"1"`)
	must(err)

	exec("CREATE TRIGGER fail_empty_trash BEFORE DELETE ON transactions WHEN (SELECT count(*) FROM transactions WHERE deleted_at IS NOT NULL) = 1 BEGIN SELECT RAISE(ABORT, 'inject_fail'); END")
	if err := svc.EmptyTrash(ctx); err == nil {
		t.Fatal("expected injected empty-trash failure")
	}
	exec("DROP TRIGGER fail_empty_trash")
	if before, err := svc.ListTransactions(ctx, transactions.ListTransactionsInput{Trash: true}); err != nil || before.TotalCount != 2 {
		t.Fatalf("failed empty-trash did not roll back: %+v, %v", before, err)
	}
	must(svc.EmptyTrash(ctx))
	if after, err := svc.ListTransactions(ctx, transactions.ListTransactionsInput{Trash: true}); err != nil || after.TotalCount != 0 {
		t.Fatalf("trash not empty: %+v, %v", after, err)
	}
	if actGot, err := svc.GetTransaction(ctx, actRes.ID); err != nil || actGot.CategoryID != sharedCat.ID || actGot.CounterpartyName != "Shared Shop" || actGot.ETag != `"1"` {
		t.Fatalf("active transaction damaged: %+v, %v", actGot, err)
	}
	in2.AmountCents = ip(3500)
	if _, err := svc.CreateTransaction(ctx, in2); !errors.Is(err, transactions.ErrIdempotencyConflict) {
		t.Fatalf("conflict after empty trash err = %v", err)
	}
	refs, err := svc.ListReferences(ctx)
	must(err)
	if len(refs.Categories) != 2 || len(refs.Counterparties) != 2 {
		t.Fatalf("empty trash cleaned up references automatically: %+v", refs)
	}
	for _, r := range append(refs.Categories, refs.Counterparties...) {
		want := r.ID == sharedCat.ID || r.Name == "Shared Shop"
		if r.InUse != want {
			t.Fatalf("ref %s in_use = %v, want %v", r.Name, r.InUse, want)
		}
	}
}
