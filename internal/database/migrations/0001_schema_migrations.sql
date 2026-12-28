-- Migration 0001: create the schema_migrations history table as a STRICT
-- table. This migration is special: it creates the very table the runner
-- uses to record history. The runner inserts this migration's own history row
-- in the same transaction, after the CREATE TABLE statement above.
--
-- version:   sequential integer primary key, starting at 1
-- checksum:  lowercase hex SHA-256 of the migration file content
-- applied_at: UTC Unix milliseconds when the migration was committed
CREATE TABLE schema_migrations (
    version    INTEGER PRIMARY KEY,
    checksum   TEXT NOT NULL,
    applied_at INTEGER NOT NULL
) STRICT;
