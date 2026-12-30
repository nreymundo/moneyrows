-- name: GetActiveDateBounds :one
SELECT
  CAST(COALESCE(MIN(transaction_date), '') AS TEXT) AS earliest_date,
  CAST(COALESCE(MAX(transaction_date), '') AS TEXT) AS latest_date
FROM transactions
WHERE deleted_at IS NULL;

-- name: SumByMonthAndType :many
SELECT
  CAST(SUBSTR(transaction_date, 1, 7) AS TEXT) AS month,
  transaction_type,
  CAST(COALESCE(SUM(amount_cents), 0) AS INTEGER) AS total_cents
FROM transactions
WHERE deleted_at IS NULL
  AND transaction_date >= sqlc.arg(start_date)
  AND transaction_date <= sqlc.arg(end_date)
GROUP BY SUBSTR(transaction_date, 1, 7), transaction_type
ORDER BY month ASC, transaction_type ASC;

-- name: CategoryActivity :many
SELECT c.id, c.name, c.category_group, c.archived_at,
  CAST(COALESCE(SUBSTR(t.transaction_date, 1, 7), '') AS TEXT) AS month,
  CAST(COALESCE(t.transaction_type, '') AS TEXT) AS kind,
  COUNT(t.id) AS transaction_count,
  CAST(COALESCE(SUM(t.amount_cents), 0) AS INTEGER) AS total_cents
FROM categories c
LEFT JOIN transactions t ON t.category_id = c.id AND t.deleted_at IS NULL
  AND t.transaction_date BETWEEN sqlc.arg(start_date) AND sqlc.arg(end_date)
WHERE c.category_group IN ('income', 'expense')
  AND (c.archived_at IS NULL OR t.id IS NOT NULL)
GROUP BY c.id, month, t.transaction_type
ORDER BY c.category_group, c.normalized_name;
