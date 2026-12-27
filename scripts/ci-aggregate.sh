#!/usr/bin/env bash
# Fail-closed aggregate for the required `ci` status. The workflow passes every
# required job result as CI_RESULT_<JOB> (job name uppercased, dashes as
# underscores) plus CI_REQUIRED_JOBS and CI_DOCS_ONLY. The aggregate fails on
# any required failure, cancellation, missing or unknown result, and on any
# skip that is not part of an explicit docs-only change. Docs-only never
# excuses a real failure.

set -euo pipefail

docs_only="${CI_DOCS_ONLY:-}"
required="${CI_REQUIRED_JOBS:?CI_REQUIRED_JOBS must list the required jobs}"
failures=0

for job in $required; do
  var="CI_RESULT_$(printf '%s' "$job" | tr 'a-z-' 'A-Z_')"
  result="$(printenv "$var" || true)"
  case "$result" in
    success)
      printf 'PASS: %s succeeded\n' "$job"
      ;;
    skipped)
      if [[ "$docs_only" == "true" ]]; then
        printf 'PASS: %s skipped for an explicit docs-only change\n' "$job"
      else
        printf 'FAIL: %s was skipped outside an explicit docs-only change\n' "$job" >&2
        failures=$((failures + 1))
      fi
      ;;
    '')
      printf 'FAIL: %s reported no result (expected %s)\n' "$job" "$var" >&2
      failures=$((failures + 1))
      ;;
    *)
      printf 'FAIL: %s did not succeed (result: %s)\n' "$job" "$result" >&2
      failures=$((failures + 1))
      ;;
  esac
done

if [[ "$failures" -ne 0 ]]; then
  printf '%s required job(s) did not succeed\n' "$failures" >&2
  exit 1
fi
printf 'All required jobs succeeded or were explicitly skipped as docs-only.\n'
