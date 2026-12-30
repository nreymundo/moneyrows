-- name: CreateSession :exec
INSERT INTO browser_sessions (id_hash, issuer, subject, csrf_token, created_at, last_activity_at)
VALUES (sqlc.arg(id_hash), sqlc.arg(issuer), sqlc.arg(subject), sqlc.arg(csrf_token), sqlc.arg(now), sqlc.arg(now));

-- name: GetSession :one
SELECT csrf_token, issuer, subject
FROM browser_sessions
WHERE id_hash = ?
  AND last_activity_at > sqlc.arg(idle_cutoff)
  AND created_at > sqlc.arg(absolute_cutoff);

-- name: UpdateSessionActivity :exec
UPDATE browser_sessions
SET last_activity_at = sqlc.arg(new_activity_at)
WHERE id_hash = sqlc.arg(id_hash) AND last_activity_at <= sqlc.arg(throttle_cutoff);

-- name: DeleteSession :exec
DELETE FROM browser_sessions
WHERE id_hash = ?;

-- name: DeleteExpiredSessions :exec
DELETE FROM browser_sessions
WHERE last_activity_at <= sqlc.arg(idle_cutoff) OR created_at <= sqlc.arg(absolute_cutoff);

-- name: CreateLoginAttempt :exec
INSERT INTO login_attempts (state_hash, browser_hash, nonce, pkce_verifier, return_to, expires_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ConsumeLoginAttempt :one
DELETE FROM login_attempts
WHERE state_hash = ? AND browser_hash = ?
RETURNING nonce, pkce_verifier, return_to, expires_at;

-- name: DeleteExpiredLoginAttempts :exec
DELETE FROM login_attempts
WHERE expires_at <= ?;

-- name: CreateAutomationToken :exec
INSERT INTO automation_tokens (id, name, secret_hash, issuer, subject, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetActiveAutomationTokenByHash :one
SELECT id
FROM automation_tokens
WHERE secret_hash = ? AND revoked_at IS NULL;

-- name: ListAutomationTokens :many
SELECT id, name, created_at, revoked_at
FROM automation_tokens
ORDER BY created_at DESC, id ASC;

-- name: RevokeAutomationToken :execrows
UPDATE automation_tokens
SET secret_hash = NULL,
    revoked_at = COALESCE(revoked_at, CASE WHEN sqlc.arg(revoked_at) >= created_at THEN sqlc.arg(revoked_at) ELSE created_at END)
WHERE id = sqlc.arg(id);
