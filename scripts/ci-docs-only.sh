#!/usr/bin/env bash
# Print "true" when every file changed between two revisions is documentation
# only (markdown under docs/ or top-level markdown), otherwise "false".
# Anything else, including workflow and configuration changes, requires the
# full check suite. Fails closed: an empty diff, an unreadable revision or any
# git error prints "false" so a broken detection never skips required checks.
# Usage: ci-docs-only.sh <base-revision> <head-revision>

set -euo pipefail

base="${1:?usage: ci-docs-only.sh <base-revision> <head-revision>}"
head="${2:?usage: ci-docs-only.sh <base-revision> <head-revision>}"

# Resolve both revisions up front so an unknown ref fails closed instead of
# producing an empty diff that reads as docs-only.
if ! git rev-parse --verify --quiet "$base^{commit}" >/dev/null 2>&1; then
  printf 'false\n'
  exit 0
fi
if ! git rev-parse --verify --quiet "$head^{commit}" >/dev/null 2>&1; then
  printf 'false\n'
  exit 0
fi

# --no-renames: a rename from code into docs/ must count as a code change
# (delete + add), not as a docs-only rename. -z: NUL-delimited names so
# whitespace and special characters in paths cannot corrupt the comparison.
# The output goes to a file because bash command substitution strips NUL
# bytes; the exit code is checked explicitly so a git failure fails closed.
diff_file="$(mktemp)"
trap 'rm -f -- "$diff_file"' EXIT
if ! git diff --name-only --no-renames -z "$base" "$head" -- >"$diff_file"; then
  printf 'false\n'
  exit 0
fi

# An empty diff (no changes at all) is not an explicit docs-only change.
if [[ ! -s "$diff_file" ]]; then
  printf 'false\n'
  exit 0
fi

docs_only=true
while IFS= read -r -d '' file; do
  # Only markdown counts as documentation: a top-level *.md file or any
  # markdown file under docs/. A docs/foo.go, docs/config.yaml or
  # src/README.md is a code/config change and must not bypass the suite.
  if [[ "$file" == *.md ]] && [[ "$file" != */* || "$file" == docs/* ]]; then
    continue
  fi
  docs_only=false
  break
done <"$diff_file"

printf '%s\n' "$docs_only"
