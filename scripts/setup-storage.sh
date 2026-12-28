#!/usr/bin/env bash

set -euo pipefail

source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/worktree-env.sh"

DOCKER_BIN="${DOCKER_BIN:-docker}"
docker() { command "$DOCKER_BIN" "$@"; }

refuse() {
  printf 'REFUSING: %s\n' "$*" >&2
  exit 1
}

[[ "$WORKTREE_ROOT" == "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)" ]] || \
  refuse "WORKTREE_ROOT override does not match the script location"

private_volumes=(
  "${COMPOSE_PROJECT_NAME}_dev-go-cache"
  "${COMPOSE_PROJECT_NAME}_dev-node-modules"
  "${COMPOSE_PROJECT_NAME}_dev-data"
)

verify_volume_labels() {
  local name="$1" labels project id path
  if ! labels="$(docker volume inspect --format '{{index .Labels "moneyrows.worktree.project"}}|{{index .Labels "moneyrows.worktree.id"}}|{{index .Labels "moneyrows.worktree.path"}}' "$name")"; then
    refuse "could not inspect volume $name"
  fi
  IFS='|' read -r project id path <<< "$labels"
  [[ "$project" == "$COMPOSE_PROJECT_NAME" && "$id" == "$WORKTREE_ID" && "$path" == "$WORKTREE_ROOT" ]] || \
    refuse "volume $name exists with foreign ownership (project=$project id=$id path=$path); move it away before setup"
}

missing=()
for name in "${private_volumes[@]}"; do
  if docker volume inspect "$name" >/dev/null 2>&1; then
    verify_volume_labels "$name"
  else
    missing+=("$name")
  fi
done

for name in "${missing[@]}"; do
  docker volume create \
    --label "moneyrows.worktree.project=$COMPOSE_PROJECT_NAME" \
    --label "moneyrows.worktree.id=$WORKTREE_ID" \
    --label "moneyrows.worktree.path=$WORKTREE_ROOT" \
    "$name" >/dev/null
  verify_volume_labels "$name"
done

if ! docker volume inspect "$PNPM_STORE_VOLUME" >/dev/null 2>&1; then
  docker volume create --label moneyrows.shared=pnpm-store "$PNPM_STORE_VOLUME" >/dev/null
fi
shared="$(docker volume inspect --format '{{index .Labels "moneyrows.shared"}}' "$PNPM_STORE_VOLUME")" || \
  refuse "could not inspect volume $PNPM_STORE_VOLUME"
[[ "$shared" == "pnpm-store" ]] || \
  refuse "$PNPM_STORE_VOLUME exists but is not the Moneyrows shared pnpm store"

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"

docker run --rm --user 0 \
  --volume "${COMPOSE_PROJECT_NAME}_dev-go-cache:/go" \
  --volume "${COMPOSE_PROJECT_NAME}_dev-node-modules:/app/web/node_modules" \
  --volume "${COMPOSE_PROJECT_NAME}_dev-data:/data" \
  --volume "${PNPM_STORE_VOLUME}:/pnpm/store" \
  --volume "${script_dir}/init-storage.sh:/usr/local/bin/init-storage.sh:ro" \
  --env WORKTREE_ID \
  --env WORKTREE_ROOT \
  --env DEV_UID \
  --env DEV_GID \
  "moneyrows-dev:${WORKTREE_ID}" \
  bash /usr/local/bin/init-storage.sh

printf 'Storage preflight and initialization passed for %s\n' "$COMPOSE_PROJECT_NAME"
