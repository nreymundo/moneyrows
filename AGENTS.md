# Moneyrows

This is the canonical guide for agents working in this repository. Apply it throughout discovery, planning, design, implementation and review.

## Engineering Principles

### Judgment and scope

- Distinguish confirmed requirements from assumptions, recommendations and deferred decisions. Ask one question at a time when clarification matters.
- Evaluate proposals on their merits. Challenge assumptions with evidence, explain consequential trade-offs before deciding and recommend an approach.
- Keep changes within the requested scope. Leave unrelated work untouched unless correctness requires a change; explain the dependency.
- Respect recorded decisions. When new evidence warrants reconsideration, identify the affected decision and explain why it should change.

### Simplicity and architecture

- Choose the simplest proven approach that meets current needs. Optimize for readability, maintainability and ease of operation.
- Prefer composition and explicit behaviour. Extract shared logic when it represents the same rule; let incidental similarities evolve independently.
- Add layers or extension points only for known requirements. Measure before optimizing.
- Weigh each dependency's concrete benefit against its maintenance, security and operational costs.

### Change size

- One implementer owns a ticket and its review corrections by default. The coordinator names the behaviour already covered, the behaviour still missing and the fixtures and files both share instead of delegating overlapping work.
- Every implementation, fix and review brief states the smallest complete change, its scope, the existing code and fixtures to reuse, the behaviour each test must prove and the assigned budget. The coordinator chooses and passes the budget before edits, estimated in gross added lines (Markdown, `go.sum` and `web/pnpm-lock.yaml` excluded): small fix 100, ordinary change 400, substantial change 800, exceptional change 1500.
- Measure cumulative size with `scripts/check-size.sh <base-revision> [budget]` during implementation after each small increment, after every review fix and before review. Inspect and simplify the diff from 75% of the budget, stop expanding at 100% and never raise the assigned budget; the script defaults to 1500, accepts nothing higher locally and the pull request CI workflow enforces 1500.
- Before committing, publishing or approving, inspect the full diff against the target branch, including new files, delegated changes and review fixes. Use `git diff --stat` and read the largest handwritten changes. Account for generated output separately.
- Remove speculative behaviour and unnecessary layers. Preserve readability, safety checks and every acceptance criterion.
- Reviewers must identify concrete removable code or shared fixtures; demonstrated duplication blocks approval until it is cut or justified. Requested fixes stay tied to a requirement, a reproducible defect, material risk or a repository rule.
- Report user and coordinator interventions, duplication found, size against budget and any overruns, and safety impact in the PR; the coordinator explains substantial handwritten additions that remain.

### Implementation

- Write idiomatic, self-explanatory code consistent with nearby conventions. Avoid dead code and unnecessary boilerplate.
- Write self-explanatory code without comments. The pre-commit comment guard (`scripts/comment-lint.py`) rejects comments in tracked sources; only the narrow machine-consumed directives it encodes are allowed. Extend its language mappings when adding a new source language.
- Handle failures explicitly. Consider how errors and partial operations affect security, data integrity and reliability.

### Testing and verification

- Test observable behaviour, business rules, invariants and meaningful failures at the level that provides confidence most directly.
- Prioritize risk over coverage targets. Avoid tests of framework behaviour, trivial plumbing or internal call sequences.
- Hold tests to production code standards. Keep them deterministic, isolated and maintainable; use mocks sparingly.
- Each test names the unique defect it catches that existing tests miss. Extend existing cases instead of adding parallel ones, cover one boundary per behaviour unless a distinct risk justifies more, and show the regression failing on the unfixed code where practical, without losing readability or safety.
- Verify changes before reporting completion. State what was checked, what remains unverified and any uncertainty or limitations.

### Documentation

- Give each concern one authoritative home. Link to it and update it when behaviour or decisions change.
- Keep guidance concise, accurate and actionable. Document reasoning that readers cannot infer from the code.

## Agent skills

### Issue tracker

Use GitHub Issues for specs and tickets. Before working with issues, read [issue tracker conventions](docs/agents/issue-tracker.md).

### Triage labels

Use the [default triage labels](docs/agents/triage-labels.md) when classifying issues or changing their readiness.

### Domain docs

This repository has one domain context. Before exploring, designing or reviewing changes, read [domain documentation conventions](docs/agents/domain.md) for glossary usage and architecture decision records.

### Development workflow

When branching, committing, opening pull requests, reviewing changes or handling releases, read [development workflow conventions](docs/agents/development-workflow.md).

## Development commands

Run `make help` for the full target list. Host prerequisites are a non-root user, GNU Make, Bash, Docker with Compose v2, curl, OpenSSL, `sha256sum`, Python >=3.10 and pre-commit 4.5.1 (`pipx install pre-commit==4.5.1`); the first comment-guard hook environment install downloads its pinned tree-sitter packages, so it needs network on first install per cache. The owner installs the hook once per shared worktree with `pre-commit install --allow-missing-config`, including worktrees whose revision lacks `.pre-commit-config.yaml`. Host Go, Node.js and pnpm installations are not used: setup, tests, checks and builds run in the pinned Compose development image. The Dev Container uses that same `dev` service and has no Docker socket mount. The same `make setup`, `make test`, `make check` and `make build` commands also work directly inside that container; inner targets use the identity injected by Compose and never derive host identity or invoke Docker. Host-only targets (`dev`, `urls`, `status`, `logs`, `stop`, `image`, `destroy`, `check-ci`, `test-destroy-guard`, `test-lifecycle` and `test-image-smoke`) must be run on the host, never inside the development image; the inner Makefile refuses them explicitly.

The canonical checkout path determines the Compose project and the two `.localhost` hostnames. Docker assigns fresh loopback ports on each `up`; `make dev` records the actual assignments in `.run/ports.env`, and `make urls` refreshes them whenever services are running so a recreate cannot leave stale addresses. Do not override identity variables on the Make command line.

### Daily flow

- `make prepare` — generate per-checkout TLS material, preflight existing private volumes by exact name and ownership labels before any mutation (refusing foreign volumes even with expected names), create the shared external pnpm download store when absent, initialize isolated Go/node/data volumes, and install frozen Go and pnpm dependencies. The Go module download runs from a disposable directory holding copies of `go.mod` and `go.sum` with the workspace disabled and the shared caches inherited, and fails with an actionable message instead of rewriting the tracked module files when the manifest is incomplete. Unlike `make setup`, it never opens the development database, so it is safe while development services run.
- `make setup` — run `make prepare`, then initialize or migrate the isolated dev-data database through `scripts/dev-database`, without building the web assets or regenerating sources first. Storage initialization is idempotent while development services run: existing initialized storage is left in use and only missing storage is created. The data volume is verified empty before initialization; the Go and node volumes may contain base-image content copied up by Docker on first mount, so their ownership is proven by the volume labels checked during preflight rather than by emptiness. Storage markers are verified before any write and ownership is set without recursive chown. It is safe to repeat with the generated `.env`, but refuses to replace a non-generated one. Direct inner `make setup` installs dependencies using the injected identity and already initialized Compose volumes, then initializes missing storage through the dev-only database helper without a web build or source generation; host TLS and volume lifecycle remain on the host.
- `make dev` — build the ignored Vite output, start Air, Vite HMR and the mock OIDC provider, then wait for verified app HTTPS, the Vite client, the Go backend, matching OIDC discovery and API/auth proxy responses. The Vite app is the same-origin application entry point; the Go backend is also exposed on loopback for diagnostics.
- `make urls` — print the app (Vite), mock OIDC, backend and CA addresses from the actual Docker assignments.
- `make status` / `make logs` — inspect service state and logs.
- `make stop` — stop services while preserving isolated dependencies and data.
- `make reset` — destroy and reinitialize this worktree's development database. Dev-only and destructive; validates the worktree markers, refuses symlinks and a held storage lock, and holds that lock across removal and reinitialization. Reset never opens or migrates the existing database first, so corrupt or incompatible storage can still be reset.

### Quality

Quality, generation and build targets depend on `make prepare`, never on database setup: they install frozen dependencies but never open the persistent development database, so they keep working while `make dev` services hold the storage lock. `make generate` reads the schema and queries directly without compiling Go, so generation also recovers missing generated output.

- `make fmt` — explicitly apply Go and Prettier formatting and safe lint fixes (golangci-lint `--fix`, ESLint `--fix`) inside the development image; generated Go is excluded.
- `make lint` — run golangci-lint (govet, staticcheck, errcheck, ineffassign, unused) and type-aware ESLint with react-hooks and jsx-a11y without modifying tracked sources.
- `make test` — run Go tests and strict frontend type checks. `make test-go`, `make test-web` and `make test-race` are available separately. Go tests and race tests build `web/dist` first.
- `make generate` — explicitly regenerate all OpenAPI and sqlc outputs after contract changes, using the pinned generators preinstalled in the development image. Contract inputs are `api/openapi.yaml` with `api/oapi-codegen.yaml` (API contract slice #11) and `sqlc.yaml` (persistence slice #12, implemented for `internal/database` in #29). Before any generator runs, the configs are validated with the pinned js-yaml dependency: only sqlc v2 Go output under `internal/**/db` and an oapi-codegen `.go` output under `internal/httpapi/generated` are accepted, so generation cannot write outside the declared generated paths. Commit generated outputs separately from handwritten changes.
- `make check-generated` — validate the OpenAPI contract (Redocly) and SQL (sqlc vet), detect changed, missing and new generated files by regenerating in a disposable copy, and confirm with `go list` that every regenerated Go source is selected for compilation, so generated code excluded by filename, build tags or module boundaries cannot silently escape the build. It never modifies tracked sources.
- `make check` — verify formatting without writing sources, run lint, applicable tests, contract validation, generation drift, module-file integrity, vet, SQL validation and the production executable build, and run the isolated destroy, lifecycle, CI aggregate and comment-guard detection regressions plus the full-repository comment guard (`pre-commit run --all-files`). It does not invoke `make fmt` or hide formatting failures. Direct inner `make check` runs the inner quality checks; host-only safety regressions and the comment guard remain in the host target.
- `make check-ci` — reproduce every CI check locally: `make check` plus `make test-race` and the production image build and smoke test. Contract compatibility checks and browser E2E journeys join it when their owning slices land.
- `make test-destroy-guard` — exercise refusal and valid cleanup in a disposable fake-Docker checkout; it never runs destroy in the real checkout. Host-only: requires Bash and a fake Docker binary, not the development image.
- `make test-lifecycle` — exercise the inner Make boundary, foreign `.env` preservation, ephemeral TLS signing and certificate hostname checks in disposable fixtures. Host-only: requires Bash and OpenSSL on the host.
- `make test-image-smoke` — build and smoke-test the production image on loopback-only dynamic ports with a read-only root filesystem, real JS/CSS requests, sanitized storage failures, competing-replica refusal, private probes and graceful shutdown. Host-only: requires Docker on the host.

Generated Go and TypeScript sources (directories listed in `scripts/generated-paths.conf`, collapsed via `.gitattributes`) are committed but never hand-edited: commit them in a separate commit in the same PR as the source changes that produced them. They stay compiled, vetted and type-checked while formatting and style linting exempt them. `scripts/test-generation.sh` verifies generation, validation and drift detection against synthetic fixture contracts.

Build output symlink guards are scoped to `web`, `web/dist`, `tmp` and `bin`: the host and inner Makefiles refuse them (plus a symlinked `.run` on the host) before any target runs, the dev-services entrypoint refuses the same four `/app` paths before building, and Vite refuses a symlinked `web/dist` (`scripts/test-vite-guard.sh`). Generation containment is separate: `scripts/generate.sh` refuses a symlink at `web` itself and links under `internal` or `web/src`, and `scripts/check-generated.sh` refuses links in the disposable source copy outside installed dependencies. Generator configs are validated so generators write only under the declared paths in `scripts/generated-paths.conf`.

Frontend interaction tests and browser E2E journeys are not implemented in this shell slice; add them with their owning feature slices rather than treating the current type check as those suites. OpenAPI contract content belongs to #11; the generation, validation and drift machinery around it is implemented and activates when those inputs land. sqlc generation and vet are implemented for `internal/database` (#29).

### CI, generated sources and dependency updates

- `.github/workflows/ci.yml` runs on every pull request (including owner and release PRs) and every push to `main`. Parallel `quality`, `backend`, `frontend`, `generated` and `build` jobs execute the same Make targets as the host through the pinned development image (`scripts/ci-run.sh`); the `lifecycle` job and the production image smoke test in `build` run directly on the runner, because they exercise host Docker and shell behaviour rather than the development image. Image loading and dependency caches (keyed by lockfiles and tool manifests: `Dockerfile`, `go.mod`, `go.sum`, `web/package.json`, `web/pnpm-lock.yaml`) are shared through the `.github/actions/ci-setup` composite action, and superseded PR runs cancelled. Browser E2E and contract compatibility jobs join when their inputs land; Trivy scanning belongs to #58.
- The required aggregate `ci` check always runs and fails closed: any required failure, cancellation, missing result or unexpected skip fails it. Only an explicit docs-only change (markdown under `docs/` or top-level markdown) permits job skips. Reproduce the full suite locally with `make check-ci`.
- `renovate.json` configures the hosted Renovate GitHub App per #14: security updates immediately when available, weekly patch/minor groups per ecosystem, weekly container digest grouping, separate major PRs, monthly lockfile maintenance, a three-PR concurrency limit and no automerge. Activation — installing the hosted app on this repository — is the owner step tracked in #32; until then the file has no effect. Generator updates land in a dedicated group and require `make generate` with the regenerated outputs committed as a separate commit in the same PR. The golangci-lint pin in the `Dockerfile` is updated by deliberate PRs; Renovate does not track it yet. For security updates, enable GitHub's dependency graph and Dependabot alerts and grant Renovate read access to Dependabot alerts (#32).

### Build and cleanup

- `make build` — build the Vite assets and then compile `bin/moneyrows` with `CGO_ENABLED=0` inside Compose.
- `make image` — build `moneyrows:local-<worktree-id>` from the multi-stage Dockerfile. The production stage is static, non-root (`65532:65532`), and contains only the executable, CA certificates and timezone data.
- `make clean` — remove ignored `bin`, `tmp` and `web/dist` outputs while preserving development data and installed dependencies. The cleanup script derives its root from its own location, rejects environment overrides, and refuses symlinked ancestor paths before any removal. Later Go builds recreate `web/dist` first.
- `make destroy` — preflight and remove only containers, private volumes and networks with exact project, worktree ID and canonical path ownership, including the expected `/app` bind mount. It refuses overrides, foreign resources, orphaned foreign volumes, non-generated `.env` files and unexpected `.run` contents before mutation; cleanup names generated files instead of recursively deleting `.run`. It never uses orphan deletion and preserves the shared external pnpm store.

### Trust setup

`make setup` automatically creates a private per-checkout CA and separate app/OIDC leaf certificates under `.run/tls/`; only `certs/` is mounted into containers. The CA signing key is generated in a host temporary directory outside the checkout, used only while signing, and discarded; no CA signing key is retained in `.run` or exposed through the `/app` bind mount. Each leaf SAN contains only its intended worktree hostname, and setup uses `openssl verify -verify_hostname` (including expiry and chain checks) before reusing certificates. Leaves expire after 825 days and the CA after 3650 days. Setup reuses valid certificates and does not rotate them; after expiry, `make setup` regenerates both. To rotate before expiry: run `make stop`, remove only the generated `.run/tls/certs/*.pem` files, run `make setup`, re-import the new `.run/tls/certs/ca.pem` into any browser or OS trust store that trusted the previous CA, then `make dev`. Setup does not run `mkcert -install`, import a CA, or otherwise change host trust. For a trusted CLI request, use the generated CA and the assigned address in a subshell so identity variables do not leak into the current shell:

```bash
(source scripts/worktree-env.sh; \
  curl --cacert .run/tls/certs/ca.pem \
    --resolve "$APP_HOST:$APP_PORT:127.0.0.1" \
    "https://$APP_HOST:$APP_PORT/")
```

For a browser, manually import `.run/tls/certs/ca.pem` into that browser profile or OS trust store if desired. No CA private key remains under `.run/tls/private/`; only the leaf private keys needed by the development services are present under `certs/`. Hostnames are worktree-specific because cookies span ports; ports are dynamic and must be taken from `make urls` or `.run/ports.env`. Services bind to loopback only; use SSH or editor port forwarding for remote access.

### Reserved slices

The #27 shell intentionally left out production database initialization, SQLite migrations, application authentication, session/CSRF implementation, and CI configuration. The #29 database slice now provides durable storage initialization, migrations, development reset and health probes (see below), and #66 provides CI configuration, lint and generation drift machinery. Still reserved: application authentication, session/CSRF implementation, domain schema (transactions, categories, counterparties), seed fixtures, and OpenAPI contract content (#11). The mock OIDC process is only a local development provider and is not an authentication bypass. Domain schema and deterministic fixtures belong to the data slices, and real sign-in belongs to the auth slice.

### Durable database (#29)

The `internal/database` package owns SQLite connections, the exclusive storage lock and the embedded migration history. All persistence-specific behaviour stays in that package; feature packages receive `*sql.DB` handles through constructors and never open connections themselves.

- **Driver and connections.** Pinned `modernc.org/sqlite` through `database/sql`. WAL journal mode, `synchronous=FULL`, `BEGIN IMMEDIATE` and a five-second busy timeout on the writer; foreign keys and the same busy timeout on every connection. Initialization sets WAL explicitly and persists it in the database header; normal opening verifies WAL and FULL synchronous before any operation and never rewrites the header of an existing database. The writer uses `mode=rw` so it cannot create a missing file. One read/write connection pool (`SetMaxOpenConns(1)`) and a separate read-only pool (`SetMaxOpenConns(4)`, opened with SQLite `mode=ro` and `query_only`). Pool limits are internal and not configurable; contention is classifiable as recoverable and operations honor context deadlines.
- **Exclusive lock.** An advisory `flock` on `<database-path>.lock` is acquired before SQLite opens the file and held until after the last connection closes. A second replica fails fast with `ErrLockContended`. The lock alone cannot guarantee fencing across nodes; the operator must verify storage locking.
- **Initialization.** `moneyrows init` explicitly creates a new mode-0600 file with exclusive `O_EXCL` creation and migrates it; it refuses existing files and stale sidecars (`ErrExists`, `ErrStaleSidecars`). Failed initialization removes only files it created, while still holding the lock. Paths must be absolute and canonical; symlinked ancestors, file symlinks and hardlinks are rejected. Normal startup (`moneyrows serve`, the default) requires a non-empty regular SQLite file with a valid non-empty history prefix and never bootstraps missing, empty or foreign storage. Before SQLite opens the file, startup proves actual writer capability — the database file must open read-write and its directory must accept sidecar creation, because SQLite `mode=rw` silently falls back to read-only on write-protected files — and refuses unsuitable sidecars (symlinks, hardlinks, non-writable files, or any rollback journal, which a WAL database never creates). Missing database (`ErrNotFound`), contended lock, history gaps, checksum mismatch, newer schema, failed migration or failed integrity check all exit nonzero with sanitized actionable logs before the main listener accepts traffic. The migration runner also validates the `schema_migrations` structure itself — STRICT table, integer primary key, required columns — before trusting any history row, so a plain `CREATE TABLE AS` copy is refused.
- **Migrations.** Embedded sequential forward SQL migrations under `internal/database/migrations/` (`NNNN_name.sql`). Each complete script is executed by the SQLite driver and its generated `RecordMigration` call commits in one immediate transaction; generated `ListAppliedMigrations` reads history. `schema_migrations` is a STRICT table (`version`, `checksum` as lowercase hex SHA-256, `applied_at` as UTC Unix milliseconds). The runner requires an immutable gapless prefix and matching checksums, fails closed on mismatch, gaps or newer schema, and runs `PRAGMA foreign_key_check` and `PRAGMA quick_check` after migrations. Earlier successful migrations remain committed on failure; interrupted migrations roll back and there is no automatic downgrade.
- **Configuration.** `MONEYROWS_DATABASE_PATH` (default `/data/moneyrows.db`), `MONEYROWS_ADDR` (default `:8080`), `MONEYROWS_PROBES_ADDR` (default `:9090`).
- **Operator storage.** Provision persistent `/data` writable by runtime UID/GID `65532:65532`, with space and permissions for the database, WAL, shared-memory, rollback-journal and lock sidecars; the root filesystem remains read-only. Run one replica with stop-before-replace semantics and verify filesystem locking, durable flushes and fencing during node failure or forced replacement. The operator owns backup/restore and must never point development commands at production storage. Missing, read-only or unsuitable mounts fail rather than falling back to ephemeral storage.
- **Probes.** Unauthenticated `GET /health/startup`, `GET /health/live` and `GET /health/ready` are served on the private probes listener (default `:9090`), which must be excluded from ingress. Responses are minimal 200/503 status codes without sensitive detail. `/health/live` is independent of SQLite; `/health/ready` also pings the database and returns 503 once shutdown begins.
- **Shutdown.** On SIGTERM/SIGINT or either listener failure the process becomes unready immediately and stops intake. It drains in-flight requests for up to 30 seconds, then cancels remaining request contexts and force-closes both servers before closing database connections, releasing the storage lock and exiting. Startup readiness is never set before the application listener is bound. Because `sql.DB.Close` leaves outstanding `Conn` and `Tx` handles open, the database close verifies both pools' physical connections actually closed: while any remain, close fails with an explicit error and retains the exclusive lock so a competing process cannot open the storage underneath a live connection; callers return outstanding handles and retry, and process shutdown fails closed rather than releasing the lock early.
- **sqlc.** Root `sqlc.yaml` generates typed Go from `internal/database/queries.sql` into `internal/database/internal/db/` (private to the feature via Go's internal-package rule). Run `make generate` to regenerate and `make check-generated` to validate. Generated files are committed separately from handwritten changes, never hand-edited, and excluded from Go formatting targets while remaining in compilation and tests.
- **Development.** `make setup` initializes missing storage or migrates existing storage through `scripts/dev-database`, without building the web assets or regenerating sources first, and is idempotent while development services hold the storage lock. Quality, generation and build targets prepare host state and dependencies without opening the persistent database. `make reset` is dev-only and destructive: the helper validates `/data` markers against the injected worktree ID and canonical checkout path, rejects symlinks, and holds the same storage lock across removal of only the known SQLite files and reinitialization, without opening or migrating the existing database first so corrupt storage can be reset. Markers, the lock file and unrelated files are preserved; marker mismatch or lock contention refuses the reset.
