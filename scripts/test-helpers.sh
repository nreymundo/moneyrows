#!/usr/bin/env bash
TEST_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
TEST_TMP="$(mktemp -d "/tmp/moneyrows-test.XXXXXX")"
trap 'rm -rf -- "$TEST_TMP"' EXIT
test_failures=0
test_output="$TEST_TMP/output"
test_status=0
: > "$test_output"
pass() { printf 'PASS: %s\n' "$1"; }
fail() {
  printf 'FAIL: %s\n' "$1" >&2
  test_failures=$((test_failures + 1))
  cat "$test_output" >&2
}
run_in() {
  local dir="$1"
  shift
  if (cd "$dir" && "$@") >"$test_output" 2>&1 </dev/null; then test_status=0; else test_status=$?; fi
}
expect() {
  local label="$1" want="$2" pattern="${3:-}" ok=1
  if [[ "$want" == ok && "$test_status" -ne 0 ]] || [[ "$want" == fail && "$test_status" -eq 0 ]]; then ok=0; fi
  if [[ -n "$pattern" ]] && ! grep -qiE "$pattern" "$test_output"; then ok=0; fi
  if [[ "$ok" -eq 1 ]]; then
    pass "$label"
  else
    fail "$label"
  fi
}
finish() {
  if [[ "$test_failures" -ne 0 ]]; then
    printf '%s %s regression(s) failed\n' "$test_failures" "$1" >&2
    exit 1
  fi
  printf 'All %s regressions passed.\n' "$1"
}
