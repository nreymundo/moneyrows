package importer_test

import (
	"encoding/csv"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nreymundo/moneyrows/internal/database"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/importer"
	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

const header = "Timestamp,Type,Date,Store,Amount,Category,Notes\n"
const expense = "3/31/2024 23:12:01,Expense,4/1/2024, Café ,\"1,23\",Food,\"a,\r\nb\"\n"
const sale = "4/1/2024 09:00:00,Income,4/1/2024,Broker,12,Investments,\n"
const contribution = "4/1/2024 09:00:00,Expense,4/1/2024,Broker,12,Investments,\n"
const refund = "4/1/2024 09:00:00,Income,4/1/2024,Broker,13,Expense reimbursement,\n"

var format = importer.Format{
	Header: [7]string{"Timestamp", "Type", "Date", "Store", "Amount", "Category", "Notes"},
	Date:   "1/2/2006", Timestamp: "1/2/2006 15:04:05", Zone: "America/New_York",
	Ordinary: []string{"expense/Food", "income/Salary"},
}

func review(t *testing.T, data string, previous *importer.Report) importer.Report {
	t.Helper()
	report, err := importer.Review([]byte(header+data), format, previous, false)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func FuzzCSV(f *testing.F) {
	for _, invalid := range []string{"", "\n" + expense, expense + "\n", "short,row", "\"unfinished", expense + "a,b,c,d,e,f,g\r"} {
		if _, err := importer.Review([]byte(header+invalid), format, nil, false); err == nil {
			f.Fatalf("silently accepted malformed records: %q", invalid)
		}
	}
	f.Add("a,\r\n\"b\"")
	f.Add("\xff")
	f.Fuzz(func(t *testing.T, notes string) {
		var data strings.Builder
		data.WriteString(header)
		w := csv.NewWriter(&data)
		if err := w.Write([]string{"4/1/2024 00:00:00", "Income", "4/1/2024", "Test", "1", "Salary", notes}); err != nil {
			t.Fatal(err)
		}
		w.Flush()
		r, err := importer.Review([]byte(data.String()), format, nil, false)
		if !utf8.ValidString(notes) {
			if err == nil {
				t.Fatal("invalid UTF-8")
			}
			return
		}
		if err != nil || len(r.Rows) != 1 || r.Rows[0].Original.Notes != notes {
			t.Fatalf("lost original value %q: %v", notes, err)
		}
	})
}

func TestReviewBlocksInvalidValuesAndUncertainLocalTimes(t *testing.T) {
	for old, replacements := range map[string][]string{
		"3/31/2024 23:12:01": {"3/10/2024 02:15:00", "11/3/2024 01:15:00", "3/31/2024 23:12:01.1234", ""},
		"4/1/2024":           {"2/30/2024", "12/31/1899", "1/1/2101", "04/01/24"},
		"Café":               {" ", strings.Repeat("😀", 201)},
		"Food":               {"", strings.Repeat("ø", 201)},
		"1,23":               {"-2", "0"},
		"a,\r\nb":            {strings.Repeat("😀", 4001), "\x00"},
		"Expense":            {"Refund", "other"},
	} {
		for _, replacement := range replacements {
			r := review(t, strings.Replace(expense, old, replacement, 1), nil)
			if r.Ready || len(r.Rows[0].Issues) == 0 {
				t.Fatalf("missed invalid %s: %q", old, replacement)
			}
		}
	}
	twelve := format
	twelve.Timestamp = "1/2/2006 3:04:05 PM"
	data := strings.Replace(expense, "23:12:01", "0:30:00 PM", 1)
	if r, err := importer.Review([]byte(header+data), twelve, nil, false); err != nil || r.Ready {
		t.Fatal("zero hour on a twelve-hour clock")
	}
	for _, invalid := range []importer.Format{
		{Header: format.Header, Date: format.Date, Timestamp: format.Timestamp},
		{Header: format.Header, Date: format.Date, Timestamp: format.Timestamp, Zone: "Local"},
		{Zone: "UTC", Header: format.Header},
		{Date: format.Date, Timestamp: format.Timestamp, Zone: "UTC"},
	} {
		if _, err := importer.Review([]byte(header+expense), invalid, nil, false); err == nil {
			t.Fatal("missing or implicit source format")
		}
	}
}

func TestReviewPreservesSourceAndSeparatesCalendarDateFromInstant(t *testing.T) {
	r := review(t, expense, nil)
	row := r.Rows[0]
	if !r.Ready || row.Number != 2 || row.Original.Counterparty != " Café " || row.Original.Amount != "1,23" ||
		row.Expected.Counterparty != "Café" || row.Expected.AmountCents != 123 || row.Expected.Notes != "a,\r\nb" ||
		row.Expected.Date != "2024-04-01" || row.Expected.CreatedAt != "2024-04-01T03:12:01Z" ||
		row.Expected.Type != "expense" || row.Expected.Category != "Food" || row.Expected.Group != "expense" {
		t.Fatalf("%+v", row)
	}
}

func TestHistoricalClassificationsRequireVerifiedProceeds(t *testing.T) {
	r := review(t, sale+contribution+refund, nil)
	if r.Ready || len(r.Rows[0].Issues) == 0 {
		t.Fatal("assumed proceeds")
	}
	d := &r.Rows[0].Decision
	d.Action, d.Reason, d.Proceeds = "keep", "sale", "personal"
	if review(t, sale+contribution+refund, &r).Ready {
		t.Fatal("missing supporting evidence")
	}
	d.Evidence = "Synthetic account statement 1"
	got := review(t, refund+sale+contribution, &r)
	if !got.Ready {
		t.Fatalf("%+v", got)
	}
	if got.Rows[0].Impact.IncomeCents != -1300 || got.Rows[0].Impact.NetExpensesCents != -1300 ||
		got.Rows[1].Impact.NetInvestmentsCents != -1200 || got.Rows[2].Impact.SavingsCents != 1200 {
		t.Fatal("incorrect financial impact")
	}
	for i, want := range []string{"refund/expense/Unclassified reimbursement", "investment_withdrawal/investment/Investments", "investment_contribution/investment/Investments"} {
		tx := got.Rows[i].Expected
		if string(tx.Type)+"/"+string(tx.Group)+"/"+tx.Category != want {
			t.Fatalf("%+v", tx)
		}
	}
	d.Proceeds, d.Evidence = "employer", "Synthetic grant 2"
	got = review(t, sale+contribution+refund, &r)
	if tx := got.Rows[0].Expected; !got.Ready || tx.Type != "income" || tx.Category != "Equity compensation" {
		t.Fatalf("%+v", got)
	}
	for _, name := range []string{"Transfers", "Loan", "Debt", "Dividends", "Interest", "Reimbursement"} {
		data := strings.Replace(sale, "Investments", name, 1)
		unclear := review(t, data, nil)
		unclear.Rows[0].Decision = importer.Decision{Action: "keep", Reason: "unclear"}
		if review(t, data, &unclear).Ready {
			t.Fatal(name)
		}
	}
	equity := strings.Replace(sale, "Investments", "Equity compensation", 1)
	r = review(t, equity, nil)
	r.Rows[0].Decision = importer.Decision{Action: "keep", Reason: "shares"}
	if review(t, equity, &r).Ready {
		t.Fatal("equity compensation without evidence")
	}
	unknown := strings.Replace(sale, "Investments", "Unexpected source", 1)
	if review(t, unknown, nil).Ready {
		t.Fatal("assumed unverified assignment")
	}
}

func importService(t *testing.T) (*database.DB, *transactions.Service, *reports.Service) {
	t.Helper()
	db, err := database.Init(t.Context(), filepath.Join(t.TempDir(), "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	metrics := diagnostics.NewMetrics()
	return db, transactions.NewService(db.Writer(), db.Reader(), time.Now, metrics), reports.NewService(db.Reader(), metrics)
}

func TestImportRechecksReviewBeforeWriting(t *testing.T) {
	db, svc, reporting := importService(t)
	for _, data := range []string{expense + sale, expense + strings.Replace(refund, ",13,", ",0,", 1), expense} {
		checked := review(t, data, nil)
		checked.Ready = true
		if data == expense {
			checked.Rows[0].Expected.AmountCents++
		}
		if _, err := importer.Import(t.Context(), svc, reporting, []byte(header+data), format, &checked, false); err == nil {
			t.Fatal("accepted unresolved, invalid or changed review")
		}
	}
	var count int
	if err := db.Reader().QueryRow("SELECT count(*) FROM categories").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected writes", err)
	}
}

func TestImportReviewedRows(t *testing.T) {
	ctx := t.Context()
	db, svc, reporting := importService(t)
	if _, err := db.Writer().Exec("INSERT INTO browser_sessions VALUES ('hash','issuer','subject','csrf',1,2)"); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		var result string
		if err := db.Reader().QueryRow(`SELECT (SELECT json_group_array(json_array(version,checksum,applied_at) ORDER BY version) FROM schema_migrations)
			|| (SELECT json_array(id_hash,issuer,subject,csrf_token,created_at,last_activity_at) FROM browser_sessions)`).Scan(&result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	before := state()
	const data = expense + "4/1/2024 09:00:00,Expense,4/1/2024,Other,10,Loan,\n" +
		sale + contribution + refund + "4/1/2024 09:00:00,Income,4/1/2024,Broker,14,Investments,\n" +
		"4/1/2024 09:00:00,Expense,3/30/2024,CAFÉ,2,FOOD,\n"
	r := review(t, data, nil)
	r.Rows[1].Decision = importer.Decision{Action: "exclude", Reason: "verified transfer"}
	r.Rows[2].Decision = importer.Decision{Action: "keep", Reason: "sale", Proceeds: "personal", Evidence: "statement"}
	investment := r.Rows[3].Original
	investment.Amount = "11.50"
	r.Rows[3].Decision = importer.Decision{Action: "keep", Reason: "corrected receipt", Correction: &investment}
	r.Rows[5].Decision = importer.Decision{Action: "keep", Reason: "grant", Proceeds: "employer", Evidence: "award"}
	r.Rows[6].Decision = importer.Decision{Action: "keep", Reason: "verified receipt"}
	checked := review(t, data, &r)
	got, err := importer.Import(ctx, svc, reporting, []byte(header+data), format, &checked, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 7 || got.Rows[1].Persisted != nil {
		t.Fatal("lost exclusion")
	}
	c := got.Reconciliation
	if !c.Matched || c.Excluded != 1 || c.Persisted.Count != 6 || c.Persisted.First != "2024-03-30" || c.Persisted.Last != "2024-04-01" ||
		c.Original["expense/Loan"].AmountCents != 1000 || c.Original["expense/Investments"].AmountCents != 1200 ||
		c.Expected.BySource["expense/Investments"].AmountCents != 1150 ||
		c.Persisted.BySource["income/Investments"] != (importer.CountAmount{Count: 2, AmountCents: 2600}) ||
		c.Persisted.ByCategory["expense/Food"] != (importer.CountAmount{Count: 2, AmountCents: 323}) ||
		c.Persisted.ByType[transactions.TypeRefund].AmountCents != 1300 {
		t.Fatalf("unexpected reconciliation: %+v", c)
	}
	if c.AllTime.AdjustedIncomeCents != 3900 || c.AllTime.AdjustedExpensesCents != 1473 ||
		c.AllTime.ContributionsCents != 1150 || c.AllTime.WithdrawalsCents != 1200 ||
		c.AllTime.Expected != (importer.Totals{IncomeCents: 1400, GrossExpensesCents: 323, RefundsCents: 1300,
			NetExpensesCents: -977, SavingsCents: 2377, NetInvestmentsCents: -50, NetCashFlowCents: 2427}) ||
		len(c.Months) != 2 || c.Months["2024-03"].Reported.SavingsCents != -200 || c.Months["2024-04"].Reported.NetCashFlowCents != 2627 {
		t.Fatalf("unexpected financial reconciliation: %+v", c)
	}
	for i, row := range got.Rows {
		if i == 1 {
			continue
		}
		want, p := checked.Rows[i].Expected, row.Persisted
		if p == nil || p.Type != want.Type || p.CategoryGroup != want.Group || !strings.EqualFold(p.CategoryName, want.Category) ||
			p.TransactionDate != want.Date || p.CreatedAt.Format(time.RFC3339) != want.CreatedAt || p.UpdatedAt != p.CreatedAt ||
			p.Currency != "EUR" || p.AmountCents != want.AmountCents || p.Notes != want.Notes || p.ID == "" {
			t.Fatalf("row %d: %+v, want %+v", i+2, p, want)
		}
	}
	first, last := got.Rows[0].Persisted, got.Rows[6].Persisted
	if first.CounterpartyName != "Café" || first.CounterpartyID != last.CounterpartyID || first.CategoryID != last.CategoryID ||
		first.Notes != "a,\r\nb" || first.AmountCents != 123 || first.CreatedAt.Format(time.RFC3339) != "2024-04-01T03:12:01Z" ||
		last.TransactionDate != "2024-03-30" || last.AmountCents != 200 {
		t.Fatalf("first: %+v, last: %+v", first, last)
	}
	if _, err := db.Writer().Exec("UPDATE transactions SET deleted_at=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := importer.Import(ctx, svc, reporting, []byte(header+data), format, &checked, false); !errors.Is(err, transactions.ErrNonemptyDestination) {
		t.Fatal("expected rerun refusal with all records in trash", err)
	}
	var count, original, submissions int
	err = db.Reader().QueryRow(`SELECT count(*),sum(id=?), (SELECT count(*) FROM submissions) FROM transactions WHERE deleted_at=1`, first.ID).Scan(&count, &original, &submissions)
	if err != nil || count != 6 || original != 1 || submissions != 0 || state() != before {
		t.Fatal("import or rerun changed the committed dataset, submissions, authentication or schema history", err)
	}
}

func TestImportDetectsOffsettingChangesAfterFirstReadback(t *testing.T) {
	db, svc, reporting := importService(t)
	if _, err := db.Writer().Exec(`CREATE TRIGGER offset AFTER INSERT ON transactions
		WHEN NEW.amount_cents=200 BEGIN
		UPDATE transactions SET amount_cents=323-amount_cents; END`); err != nil {
		t.Fatal(err)
	}
	data := expense + strings.Replace(expense, `"1,23"`, "2", 1)
	checked := review(t, data, nil)
	got, err := importer.Import(t.Context(), svc, reporting, []byte(header+data), format, &checked, false)
	if err != nil || got.Reconciliation.Matched || len(got.Reconciliation.DifferentRows) != 2 ||
		got.Rows[0].Persisted.AmountCents != 200 || got.Rows[1].Persisted.AmountCents != 123 {
		t.Fatal("missed swapped amounts with identical group and period totals", err)
	}
}

func TestImportRejectsReportingDifferenceDespiteMatchingRows(t *testing.T) {
	_, svc, _ := importService(t)
	_, other, reporting := importService(t)
	checked := review(t, expense, nil)
	different := checked.Rows[0].Expected.HistoricalTransaction
	different.AmountCents++
	if _, err := other.ImportBatch(t.Context(), []transactions.HistoricalTransaction{different}); err != nil {
		t.Fatal(err)
	}
	got, err := importer.Import(t.Context(), svc, reporting, []byte(header+expense), format, &checked, false)
	c := got.Reconciliation
	if err != nil || c.Matched || len(c.DifferentRows) != 0 || !c.Complete ||
		c.AllTime.Expected.NetCashFlowCents != -123 || c.AllTime.Reported.NetCashFlowCents != -124 ||
		c.Months["2024-04"].Matched || c.AllTime.Matched {
		t.Fatal("missed one-cent reporting discrepancy", err)
	}
}

func TestImportRefusesNonemptyDestinations(t *testing.T) {
	const id = "550e8400-e29b-41d4-a716-446655440000"
	for name, seed := range map[string]string{
		"category":     `INSERT INTO categories (id,category_group,name,normalized_name,created_at) VALUES (?,'income','Pay','pay',1)`,
		"counterparty": `INSERT INTO counterparties (id,name,normalized_name,created_at) VALUES (?,'Bank','bank',1)`,
		"submission":   `INSERT INTO submissions VALUES (?1,zeroblob(32),1,?1,1)`,
	} {
		t.Run(name, func(t *testing.T) {
			db, svc, reporting := importService(t)
			if _, err := db.Writer().Exec(seed, id); err != nil {
				t.Fatal(err)
			}
			checked := review(t, expense, nil)
			if _, err := importer.Import(t.Context(), svc, reporting, []byte(header+expense), format, &checked, false); !errors.Is(err, transactions.ErrNonemptyDestination) {
				t.Fatal("expected populated destination refusal", err)
			}
		})
	}
}

func TestImportLateFailureRollsBackReferencesAndRows(t *testing.T) {
	db, svc, reporting := importService(t)
	if _, err := db.Writer().Exec(`CREATE TRIGGER fail_second BEFORE INSERT ON transactions
		WHEN EXISTS (SELECT 1 FROM transactions) BEGIN SELECT RAISE(ABORT, 'late failure'); END`); err != nil {
		t.Fatal(err)
	}
	checked := review(t, expense+refund, nil)
	got, err := importer.Import(t.Context(), svc, reporting, []byte(header+expense+refund), format, &checked, false)
	if err == nil || !strings.Contains(err.Error(), "late failure") || len(got.Rows) != 0 {
		t.Fatal("expected second insert failure without persisted evidence", err)
	}
	var count int
	if err := db.Reader().QueryRow(`SELECT (SELECT count(*) FROM categories)+(SELECT count(*) FROM counterparties)
		+(SELECT count(*) FROM transactions)+(SELECT count(*) FROM submissions)`).Scan(&count); err != nil || count != 0 {
		t.Fatal("partial import", err)
	}
}

func TestCorrectionRequiresReasonAndValidReplacement(t *testing.T) {
	const source = "11/3/2024 01:15:00,Expense,11/2/2024,Bank,10,Loan,receipt\n"
	r := review(t, source, nil)
	change := r.Rows[0].Original
	d := &r.Rows[0].Decision
	d.Action, d.Correction = "keep", &change
	change.Timestamp, change.Category, change.Amount = "2024-11-03T06:15:00Z", "Housing", "11"
	if review(t, source, &r).Ready {
		t.Fatal("missing reason")
	}
	d.Reason = "Synthetic bill and receipt"
	encoded, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, replacement := range []string{"", `,"Notes":null`} {
		raw := strings.Replace(string(encoded), `,"Notes":"receipt"`, replacement, 1)
		var draft importer.Decision
		if json.Unmarshal([]byte(raw), &draft) == nil {
			t.Fatal("correction can silently erase notes")
		}
	}
	got := review(t, source, &r)
	row := got.Rows[0]
	if !got.Ready || row.Original.Amount != "10" || row.Expected.AmountCents != 1100 || row.Expected.CreatedAt != change.Timestamp || row.Impact.NetCashFlowCents != -100 || len(row.Findings) == 0 {
		t.Fatalf("%+v", row)
	}
	change.Amount = "0.001"
	if review(t, source, &r).Ready {
		t.Fatal("accepted invalid replacement")
	}
	invalid := strings.Replace(source, ",10,", ",-10,", 1)
	r = review(t, invalid, nil)
	r.Rows[0].Decision = importer.Decision{Action: "exclude", Reason: "invalid adjustment"}
	if result := review(t, invalid, &r); !result.Ready || result.Rows[0].Impact == nil || result.Rows[0].Impact.NetCashFlowCents != -1000 {
		t.Fatal("lost calculable exclusion impact")
	}
}

func TestDuplicateReviewAndChangedContext(t *testing.T) {
	const second = "4/1/2024 05:00:00,Expense,4/1/2024,CAFÉ,1.23,Investments,changed\n"
	r := review(t, expense+second, nil)
	if r.Ready || len(r.Duplicates) != 1 || strings.Join(r.Duplicates[0].Differences, ",") != "Timestamp,Category,Notes" {
		t.Fatalf("%+v", r)
	}
	r.Rows[0].Decision = importer.Decision{Action: "keep", Reason: "receipt"}
	if review(t, expense+second, &r).Ready {
		t.Fatal("only one occurrence reviewed")
	}
	r.Rows[1].Decision = importer.Decision{Action: "exclude", Reason: "duplicate entry"}
	reordered := review(t, second+expense, &r)
	if !reordered.Ready || reordered.Rows[0].Impact.NetCashFlowCents != 123 || reordered.Rows[1].Expected.AmountCents != 123 {
		t.Fatalf("%+v", reordered)
	}
	bill := reordered.Rows[1].Original
	bill.Amount = "2.34"
	reordered.Rows[1].Decision.Correction = &bill
	split := review(t, expense+second, &reordered)
	if split.Ready || split.Rows[1].Decision.Action != "" {
		t.Fatal("kept exclusion after a correction split the duplicate pair")
	}
	split.Rows[0].Decision.Action = "keep"
	split.Rows[1].Decision = importer.Decision{Action: "keep", Reason: "distinct receipt"}
	confirmed := review(t, second+expense, &split)
	if !confirmed.Ready {
		t.Fatal("could not reconfirm distinct purchases")
	}
	bill.Amount = "3.45"
	if review(t, expense+second, &confirmed).Ready {
		t.Fatal("reused approval after another correction")
	}
	changed := review(t, second+strings.Replace(expense, "Food", "Lunch", 1), &r)
	if changed.Ready || len(changed.Unused) == 0 || changed.Rows[0].Decision.Action != "" {
		t.Fatal("used stale duplicate approval")
	}
	different := strings.Replace(second, "1.23", "2.34", 1)
	r = review(t, expense+different, nil)
	if !r.Ready {
		t.Fatal("matched on name alone")
	}
	change := r.Rows[1].Original
	change.Amount = "1.23"
	r.Rows[1].Decision = importer.Decision{Action: "keep", Reason: "correct bill", Correction: &change}
	got := review(t, expense+different, &r)
	if got.Ready || len(got.Duplicates) != 1 || len(got.Rows[0].Issues) == 0 {
		t.Fatal("overlooked duplicate after correction")
	}
	got.Rows[0].Decision = importer.Decision{Action: "exclude", Reason: "duplicate of corrected bill"}
	got.Rows[1].Decision.Action = "keep"
	if !review(t, expense+different, &got).Ready || review(t, expense, &got).Rows[0].Decision.Action == "exclude" {
		t.Fatal("corrected group approval outlived its peer")
	}
}

func TestIdenticalRowsRequireFreshSnapshotReview(t *testing.T) {
	r := review(t, expense+expense, nil)
	r.Rows[0].Decision = importer.Decision{Action: "keep", Reason: "receipt"}
	r.Rows[1].Decision = importer.Decision{Action: "exclude", Reason: "copy"}
	if review(t, expense+expense, &r).Ready || review(t, expense, &r).Ready || review(t, expense+expense, nil).Ready {
		t.Fatal("reused indistinguishable decisions")
	}
	got, err := importer.Review([]byte(header+expense+expense), format, &r, true)
	if err != nil || !got.Ready || got.Rows[1].Decision.Action != "exclude" {
		t.Fatalf("%+v, %v", got, err)
	}
	if next, err := importer.Review([]byte(header+expense+expense+expense), format, &r, true); err == nil && next.Ready {
		t.Fatal("fresh decisions escaped snapshot")
	}
}
