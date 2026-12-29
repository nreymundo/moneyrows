CREATE TABLE categories (
    id              TEXT PRIMARY KEY CHECK (length(id) = 36),
    category_group  TEXT NOT NULL CHECK (category_group IN ('income', 'expense', 'investment')),
    name            TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    normalized_name TEXT NOT NULL CHECK (length(normalized_name) > 0),
    revision        INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    created_at      INTEGER NOT NULL,
    archived_at     INTEGER,
    UNIQUE (category_group, normalized_name)
) STRICT;
