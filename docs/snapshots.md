# SQLite snapshots

Run the production executable on the same host and filesystem as the serving process. Use the same image version and `MONEYROWS_DATABASE_PATH` (default `/data/moneyrows.db`). Provide writable persistent storage for the primary and its sidecars and a separate, private writable mount such as `/backups` for output. Use absolute canonical paths without symlinks. The commands require neither OIDC settings nor a shell in the image.

| Command | When to run |
| --- | --- |
| `/moneyrows backup live /backups/daily-2026-01-01` | While one compatible instance serves. Allow space for WAL growth while SQLite holds a read snapshot. |
| `/moneyrows backup stopped /backups/pre-upgrade` | After stopping the server and externally fencing all writers. Use the current image before installing pending migrations. |
| `/moneyrows validate /copies/daily-2026-01-01` | On a transferred, standalone copy. Mount the copy read-only and leave the primary unmounted. |

Use a **new directory name** for each backup. The parent must exist and be writable by UID/GID `65532:65532`. Only accept exit status zero. On failure check the mode, competing processes, image compatibility, storage permissions and free space. Discard any interrupted output privately and retry with a fresh name. Never copy a live main file alone.

Backup uses SQLite's Online Backup API within a pinned read transaction including committed WAL changes. Transfer the entire private directory: `snapshot.db` contains all tables, including trash, submissions, login attempts, sessions and token hashes. `metadata.json` records the UTC cutoff at the start of the read, table counts (transactions split into active and trash), active EUR cent totals by transaction type and a SHA-256 digest binding the cutoff to the file. Protect both files like the primary. Do not edit or reformat the metadata. The digest detects damage and mix-ups; the operator must protect against malicious replacement.

Validation requires a standalone database without WAL, shared memory or journal files. Provide a writable private scratch mount at `/tmp` or set `TMPDIR` to its absolute path. Allow space for a full temporary copy there and twice the database size on the backup mount during creation. SQLite skips CHECK constraints on read-only files, so the commands run full integrity and foreign-key checks on a private, query-only staging copy. They also verify the exact migration history and schema for this image, the digest, counts and totals. Both commands have a 30-minute deadline. Neither upgrades the database. Abort upgrades unless a fresh stopped backup has been transferred to independent storage and validated there. Never serve a snapshot directly: it can revive deleted records and credentials.

## Fencing and scheduling

All cooperating operations take the exclusive `<database-path>.maintenance` lock before trying the exclusive `<database-path>.lock`. Serving releases the maintenance lock only after startup database checks and keeps the primary lock until closure. Live backup requires the primary lock to be held; stopped backup must acquire it. Both hold maintenance throughout, excluding initialization, replacement and other backups even if the server exits. Preserve both lock files. Require this protocol for every maintenance tool and keep external fencing in place during replacement or failover. Verify same-host locking and durable flushes on the actual volume.

Schedule daily by default, transfer to independent storage, verify there and retain 7 daily, 4 weekly and 12 monthly copies. Retry automatically and alert immediately on failure or if the newest verified independent copy's cutoff is over 24 hours old. Allow for transfer and validation time: a daily schedule can exceed the 24-hour target. Keep counts, totals, credentials and backup contents out of logs, metrics and CI.
