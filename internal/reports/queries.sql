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
  CAST(CASE WHEN CAST(sqlc.arg(by_category) AS INTEGER) THEN category_id ELSE '' END AS TEXT) AS category_key,
  transaction_type,
  COUNT(*) AS transaction_count,
  CAST(COALESCE(SUM(amount_cents), 0) AS INTEGER) AS total_cents
FROM transactions
WHERE deleted_at IS NULL
  AND transaction_date >= sqlc.arg(start_date)
  AND transaction_date <= sqlc.arg(end_date)
GROUP BY month, transaction_type, category_key;
