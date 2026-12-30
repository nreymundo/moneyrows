-- name: GetEarliestActiveDate :one
SELECT CAST(COALESCE(MIN(transaction_date), '') AS TEXT) AS earliest_date
FROM transactions
WHERE deleted_at IS NULL;

-- name: SumDashboardByType :many
SELECT
  transaction_type,
  CAST(COALESCE(SUM(CASE WHEN transaction_date >= sqlc.arg(month_start) THEN amount_cents ELSE 0 END), 0) AS INTEGER) AS mtd_cents,
  CAST(COALESCE(SUM(amount_cents), 0) AS INTEGER) AS ytd_cents
FROM transactions
WHERE deleted_at IS NULL
  AND transaction_date >= sqlc.arg(year_start)
  AND transaction_date <= sqlc.arg(today)
GROUP BY transaction_type;
