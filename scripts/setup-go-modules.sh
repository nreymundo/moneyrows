#!/usr/bin/env bash

set -euo pipefail

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"

[[ -f "$root/go.mod" && -f "$root/go.sum" ]] || {
  printf 'error: %s must contain both go.mod and go.sum\n' "$root" >&2
  exit 1
}

tmp="$(mktemp -d /tmp/moneyrows-go-mod.XXXXXX)"
trap 'rm -rf -- "$tmp"' EXIT

cp "$root/go.mod" "$root/go.sum" "$tmp/"

(cd "$tmp" && GOWORK=off go mod download)

changed=()
cmp -s "$root/go.mod" "$tmp/go.mod" || changed+=("go.mod")
cmp -s "$root/go.sum" "$tmp/go.sum" || changed+=("go.sum")
if [[ "${#changed[@]}" -ne 0 ]]; then
  printf 'error: go mod download would modify tracked %s; setup never rewrites module files\n' "${changed[*]}" >&2
  printf "error: update the manifest explicitly (for example 'go mod tidy'), review the diff and commit go.mod and go.sum\n" >&2
  exit 1
fi
