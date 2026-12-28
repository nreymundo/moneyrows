#!/usr/bin/env bash

set -euo pipefail

base="${1:?usage: ci-docs-only.sh <base-revision> <head-revision>}"
head="${2:?usage: ci-docs-only.sh <base-revision> <head-revision>}"

docs_only=false
diff_file="$(mktemp)"
trap 'rm -f -- "$diff_file"' EXIT

if git rev-parse --verify --quiet "$base^{commit}" >/dev/null 2>&1 &&
   git rev-parse --verify --quiet "$head^{commit}" >/dev/null 2>&1 &&
   git diff --name-only --no-renames -z "$base" "$head" -- >"$diff_file" &&
   [[ -s "$diff_file" ]]; then
  docs_only=true
  while IFS= read -r -d '' file; do
    if [[ "$file" == *.md ]] && [[ "$file" != */* || "$file" == docs/* ]]; then
      continue
    fi
    docs_only=false
    break
  done <"$diff_file"
fi

printf '%s\n' "$docs_only"
