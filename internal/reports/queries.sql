-- name: GetEarliestActiveDate :one
SELECT CAST(COALESCE(MIN(transaction_date), '') AS TEXT) AS earliest_date
FROM transactions
WHERE deleted_at IS NULL;

-- name: SumYearToDateByMonthAndType :many
SELECT
  CAST(SUBSTR(transaction_date, 1, 7) AS TEXT) AS month,
  transaction_type,
  CAST(COALESCE(SUM(amount_cents), 0) AS INTEGER) AS total_cents
FROM transactions
WHERE deleted_at IS NULL
  AND transaction_date >= sqlc.arg(year_start)
  AND transaction_date <= sqlc.arg(today)
GROUP BY SUBSTR(transaction_date, 1, 7), transaction_type
ORDER BY month ASC, transaction_type ASC;
