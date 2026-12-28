#!/usr/bin/env bash
# Download Go module dependencies without ever mutating the tracked go.mod or
# go.sum. `go mod download` rewrites go.sum even with GOFLAGS=-mod=readonly
# when the manifest is incomplete, so the download runs from a disposable
# directory holding copies of both files: the workspace is disabled (GOWORK=off)
# and the shared module and build caches are inherited unchanged, so the caches
# still fill for subsequent builds. Both copies are then compared byte-for-byte
# with the tracked files; if the download would have changed either, this
# script fails with an actionable message instead of silently rewriting tracked
# sources. The disposable directory is removed on every exit, including errors.
#
# The module root is the checkout containing this script, the same derivation
# scripts/clean.sh uses: inner.mk and dev-services.sh invoke it in place, and
# the setup regression fixture copies it into a disposable module root.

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
