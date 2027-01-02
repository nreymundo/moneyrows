#!/usr/bin/env bash

set -euo pipefail

skip_checks="${CI_SKIP_CHECKS:-}"
required="${CI_REQUIRED_JOBS:?CI_REQUIRED_JOBS must list the required jobs}"
failures=0

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  failures=$((failures + 1))
}

for job in $required; do
  var="CI_RESULT_$(printf '%s' "$job" | tr 'a-z-' 'A-Z_')"
  result="$(printenv "$var" || true)"
  case "$result" in
    success) printf 'PASS: %s succeeded\n' "$job" ;;
    skipped)
      if [[ "$skip_checks" == "true" ]]; then
        printf 'PASS: %s skipped for an explicit docs-only or release-metadata-only change\n' "$job"
      else
        fail "$job was skipped outside an explicit docs-only or release-metadata-only change"
      fi
      ;;
    '') fail "$job reported no result (expected $var)" ;;
    *) fail "$job did not succeed (result: $result)" ;;
  esac
done

if [[ "$failures" -ne 0 ]]; then
  printf '%s required job(s) did not succeed\n' "$failures" >&2
  exit 1
fi
printf 'All required jobs succeeded or were explicitly skipped.\n'
