-- name: CreateSession :exec
INSERT INTO browser_sessions (id_hash, issuer, subject, csrf_token, created_at, last_activity_at)
VALUES (sqlc.arg(id_hash), sqlc.arg(issuer), sqlc.arg(subject), sqlc.arg(csrf_token), sqlc.arg(now), sqlc.arg(now));

-- name: GetSession :one
SELECT csrf_token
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
