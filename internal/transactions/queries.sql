-- name: HasFinancialData :one
SELECT CAST(EXISTS (SELECT 1 FROM transactions)
         OR EXISTS (SELECT 1 FROM categories)
         OR EXISTS (SELECT 1 FROM counterparties)
         OR EXISTS (SELECT 1 FROM submissions) AS INTEGER);

-- name: ListActiveCategories :many
SELECT id, name, category_group
FROM categories
WHERE archived_at IS NULL
ORDER BY category_group ASC, normalized_name ASC, id ASC;

-- name: CreateCategory :exec
INSERT INTO categories (id, category_group, name, normalized_name, created_at)
VALUES (?, ?, ?, ?, ?);

-- name: GetSubmission :one
SELECT transaction_id, fingerprint, fingerprint_version
FROM submissions
WHERE submission_key = ?;

-- name: GetCategoryForEntry :one
SELECT category_group, archived_at
FROM categories
WHERE id = ?;

-- name: GetCounterpartyByID :one
SELECT id
FROM counterparties
WHERE id = ?;

-- name: GetCounterpartyByNormalizedName :one
SELECT id
FROM counterparties
WHERE normalized_name = ?;

-- name: CreateCounterparty :exec
INSERT INTO counterparties (id, name, normalized_name, created_at)
VALUES (?, ?, ?, ?);

-- name: CreateTransaction :exec
INSERT INTO transactions (id, transaction_type, amount_cents, currency, transaction_date, counterparty_id, category_id, notes, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CreateSubmission :exec
INSERT INTO submissions (submission_key, fingerprint, fingerprint_version, transaction_id, created_at)
VALUES (?, ?, ?, ?, ?);

-- name: ListRecentCounterparties :many
SELECT c.id
FROM counterparties c
JOIN transactions t ON t.counterparty_id = c.id
WHERE t.deleted_at IS NULL
GROUP BY c.id, c.normalized_name
ORDER BY MAX(t.created_at) DESC, c.normalized_name ASC, c.id ASC
LIMIT 5;

-- name: ListCounterparties :many
SELECT id, name
FROM counterparties
ORDER BY normalized_name ASC, id ASC;

-- name: ListRecentCategoriesByGroup :many
SELECT c.id
FROM categories c
JOIN transactions t ON t.category_id = c.id
WHERE c.archived_at IS NULL
  AND c.category_group = ?
  AND t.deleted_at IS NULL
GROUP BY c.id, c.normalized_name
ORDER BY MAX(t.created_at) DESC, c.normalized_name ASC, c.id ASC
LIMIT 5;

-- name: CountTransactions :one
SELECT COUNT(*) AS total_count FROM transactions t
WHERE ((sqlc.arg(trash) = 0 AND t.deleted_at IS NULL) OR (sqlc.arg(trash) = 1 AND t.deleted_at IS NOT NULL))
  AND (sqlc.arg(date_from) = '' OR t.transaction_date >= sqlc.arg(date_from))
  AND (sqlc.arg(date_to) = '' OR t.transaction_date <= sqlc.arg(date_to));

-- name: ListTransactions :many
SELECT t.id, t.transaction_type, t.amount_cents, t.currency, t.transaction_date, t.counterparty_id, cp.name AS counterparty_name, t.category_id, cat.name AS category_name, cat.category_group, cat.archived_at AS category_archived_at, t.notes, t.revision, t.created_at, t.updated_at, t.deleted_at
FROM transactions t JOIN counterparties cp ON cp.id = t.counterparty_id JOIN categories cat ON cat.id = t.category_id
WHERE ((sqlc.arg(trash) = 0 AND t.deleted_at IS NULL) OR (sqlc.arg(trash) = 1 AND t.deleted_at IS NOT NULL))
  AND (sqlc.arg(date_from) = '' OR t.transaction_date >= sqlc.arg(date_from))
  AND (sqlc.arg(date_to) = '' OR t.transaction_date <= sqlc.arg(date_to))
ORDER BY
  CASE WHEN sqlc.arg(trash) = 1 THEN t.deleted_at END DESC,
  CASE WHEN sqlc.arg(sort_by) = 'transaction_date' AND sqlc.arg(sort_dir) = 'asc'  THEN t.transaction_date END ASC,
  CASE WHEN sqlc.arg(sort_by) = 'amount_cents'     AND sqlc.arg(sort_dir) = 'desc' THEN t.amount_cents END DESC,
  CASE WHEN sqlc.arg(sort_by) = 'amount_cents'     AND sqlc.arg(sort_dir) = 'asc'  THEN t.amount_cents END ASC,
  CASE WHEN sqlc.arg(sort_by) = 'type'             AND sqlc.arg(sort_dir) = 'desc' THEN t.transaction_type END DESC,
  CASE WHEN sqlc.arg(sort_by) = 'type'             AND sqlc.arg(sort_dir) = 'asc'  THEN t.transaction_type END ASC,
  CASE WHEN sqlc.arg(sort_by) = 'counterparty'     AND sqlc.arg(sort_dir) = 'desc' THEN cp.normalized_name END DESC,
  CASE WHEN sqlc.arg(sort_by) = 'counterparty'     AND sqlc.arg(sort_dir) = 'asc'  THEN cp.normalized_name END ASC,
  CASE WHEN sqlc.arg(sort_by) = 'category'         AND sqlc.arg(sort_dir) = 'desc' THEN cat.normalized_name END DESC,
  CASE WHEN sqlc.arg(sort_by) = 'category'         AND sqlc.arg(sort_dir) = 'asc'  THEN cat.normalized_name END ASC,
  CASE WHEN sqlc.arg(sort_by) = 'transaction_date' AND sqlc.arg(sort_dir) = 'asc'  THEN t.created_at END ASC,
  t.transaction_date DESC, t.created_at DESC, t.id ASC
LIMIT sqlc.arg(page_limit) OFFSET sqlc.arg(page_offset);

-- name: GetActiveTransactionByID :one
SELECT t.id, t.transaction_type, t.amount_cents, t.currency, t.transaction_date, t.counterparty_id, cp.name AS counterparty_name, t.category_id, cat.name AS category_name, cat.category_group, cat.archived_at AS category_archived_at, t.notes, t.revision, t.created_at, t.updated_at, t.deleted_at
FROM transactions t JOIN counterparties cp ON cp.id = t.counterparty_id JOIN categories cat ON cat.id = t.category_id
WHERE t.id = ? AND t.deleted_at IS NULL;

-- name: UpdateTransaction :execrows
UPDATE transactions
SET transaction_type = ?, amount_cents = ?, transaction_date = ?, counterparty_id = ?, category_id = ?, notes = ?, revision = ?, updated_at = ?
WHERE id = ? AND deleted_at IS NULL AND revision = sqlc.arg(expected_revision);

-- name: ListManagedReferences :many
SELECT 'categories' AS kind, c.id, c.category_group, c.name, c.normalized_name, c.revision, c.archived_at,
       CAST(EXISTS (SELECT 1 FROM transactions t WHERE t.category_id = c.id) AS INTEGER) AS in_use
FROM categories c
WHERE (CAST(?1 AS TEXT) = '' OR c.id = ?1)
UNION ALL
SELECT 'counterparties' AS kind, c.id, '' AS category_group, c.name, c.normalized_name, c.revision, NULL AS archived_at,
       CAST(EXISTS (SELECT 1 FROM transactions t WHERE t.counterparty_id = c.id) AS INTEGER) AS in_use
FROM counterparties c
WHERE (CAST(?1 AS TEXT) = '' OR c.id = ?1)
ORDER BY 1 ASC, 3 ASC, 5 ASC, 2 ASC;

-- name: GetCategoryByGroupAndNormalizedName :one
SELECT id, archived_at FROM categories WHERE category_group = ? AND normalized_name = ?;

-- name: UpdateCategory :exec
UPDATE categories SET name = ?, normalized_name = ?, archived_at = ?, revision = revision + 1 WHERE id = ?;

-- name: DeleteCategory :exec
DELETE FROM categories WHERE id = ?;

-- name: UpdateCounterparty :exec
UPDATE counterparties SET name = ?, normalized_name = ?, revision = revision + 1 WHERE id = ?;

-- name: DeleteCounterparty :exec
DELETE FROM counterparties WHERE id = ?;

-- name: GetTransactionState :one
SELECT revision, deleted_at FROM transactions WHERE id = ?;

-- name: SetTransactionDeletedAt :exec
UPDATE transactions
SET deleted_at = ?, revision = revision + 1
WHERE id = ?;

-- name: DeleteTrashedTransaction :exec
DELETE FROM transactions
WHERE id = ? AND deleted_at IS NOT NULL;

-- name: EmptyTrash :exec
DELETE FROM transactions
WHERE deleted_at IS NOT NULL;
