#!/usr/bin/env bash
# Initialize per-worktree storage inside a root container with the private
# volumes mounted at /go, /data, /app/web/node_modules and /pnpm/store.
# Markers are verified before any write. Only verified-empty volumes are
# initialized. Ownership is set on specific paths, never recursively.
# Expected environment: WORKTREE_ID, WORKTREE_ROOT, DEV_UID, DEV_GID.
# STORAGE_PREFIX redirects all absolute paths for testing (default: empty).

set -euo pipefail

: "${WORKTREE_ID:?missing worktree ID}"
: "${WORKTREE_ROOT:?missing worktree root}"
: "${DEV_UID:?missing dev UID}"
: "${DEV_GID:?missing dev GID}"

prefix="${STORAGE_PREFIX:-}"
data_dir="${prefix}/data"
go_dir="${prefix}/go"
node_modules_dir="${prefix}/app/web/node_modules"
pnpm_uid_dir="${prefix}/pnpm/store/${DEV_UID}"

refuse() {
  printf 'REFUSING: %s\n' "$*" >&2
  exit 1
}

# Refuse symlink markers: a symlinked marker could redirect reads or writes.
[[ ! -L "$data_dir/.moneyrows-worktree" ]] || \
  refuse "storage marker $data_dir/.moneyrows-worktree must not be a symlink"
[[ ! -L "$data_dir/.moneyrows-path" ]] || \
  refuse "storage marker $data_dir/.moneyrows-path must not be a symlink"

# Verify existing markers before any write. Mismatched markers mean this
# volume belongs to a different checkout; refuse and preserve everything.
if [[ -e "$data_dir/.moneyrows-worktree" || -e "$data_dir/.moneyrows-path" ]]; then
  [[ -f "$data_dir/.moneyrows-worktree" && -f "$data_dir/.moneyrows-path" ]] || \
    refuse "incomplete storage markers in $data_dir; refusing to initialize"
  [[ "$(cat "$data_dir/.moneyrows-worktree")" == "$WORKTREE_ID" ]] || \
    refuse "storage markers belong to a different worktree"
  [[ "$(cat "$data_dir/.moneyrows-path")" == "$WORKTREE_ROOT" ]] || \
    refuse "storage markers belong to a different checkout path"
  # Markers match: this volume is ours. Ensure the pnpm UID store exists and
  # the dev user can access the mount roots without recursively changing
  # existing content ownership. Fail closed on any error.
  mkdir -p "$pnpm_uid_dir"
  chown "$DEV_UID:$DEV_GID" "$go_dir" "$data_dir" "$node_modules_dir" "$pnpm_uid_dir"
  exit 0
fi

# No markers: only initialize when the data volume is verified empty. The go
# and node_modules volumes may contain base-image content copied up by Docker
# on first mount; their ownership is proven by the volume labels checked
# during preflight, not by emptiness. Fail closed if find itself errors.
if ! find_output="$(find "$data_dir" -mindepth 1 -print -quit)"; then
  refuse "could not verify $data_dir is empty; refusing to initialize"
fi
if [[ -n "$find_output" ]]; then
  refuse "$data_dir is not empty and has no Moneyrows markers; refusing to initialize"
fi

mkdir -p "$go_dir" "$data_dir" "$node_modules_dir" "$pnpm_uid_dir"
printf '%s\n' "$WORKTREE_ID" > "$data_dir/.moneyrows-worktree"
printf '%s\n' "$WORKTREE_ROOT" > "$data_dir/.moneyrows-path"
chown "$DEV_UID:$DEV_GID" "$go_dir" "$data_dir" "$node_modules_dir" "$pnpm_uid_dir"
chown "$DEV_UID:$DEV_GID" "$data_dir/.moneyrows-worktree" "$data_dir/.moneyrows-path"
