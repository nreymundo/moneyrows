-- name: GetActiveDateBounds :one
SELECT
  CAST(COALESCE(MIN(transaction_date), '') AS TEXT) AS earliest_date,
  CAST(COALESCE(MAX(transaction_date), '') AS TEXT) AS latest_date
FROM transactions
WHERE deleted_at IS NULL;

-- name: ListReportCategories :many
SELECT id, name, category_group, archived_at
FROM categories
WHERE category_group IN ('income', 'expense')
ORDER BY category_group, normalized_name, id;

-- name: SumByMonthAndType :many
SELECT
  CAST(SUBSTR(transaction_date, 1, 7) AS TEXT) AS month,
  transaction_type,
  COUNT(*) AS transaction_count,
  CAST(COALESCE(SUM(amount_cents), 0) AS INTEGER) AS total_cents
FROM transactions
WHERE deleted_at IS NULL
  AND transaction_date >= sqlc.arg(start_date)
  AND transaction_date <= sqlc.arg(end_date)
  AND (category_id = sqlc.arg(category_id) OR sqlc.arg(category_id) = '')
GROUP BY SUBSTR(transaction_date, 1, 7), transaction_type
ORDER BY month ASC, transaction_type ASC;
