# Development workflow

Conventions for branching, committing, reviewing, CI and releases. For issue traceability, see [issue tracker conventions](issue-tracker.md).

## Branches

Keep `main` releasable as the only permanent branch. Branch from it as `<type>/<issue-number>-<short-description>` (omit the number for issue-less work). Keep branches short-lived. Use squash and merge only, then delete the branch.

## Agent authority

Agents may investigate and file new issues independently. Start implementation only on assignment or explicit instruction. Within scope, agents may branch, commit, push, open and update PRs, and address feedback and CI failures. Keep unrelated work separate.

The owner approves scope or acceptance changes, ordinary merges and production deployment. Only Release Please PRs merge automatically once `main` branch protection and required checks pass. Revisit autonomy as confidence grows.

## Commits

Use atomic, coherent [Conventional Commits](https://www.conventionalcommits.org/): `type(optional-scope): description`, with optional meaningful scopes, concise English imperative descriptions and rationale when useful.

Types: `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`, `ci`, `chore`, `revert`. Mark breaking changes with `!` and a `BREAKING CHANGE:` footer. Fold checkpoints and review corrections into logical commits before final review. Issue references are optional in commits. No AI attribution, generated-by messages or co-author trailers.

## Pull requests

Each PR covers one concern. GitHub uses the PR title as the squash commit subject, so use a Conventional Commit title that reflects the release impact. For breaking changes, include `!` in the title and preserve the `BREAKING CHANGE:` footer in the squash commit body. Include visuals for meaningful UI changes. Use synthetic data only.

Implementers verify and inspect their diff before requesting review. For the next three implementation tickets, the PR reports the [change size](../../AGENTS.md#change-size) items through the pull request template.

For substantive changes, two independent agents review the same revision in parallel: one checks requirements, correctness, security, regressions and tests; the other checks engineering quality, simplicity, architecture and conventions. Both apply the [change size](../../AGENTS.md#change-size) rules. Record outcomes in PR comments. Resolve high and critical findings, assess others on merit, and repeat both reviews on revised changes. Trivial low-risk changes may skip independent review.

Keep model and orchestration choices outside this agreement.

## CI

Run CI on every PR and push to `main`. Require an up-to-date branch and passing applicable checks on the reviewed revision, including owner and release PRs. Automated path filtering skips redundant checks only for docs-only PRs and strict release-metadata-only diffs (`CHANGELOG.md`, `version.txt`, `.release-please-manifest.json`) on PRs and `main` pushes; mixed or ordinary changes run the full suite.

The workflow is `.github/workflows/ci.yml` and the required aggregate check is `ci`; `make check-ci` reproduces the suite locally. Branch ruleset protection on `main` requires PRs, up-to-date branches, resolved conversations, signed commits, squash-only merges and passing `ci` (#32).

For [automation](../automation.md) changes, `make check-compatibility` runs the `generated` job's compatibility gate. It fetches the latest public GitHub Release's `openapi.yaml`, skipping comparison only when the release list is empty. The checker follows local component references in the two marked operations, compares bearer security, parameters, request and response schemas and submission metadata, and ignores browser-only routes and counterparty selection. Review changes to prose and business rules alongside the synthetic HTTP fixtures in `TestIntegration`; structural checks cannot prove runtime semantics. To compare two local contracts inside the development image, run `node web/scripts/check-compatibility.mjs <published.yaml> <candidate.yaml>` from the repository root.

Agents may never bypass or weaken checks to pass. Only the owner may override CI in an emergency; document why on the PR and track outstanding remediation in an issue.

## Releases and images

[Release Please](../../.github/workflows/release-please.yml) maintains a version and changelog PR from `main`, skips release creation, pauses while the latest manifest version is still unpublished, and enables GitHub native auto squash merge on that trusted same-repo bot PR pinned to its expected head SHA. The [configuration](../../release-please-config.json) starts at `0.1.0` (`0.0.0` means unreleased) and keeps open release PRs up to date with `main`. Use SemVer: `fix` and `perf` patch, `feat` minor, breaking changes minor before 1.0 and major thereafter. Other nonbreaking types alone do not trigger releases. Promotion to 1.0 requires an explicit owner decision and corresponding gate change. No fixed cadence.

Squash-merging the release PR (automatically via the Release Please App once `main` protection and required checks pass, or manually by `nreymundo`) authorizes automated Git tagging, GitHub Release and image publication. Ordinary PRs never auto-merge. Publish only approved releases to `ghcr.io/nreymundo/moneyrows:<version>`. Never overwrite version tags or publish floating tags. Include OCI source, revision and version metadata and record the digest in the release. Match repository visibility: explicitly verify public package access on first publication because [GHCR defaults to private](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#pushing-container-images). Deploy independently outside this repository by exact version or digest.

### Owner setup and approval

Proposal automation stays disabled while both App variables are unset. Setting either activates it on the next push to `main`; incomplete credentials or a mismatched bot login fail the job.

1. Reuse the existing `nico-release-bot` GitHub App installed on selected repositories only (including `nreymundo/moneyrows`), granting Contents and Pull requests read/write (Pull requests write covers PR labels, so Issues permission is not required). Because sharing one App private key across selected repositories allows any repository holding that secret to mint installation tokens for the other selected repositories, restrict installation strictly to trusted selected repositories; `release-please.yml` keeps the minted short-lived installation token scoped to `nreymundo/moneyrows` only. Enable **Allow auto-merge** in repository Pull Request settings. Set Actions variables `RELEASE_PLEASE_CLIENT_ID` and `RELEASE_PLEASE_LOGIN` (the App slug followed by `[bot]`) and secret `RELEASE_PLEASE_PRIVATE_KEY`. The installation token allows PR CI and post-merge release workflows to run. Keep branch rules and default Actions restrictions in place. Grant the repository Actions write access to the GHCR package and keep the serialized publication workflow its sole writer: GHCR has no atomic create-only tag operation.
2. Release Please enables GitHub native auto squash merge only for its own same-repo `release-please--branches--main` PR carrying `autorelease: pending`, waiting for `main` branch protection and passing required checks. `nreymundo` may also squash-merge it manually. Before production deployment, still check the [quality gates](https://github.com/nreymundo/moneyrows/issues/15#issuecomment-8126460696), real Authentik admission, denial and logout, scan findings and any exceptions, retaining private evidence separately.
3. [Publication](../../.github/workflows/release.yml) checks the merged PR (merged by `nreymundo` or `RELEASE_PLEASE_LOGIN`), exact SHA, changelog, version and successful `main` push CI including `ci`. It follows the [publication order](https://github.com/nreymundo/moneyrows/issues/20#issuecomment-8127903603) below. Run `python3 -B scripts/test-release.py` for synthetic gate tests without credentials.
4. On first publication, open the GitHub package settings and explicitly set visibility to **Public**. Confirm anonymous access from a clean host by running `DOCKER_CONFIG="$(mktemp -d)" docker pull "ghcr.io/nreymundo/moneyrows@$digest"` using the published index digest. Record the result before deployment.

### Production image verification

For deployment, upgrades and recovery, follow [Production operations](../operations.md). Keep [populated upgrade coverage](../../internal/database/migrate_test.go) for every released schema when adding migrations.

Every PR and `main` push outside skipped docs-only PRs or release-metadata-only diffs requires [both native Linux runners](../../.github/workflows/verify-images.yml). Locally `make check-ci` runs the host architecture through `make test-image-smoke`; reproduce the other on a matching Docker host or with existing emulation using `bash scripts/test-image-smoke.sh arm64` or `amd64`. The smoke test checks OCI metadata, static linkage, non-root read-only operation, initialization, upgrade from migration 1, storage refusals, probes, assets, version, shutdown and restart. Trivy scans the saved image without Docker socket access.

For releases the read-only verification workflow takes the full approved SHA and version without `v`; it skips smoke tests and runs only the production build (`scripts/build-image.sh`), archive export, vulnerability gate and SPDX SBOM generation (`scripts/scan-image.sh ... release`). Both platforms must pass before any push. The publisher builds the index from the same run's `verified-amd64` and `verified-arm64` archives, checks Trivy's SPDX documents against their image IDs, revision and version, and records the intended digests in a draft before pushing by digest. It signs the index with keyless Cosign, creates GitHub provenance for the index and SBOMs, verifies the evidence, then [attaches and byte-checks](../../scripts/attach-contract.sh) both SBOMs and `openapi.yaml` from the approved commit. Only then can it assign the image version, create `v<version>` and publish. Omitting `version` selects CI verification (smoke tests and review scan) with a short SHA and produces no release artifacts.

On interruption inspect the original run and draft. For an evidenced infrastructure failure use **Re-run failed jobs** on that run. Preserve the verified artifacts, pending label and draft; never rebuild after staging. Resume requires the original SHA, digests and identical attachments; matching tags are reused. Stop and investigate any conflict, lost artifacts or missing evidence. If only pending-label cleanup failed after finalization, verify the release below before removing `autorelease: pending` manually. Never deploy a draft or an unverified tag.

### Before deployment

Read the approved merge SHA from the PR and index digest from the finalized release. In an empty directory with authenticated GitHub CLI, regctl and Cosign 3, set `sha`, `version` (without `v`) and `digest` (`sha256:…`). Run with Bash:

```bash
set -euo pipefail
repo=nreymundo/moneyrows
image=ghcr.io/$repo
identity=https://github.com/$repo/.github/workflows/release.yml@refs/heads/main
test "$(gh api "repos/$repo/git/ref/tags/v$version" --jq .object.sha)" = "$sha"
test "$(regctl manifest digest "$image:$version")" = "$digest"
cosign verify --certificate-identity "$identity" --certificate-github-workflow-sha "$sha" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com "$image@$digest"
gh release download "v$version" -R "$repo" -p '*.spdx.json' -p openapi.yaml
for subject in "oci://$image@$digest" moneyrows-{amd64,arm64}.spdx.json; do
  gh attestation verify "$subject" --repo "$repo" --source-digest "$sha" \
    --source-ref refs/heads/main --cert-identity "$identity"
done
regctl manifest get "$image@$digest"
sha256sum moneyrows-*.spdx.json
gh api "repos/$repo/contents/api/openapi.yaml?ref=$sha" -H 'Accept: application/vnd.github.raw+json' | cmp - openapi.yaml
```

Match both platform digests and SBOM checksums to the release. Stop on failure. Deploy independently by verified digest or exact verified version following [Production operations](../operations.md).

### Scan findings and exceptions

Inspect every finding in the scan step, including those with no fix. Scanner errors and incomplete reports always fail verification. PRs and main report fixable HIGH/CRITICAL findings as release blockers. Supplying a release version (locally `bash scripts/test-image-smoke.sh amd64 0.1.0`) enforces that block. Only the owner may approve a temporary exception. Record the exact finding, package, installed version, mitigation and expiry in an owner-authored issue comment. The owner sets the repository Actions variable `TRIVY_EXCEPTIONS` to a JSON array, for example:

```json
[{"id":"CVE-2099-1234","package":"example","installed":"1","approval":"https://github.com/nreymundo/moneyrows/issues/58#issuecomment-1","justification":"Synthetic mitigation","expires":"2099-01-01"}]
```

Verify authorship and scope against the comment during release review. The gate checks the link format, justification, exact match and expiry (inactive from 00:00 UTC on that date). Remove resolved entries. To reproduce locally export the same JSON. [Weekly rescans](../../.github/workflows/rescan.yml) pull both platforms of the latest public GitHub Release by immutable version, open a GitHub issue mentioning the owner for findings or errors, and skip only while there is no stable release.
