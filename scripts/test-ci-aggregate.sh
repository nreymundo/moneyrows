#!/usr/bin/env bash
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/test-helpers.sh"

aggregate="$TEST_ROOT/scripts/ci-aggregate.sh"
docs_only_script="$TEST_ROOT/scripts/ci-docs-only.sh"

check_aggregate() {
  local req="$1" docs="$2" want="$3" label="$4"
  shift 4
  local env_args=(PATH="$PATH" CI_REQUIRED_JOBS="$req")
  [[ "$docs" == - ]] || env_args+=(CI_DOCS_ONLY="$docs")
  if env -i "${env_args[@]}" "$@" bash "$aggregate" >"$test_output" 2>&1 </dev/null; then
    test_status=0
  else
    test_status=$?
  fi
  if [[ "$test_status" -eq "$want" ]]; then
    pass "$label"
  else
    fail "$label (expected exit $want, got $test_status)"
  fi
}

while IFS='|' read -r req docs want label results; do
  read -ra pairs <<< "$results"
  check_aggregate "$req" "$docs" "$want" "$label" "${pairs[@]}"
done <<'EOF'
quality backend|false|0|aggregate passes when every required job succeeds|CI_RESULT_QUALITY=success CI_RESULT_BACKEND=success
quality backend|false|1|aggregate fails when a required job fails|CI_RESULT_QUALITY=success CI_RESULT_BACKEND=failure
quality backend|false|1|aggregate fails when a required job is cancelled|CI_RESULT_QUALITY=cancelled CI_RESULT_BACKEND=success
quality backend|false|1|aggregate fails on an unexpected skip|CI_RESULT_QUALITY=skipped CI_RESULT_BACKEND=success
quality backend|true|0|aggregate permits skips for an explicit docs-only change|CI_RESULT_QUALITY=skipped CI_RESULT_BACKEND=skipped
quality backend|true|1|aggregate still fails a real failure on a docs-only change|CI_RESULT_QUALITY=skipped CI_RESULT_BACKEND=failure
quality backend|false|1|aggregate fails closed when a required result is missing|CI_RESULT_QUALITY=success
quality backend|false|1|aggregate fails closed on an unknown result value|CI_RESULT_QUALITY=success CI_RESULT_BACKEND=banana
dev-image|false|0|aggregate maps dashed job names to result variables|CI_RESULT_DEV_IMAGE=success
quality|-|1|aggregate treats an unset docs-only flag as not docs-only|CI_RESULT_QUALITY=skipped
EOF

expect_docs() {
  local got=""
  got="$(bash "$docs_only_script" "$1" "$2" 2>/dev/null)" || true
  if [[ "$got" == "$3" ]]; then
    pass "$4"
  else
    fail "$4 (got: $got)"
  fi
}

repo="$TEST_TMP/repo"
mkdir -p "$repo/docs" "$repo/src" "$repo/.github"
cd "$repo"
git init -q .
git config user.email fixture@example.invalid
git config user.name fixture
printf '# Title\n' > README.md
printf '# Guide\n' > docs/guide.md
printf 'package main\n' > src/main.go
printf 'name: ci\n' > .github/ci.yml
git add -A && git commit -qm base

expect_docs nonexistent-ref HEAD false 'docs-only detection fails closed on a nonexistent base revision'
expect_docs HEAD nonexistent-ref false 'docs-only detection fails closed on a nonexistent head revision'
expect_docs HEAD HEAD false 'docs-only detection fails closed on an empty diff'

printf '# Guide v2\n' > docs/guide.md
printf '# Title v2\n' > README.md
git add -A && git commit -qm docs
expect_docs HEAD^ HEAD true 'docs-only detection accepts docs and top-level markdown changes'

mkdir -p docs/a/b
printf '# Deep\n' > docs/a/b/deep.md
git add -A && git commit -qm 'deep docs'
expect_docs HEAD^ HEAD true 'docs-only detection accepts nested markdown under docs/'

printf 'package foo\n' > docs/foo.go
git add -A && git commit -qm 'docs code'
expect_docs HEAD^ HEAD false 'docs-only detection rejects non-markdown files under docs/'

printf '# Src\n' > src/README.md
git add -A && git commit -qm 'src readme'
expect_docs HEAD^ HEAD false 'docs-only detection rejects markdown outside docs/ and top level'

git mv src/main.go docs/moved.md
git commit -qm 'rename code to docs'
expect_docs HEAD^ HEAD false 'docs-only detection rejects a rename from code into docs/'

printf 'package main\n\nfunc main() {}\n' > src/main.go
git add -A && git commit -qm code
expect_docs HEAD^ HEAD false 'docs-only detection rejects source changes'

printf 'name: ci v2\n' > .github/ci.yml
git add -A && git commit -qm workflow
expect_docs HEAD^ HEAD false 'docs-only detection rejects workflow changes'

cd "$TEST_ROOT"

finish 'ci aggregate'
