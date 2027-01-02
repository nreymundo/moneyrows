#!/usr/bin/env bash

set -euo pipefail

if [[ $# -lt 2 ]]; then
  printf 'usage: ci-docs-only.sh <base-revision> <head-revision> [event]\n' >&2
  exit 2
fi

base="$1"
head="$2"
event="${3-pull_request}"

skip=false
diff_file="$(mktemp)"
trap 'rm -f -- "$diff_file"' EXIT

if git rev-parse --verify --quiet "$base^{commit}" >/dev/null 2>&1 &&
   git rev-parse --verify --quiet "$head^{commit}" >/dev/null 2>&1 &&
   [[ "$event" == "pull_request" || "$event" == "push" ]] &&
   git diff --name-status --no-renames -z "$base" "$head" -- >"$diff_file" &&
   [[ -s "$diff_file" ]]; then
  docs_only=true
  release_only=true
  release_count=0
  while IFS= read -r -d '' status && IFS= read -r -d '' file; do
    if ! { [[ "$file" == *.md ]] && [[ "$file" != */* || "$file" == docs/* ]]; }; then
      docs_only=false
    fi
    if [[ "$status" == A || "$status" == M ]] &&
       [[ "$file" == CHANGELOG.md || "$file" == version.txt || "$file" == .release-please-manifest.json ]]; then
      release_count=$((release_count + 1))
    else
      release_only=false
    fi
  done <"$diff_file"
  if [[ "$release_only" == true && "$release_count" -eq 3 ]]; then
    skip=true
  elif [[ "$event" == "pull_request" && "$docs_only" == true ]]; then
    skip=true
  fi
fi

printf '%s\n' "$skip"
