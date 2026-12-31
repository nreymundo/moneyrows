package importer_test

import (
	"encoding/csv"
	"encoding/json/v2"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nreymundo/moneyrows/internal/importer"
)

const header = "Timestamp,Type,Date,Store,Amount,Category,Notes\n"
const expense = "3/31/2024 23:12:01,Expense,4/1/2024, Café ,\"1,23\",Food,\"a,\r\nb\"\n"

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
	const sale = "4/1/2024 09:00:00,Income,4/1/2024,Broker,12,Investments,\n"
	const contribution = "4/1/2024 09:00:00,Expense,4/1/2024,Broker,12,Investments,\n"
	const refund = "4/1/2024 09:00:00,Income,4/1/2024,Broker,13,Expense reimbursement,\n"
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
