# SQLite runtime and deployment compatibility

Research for [issue #7](https://github.com/nreymundo/moneyrows/issues/7), checked 2026-12-27. This compares constraints; it does not select a driver or journal mode. Persistence design owns that choice.

## Context in this repository

- [ADR 0001](../adr/0001-single-deployable-application.md) calls for a Go backend serving embedded frontend assets in one OCI image; Go's self-contained executable and small runtime footprint were preferred.
- [ADR 0002](../adr/0002-sqlite-and-exact-money.md) selects SQLite with direct SQL and sqlc, a single active replica, persistent storage with reliable locking and durability, and embedded versioned startup migrations. Migration failures must fail safely; recovery may require a verified backup.
- [Product operations requirements](../product.md#operating-and-maintaining-moneyrows) require non-root operation, persistent storage and daily independent backups with 24-hour RPO and tested restore. Deployment itself is outside this repository.
- Issue #7 asks which driver/build constraints affect those requirements and explicitly leaves the choice to persistence design.

## Findings

### Go driver and image

Both `github.com/mattn/go-sqlite3` and `modernc.org/sqlite` implement Go's `database/sql` driver interface, which is the integration surface sqlc-generated Go code can use. sqlc generates typed code from SQL; it is not itself a SQLite driver. As of this research, sqlc's published language-support table marks SQLite support as **Beta**, unlike its stable PostgreSQL and MySQL support; include generation and real-driver tests in the acceptance checks.

- `mattn/go-sqlite3` documents that it requires cgo enabled and a C compiler for builds. Bundling SQLite's amalgamation avoids depending on a host SQLite install by default, but cgo still requires a compatible C toolchain and affects cross-compilation and runtime linkage. Its documented `libsqlite3` build tag instead links a system library. This is viable for a one-image deployment, but the build and runtime image must match the selected libc/architecture and shared-library strategy.
- `modernc.org/sqlite` describes itself as a CGo-free Go port of SQLite and uses `database/sql`. It removes the C compiler and cgo linkage from application builds, simplifying static/scratch-like runtime packaging and cross-compilation. Its tradeoff is a larger Go dependency/generated-source surface; pin compatible module versions and review its transitive dependencies and license along with all production dependencies.
- A non-root container still needs write and search permission on the mounted database directory, not just the database file: SQLite may create journal/WAL sidecar files and migrations/backups need filesystem operations. Configure the image's UID/GID and volume ownership deliberately. A read-only root filesystem is compatible only if the database and any required runtime state are on explicit writable mounts.

For either driver, keep sqlc's generated code on the standard `database/sql` abstraction and test it against the actual selected driver in CI and the production image. Verify generated query behavior against SQLite's supported SQL dialect; choosing sqlc does not remove SQLite locking, durability or migration constraints.

### Locking and durable writes

SQLite serializes writers; WAL permits readers and a writer to proceed concurrently, but still only one writer at a time. SQLite's WAL documentation requires all processes using a WAL database to be on the same host and says WAL does not work over a network filesystem. SQLite's network-filesystem guidance warns that locking and sync reliability vary by implementation and installation, and faulty locks or flushes can corrupt data.

The ADR's one active application replica aligns with SQLite's single-writer model, but does not by itself prove safe storage. The database, and its journal/WAL sidecars, must live on a filesystem mounted for local access by that one host/replica, with working SQLite-compatible locks and durable flush semantics. A Kubernetes PVC is not a guarantee of those properties: its access mode, CSI driver, backing filesystem, node placement, failover behavior, fsync semantics and lock implementation must be confirmed for the actual cluster. Avoid multi-host/network-backed shared storage for WAL unless its exact behavior is explicitly supported and verified; otherwise use a local reliable volume or revisit the database architecture.

Do not trade away SQLite's default durability settings casually. The durability contract depends on the operating system and storage honoring flush/sync requests; SQLite documents that broken sync implementations can undermine crash safety. WAL also introduces `-wal` and `-shm` files, checkpointing, and backup implications. A crash or abrupt pod termination must leave SQLite able to recover using its sidecar files; do not copy, delete or move them independently while active.

### Migrations and backups

Embedded versioned SQL migrations can be applied at process startup as ADR 0002 specifies; startup must serialize migration execution, use a transaction where the migration permits it, and abort readiness/startup on migration failure or an incompatible schema. A single replica reduces competing migrators, but rolling deployment or overlapping old/new pods must not accidentally create two active processes. Test migration interruption and restart against real SQLite.

For backups while the database is live, SQLite's Online Backup API produces a consistent snapshot and can copy incrementally while allowing other connections to continue. SQLite also documents `VACUUM INTO` as a consistent snapshot alternative, with more CPU and a non-incremental operation; an interrupted output may be incomplete, so publish it only after successful completion. A raw copy of only the main database file while writes are active is not a consistent general backup strategy, especially in WAL mode. A stopped/cleanly quiesced application can permit a filesystem-level backup of the complete database state, but procedure and restore must account for journal/WAL files and shutdown correctness.

The selected Go driver must expose or permit use of a supported consistent snapshot mechanism (Backup API, `VACUUM INTO`, or controlled quiescence). Both reviewed driver projects document backup support in their APIs (`modernc.org/sqlite` exposes a `Backup` type; `mattn/go-sqlite3` has `Backup` implementation), but confirm the exact pinned version and API behavior before relying on it. Test the full backup-to-independent-storage and restore path, including integrity checks and any required migration compatibility. Ensure backup completion cadence actually meets the product's 24-hour RPO; a daily schedule alone does not demonstrate that.

## Operator verification still required

Public documentation cannot establish the target cluster's guarantees. Before production, verify with the operator and actual volume:

1. The PVC's storage class/CSI backend, topology and mount type; whether database files are local to the one running pod/node or traverse network storage.
2. Lock behavior under the exact mount and pod scheduling/failover conditions, including any possibility of two pods opening the same database.
3. Whether successful SQLite fsync/fdatasync reaches durable storage as expected, and what the storage provider promises through node, volume and power failures.
4. Non-root UID/GID ownership and write permissions for the full data directory, including SQLite sidecars and temporary backup destinations.
5. Backup destination independence from primary storage, backup schedule/retention, and a timed restore drill that measures the real recovery point and verifies data/schema integrity.
6. Final image architecture/libc, non-root execution and SQLite driver linkage with the production build.

## Primary sources

- [SQLite WAL](https://www.sqlite.org/wal.html) — WAL concurrency, single-writer behavior, same-host constraint, network filesystem limitation and sidecar/checkpoint behavior.
- [SQLite: SQLite Over a Network](https://www.sqlite.org/useovernet.html) — file locking and sync risks on network filesystems and deployment alternatives.
- [SQLite Atomic Commit](https://www.sqlite.org/atomiccommit.html) — assumptions about locking, flushes and crash durability.
- [SQLite Online Backup API](https://www.sqlite.org/backup.html) — consistent live snapshots and incremental operation.
- [SQLite VACUUM](https://www.sqlite.org/lang_vacuum.html#vacuuminto) — `VACUUM INTO` snapshot behavior and interruption caveat.
- [`mattn/go-sqlite3` README](https://github.com/mattn/go-sqlite3#compilation) — cgo/compiler requirements, linking modes and cross-compilation notes.
- [`modernc.org/sqlite` package documentation](https://pkg.go.dev/modernc.org/sqlite) — CGo-free `database/sql` driver, supported targets and version-specific behavior.
- [sqlc getting started with SQLite](https://docs.sqlc.dev/en/latest/tutorials/getting-started-sqlite.html) and [database/language support](https://docs.sqlc.dev/en/latest/reference/language-support.html) — SQLite configuration, use with a Go SQLite driver, and the current Beta support status.
- [`mattn/go-sqlite3` backup implementation](https://github.com/mattn/go-sqlite3/blob/master/backup.go) and [`modernc.org/sqlite` backup API](https://pkg.go.dev/modernc.org/sqlite#Backup) — driver-specific backup surfaces to check against the pinned version.
- [Go `database/sql`](https://pkg.go.dev/database/sql) — standard driver and connection-pool contract.

## Limits

No application code, image, Kubernetes manifests, volume configuration or backup implementation exists in the repository yet. This is compatibility research, not a deployment certification, benchmark, security audit or driver recommendation. Sources describe general capabilities; exact behavior depends on pinned driver/SQLite versions, build options, SQL migrations and the operator's storage stack.
