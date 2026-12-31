package importer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

type Format struct {
	Header                [7]string
	Date, Timestamp, Zone string
	Ordinary              []string
}

type Source struct {
	Timestamp, Type, Date, Counterparty, Amount, Category, Notes string
}

func (s *Source) UnmarshalJSON(data []byte) error {
	type fields Source
	var value struct {
		fields
		Notes *string
	}
	if err := json.Unmarshal(data, &value, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if value.Notes == nil {
		return errors.New("source requires explicit notes")
	}
	*s = Source(value.fields)
	s.Notes = *value.Notes
	return nil
}

type Transaction struct {
	transactions.HistoricalTransaction
	categoryKey, counterpartyKey string
}

type Row struct {
	Number           int
	Key              string
	DuplicateGroup   string
	CorrectedGroup   string
	RequiresDecision bool
	Original         Source
	Decision         Decision
	Expected         Transaction
	Persisted        *transactions.Transaction `json:",omitempty"`
	Findings         []string
	Impact           *Impact
	Issues           []string
	source           Transaction
	corrected        *Transaction
}

type Report struct {
	Format         Format
	Snapshot       string
	Duplicates     []Duplicate
	Unused         []int
	Ready          bool
	Rows           []Row
	Reconciliation *Reconciliation `json:",omitempty"`
}

func Import(ctx context.Context, service *transactions.Service, reporting *reports.Service, data []byte, format Format, checked *Report, fresh bool) (Report, error) {
	report, err := Review(data, format, checked, fresh)
	if err != nil {
		return Report{}, err
	}
	expected, err := json.Marshal(checked)
	actual, reviewErr := json.Marshal(report)
	if !report.Ready || err != nil || reviewErr != nil || !bytes.Equal(expected, actual) {
		return Report{}, errors.New("import requires a matching ready review of this snapshot")
	}
	var batch []transactions.HistoricalTransaction
	var included []*Row
	for i := range report.Rows {
		row := &report.Rows[i]
		if row.Decision.Action != "exclude" {
			batch = append(batch, row.Expected.HistoricalTransaction)
			included = append(included, row)
		}
	}
	saved, err := service.ImportBatch(ctx, batch)
	if err != nil {
		return Report{}, err
	}
	for i, row := range included {
		row.Persisted = &saved[i]
	}
	report.Reconciliation = &Reconciliation{}
	report.reconcile(ctx, service, reporting)
	return report, nil
}

func Review(data []byte, format Format, previous *Report, fresh bool) (Report, error) {
	zone, err := time.LoadLocation(format.Zone)
	if err != nil || format.Zone == "" || format.Zone == "Local" {
		return Report{}, errors.New("invalid source zone")
	}
	dates := []string{"1/2/2006", "2/1/2006", "01/02/2006", "02/01/2006", time.DateOnly}
	day, clock, _ := strings.Cut(format.Timestamp, " ")
	if !slices.Contains(dates, format.Date) || !slices.Contains(dates, day) ||
		(clock != "15:04:05" && clock != "3:04:05 PM") {
		return Report{}, errors.New("unsupported date or timestamp layout")
	}
	report, err := readCSV(data, format, zone)
	if err != nil {
		return Report{}, err
	}
	report.duplicates(false)
	return report.apply(previous, fresh, zone)
}

func readCSV(data []byte, format Format, zone *time.Location) (Report, error) {
	if !utf8.Valid(data) || bytes.HasSuffix(data, []byte{'\r'}) {
		return Report{}, errors.New("expected UTF-8 CSV with LF or CRLF line endings")
	}
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = 7
	lines := bytes.Split(data, []byte{'\n'})
	report := Report{Ready: true, Format: format, Snapshot: fmt.Sprintf("%x", sha256.Sum256(data))}
	nextLine := 1
	for number := 1; ; number++ {
		fields, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Report{}, fmt.Errorf("invalid CSV record %d", number)
		}
		line, _ := reader.FieldPos(0)
		if line != nextLine {
			return Report{}, fmt.Errorf("blank CSV line %d", nextLine)
		}
		if number == 1 {
			if [7]string(fields) != format.Header || slices.Contains(fields, "") {
				return Report{}, errors.New("unconfirmed CSV header")
			}
			nextLine++
			continue
		}
		for i, field := range fields {
			parts := strings.Split(field, "\n")
			for j := range len(parts) - 1 {
				if bytes.HasSuffix(lines[line-1], []byte{'\r'}) {
					parts[j] += "\r"
				}
				line++
			}
			fields[i] = strings.Join(parts, "\n")
		}
		nextLine = line + 1
		row := Row{Number: number, Original: Source{fields[0], fields[1], fields[2], fields[3], fields[4], fields[5], fields[6]}}
		row.Key = fingerprint(row.Original)
		row.source, row.Findings = parse(row.Original, format, zone, false)
		report.Rows = append(report.Rows, row)
	}
	if len(report.Rows) == 0 || nextLine < len(lines) {
		return Report{}, errors.New("empty worksheet or trailing blank records")
	}
	return report, nil
}

func (report Report) apply(previous *Report, fresh bool, zone *time.Location) (Report, error) {
	format := report.Format
	prior := make(map[string][]Row)
	counts := make(map[string]int)
	for _, row := range report.Rows {
		counts[row.Key]++
	}
	if fresh && (previous == nil || previous.Snapshot != report.Snapshot || len(previous.Rows) != len(report.Rows)) {
		return Report{}, errors.New("fresh review requires the same snapshot")
	}
	if previous != nil {
		p := previous.Format
		if p.Header != format.Header || p.Date != format.Date || p.Timestamp != format.Timestamp || p.Zone != format.Zone || !slices.Equal(p.Ordinary, format.Ordinary) {
			return Report{}, errors.New("source format differs from prior review")
		}
		for i, row := range previous.Rows {
			if fresh && (row.Key != report.Rows[i].Key || row.Number != report.Rows[i].Number) {
				return Report{}, errors.New("fresh review requires original row order")
			}
			if row.Key != fingerprint(row.Original) {
				return Report{}, errors.New("changed original values in review")
			}
			prior[row.Key] = append(prior[row.Key], row)
		}
	}
	used := make(map[string]bool)
	hasCorrections := false
	priorGroups := make([]string, len(report.Rows))
	for i := range report.Rows {
		row := &report.Rows[i]
		matches := prior[row.Key]
		if fresh {
			matches = previous.Rows[i : i+1]
		}
		if len(matches) == 1 && (fresh || counts[row.Key] == 1) && matches[0].DuplicateGroup == row.DuplicateGroup {
			row.Decision = matches[0].Decision
			priorGroups[i] = matches[0].CorrectedGroup
			row.RequiresDecision = matches[0].RequiresDecision
			used[row.Key] = true
		} else if previous != nil {
			row.RequiresDecision = true
		}
		if change := row.Decision.Correction; change != nil {
			tx, issues := parse(*change, format, zone, true)
			row.corrected, row.Issues = &tx, issues
			hasCorrections = true
		}
	}
	if hasCorrections {
		report.duplicates(true)
	}
	for i := range report.Rows {
		row := &report.Rows[i]
		if row.CorrectedGroup != priorGroups[i] {
			row.Decision.Action = ""
			row.RequiresDecision = true
		}
		row.resolve(format.Ordinary)
		row.RequiresDecision = row.RequiresDecision || row.DuplicateGroup != "" || row.CorrectedGroup != "" || counts[row.Key] > 1
		if row.Decision.Action == "" && row.RequiresDecision {
			row.Issues = append(row.Issues, "review new, changed or duplicate record")
		}
		if len(row.Issues) == 0 {
			row.Impact = row.impact()
		} else {
			report.Ready = false
		}
	}
	if previous != nil {
		for _, row := range previous.Rows {
			if !used[row.Key] && row.Decision != (Decision{}) {
				report.Unused = append(report.Unused, row.Number)
				report.Ready = false
			}
		}
	}
	return report, nil
}

func fingerprint(s Source) string {
	data, _ := json.Marshal(s)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func parse(s Source, format Format, zone *time.Location, corrected bool) (Transaction, []string) {
	var tx Transaction
	tx.Currency, tx.Notes = "EUR", s.Notes
	var issues []string
	date, err := time.Parse(format.Date, s.Date)
	if err != nil || transactions.ValidateCalendarDate(date.Format(time.DateOnly)) != "" {
		issues = append(issues, "invalid transaction date")
	} else {
		tx.Date = date.Format(time.DateOnly)
	}
	tx.CreatedAt = instant(s.Timestamp, format.Timestamp, zone)
	if corrected {
		if stamp, err := time.Parse(time.RFC3339, s.Timestamp); err == nil && stamp.UTC().Format(time.RFC3339) == s.Timestamp {
			tx.CreatedAt = s.Timestamp
		}
	}
	if tx.CreatedAt == "" {
		issues = append(issues, "invalid or ambiguous source timestamp (check DST)")
	}
	tx.AmountCents, _ = Amount(s.Amount)
	if tx.AmountCents == 0 {
		issues = append(issues, "invalid EUR amount")
	}
	tx.Counterparty, tx.counterpartyKey, _ = transactions.NormalizeName(s.Counterparty)
	if tx.Counterparty == "" {
		issues = append(issues, "invalid counterparty")
	}
	tx.Category, tx.categoryKey, _ = transactions.NormalizeName(s.Category)
	if tx.Category == "" {
		issues = append(issues, "invalid category")
	}
	if transactions.ValidateNotes(s.Notes) != "" {
		issues = append(issues, "invalid notes")
	}
	tx.Type = transactions.TransactionType(strings.ToLower(strings.TrimSpace(s.Type)))
	if tx.Type != transactions.TypeIncome && tx.Type != transactions.TypeExpense {
		issues = append(issues, "invalid source type")
	}
	return tx, issues
}

func instant(raw, layout string, zone *time.Location) string {
	if strings.HasSuffix(layout, " PM") && (strings.Contains(raw, " 0:") || strings.Contains(raw, " 00:")) {
		return ""
	}
	wall, err := time.Parse(layout, raw)
	if err != nil || strings.ContainsAny(raw, ".,") {
		return ""
	}
	local, err := time.ParseInLocation(layout, raw, zone)
	if err != nil || local.Format(time.DateTime) != wall.Format(time.DateTime) {
		return ""
	}
	start, end := local.ZoneBounds()
	for _, adjacent := range []time.Time{start.Add(-time.Second), end} {
		_, offset := adjacent.In(zone).Zone()
		other := wall.Add(-time.Duration(offset) * time.Second)
		if !other.Equal(local) && other.In(zone).Format(time.DateTime) == wall.Format(time.DateTime) {
			return ""
		}
	}
	return local.UTC().Format(time.RFC3339)
}
