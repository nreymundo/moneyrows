# Development workflow

Conventions for branching, committing, reviewing, CI and releases. For issue traceability, see [issue tracker conventions](issue-tracker.md).

## Branches

Keep `main` releasable as the only permanent branch. Branch from it as `<type>/<issue-number>-<short-description>` (omit the number for issue-less work). Keep branches short-lived. Use squash and merge only, then delete the branch.

## Agent authority

Agents may investigate and file new issues independently. Start implementation only on assignment or explicit instruction. Within scope, agents may branch, commit, push, open and update PRs, and address feedback and CI failures. Keep unrelated work separate.

The owner approves scope or acceptance changes and ordinary merges, and retains exclusive release approval and production deployment authority. Revisit autonomy as confidence grows.

## Commits

Use atomic, coherent [Conventional Commits](https://www.conventionalcommits.org/): `type(optional-scope): description`, with optional meaningful scopes, concise English imperative descriptions and rationale when useful.

Types: `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`, `ci`, `chore`, `revert`. Mark breaking changes with `!` and a `BREAKING CHANGE:` footer. Fold checkpoints and review corrections into logical commits before final review. Issue references are optional in commits. No AI attribution, generated-by messages or co-author trailers.

## Pull requests

Each PR covers one concern. GitHub uses the PR title as the squash commit subject, so use a Conventional Commit title that reflects the release impact. For breaking changes, include `!` in the title and preserve the `BREAKING CHANGE:` footer in the squash commit body. Include visuals for meaningful UI changes. Use synthetic data only.

Implementers verify and inspect their diff before requesting review. For the next three implementation tickets, the PR reports the [change size](../../AGENTS.md#change-size) items through the pull request template.

For substantive changes, two independent agents review the same revision in parallel: one checks requirements, correctness, security, regressions and tests; the other checks engineering quality, simplicity, architecture and conventions. Both apply the [change size](../../AGENTS.md#change-size) rules. Record outcomes in PR comments. Resolve high and critical findings, assess others on merit, and repeat both reviews on revised changes. Trivial low-risk changes may skip independent review.

Keep model and orchestration choices outside this agreement.

## CI

Run CI on every PR and push to `main`. Require an up-to-date branch and passing applicable checks on the reviewed revision, including owner and release PRs. Automated path filtering may skip irrelevant checks for docs-only changes.

The workflow is `.github/workflows/ci.yml` and the required aggregate check is `ci`; `make check-ci` reproduces the suite locally. Branch ruleset protection on `main` requires PRs, up-to-date branches, resolved conversations, signed commits, squash-only merges and passing `ci` (#32).

For [automation](../automation.md) changes, `make check-compatibility` runs the `generated` job's compatibility gate. It fetches the latest public GitHub Release's `openapi.yaml`, skipping comparison only when the release list is empty. The checker follows local component references in the two marked operations, compares bearer security, parameters, request and response schemas and submission metadata, and ignores browser-only routes and counterparty selection. Review changes to prose and business rules alongside the synthetic HTTP fixtures in `TestIntegration`; structural checks cannot prove runtime semantics. To compare two local contracts inside the development image, run `node web/scripts/check-compatibility.mjs <published.yaml> <candidate.yaml>` from the repository root.

Agents may never bypass or weaken checks to pass. Only the owner may override CI in an emergency; document why on the PR and track outstanding remediation in an issue.

## Releases and images

Release Please maintains a version and changelog PR from `main`. Start at `0.1.0`. Use SemVer: `fix` and `perf` patch, `feat` minor, breaking changes minor before 1.0 and major thereafter. Other nonbreaking types alone do not trigger releases. Explicitly decide when to promote to 1.0. No fixed cadence.

The owner merges the release PR to authorize automated Git tagging, GitHub Release and image publication. Publish only approved releases to `ghcr.io/nreymundo/moneyrows:<version>`. Never overwrite version tags or publish floating tags. Include OCI source, revision and version metadata and record the digest in the release. Match repository visibility: explicitly verify public package access on first publication because [GHCR defaults to private](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#pushing-container-images). Deploy independently outside this repository by exact version or digest.

Follow the [quality gates](https://github.com/nreymundo/moneyrows/issues/15#issuecomment-8126460696) and [release verification and publication order](https://github.com/nreymundo/moneyrows/issues/20#issuecomment-8127903603). Configure Release Please so approval cannot publish a completed GitHub Release or versioned image before verification. Resume interrupted publication against the approved commit and existing digests.

After owner approval and verification, before finalizing the release, run `bash scripts/attach-contract.sh <release-tag> <approved-full-commit-sha>` with GitHub CLI release write access. The draft must target that exact SHA. The script uploads `api/openapi.yaml` from the commit as `openapi.yaml` and verifies the downloaded bytes, reusing an identical attachment on resume. Stop on failure. Approval, draft creation and finalization belong to #59.

### Production image verification

For deployment, upgrades and recovery, follow [Production operations](../operations.md). Keep [populated upgrade coverage](../../internal/database/migrate_test.go) for every released schema when adding migrations.

Every non-docs PR and main push requires [both native Linux runners](../../.github/workflows/verify-images.yml). Locally `make check-ci` runs the host architecture through `make test-image-smoke`; reproduce the other on a matching Docker host or with existing emulation using `bash scripts/test-image-smoke.sh arm64` or `amd64`. The smoke test checks OCI metadata, static linkage, non-root read-only operation, initialization, upgrade from migration 1, storage refusals, probes, assets, version, shutdown and restart. Trivy scans the saved image without Docker socket access.

For release, #59 must call `./.github/workflows/verify-images.yml` with `revision` set to the approved full commit SHA and `version` to the approved version (e.g. `0.1.0`, without `v`). Require success before any push. Consume `image.tar` from each of the same run’s `verified-amd64` and `verified-arm64` artifacts. Stop on missing evidence; never rebuild between verification and publication. Omitting `version` selects CI verification with a short SHA and produces no release artifacts. This workflow has read-only repository permissions and publishes nothing to GHCR.

Inspect every finding in the scan step, including those with no fix. Scanner errors and incomplete reports always fail verification. PRs and main report fixable HIGH/CRITICAL findings as release blockers. Supplying a release version (locally `bash scripts/test-image-smoke.sh amd64 0.1.0`) enforces that block. Only the owner may approve a temporary exception. Record the exact finding, package, installed version, mitigation and expiry in an owner-authored issue comment. The owner sets the repository Actions variable `TRIVY_EXCEPTIONS` to a JSON array, for example:

```json
[{"id":"CVE-2099-1234","package":"example","installed":"1","approval":"https://github.com/nreymundo/moneyrows/issues/58#issuecomment-1","justification":"Synthetic mitigation","expires":"2099-01-01"}]
```

Verify authorship and scope against the comment during release review. The gate checks the link format, justification, exact match and expiry (inactive from 00:00 UTC on that date). Remove resolved entries. To reproduce locally export the same JSON. [Weekly rescans](../../.github/workflows/rescan.yml) pull both platforms of the latest public GitHub Release by immutable version, open a GitHub issue mentioning the owner for findings or errors, and skip only while there is no stable release.
