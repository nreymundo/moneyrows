-- name: ListActiveCategories :many
SELECT id, name, category_group
FROM categories
WHERE archived_at IS NULL
ORDER BY category_group ASC, normalized_name ASC, id ASC;

-- name: CreateCategory :exec
INSERT INTO categories (id, category_group, name, normalized_name, revision, created_at)
VALUES (?, ?, ?, ?, 1, ?);

-- name: GetCategoryArchivedAt :one
SELECT archived_at
FROM categories
WHERE category_group = ? AND normalized_name = ?;

-- name: GetCategoryByID :one
SELECT id, category_group, name, archived_at
FROM categories
WHERE id = ?;
