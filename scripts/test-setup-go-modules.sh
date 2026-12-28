#!/usr/bin/env bash
# Regression: dependency setup must never mutate the tracked go.mod or go.sum.
# `go mod download` rewrites go.sum even with GOFLAGS=-mod=readonly when the
# manifest is incomplete, so scripts/setup-go-modules.sh runs the download from
# a disposable directory holding copies of both files and fails instead of
# rewriting tracked sources. Runs inside the development image against the real
# pinned Go toolchain and the real project manifest; every fixture is a
# disposable module root holding a copy of the guard under test.

set -euo pipefail

REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
fixture="$(mktemp -d /tmp/moneyrows-setup-go-modules.XXXXXX)"
trap 'rm -rf -- "$fixture"' EXIT
failures=0

pass() {
  printf 'PASS: %s\n' "$1"
}

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

# A disposable module root with the guard under test in scripts/, mirroring how
# inner.mk invokes it from the checkout root.
make_fixture() {
  local dir="$1"
  mkdir -p "$dir/scripts"
  cp "$REPO_ROOT/scripts/setup-go-modules.sh" "$dir/scripts/"
}

run_guard() {
  local dir="$1"
  set +e
  (cd "$dir" && bash scripts/setup-go-modules.sh) >"$fixture/output" 2>&1
  status=$?
  set -e
}

temp_dirs() {
  ls -d /tmp/moneyrows-go-mod.* 2>/dev/null || true
}

# 1. An incomplete manifest (the real project go.mod with an empty go.sum)
#    must fail loudly, name the affected tracked file, leave both files
#    byte-for-byte unchanged and remove its disposable directory.
make_fixture "$fixture/incomplete"
cp "$REPO_ROOT/go.mod" "$fixture/incomplete/go.mod"
: > "$fixture/incomplete/go.sum"
cp "$fixture/incomplete/go.mod" "$fixture/expected.go.mod"
cp "$fixture/incomplete/go.sum" "$fixture/expected.go.sum"
before="$(temp_dirs)"
run_guard "$fixture/incomplete"
after="$(temp_dirs)"
if [[ "$status" -ne 0 ]] && \
   grep -q 'go.sum' "$fixture/output" && \
   cmp -s "$fixture/incomplete/go.mod" "$fixture/expected.go.mod" && \
   cmp -s "$fixture/incomplete/go.sum" "$fixture/expected.go.sum" && \
   [[ "$before" == "$after" ]]; then
  pass 'incomplete manifest fails without mutating go.mod or go.sum and cleans up'
else
  fail 'incomplete manifest was accepted, mutated tracked files or leaked temp state'
  cat "$fixture/output" >&2
fi

# 2. A complete manifest (the real project go.mod and go.sum) must succeed
#    and leave both tracked files byte-for-byte unchanged.
make_fixture "$fixture/complete"
cp "$REPO_ROOT/go.mod" "$REPO_ROOT/go.sum" "$fixture/complete/"
cp "$fixture/complete/go.mod" "$fixture/expected.go.mod"
cp "$fixture/complete/go.sum" "$fixture/expected.go.sum"
run_guard "$fixture/complete"
if [[ "$status" -eq 0 ]] && \
   cmp -s "$fixture/complete/go.mod" "$fixture/expected.go.mod" && \
   cmp -s "$fixture/complete/go.sum" "$fixture/expected.go.sum"; then
  pass 'complete manifest succeeds without mutating go.mod or go.sum'
else
  fail 'complete manifest failed or mutated tracked files'
  cat "$fixture/output" >&2
fi

if [[ "$failures" -ne 0 ]]; then
  printf '%s setup module regression(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'All setup module regressions passed.\n'
