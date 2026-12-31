# Private CSV review

`cmd/import` performs [historical review](product.md#historical-migration) only. It has no database access and is absent from the production image. A ready review is a proposal. Persisted reconciliation and owner approval still have to happen separately.

## Prepare

Build on a trusted Linux host from the checkout using the pinned development image:

```sh
make prepare
docker compose run --rm --no-deps dev go build -o /app/bin/review ./cmd/import
```

Keep the binary path handy. Work outside the checkout, CI and application storage in a private directory (mode 0700, `umask 077`). Keep the original independent CSV snapshot read-only and retain it with the format, decisions, reports and supporting evidence. Use protected storage and backups, a local text editor and a trusted timezone database. Never put real values in logs, tickets, tests, editor sync, AI tools or command arguments. Only synthetic examples belong in the repository.

Confirm the worksheet column order, actual header text, formats, IANA spreadsheet timezone and ordinary assignments during private rehearsal. For example, `format.json`:

```json
{
  "Header": ["Timestamp", "Type", "Date", "Store", "Amount", "Category", "Notes"],
  "Date": "1/2/2006",
  "Timestamp": "1/2/2006 15:04:05",
  "Zone": "America/New_York",
  "Ordinary": ["expense/Food", "income/Salary"]
}
```

Use UTF-8 comma-separated CSV, LF or CRLF, with seven fields in that order. Leave optional notes empty. Quote decimal commas, multiline values and embedded commas; double embedded quotes. Structural errors stop review: investigate or obtain a clean independent export, preserving the original. Row numbers count logical records, header first.

Use Go layouts: `1/2/2006` (month/day), `2/1/2006` (day/month), their zero-padded equivalents or `2006-01-02`. For timestamps append a space and `15:04:05` or `3:04:05 PM`. Never choose an order from ambiguous examples alone. Transaction dates remain fixed; submission times become UTC. Unsupported formats, impossible times and repeated local times require investigation.

`Ordinary` lists verified `income/` or `expense/` assignments with exact normalized display spelling. Omit uncertain assignments to review each occurrence. The product mappings take precedence. Check for exceptional meanings even within an ordinary category.

## Inspect and decide

```sh
/path/to/bin/review -csv snapshot.csv -format format.json -out inspection.json
cp inspection.json decisions.json
```

The command creates a new 0600 file and exits nonzero for unresolved issues or unused decisions. Keep each revision. Edit only `Rows[].Decision` in the copy. Read `Original`, `Findings`, proposed `Expected`, current `Issues` and `Duplicates` (row numbers and fields that differ). A blank action leaves ordinary assignments and automatic mappings intact. For each exception:

- Set `Action` to `keep` or `exclude` and give a specific `Reason`. Confirm each legitimate repeat separately against evidence. Exclusions require owner approval and no correction or proceeds fields. An excluded row has no expected transaction (empty fields).
- For Income / Investments, verify the funding source individually. Example: `{"Action":"keep","Reason":"Employer grant sold","Proceeds":"employer","Evidence":"Synthetic grant statement A"}`. Use `personal` for personally funded withdrawals. Cite the private proof; the utility cannot verify its truth. Never infer from names.
- For a correction, copy the complete `Original` object to `Decision.Correction` and change only verified fields. Keep `Notes` present; use `""` to clear it explicitly. Use source formats, or an exact UTC timestamp like `2024-11-03T06:15:00Z` when verified independently. Resolve Transfers, Loan, Debt, separate interest, dividends and unclear reimbursements with a verified corrected assignment or approved exclusion. Leave genuinely unclear rows unresolved. Avoid historical cleanup.

```sh
/path/to/bin/review -csv snapshot.csv -format format.json -previous decisions.json -out checked.json
```

Review the result and repeat using a copy of the latest output. `Impact` gives signed changes in EUR cents relative to source income or expense, or null where unresolved or incalculable. Compare original and expected dates and categories even for zero financial change. `Ready` requires zero outstanding issues and unused decisions.

For the fresh export, supply the saved review as `-previous` with the same format. SHA-256 keys cover original values independently of position. Inspect `Unused` against **prior** row numbers. New, changed and ambiguous matches require fresh decisions. A changed duplicate group invalidates prior approvals; a new group after corrections clears actions for reconfirmation. For indistinguishable records, review each occurrence afresh, edit a copy of that snapshot’s inspection, then add `-fresh` to attest to those decisions on that exact snapshot and row order. Never routinely enable it for reuse.
