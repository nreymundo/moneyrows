#!/usr/bin/env bash
# Safely remove ignored build outputs (bin, tmp, web/dist) for this checkout.
# The cleanup root is derived from this script's own location and cannot be
# overridden. Every path component from the root to each target is checked
# for symlinks before any removal, so a symlinked ancestor cannot redirect
# deletion into a foreign directory.

set -euo pipefail

# The cleanup root is the parent of this script's directory, canonicalized.
# It is never taken from the environment or command line.
root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"

refuse() {
  printf 'REFUSING: %s\n' "$*" >&2
  exit 1
}

# Reject environment overrides of the cleanup root.
[[ -z "${WORKTREE_ROOT:-}" || "$WORKTREE_ROOT" == "$root" ]] || \
  refuse "WORKTREE_ROOT override ($WORKTREE_ROOT) does not match script root ($root)"
[[ -z "${INNER_ROOT:-}" || "$INNER_ROOT" == "$root" ]] || \
  refuse "INNER_ROOT override ($INNER_ROOT) does not match script root ($root)"

# Verify the root looks like a Moneyrows checkout before touching anything.
[[ -f "$root/Makefile" && -f "$root/compose.yaml" && -d "$root/scripts" ]] || \
  refuse "script root $root is not a Moneyrows checkout"

# Check every component of each target path for symlinks, from the root down.
# This protects ancestor paths: a symlinked "web" would otherwise redirect
# "web/dist" removal into a foreign directory.
check_path() {
  local target="$1"
  local current="$root"
  local component rest
  rest="${target#"$root"/}"
  [[ "$rest" != "$target" ]] || refuse "target $target is outside $root"
  while [[ -n "$rest" ]]; do
    component="${rest%%/*}"
    if [[ "$rest" == */* ]]; then
      rest="${rest#*/}"
    else
      rest=""
    fi
    current="$current/$component"
    [[ ! -L "$current" ]] || refuse "symlink in cleanup path: $current"
  done
}

targets=(bin tmp web/dist)
for target in "${targets[@]}"; do
  check_path "$root/$target"
done

# All checks passed. Remove only the known output directories.
for target in "${targets[@]}"; do
  rm -rf -- "$root/$target"
done

printf 'Build outputs removed from %s; development data preserved.\n' "$root"
