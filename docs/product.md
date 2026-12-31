# Moneyrows product decisions

Moneyrows is a self-hosted personal expense tracker for one person. The owner currently opens a Google Form from a phone shortcut immediately after a purchase or on noticing a charge or credit. A single Google Sheet holds years of entries and computes reports. The replacement must make that daily habit easy, improve data quality and analysis, and keep financial data under the owner's control. Programmatic entry removes the need to automate Google Forms or Google OAuth.

The central question is **“Did I spend more than I earned this month, and am I still saving overall this year?”** The old sheet counted investing as spending. Moving substantial amounts into investments could make an otherwise healthy year look like a poor one. Moneyrows separates spending, savings and investment activity.

The owner also values learning and customization, especially integration with tools already running at home. Those motivations justify a supported entry API; they do not justify building a general integration platform.

## What counts as a replacement

- **P0 — required:** The owner can retire Forms and Sheets after verifying the historical migration. Mobile entry, transaction management, correct financial calculations, essential reports and period selection, minimal programmatic entry, authentication, deployment and recovery must work independently of Google.
- **P1 — intended, negotiable:** Improvements marked P1 below are agreed behaviours if included. Reassess their cost before treating them as release blockers. Prefer reusing existing capabilities.
- **P2 — deferred:** Future possibilities are listed at the end. They carry no implementation commitment.

Parity means preserving essential information and workflows. Intentional changes to financial classifications and chart presentation are part of the replacement. See the [glossary](../GLOSSARY.md) for canonical terminology, relationships and financial formulas.

## Recording transactions

Opening Moneyrows normally shows the dashboard. Saving the dedicated entry page to the phone's home screen must give it an app name and icon and open directly to entry, including after authentication. The owner should be able to save a purchase and put the phone away without navigating through reports or exposing balances.

1. Show one compact form with visible, editable defaults of **Expense** and **today**. Start with the amount and offer a numeric keyboard.
2. Search or enter the counterparty, then explicitly select the category. Show the role appropriate to the type: merchant, source, refunded by or investment provider. Offer up to five recent distinct counterparties across roles and up to five recent eligible categories, using active transactions in creation order, newest first. Notes expand on demand and are the only optional input.
3. Confirm success visibly only after persistence. Offer immediate Edit and Delete actions, reset the form to its defaults and leave it ready for another entry.
4. On failure, keep the values while the page remains open, explain the failure and allow a [safe retry](adr/0004-submission-identity.md). Repeated attempts at the same submission must create at most one transaction. Entry requires connectivity to Moneyrows.

**P1 duplicate warning:** For a separate submission matching an active transaction's date, type, counterparty and amount, warn and allow an explicit override. Two identical purchases can be legitimate. Notes and category differences do not disqualify a match.

### Input and presentation

- All amounts are positive EUR, €0.01–€9,999,999.99 inclusive, with at most two decimal places. Accept a comma or period as the decimal separator. Reject grouping separators, zero, negative amounts and excess precision. Type determines direction. Follow the [precision, overflow and rounding rules](https://github.com/nreymundo/moneyrows/issues/2#issuecomment-8124100773).
- Accept transaction dates and custom report boundaries from 01/01/1900 through 31/12/2100 inclusive. Limit category and counterparty names to 200 Unicode code points after trimming, collapsing whitespace and normalizing the display name to NFC. Limit notes to 4,000 Unicode code points as entered. Apply the same rules to manual changes, automation and migration. Reject invalid values without truncation; flag historical exceptions for review.
- Use the device's local calendar date for entry and reporting boundaries. Once recorded, the transaction date stays fixed across time zones unless edited. Keep technical timestamps in UTC and display them locally.
- English interface, `DD/MM/YYYY`, 24-hour time, Monday-start weeks and amounts such as `€1,234.56`. Use ISO 8601 dates for the API.
- Mobile-first, responsive and touch-friendly throughout. Prioritize current iPhone and iPad Safari and desktop/laptop Firefox. Other modern browsers are best effort.

### Categories and counterparties

| Category group | Permitted transaction types |
| --- | --- |
| Income | Income |
| Expense | Expense, Refund |
| Investment | Investment contribution, Investment withdrawal |

Use one flat, user-managed category per transaction. Names are unique within a group; the same name can occur in different groups. Categories may describe context: meals and transport can both belong to Business Trip or Vacation. Partner remains an ordinary category. Represent a payment spanning multiple categories with independent entries if needed.

Create, rename, archive and restore categories. Renaming preserves identity and updates historical presentation. Archived categories remain in historical reports and filters, disappear from new entry and are never suggested. Delete a category only if no transactions reference it.

Counterparties share one directory across roles. Apply the [name and lifecycle rules](https://github.com/nreymundo/moneyrows/issues/3#issuecomment-8124681203) to both directories. Autocomplete existing names and create a new counterparty on submission without a separate registration step. Renaming preserves historical associations. This addresses repeated typing and spelling variations while allowing one employer to pay both salary and reimbursements.

**P1 category suggestions:** Use previous transactions for the same counterparty and type, including imported history. With at least three examples and at least 80% in one eligible category, preselect it visibly. Otherwise prioritize frequent categories without selecting one; with no history, offer no suggestion. Respect manual selections and allow overrides. An occasional vacation purchase should not erase a strong preference, while a varied merchant may have no obvious default.

### Corrections and deletion

Make all active transactions reachable in manageable result sets. Default to newest transaction date first, allow inclusive transaction-date ranges and order ties deterministically. Show trash separately, newest deletion first. Keep immediate corrections within entry. If a record changed since the owner reviewed it, show the current state and preserve pending edits for review before applying any change.

Allow edits at any age to all user-entered fields. Preserve creation time and record last modification. Deletion records when it occurred and removes the transaction from active searches, reports and suggestions. Retain trash indefinitely, with individual restore, permanent deletion and empty-trash actions. Require explicit confirmation for permanent removal.

**P1 bulk changes:** Preview selected records and count, confirm and apply atomically. Allow compatible category changes, counterparty reassignment, deletion and restoration. Leave amounts, dates and types to individual edits.

## Interpreting financial activity

- Record card purchases when they happen. Paying the card statement again would double-count them. Transfers between personal cash accounts need no entry; savings are calculated automatically.
- Salary, annual tax refunds and proceeds from selling employer-granted shares count as income. Use a distinct Equity compensation category so salary-only analysis can exclude those proceeds.
- Record actual contributions to and withdrawals from personally funded investments. Neither affects savings. A sale for less than the purchase price is one withdrawal for the proceeds. No separate profit or loss calculation. For example, €5,000 earned, €2,000 spent and €2,000 invested means €3,000 saved and €1,000 net cash flow.
- Use Refund for full or partial merchant returns and third-party reimbursements. Preserve the purchase. Apply the refund on receipt to the selected expense category and the party who returned the money. No purchase linkage or retroactive attribution. A February reimbursement for a January flight may make February's Business Trip spending negative; the airline still received the payment and the employer issued the refund.

## Understanding financial health

### Dashboard and reports

Show month-to-date and year-to-date together on an unfiltered dashboard, both through today. Include income, net expenses, savings, savings rate, net investments and net cash flow. Show year-to-date monthly income versus net expense bars and cumulative savings, with equivalent tables. Show actuals, identify incomplete periods and avoid automatic warnings about negative savings: payday may be near month-end. Show net expenses as a percentage of income only in detailed reports.

Detailed reports support grouped income versus expense bars, positive and negative periodic savings bars around zero, and cumulative savings from the selected period's start. Provide income and expense breakdowns by category, category trends and average reference lines. Use ranked horizontal bars with sortable tables for totals, monthly averages, shares and counts. This replaces redundant doughnut charts, accommodates many categories and makes negative values visible.

Default to net expenses. Show gross expenses and refunds separately in detail. A distribution's denominator is the sum of **positive net amounts** at the selected grouping level. Keep negative groups in totals and monetary views but exclude them from shares. Show unavailable values as `—` when a denominator is zero.

Compute savings rate from period totals, never the mean of monthly rates. It can be negative or exceed 100% after refunds. With zero income, it is undefined. Base all measures on the same active transactions and transaction dates.

### Periods and averages

- Follow the [reporting boundaries and presentation rules](https://github.com/nreymundo/moneyrows/issues/10#issuecomment-8125767986). Support This month, Last month, Last 3/6/12 months, Year to date, Last year, All time and inclusive Custom. Historical month presets cover whole months preceding the current month. Reports may include recorded future activity within the selection.
- Include incomplete months in totals and charts and mark them visibly. A complete month falls wholly within recorded history and the selection and ends before device-local today. Use only these months for monthly averages and reference lines, including zero-activity months. Indicate the number used. With none, show `—` and omit average lines.
- Preserve the ability to select an expense category and inspect monthly activity, its total and monthly average. No budget or target calculations are needed.

### P1 analytical improvements

- **Grouping:** Offer daily, weekly, monthly, quarterly and yearly aggregation with sensible automatic selection and a manual override. Favor monthly grouping for familiar multi-month presets.
- **Filters:** Alongside date ranges, support type, category, counterparty, amount bounds and text search across notes and counterparty names in reports and transaction history. Include or exclude categories and counterparties. Match alternatives within a filter and require all active filters. Show selections and allow individual removal or clearing all.
- **Context:** Recalculate from filtered records and show relevant measures. Excluding equity compensation should recompute savings; selecting only Groceries should emphasize spending rather than implying a household deficit. Keep report filters separate from the dashboard.
- **Traceability:** Open a prefiltered transaction list from a chart element or summary where meaningful. Include refunds in expense detail, permit inspection and correction, and preserve the original report state on return.
- **Comparisons:** Offer the preceding equivalent period and the equivalent period last year. Compare like elapsed portions for incomplete periods. Show absolute changes and meaningful percentage changes, using percentage points for savings rates.
- **Counterparties:** Reuse category analysis with counterparty grouping, including actual refund sources even when their net expenditure is negative.
- **Investment activity:** Reuse reporting for contributions, withdrawals, cumulative net investments, average monthly contributions, contributions as a share of income, category/provider breakdowns and comparisons. A contribution can come from older savings, so it need not fit within this period's savings.

## Historical migration

Use the [private CSV review procedure](historical-review.md) to inspect a snapshot and resolve exceptions before writing any transactions.

The source is one continuous worksheet with a consistent layout: submission timestamp, income/expense type, transaction date, store/vendor, amount, category and optional notes. The original form required all other user inputs. Its 31 expense and eight income categories include unused options and overlapping names. They describe the source, not a fixed catalog. Take an independent CSV snapshot and use a one-time migration utility. No Google integration is needed.

**Pass 1 — faithful migration with financial corrections (P0).** Rehearse privately against an empty dataset before importing a fresh export into production. Validate records before writing, flag ambiguous or invalid values and potential duplicates, and summarize counts, date range and financial totals. Preserve the original timestamp and transaction date independently. Interpret timestamps in the source timezone and dates according to the export, whose example uses US month/day order. Preserve category assignments except for agreed transformations:

| Spreadsheet type and category | Moneyrows type and category |
| --- | --- |
| Expense / Investments | Investment contribution / Investments |
| Income / Investments | Employer-granted shares: Income / Equity compensation. Personally funded investments: Investment withdrawal / Investments (Investment group). Verify the source before classifying. |
| Income / Expense reimbursement | Refund / Unclassified reimbursement (temporary Expense category) |

Reconcile source records and amounts, accounting for the changed classifications. Moving contributions out of expenses raises savings. Reclassifying reimbursements reduces income and net expenses equally, leaving savings unchanged. With only these transformations, new net cash flow should match the old income-minus-expenses total. Old purchases deleted after full refunds cannot be recovered from this export.

**Pass 2 — historical cleanup (P1).** After reconciliation, align old classifications with current usage, such as moving a service from Subscriptions to AI. Correct counterparty variations and assign reimbursements to their actual expense categories, then archive the temporary category. Avoid guessing from merchant names or choosing a single default expense category for all reimbursements.

The owner may enter data in both systems temporarily and resolve differences manually. Parallel use creates no synchronization, merge or cutover feature. The new year is a useful classification boundary, with no release deadline attached.

## Access and privacy

- One owner, one collection of records. [Access boundaries](adr/0003-shared-api-and-access.md) rely on Authentik restricting admission. Browser sessions expire after seven inactive days or 30 days total; support explicit logout.
- Create named API tokens in the app, show the secret once, retain only a secure hash, list names and creation dates, and allow individual revocation. Permit only [listing active categories and creating a transaction](https://github.com/nreymundo/moneyrows/issues/4#issuecomment-8125092167) by counterparty name with an explicit client-supplied date. No counterparty lookup, transaction history, reports, edits, deletion or token administration through these credentials.
- Keep runtime assets local. No unsolicited outbound communication, third-party telemetry, analytics, hosted assets, error reporting or automatic external lookups. External integrations require explicit configuration. Never disclose financial data to AI services by default.
- Exclude amounts, notes, counterparty names, credentials, cookies, request bodies and sensitive query data from operational logs and metrics.

## Operating and maintaining Moneyrows

The owner operates a personal k3s cluster and supplies the hostname, HTTPS, networking and monitoring infrastructure. Deliver a [single application image](adr/0001-single-deployable-application.md) with documented configuration, secrets, persistent storage, graceful shutdown and non-root operation. Deployment stays outside this repository.

- Best-effort availability; occasional downtime is acceptable. Prioritize durability. Automate daily independent backups with a 24-hour recovery point target measured from the newest verified independent copy's data cutoff. Document recovery and test it automatically under the [backup and recovery policy](https://github.com/nreymundo/moneyrows/issues/21#issuecomment-8128114219). Account for [SQLite storage and migration constraints](adr/0002-sqlite-and-exact-money.md).
- Provide structured JSON logs, request status/duration and actionable errors, application version, liveness and readiness checks, and Prometheus metrics for HTTP traffic, failures, database performance and runtime health. The cluster already runs Grafana, Alloy, Prometheus and Alertmanager.
- Use Mantine for responsive controls and Mantine Charts with Recharts for visualization. Keep financial calculations independent of chart choice.
- Focus automated verification on financial invariants, reporting boundaries, persistence against real SQLite, access control, migration reconciliation, duplicate prevention and a few critical browser workflows. Use synthetic fixtures in the repository and CI.
- Automate formatting, linting, type, test, generated-contract and production build checks. Use Conventional Commits and Release Please for version selection and changelogs. Merging the release PR approves publication of a tagged release and versioned image. Production deployment is independent.

## Boundaries and open questions

**Excluded from the MVP:** bank account management, banking integrations and automatic bank synchronization; balances, net worth, loan/debt management and portfolio valuation; budgeting, forecasts and spending alerts. Historical reports describe recorded events. No requirement for high availability or precise bank reconciliation.

**Deferred (P2):**

- Offline entry and synchronization, notifications, dedicated AI integrations (including Hermes), wider API permissions and multiple currencies.
- Multiple users, tags, native splits, purchase/refund links and retroactive attribution, edit history, category or counterparty merging and fuzzy matching.
- Alternative charts, configurable dashboards, advanced queries and permanent file import. User-facing export was dropped from the initial scope to limit feature creep; operational backups remain required.
- Fully automated release approval. No schedule is committed for these enhancements.

**Still open:**

- Confirm the source timezone, actual CSV formats and any exceptional records during rehearsal. Entries labelled Transfers, Loan or Debt have no agreed mapping. Resolve them explicitly without introducing debt management.
- Historical reimbursements covering several categories may need individual review. No classification was settled for separately paid dividends or interest.
- Decide chart grouping thresholds and treatment of unequal comparison periods only if the corresponding P1 features are selected.
- Which P1 improvements ship initially depends on effort. Future user isolation and data ownership remain undecided.
