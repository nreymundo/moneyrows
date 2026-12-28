#!/usr/bin/env bash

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

for marker in .moneyrows-worktree .moneyrows-path; do
  [[ ! -L "$data_dir/$marker" ]] || \
    refuse "storage marker $data_dir/$marker must not be a symlink"
done

if [[ -e "$data_dir/.moneyrows-worktree" || -e "$data_dir/.moneyrows-path" ]]; then
  [[ -f "$data_dir/.moneyrows-worktree" && -f "$data_dir/.moneyrows-path" ]] || \
    refuse "incomplete storage markers in $data_dir; refusing to initialize"
  [[ "$(cat "$data_dir/.moneyrows-worktree")" == "$WORKTREE_ID" ]] || \
    refuse "storage markers belong to a different worktree"
  [[ "$(cat "$data_dir/.moneyrows-path")" == "$WORKTREE_ROOT" ]] || \
    refuse "storage markers belong to a different checkout path"
  mkdir -p "$pnpm_uid_dir"
  chown "$DEV_UID:$DEV_GID" "$go_dir" "$data_dir" "$node_modules_dir" "$pnpm_uid_dir"
  exit 0
fi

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
