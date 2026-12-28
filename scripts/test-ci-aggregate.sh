#!/usr/bin/env bash
# Focused regressions for the required aggregate ci status and the docs-only
# change detection. All fixtures are disposable; no repository state is read
# beyond the scripts under test.

set -euo pipefail

REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
fixture="$(mktemp -d /tmp/moneyrows-ci-aggregate.XXXXXX)"
trap 'rm -rf -- "$fixture"' EXIT
failures=0

pass() {
  printf 'PASS: %s\n' "$1"
}

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

aggregate="$REPO_ROOT/scripts/ci-aggregate.sh"
docs_only_script="$REPO_ROOT/scripts/ci-docs-only.sh"

# Run the aggregate with a controlled job-result environment. Arguments are
# JOB=RESULT pairs; CI_DOCS_ONLY and CI_REQUIRED_JOBS come from the environment.
run_aggregate() {
  local env_args=()
  local pair
  for pair in "$@"; do
    env_args+=( "$pair" )
  done
  set +e
  env -i PATH="$PATH" \
    CI_REQUIRED_JOBS="${CI_REQUIRED_JOBS:-quality backend}" \
    CI_DOCS_ONLY="${CI_DOCS_ONLY:-false}" \
    "${env_args[@]}" \
    bash "$aggregate" >"$fixture/output" 2>&1
  status=$?
  set -e
}

expect_status() {
  local expected="$1" description="$2"
  if [[ "$status" -eq "$expected" ]]; then
    pass "$description"
  else
    fail "$description (expected exit $expected, got $status)"
    cat "$fixture/output" >&2
  fi
}

# All required jobs succeed: the aggregate passes.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=false \
  run_aggregate CI_RESULT_QUALITY=success CI_RESULT_BACKEND=success
expect_status 0 'aggregate passes when every required job succeeds'

# A failed required job fails the aggregate.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=false \
  run_aggregate CI_RESULT_QUALITY=success CI_RESULT_BACKEND=failure
expect_status 1 'aggregate fails when a required job fails'

# A cancelled required job fails the aggregate.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=false \
  run_aggregate CI_RESULT_QUALITY=cancelled CI_RESULT_BACKEND=success
expect_status 1 'aggregate fails when a required job is cancelled'

# A skipped required job outside a docs-only change is an unexpected skip.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=false \
  run_aggregate CI_RESULT_QUALITY=skipped CI_RESULT_BACKEND=success
expect_status 1 'aggregate fails on an unexpected skip'

# Skips are permitted only for an explicit docs-only change.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=true \
  run_aggregate CI_RESULT_QUALITY=skipped CI_RESULT_BACKEND=skipped
expect_status 0 'aggregate permits skips for an explicit docs-only change'

# Docs-only never excuses a real failure.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=true \
  run_aggregate CI_RESULT_QUALITY=skipped CI_RESULT_BACKEND=failure
expect_status 1 'aggregate still fails a real failure on a docs-only change'

# A missing result fails closed.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=false \
  run_aggregate CI_RESULT_QUALITY=success
expect_status 1 'aggregate fails closed when a required result is missing'

# An unknown result value fails closed.
CI_REQUIRED_JOBS="quality backend" CI_DOCS_ONLY=false \
  run_aggregate CI_RESULT_QUALITY=success CI_RESULT_BACKEND=banana
expect_status 1 'aggregate fails closed on an unknown result value'

# Job names with dashes map to underscored result variables.
CI_REQUIRED_JOBS="dev-image" CI_DOCS_ONLY=false \
  run_aggregate CI_RESULT_DEV_IMAGE=success
expect_status 0 'aggregate maps dashed job names to result variables'

# An unset docs-only flag fails closed rather than permitting skips.
CI_REQUIRED_JOBS="quality" CI_DOCS_ONLY= \
  run_aggregate CI_RESULT_QUALITY=skipped
expect_status 1 'aggregate treats an unset docs-only flag as not docs-only'

# Docs-only detection: only markdown under docs/ and top-level markdown
# changes qualify. Every fixture commit uses an explicit identity so the
# tests run on a clean Actions runner without global git config.
mkdir -p "$fixture/repo/docs" "$fixture/repo/src" "$fixture/repo/.github"
cd "$fixture/repo"
git init -q .
git config user.email fixture@example.invalid
git config user.name fixture
printf '# Title\n' > README.md
printf '# Guide\n' > docs/guide.md
printf 'package main\n' > src/main.go
printf 'name: ci\n' > .github/ci.yml
git add -A && git commit -qm base
base="$(git rev-parse HEAD)"

run_docs_only() {
  set +e
  docs_only="$(bash "$docs_only_script" "$1" "$2" 2>/dev/null)"
  set -e
}

# A nonexistent base revision must fail closed (false), never read as
# docs-only from an empty diff.
run_docs_only "nonexistent-ref" HEAD
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection fails closed on a nonexistent base revision'
else
  fail "docs-only detection accepted a nonexistent base revision (got: $docs_only)"
fi

# A nonexistent head revision must also fail closed.
run_docs_only "$base" "nonexistent-ref"
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection fails closed on a nonexistent head revision'
else
  fail "docs-only detection accepted a nonexistent head revision (got: $docs_only)"
fi

# An empty diff (identical revisions) is not an explicit docs-only change.
run_docs_only "$base" "$base"
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection fails closed on an empty diff'
else
  fail "docs-only detection accepted an empty diff (got: $docs_only)"
fi

printf '# Guide v2\n' > docs/guide.md
printf '# Title v2\n' > README.md
git add -A && git commit -qm docs
docs_head="$(git rev-parse HEAD)"
run_docs_only "$base" "$docs_head"
if [[ "$docs_only" == "true" ]]; then
  pass 'docs-only detection accepts docs and top-level markdown changes'
else
  fail "docs-only detection rejected a docs-only change (got: $docs_only)"
fi

# Nested markdown under docs/ at any depth still qualifies.
mkdir -p docs/a/b
printf '# Deep\n' > docs/a/b/deep.md
git add -A && git commit -qm 'deep docs'
deep_head="$(git rev-parse HEAD)"
run_docs_only "$docs_head" "$deep_head"
if [[ "$docs_only" == "true" ]]; then
  pass 'docs-only detection accepts nested markdown under docs/'
else
  fail "docs-only detection rejected nested docs markdown (got: $docs_only)"
fi
git reset -q --hard "$docs_head"

# A non-markdown file under docs/ (docs/foo.go) must not bypass the suite.
printf 'package foo\n' > docs/foo.go
git add -A && git commit -qm 'docs code'
docs_code_head="$(git rev-parse HEAD)"
run_docs_only "$docs_head" "$docs_code_head"
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection rejects non-markdown files under docs/'
else
  fail "docs-only detection accepted docs/foo.go (got: $docs_only)"
fi
git reset -q --hard "$docs_head"

# Markdown outside docs/ and the top level (src/README.md) is a code change.
printf '# Src\n' > src/README.md
git add -A && git commit -qm 'src readme'
src_md_head="$(git rev-parse HEAD)"
run_docs_only "$docs_head" "$src_md_head"
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection rejects markdown outside docs/ and top level'
else
  fail "docs-only detection accepted src/README.md (got: $docs_only)"
fi
git reset -q --hard "$docs_head"

# A rename from code into docs/ must count as a code change (--no-renames
# surfaces it as delete + add), not as a docs-only rename.
git mv src/main.go docs/moved.md
git commit -qm 'rename code to docs'
rename_head="$(git rev-parse HEAD)"
run_docs_only "$docs_head" "$rename_head"
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection rejects a rename from code into docs/'
else
  fail "docs-only detection accepted a code-to-docs rename (got: $docs_only)"
fi
git reset -q --hard "$docs_head"

printf 'package main // changed\n' > src/main.go
git add -A && git commit -qm code
code_head="$(git rev-parse HEAD)"
run_docs_only "$docs_head" "$code_head"
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection rejects source changes'
else
  fail "docs-only detection accepted a source change (got: $docs_only)"
fi

printf 'name: ci v2\n' > .github/ci.yml
git add -A && git commit -qm workflow
workflow_head="$(git rev-parse HEAD)"
run_docs_only "$code_head" "$workflow_head"
if [[ "$docs_only" == "false" ]]; then
  pass 'docs-only detection rejects workflow changes'
else
  fail "docs-only detection accepted a workflow change (got: $docs_only)"
fi

cd "$REPO_ROOT"

if [[ "$failures" -ne 0 ]]; then
  printf '%s ci aggregate regression(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'All ci aggregate regressions passed.\n'
