#!/usr/bin/env bash
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/test-helpers.sh"

temp_dirs() { ls -d /tmp/moneyrows-go-mod.* 2>/dev/null || true; }

run_case() {
  local name="$1" want="$2" sum_source="$3" pattern="$4" label="$5"
  local d="$TEST_TMP/$name"
  local before after
  mkdir -p "$d/scripts"
  cp "$TEST_ROOT/scripts/setup-go-modules.sh" "$d/scripts/"
  cp "$TEST_ROOT/go.mod" "$d/go.mod"
  cp "$sum_source" "$d/go.sum"
  cp "$d/go.mod" "$d/expected.go.mod"
  cp "$d/go.sum" "$d/expected.go.sum"
  before="$(temp_dirs)"
  run_in "$d" bash scripts/setup-go-modules.sh
  after="$(temp_dirs)"
  if [[ "$test_status" -eq "$want" ]] && \
     cmp -s "$d/go.mod" "$d/expected.go.mod" && \
     cmp -s "$d/go.sum" "$d/expected.go.sum" && \
     [[ "$before" == "$after" ]] && \
     { [[ -z "$pattern" ]] || grep -q "$pattern" "$test_output"; }; then
    pass "$label"
  else
    fail "$label"
  fi
}

: > "$TEST_TMP/empty.go.sum"
run_case incomplete 1 "$TEST_TMP/empty.go.sum" 'go.sum' 'incomplete manifest fails without mutating go.mod or go.sum and cleans up'
run_case complete 0 "$TEST_ROOT/go.sum" '' 'complete manifest succeeds without mutating go.mod or go.sum'

finish 'setup module'
