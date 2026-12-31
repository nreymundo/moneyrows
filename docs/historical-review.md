# Private CSV review and one-time import

`cmd/import` performs [historical review](product.md#historical-migration) without database access unless you explicitly pass `-import-into`. The utility is absent from the production image. Import writes a private reconciliation after commit. Only the owner can approve it.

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

## Rehearse, then import once

1. Rehearse privately on **disposable storage**. Use `moneyrows init` with `MONEYROWS_DATABASE_PATH` pointing at a new absolute database path. Keep storage separate from the private evidence directory. Stop and fence all application instances and backup jobs. Run the utility with access to the database and its directory, using the same revision as the installation.
2. Inspect a ready review of this exact CSV and format. Keep the reviewed file unchanged. From the private evidence directory, run:

   ```sh
   /path/to/bin/review -csv snapshot.csv -format format.json -previous checked.json \
     -import-into /private/rehearsal/moneyrows.db -out persisted.json
   ```

   Repeat `-fresh` only when required for the same freshly reviewed indistinguishable occurrences. The utility regenerates the review and requires a complete match. It reserves a new 0600 output file, requires exclusive access and the current schema, and never initializes or migrates storage. The atomic write refuses any transactions (including trash), categories, counterparties or retained submissions. It preserves authentication and migration history and creates no live submission keys.
3. Keep `persisted.json` privately alongside the checked review. Follow [Approve the reconciliation](#approve-the-reconciliation) before proceeding.
4. For production, obtain a **fresh independent export**, repeat review using the reusable decisions, and run the same procedure with the new snapshot, its own checked review, a new evidence file and the fenced, financially empty production database. Never promote the rehearsal database. Reconcile and obtain approval before parallel manual entry starts. Never clear live entries for a rerun.

The database operation has a ten-minute deadline. A failed batch rolls back. A mismatch, incomplete reconciliation or evidence write failure after commit exits nonzero and cannot undo the import. On any failure keep storage fenced, preserve the inputs and any partial output, and inspect the database privately. After interruption or uncertain commit, verify the outcome before acting. Retry only on a verified empty destination with a new output path. If committed, do not rerun; recover any missing evidence from the preserved review and committed data before approval.

## Approve the reconciliation

Require a successful command, `Ready: true`, no unused decisions or unresolved issues, and **both** `Reconciliation.Complete` and `Reconciliation.Matched` true. An incomplete report may still contain in-transaction readbacks. Never approve partial evidence.

- Check every `Original` against the unchanged snapshot, and each finding, decision, correction, exclusion, reason, supporting record and `Impact` against the reviewed evidence. The utility independently derives the expected fields from the original or approved replacement, checks `Expected` and reads `Persisted` again by ID after commit. Equivalent names share the first included spelling within each directory (per group for categories). Exclusions have no `Persisted`. Require empty `DifferentRows`, zero trash and one distinct active transaction per source record less approved exclusions.
- Check the date range and counts and cents in `Expected` and `Persisted`. `Reconciliation.Original` includes all records by source type/category, with `UnknownAmounts` counting amounts omitted from the sum when incalculable. Account for each privately. `BySource` keeps the original grouping after exclusions and amount corrections. `ByCategory` uses the resulting group/name, and `ByType` the resulting transaction type.
- Check `Months` and `AllTime`. Adjusted source income and expenses use approved corrections and omit exclusions. Moving contributions out of expenses raises savings; reimbursements reduce income and net expenses equally; withdrawals reduce income and net investments equally. Net cash flow must equal adjusted income less adjusted expenses. Compare all seven expected measures with the shared report in EUR cents, including empty months between the first and last transaction.

Require zero unexplained differences. Record **explicit owner approval** separately in the private evidence directory for this exact destination, snapshot and report (record their identifiers, the report’s SHA-256, approval statement, owner and date). Preserve the unchanged report and approval together outside the database, repository and CI. A match alone never authorizes parallel entry. Approve rehearsal and fresh production independently.
