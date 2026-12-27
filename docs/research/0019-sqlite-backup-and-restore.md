# SQLite backup and restore mechanisms

Research for [SQLite backup and restore mechanisms](https://github.com/nreymundo/moneyrows/issues/19), checked 2026-12-27. [Persistence design and data integrity](https://github.com/nreymundo/moneyrows/issues/12) owns the SQLite driver, journal and connection choices; [Backup, restoration and disaster recovery](https://github.com/nreymundo/moneyrows/issues/21) owns operational policy and procedure.

## Context

[ADR 0002](../adr/0002-sqlite-and-exact-money.md) selects embedded SQLite, one active replica and WAL with `synchronous=FULL`; the [product operations requirements](../product.md#operating-and-maintaining-moneyrows) call for daily backups of all persistent data, independent of primary storage, a 24-hour recovery point objective (RPO), and a documented, tested restore. The resolved [credential decision](https://github.com/nreymundo/moneyrows/issues/9#issuecomment-8125520404) requires invalidating every browser session and pending login attempt, and revoking all automation tokens after restore, before access resumes. Keep financial records and `submissions` intact; a backup cannot determine the outcome of submissions after its snapshot.

## Findings

### Creating a consistent backup

- **Online Backup API — preferred fit for live scheduled backups.** SQLite's API copies a consistent snapshot of a live database. Incremental steps release the source read lock between batches, permitting normal use; completion yields the snapshot as of backup start. SQLite says concurrent writes can restart work in some cases, so a busy database may delay completion. Treat any API error or unfinished operation as a failed backup, not a usable artifact. The official CLI `.backup` command is another interface to the Backup API, but the application can instead use its pinned driver API to avoid introducing an external CLI dependency.
- **`VACUUM INTO` — supported SQL alternative.** It creates a consistent snapshot in a new file, removes free pages and deleted-content traces, but uses more CPU and cannot be incremental. The destination must be absent or empty. On interruption it may be incomplete/corrupt; only publish it after the statement succeeds. SQLite syncs the completed output when source `synchronous` is `NORMAL` or `FULL`, subject to OS/filesystem/hardware honoring flushes.
- **Stopped copy — viable for a planned outage only.** After a clean, complete application shutdown (all SQLite connections closed), copy the whole database state. Do not copy only the main file while WAL is active: committed content may live in `-wal`, and separating that file can lose transactions or corrupt the copy. Never remove sidecars manually to make a copy look standalone. A SQLite-aware snapshot API avoids dependence on shutdown and sidecar-copy coordination.
- **Avoid checkpoint-then-copy as the live backup design.** A checkpoint is not an atomic handoff to a later file copy; another write can occur between them. WAL checkpoint modes may also be blocked by readers. Prefer the Backup API or `VACUUM INTO`, or quiesce the service fully.

The Backup API is the simplest match for the selected `modernc.org/sqlite` runtime: its versioned package documentation/source exposes a `Backup` API around SQLite's online backup functions. Verify the exact API and error/finish behavior against the module version actually pinned by the implementation; no dependency version exists in this research checkout. Both API approaches produce a standalone SQLite database suitable for independent storage after successful completion.

### Restore and validation

A sound restore is an operator-controlled, stopped-service operation: select a known completed backup, keep Moneyrows unavailable, restore the file to the configured persistent location, validate it before start, then start the application and let its existing serialized forward migrations and startup integrity checks run. Do not open a stale WAL beside a replacement file or mix sidecars from different database generations. Retain the pre-restore database separately until recovery is verified.

At minimum, open the candidate with the same SQLite runtime and run `PRAGMA integrity_check` (expect exactly `ok`) and `PRAGMA foreign_key_check` (expect no rows). `quick_check` is faster but omits UNIQUE/index consistency checks; it is not a full substitute. Also verify the expected schema/migration version and synthetic sentinel or aggregate counts appropriate to the test dataset. SQLite checks structural consistency, not business correctness or whether a backup is current. Startup must fail closed on migration/history/check failure, consistent with issue 12.

Before making the restored service reachable, invalidate all browser sessions and pending authentication attempts and revoke all automation tokens. This is necessary because restoring an older database can resurrect credentials revoked after its snapshot. Then verify fresh sign-in and, where needed, explicitly reissue integration tokens. Keep this credential-recovery gate and its operator verification in issue 21, not as a second policy here.

### Failure detection and RPO

The mechanisms return errors for failed/open/locked/interrupted operations; the scheduler or operator must treat nonzero exit/error, timeout, missing output, validation failure, or inability to store the result as backup failure. Write to a unique staging destination, validate, and only then mark/publish it as the latest good backup. Keep completion timestamps and alert before the newest verified, independent backup exceeds 24 hours. An attempted daily run is not proof of RPO compliance. A daily successful run can still exceed 24 hours between recovery points if it fails or runs late.

Backup output is sensitive financial data. The independent destination must have access controls and encryption appropriate to the deployment, protect against loss of the primary volume, and have enough capacity for the database plus temporary output. Retention and encryption/key-management specifics are operational policy, not decided by this research ticket.

## Operator verification still required

SQLite documentation cannot establish Moneyrows' storage-provider guarantees. Before production, verify the actual backup destination's independence from the primary volume, durable completion/flush semantics, access controls, retention and monitoring; confirm the selected driver/version's backup API in the production image; and run a timed restore drill on the real deployment. Measure the recovered snapshot age and restore duration, validate integrity and schema, and prove the credential invalidation gate before reopening access. No cluster, storage, backup job, or production data was tested here.

## Primary sources

- [SQLite Online Backup API](https://www.sqlite.org/backup.html) — consistent online snapshots, incremental locking and CLI interface.
- [SQLite Backup API C reference](https://www.sqlite.org/c3ref/backup_finish.html) — API locking and lifecycle details.
- [SQLite `VACUUM INTO`](https://www.sqlite.org/lang_vacuum.html#vacuuminto) — snapshot, destination and interruption semantics.
- [SQLite WAL](https://www.sqlite.org/wal.html) — same-host requirement, WAL sidecar state, checkpoints and synchronous behavior.
- [SQLite PRAGMA reference: `integrity_check`, `quick_check`, `foreign_key_check`](https://www.sqlite.org/pragma.html) — validation checks and limits.
- [SQLite CLI](https://www.sqlite.org/cli.html) — `.backup` and `.restore` commands.
- [`modernc.org/sqlite` package documentation](https://pkg.go.dev/modernc.org/sqlite) and [versioned backup source](https://gitlab.com/cznic/sqlite/-/blob/v1.64.0/backup.go) — driver-specific backup surface; pin-specific use remains to verify.
- [Issue 12 resolution](https://github.com/nreymundo/moneyrows/issues/12#issuecomment-8126066749) and [issue 9 resolution](https://github.com/nreymundo/moneyrows/issues/9#issuecomment-8125520404) — persistence and post-restore credential requirements.

## Limits

This note is mechanism research, not a backup implementation or disaster-recovery policy. There is no application code, pinned SQLite dependency, deployment volume, backup destination, or production dataset in the repository. Synthetic examples only; no private data was used.
