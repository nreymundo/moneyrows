#!/usr/bin/env bash

set -euo pipefail

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"

refuse() {
  printf 'REFUSING: %s\n' "$*" >&2
  exit 1
}

[[ -z "${WORKTREE_ROOT:-}" || "$WORKTREE_ROOT" == "$root" ]] || \
  refuse "WORKTREE_ROOT override ($WORKTREE_ROOT) does not match script root ($root)"
[[ -z "${INNER_ROOT:-}" || "$INNER_ROOT" == "$root" ]] || \
  refuse "INNER_ROOT override ($INNER_ROOT) does not match script root ($root)"

[[ -n "$root" && -f "$root/Makefile" && -f "$root/compose.yaml" && -d "$root/scripts" ]] || \
  refuse "script root $root is not a Moneyrows checkout"

for path in "$root/bin" "$root/tmp" "$root/web" "$root/web/dist"; do
  [[ ! -L "$path" ]] || refuse "symlink in cleanup path: $path"
done

rm -rf -- "${root:?}/bin" "${root:?}/tmp" "${root:?}/web/dist"

printf 'Build outputs removed from %s; development data preserved.\n' "$root"
