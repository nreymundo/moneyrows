# Production operations

The owner deploys separately from release publication. Keep manifests, storage protection, scheduling, monitoring and private validation evidence outside this repository. Before first use with production data, verify the checks below on the actual infrastructure with synthetic data. Repeat affected checks when the image or environment changes.

## Configure one installation

1. Select a finalized [release](agents/development-workflow.md#releases-and-images). Match the GHCR index digest to the release, verify its Cosign signature against the expected repository workflow and GitHub Actions OIDC issuer, check provenance against the approved commit and digest, and check both platform SBOMs. Stop on missing or inconsistent evidence. Pin the verified digest, preferably, or the exact verified version. Keep the previous compatible image available.
2. Use **one replica**, `Recreate`, UID/GID `65532:65532`, read-only root. Mount a writable persistent directory at `/data` with room for the database and adjacent `-wal`, `-shm`, `.lock` and `.maintenance` files. Use an absolute canonical path without links. Verify permissions, persistence across replacement, durable flushes, same-host WAL and lock exclusion on the real filesystem. Prove the old node loses access before forced replacement or failover. The exclusive file lock spans SQLite open through closure; it cannot fence another node.
3. Configure Authentik group admission carefully: everyone admitted shares all records. Register `https://moneyrows.example.com/auth/callback` for the example below. Mount the OIDC client secret from a Kubernetes Secret as a read-only file readable by the runtime user. Supply only the path in the environment. Restart to apply configuration or secret rotation.

| Environment variable | Required for `serve` (synthetic example) or default |
| --- | --- |
| `MONEYROWS_PUBLIC_URL` | Required: `https://moneyrows.example.com` (HTTPS origin only) |
| `MONEYROWS_OIDC_ISSUER` | Required: `https://auth.example.com/application/o/moneyrows/` (exact HTTPS issuer) |
| `MONEYROWS_OIDC_CLIENT_ID` | Required: `moneyrows` |
| `MONEYROWS_OIDC_CLIENT_SECRET_FILE` | Required: `/run/secrets/oidc-client-secret` (non-empty after trimming) |
| `MONEYROWS_DATABASE_PATH` | `/data/moneyrows.db` |
| `MONEYROWS_ADDR` | `:8080` |
| `MONEYROWS_PROBES_ADDR` | `:9090` |
| `MONEYROWS_LOG_LEVEL` | `INFO`; also `DEBUG`, `WARN`, `ERROR` |

Terminate TLS at ingress, redirect HTTP to HTTPS and route the UI, API and OIDC callbacks together to `:8080`. Moneyrows uses the configured origin for security decisions and ignores forwarded headers. Keep `:9090` out of ingress; allow only probes and monitoring via network policy. Its endpoints are unauthenticated.

## Initialize and validate

For **new storage only**, fence the volume, exclude other operations and run `/moneyrows init` once. It refuses overwrite. If existing data is missing, stop and investigate the mount. Never initialize replacement storage as a fallback. Run `/moneyrows serve` (the image default) with the same database path. Invalid settings, inaccessible storage, competing locks and failed database checks cause nonzero exit; inspect the sanitized error code before retrying.

Before opening traffic:

- Allow startup time for migrations. On the private listener check `GET /health/startup` (startup checks complete), `/health/live` (process responds) and `/health/ready` (startup complete, SQLite responds and no shutdown). Expect 200 for success, 503 otherwise. Confirm the intended version in `/metrics` (`moneyrows_build_info`) and the serving event on stdout. Monitor HTTP errors and latency, SQLite contention, latency and pools, authentication failures and process health.
- Verify HTTPS redirects, embedded assets and CSP, denied anonymous API access, real Authentik admission, denial, callback and logout. Confirm diagnostics are unreachable through ingress. Authentik outages leave readiness, valid sessions and valid tokens working, even after restart; new sign-ins require manual retry.
- Inspect JSON stdout and ingress, proxy and monitoring output with synthetic requests. Use bounded route templates and status codes. Exclude financial values and counts, names, notes, record IDs, submission keys, raw URLs, queries, bodies, SQL, credentials, cookies, OIDC claims and codes, IPs and user agents at every level. Disable ingress access logs unless verified safe.
- Automate [daily snapshots, independent transfer, verification, retention, retries and age alerts](snapshots.md#fencing-and-scheduling). Verify the transferred copy and test failure alerts on the actual path. Measure age from the verified data cutoff. Automated SQLite tests cannot verify storage or transfer guarantees.

## Replace or upgrade

1. Compare the installed and target [migration sets](../internal/database/migrations/). Treat uncertainty as pending migrations. Close access, pause automation and scheduled backups, prevent automatic restarts and stop the old replica. Set `terminationGracePeriodSeconds: 45`. SIGTERM or SIGINT makes the app unready and stops intake; it drains for up to 30 seconds, cancels remaining work and allows rollback before closing SQLite and releasing the lock. Investigate incomplete shutdown. Confirm exit, fence writers and wait for maintenance to finish.
2. **Before pending migrations**, use the installed image for a fresh [stopped backup and standalone validation](snapshots.md) of the independent copy. **Abort the upgrade** if backup, transfer or verification fails. Keep writes fenced from cutoff through replacement.
3. Give only the new instance access and run `/moneyrows serve`. Startup checks the sequential SHA-256 migration history and corresponding schema, then commits each pending script with its history row. Foreign-key and quick integrity checks must pass before serving. Repeat [deployment validation](#initialize-and-validate), then reopen access and resume automation and backups.
4. On failure keep access closed and stop the new instance. Earlier migrations may have committed. Never edit history or attempt automatic downgrade. Correct forward with a compatible fixed image or recover the pre-upgrade backup with the previous compatible image. Never assume a previous image can open the changed database.

## Recover after loss or failed upgrade

Follow the [recovery decision](https://github.com/nreymundo/moneyrows/issues/21#issuecomment-8128114219). Stop and fence as above. Preserve the affected database and all associated files. Select a verified independent copy and validate it with its matching image. Older backups can bring back permanently deleted records.

Use only a compatible release with a documented recovery command. **If unavailable, stay offline.** Never serve a snapshot directly. Require exclusive recovery into a clean location free of stale WAL and shared memory. Verify full SQLite integrity, foreign keys, migration history, schema compatibility and expected records and financial totals against the private metadata. Preserve submission keys. Invalidate all browser sessions and pending logins and revoke every automation token, including resurrected credentials, before access. Keep access closed on any failure.

Start the compatible image, confirm readiness and require fresh sign-in and [replacement tokens](automation.md). Treat post-cutoff outcomes as unknown: reconcile privately before retrying uncertain submissions. Preserve the original key and payload for identical retries. Resume backups and integrations only after validation. No operator restore rehearsal is required.
