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
