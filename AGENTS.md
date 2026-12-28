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

### Implementation

- Write idiomatic, self-explanatory code consistent with nearby conventions. Avoid dead code and unnecessary boilerplate.
- Use comments to explain non-obvious intent, constraints and trade-offs.
- Handle failures explicitly. Consider how errors and partial operations affect security, data integrity and reliability.

### Testing and verification

- Test observable behaviour, business rules, invariants and meaningful failures at the level that provides confidence most directly.
- Prioritize risk over coverage targets. Avoid tests of framework behaviour, trivial plumbing or internal call sequences.
- Hold tests to production code standards. Keep them deterministic, isolated and maintainable; use mocks sparingly.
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

Run `make help` for the full target list. Host prerequisites are a non-root user, GNU Make, Bash, Docker with Compose v2, curl, OpenSSL and `sha256sum`. Host Go, Node.js and pnpm installations are not used: setup, tests, checks and builds run in the pinned Compose development image. The Dev Container uses that same `dev` service and has no Docker socket mount. The same `make setup`, `make test`, `make check` and `make build` commands also work directly inside that container; inner targets use the identity injected by Compose and never derive host identity or invoke Docker. Host-only targets (`dev`, `urls`, `status`, `logs`, `stop`, `image`, `destroy`, `check-ci`, `test-destroy-guard`, `test-lifecycle` and `test-image-smoke`) must be run on the host, never inside the development image; the inner Makefile refuses them explicitly.

The canonical checkout path determines the Compose project and the two `.localhost` hostnames. Docker assigns fresh loopback ports on each `up`; `make dev` records the actual assignments in `.run/ports.env`, and `make urls` refreshes them whenever services are running so a recreate cannot leave stale addresses. Do not override identity variables on the Make command line.

### Daily flow

- `make setup` — generate per-checkout TLS material, preflight existing private volumes by exact name and ownership labels before any mutation (refusing foreign volumes even with expected names), create the shared external pnpm download store when absent, initialize isolated Go/node/data volumes, and install frozen Go and pnpm dependencies. The Go module download runs from a disposable directory holding copies of `go.mod` and `go.sum` with the workspace disabled and the shared caches inherited, and fails with an actionable message instead of rewriting the tracked module files when the manifest is incomplete. The data volume is verified empty before initialization; the Go and node volumes may contain base-image content copied up by Docker on first mount, so their ownership is proven by the volume labels checked during preflight rather than by emptiness. Storage markers are verified before any write and ownership is set without recursive chown. It is safe to repeat with the generated `.env`, but refuses to replace a non-generated one. Direct inner `make setup` installs dependencies using the injected identity and already initialized Compose volumes; host TLS and volume lifecycle remain on the host.
- `make dev` — build the ignored Vite output, start Air, Vite HMR and the mock OIDC provider, then wait for verified app HTTPS, the Vite client, the Go backend, matching OIDC discovery and API/auth proxy responses. The Vite app is the same-origin application entry point; the Go backend is also exposed on loopback for diagnostics.
- `make urls` — print the app (Vite), mock OIDC, backend and CA addresses from the actual Docker assignments.
- `make status` / `make logs` — inspect service state and logs.
- `make stop` — stop services while preserving isolated dependencies and data.

### Quality

- `make fmt` — explicitly apply Go and Prettier formatting and safe lint fixes (golangci-lint `--fix`, ESLint `--fix`) inside the development image.
- `make lint` — run golangci-lint (govet, staticcheck, errcheck, ineffassign, unused) and type-aware ESLint with react-hooks and jsx-a11y without modifying tracked sources.
- `make test` — run Go tests and strict frontend type checks. `make test-go`, `make test-web` and `make test-race` are available separately. Go tests and race tests build `web/dist` first.
- `make generate` — explicitly regenerate all OpenAPI and sqlc outputs after contract changes, using the pinned generators preinstalled in the development image. Contract inputs are `api/openapi.yaml` with `api/oapi-codegen.yaml` (API contract slice #11) and `sqlc.yaml` (persistence slice #12); until they land the target reports the missing inputs explicitly. Before any generator runs, the configs are validated with the pinned js-yaml dependency: only sqlc v2 Go output under `internal/**/db` and an oapi-codegen `.go` output under `internal/httpapi/generated` are accepted, so generation cannot write outside the declared generated paths.
- `make check-generated` — validate the OpenAPI contract (Redocly) and SQL (sqlc vet), detect changed, missing and new generated files by regenerating in a disposable copy, and confirm with `go list` that every regenerated Go source is selected for compilation, so generated code excluded by filename, build tags or module boundaries cannot silently escape the build. It never modifies tracked sources.
- `make check` — verify formatting without writing sources, run lint, applicable tests, contract validation, generation drift, module-file integrity, vet and the production executable build, and run the isolated destroy, lifecycle and CI aggregate regressions. It does not invoke `make fmt` or hide formatting failures. Direct inner `make check` runs the inner quality checks; host-only safety regressions remain in the host target.
- `make check-ci` — reproduce every CI check locally: `make check` plus `make test-race` and the production image build and smoke test. Contract compatibility checks and browser E2E journeys join it when their owning slices land.
- `make test-destroy-guard` — exercise refusal and valid cleanup in a disposable fake-Docker checkout; it never runs destroy in the real checkout. Host-only: requires Bash and a fake Docker binary, not the development image.
- `make test-lifecycle` — exercise the inner Make boundary, foreign `.env` preservation, ephemeral TLS signing and certificate hostname checks in disposable fixtures. Host-only: requires Bash and OpenSSL on the host.
- `make test-image-smoke` — build and smoke-test the production image on a loopback-only dynamic port with a read-only root filesystem, real JS/CSS requests and graceful shutdown. Host-only: requires Docker on the host.

Generated Go and TypeScript sources (directories listed in `scripts/generated-paths.conf`, collapsed via `.gitattributes`) are committed but never hand-edited: commit them in a separate commit in the same PR as the source changes that produced them. They stay compiled, vetted and type-checked while formatting and style linting exempt them. `scripts/test-generation.sh` verifies generation, validation and drift detection against synthetic fixture contracts, because no product schemas exist yet.

Frontend interaction tests and browser E2E journeys are not implemented in this shell slice; add them with their owning feature slices rather than treating the current type check as those suites. OpenAPI/sqlc contract content belongs to #11/#12; the generation, validation and drift machinery around it is implemented here and activates when those inputs land.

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

This #27 shell intentionally has no production database initialization, SQLite migrations, seed/reset commands, application authentication, or session/CSRF implementation. The mock OIDC process is only a local development provider and is not an authentication bypass. OpenAPI/sqlc contract content belongs to the API contract slice (#11), data initialization and deterministic fixtures belong to the data slices, and real sign-in belongs to the auth slice; the generation, validation and drift machinery around those contracts is provided by #28. The production server currently defaults to `MONEYROWS_ADDR=:8080`; storage and health semantics requiring SQLite remain with their owning slices.
