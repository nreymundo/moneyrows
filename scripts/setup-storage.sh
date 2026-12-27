#!/usr/bin/env bash
# Preflight and initialize per-worktree Docker volumes for this checkout.
# Every existing private volume is verified by exact expected name and
# Moneyrows ownership labels BEFORE any mutation. Foreign volumes are refused
# even when their names match. Newly created volumes are re-verified after
# creation because docker volume create returns a pre-existing volume on name
# collision without updating its labels. Storage markers are verified before
# any write; only verified-empty volumes are initialized. No recursive chown.

set -euo pipefail

# shellcheck source=scripts/worktree-env.sh
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/worktree-env.sh"

DOCKER_BIN="${DOCKER_BIN:-docker}"
docker() { command "$DOCKER_BIN" "$@"; }

refuse() {
  printf 'REFUSING: %s\n' "$*" >&2
  exit 1
}

[[ "$WORKTREE_ROOT" == "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)" ]] || \
  refuse "WORKTREE_ROOT override does not match the script location"

# Expected private volume names derived from the Compose project name.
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

# Phase 1: preflight every existing private volume by exact name and labels.
# No mutation has happened yet, so any mismatch leaves all volumes intact.
# Volumes whose inspect fails are treated as missing and created in phase 2.
declare -a missing_volumes=()
for name in "${private_volumes[@]}"; do
  if ! docker volume inspect "$name" >/dev/null 2>&1; then
    missing_volumes+=("$name")
    continue
  fi
  verify_volume_labels "$name"
done

# Phase 2: create any missing private volumes with exact ownership labels.
# docker run --volume would auto-create them without labels, so create them
# explicitly here before any container mounts them.
for name in "${missing_volumes[@]}"; do
  docker volume create \
    --label "moneyrows.worktree.project=$COMPOSE_PROJECT_NAME" \
    --label "moneyrows.worktree.id=$WORKTREE_ID" \
    --label "moneyrows.worktree.path=$WORKTREE_ROOT" \
    "$name" >/dev/null
done

# Phase 3: re-verify newly created volumes. docker volume create is idempotent
# and returns a pre-existing volume on name collision without updating labels,
# so a transient inspect failure in phase 1 could have masked a foreign volume.
for name in "${missing_volumes[@]}"; do
  verify_volume_labels "$name"
done

# Phase 4: verify or create the shared external pnpm store, then verify its
# label. As above, a newly created store is re-verified after creation.
if docker volume inspect "$PNPM_STORE_VOLUME" >/dev/null 2>&1; then
  if ! shared="$(docker volume inspect --format '{{index .Labels "moneyrows.shared"}}' "$PNPM_STORE_VOLUME")"; then
    refuse "could not inspect volume $PNPM_STORE_VOLUME"
  fi
  [[ "$shared" == "pnpm-store" ]] || \
    refuse "$PNPM_STORE_VOLUME exists but is not the Moneyrows shared pnpm store"
else
  docker volume create --label moneyrows.shared=pnpm-store "$PNPM_STORE_VOLUME" >/dev/null
  if ! shared="$(docker volume inspect --format '{{index .Labels "moneyrows.shared"}}' "$PNPM_STORE_VOLUME")"; then
    refuse "could not inspect volume $PNPM_STORE_VOLUME after creation"
  fi
  [[ "$shared" == "pnpm-store" ]] || \
    refuse "$PNPM_STORE_VOLUME was created but lacks the Moneyrows shared label; a volume with this name already existed"
fi

# Phase 5: initialize storage inside a root container. The dev image must
# already be built (the Makefile builds it before calling this script).
# The init script is mounted read-only from this checkout.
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
