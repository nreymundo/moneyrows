CREATE TABLE counterparties (
    id              TEXT PRIMARY KEY CHECK (length(id) = 36),
    name            TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    normalized_name TEXT NOT NULL UNIQUE CHECK (length(normalized_name) > 0),
    revision        INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    created_at      INTEGER NOT NULL
) STRICT;

CREATE TABLE transactions (
    id               TEXT PRIMARY KEY CHECK (length(id) = 36),
    transaction_type TEXT NOT NULL CHECK (transaction_type IN ('income', 'expense', 'refund', 'investment_contribution', 'investment_withdrawal')),
    amount_cents     INTEGER NOT NULL CHECK (amount_cents BETWEEN 1 AND 999999999),
    currency         TEXT NOT NULL CHECK (currency = 'EUR'),
    transaction_date TEXT NOT NULL CHECK (length(transaction_date) = 10 AND transaction_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]' AND transaction_date BETWEEN '1900-01-01' AND '2100-12-31'),
    counterparty_id  TEXT NOT NULL REFERENCES counterparties(id),
    category_id      TEXT NOT NULL REFERENCES categories(id),
    notes            TEXT NOT NULL DEFAULT '' CHECK (length(notes) <= 4000),
    revision         INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL CHECK (updated_at >= created_at),
    deleted_at       INTEGER
) STRICT;

CREATE TABLE submissions (
    submission_key      TEXT PRIMARY KEY CHECK (length(submission_key) = 36),
    fingerprint         BLOB NOT NULL CHECK (length(fingerprint) = 32),
    fingerprint_version INTEGER NOT NULL CHECK (fingerprint_version >= 1),
    transaction_id      TEXT NOT NULL UNIQUE CHECK (length(transaction_id) = 36),
    created_at          INTEGER NOT NULL
) STRICT;
