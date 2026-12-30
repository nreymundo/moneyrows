CREATE TABLE automation_tokens (
    id          TEXT PRIMARY KEY CHECK (length(id) = 36),
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    secret_hash TEXT UNIQUE,
    issuer      TEXT NOT NULL CHECK (length(issuer) > 0),
    subject     TEXT NOT NULL CHECK (length(subject) > 0),
    created_at  INTEGER NOT NULL,
    revoked_at  INTEGER,
    CHECK ((revoked_at IS NULL AND secret_hash IS NOT NULL AND length(secret_hash) > 0)
        OR (revoked_at IS NOT NULL AND secret_hash IS NULL AND revoked_at >= created_at))
) STRICT;
