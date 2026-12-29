-- name: ListActiveCategories :many
SELECT id, name, category_group
FROM categories
WHERE archived_at IS NULL
ORDER BY category_group ASC, normalized_name ASC, id ASC;

-- name: CreateCategory :exec
INSERT INTO categories (id, category_group, name, normalized_name, created_at)
VALUES (?, ?, ?, ?, ?);
