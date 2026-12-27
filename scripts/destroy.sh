#!/usr/bin/env bash
# Remove only resources positively identified as belonging to this checkout.
# The shared external pnpm store is deliberately not a destroy candidate.

set -euo pipefail

requested_project="${COMPOSE_PROJECT_NAME-}"
requested_root="${WORKTREE_ROOT-}"
requested_id="${WORKTREE_ID-}"
# shellcheck source=scripts/worktree-env.sh
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/worktree-env.sh"

DOCKER_BIN="${DOCKER_BIN:-docker}"

refuse() {
  printf 'REFUSING: %s\n' "$*" >&2
  exit 1
}

[[ "$requested_project" == "" || "$requested_project" == "$COMPOSE_PROJECT_NAME" ]] || \
  refuse "COMPOSE_PROJECT_NAME override ($requested_project) does not match $COMPOSE_PROJECT_NAME"
[[ "$requested_root" == "" || "$requested_root" == "$WORKTREE_ROOT" ]] || \
  refuse "WORKTREE_ROOT override ($requested_root) does not match $WORKTREE_ROOT"
[[ "$requested_id" == "" || "$requested_id" == "$WORKTREE_ID" ]] || \
  refuse "WORKTREE_ID override ($requested_id) does not match $WORKTREE_ID"

[[ -f "$WORKTREE_ROOT/Makefile" && -f "$WORKTREE_ROOT/compose.yaml" && -f "$WORKTREE_ROOT/scripts/worktree-env.sh" ]] || \
  refuse "authoritative checkout files are missing at $WORKTREE_ROOT"
[[ ! -L "$WORKTREE_ROOT/.run" ]] || refuse ".run must not be a symlink"
[[ ! -L "$WORKTREE_ROOT/.env" ]] || refuse ".env must not be a symlink"
if [[ -e "$WORKTREE_ROOT/.env" || -L "$WORKTREE_ROOT/.env" ]]; then
  _wt_env_owned || refuse ".env is not an exact Moneyrows-generated file; refusing to delete it"
fi

# Refuse unexpected runtime state before touching Docker. Only files created by
# this shell's setup/dev lifecycle are cleanup candidates; foreign files must
# remain untouched and make the operation fail closed.
check_run_contents() {
  local run="$WORKTREE_ROOT/.run"
  local path relative tmp
  [[ -e "$run" ]] || return 0
  [[ -d "$run" && ! -L "$run" ]] || refuse ".run must be a real directory"
  # Capture find output in a temp file so a find error is detected before any
  # mutation. Command substitution cannot hold null bytes from -print0.
  tmp="$(mktemp)" || refuse "could not create temporary file"
  if ! find "$run" -mindepth 1 -print0 > "$tmp"; then
    rm -f "$tmp"
    refuse "could not list .run contents; refusing to proceed"
  fi
  while IFS= read -r -d '' path; do
    relative="${path#"$run"/}"
    [[ ! -L "$path" ]] || { rm -f "$tmp"; refuse ".run contains a symlink: $relative"; }
    case "$relative" in
      identity.mk|ports.env|\
      tls|tls/certs|\
      tls/certs/ca.pem|tls/certs/app-cert.pem|tls/certs/app-key.pem|\
      tls/certs/oidc-cert.pem|tls/certs/oidc-key.pem)
        ;;
      *)
        rm -f "$tmp"
        refuse "unexpected .run content: $relative"
        ;;
    esac
  done < "$tmp"
  rm -f "$tmp"
}
check_run_contents

command -v "$DOCKER_BIN" >/dev/null 2>&1 || refuse "Docker executable not found: $DOCKER_BIN"
docker() {
  command "$DOCKER_BIN" "$@"
}

# Collect by both Compose's label and Moneyrows' own label. A resource with
# either label is a candidate and must pass every ownership check below.
declare -A containers=()
declare -A volumes=()
declare -A networks=()

# Docker uses different list commands for containers and volumes/networks.
if ! output="$(docker ps -a --no-trunc --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME" --format '{{.ID}}')"; then
  refuse "could not list Compose containers"
fi
while IFS= read -r id; do
  [[ -z "$id" ]] && continue
  [[ "$id" =~ ^[0-9a-f]{12,64}$ ]] || refuse "unexpected container ID: $id"
  containers["$id"]=1
done <<< "$output"
if ! output="$(docker ps -a --no-trunc --filter "label=moneyrows.worktree.project=$COMPOSE_PROJECT_NAME" --format '{{.ID}}')"; then
  refuse "could not list Moneyrows containers"
fi
while IFS= read -r id; do
  [[ -z "$id" ]] && continue
  [[ "$id" =~ ^[0-9a-f]{12,64}$ ]] || refuse "unexpected container ID: $id"
  containers["$id"]=1
done <<< "$output"

if ! output="$(docker volume ls --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME" --format '{{.Name}}')"; then
  refuse "could not list Compose volumes"
fi
while IFS= read -r name; do
  [[ -z "$name" ]] && continue
  volumes["$name"]=1
done <<< "$output"
if ! output="$(docker volume ls --filter "label=moneyrows.worktree.project=$COMPOSE_PROJECT_NAME" --format '{{.Name}}')"; then
  refuse "could not list Moneyrows volumes"
fi
while IFS= read -r name; do
  [[ -z "$name" ]] && continue
  volumes["$name"]=1
done <<< "$output"
# Also find a volume with an ID label but a missing/overridden project label.
if ! output="$(docker volume ls --filter "label=moneyrows.worktree.id=$WORKTREE_ID" --format '{{.Name}}')"; then
  refuse "could not list worktree volumes"
fi
while IFS= read -r name; do
  [[ -z "$name" ]] && continue
  volumes["$name"]=1
done <<< "$output"

if ! output="$(docker network ls --filter "label=com.docker.compose.project=$COMPOSE_PROJECT_NAME" --format '{{.ID}}')"; then
  refuse "could not list Compose networks"
fi
while IFS= read -r id; do
  [[ -z "$id" ]] && continue
  networks["$id"]=1
done <<< "$output"
if ! output="$(docker network ls --filter "label=moneyrows.worktree.project=$COMPOSE_PROJECT_NAME" --format '{{.ID}}')"; then
  refuse "could not list Moneyrows networks"
fi
while IFS= read -r id; do
  [[ -z "$id" ]] && continue
  networks["$id"]=1
done <<< "$output"

# Preflight containers, including their authoritative bind mount. No removal
# has happened yet, so any mismatch leaves the complete resource set intact.
for id in "${!containers[@]}"; do
  if ! labels="$(docker inspect --format '{{index .Config.Labels "com.docker.compose.project"}}|{{index .Config.Labels "moneyrows.worktree.project"}}|{{index .Config.Labels "moneyrows.worktree.id"}}|{{index .Config.Labels "moneyrows.worktree.path"}}|{{index .Config.Labels "com.docker.compose.service"}}' "$id")"; then
    refuse "could not inspect container $id"
  fi
  IFS='|' read -r project worktree_project worktree_id worktree_path service <<< "$labels"
  [[ "$project" == "$COMPOSE_PROJECT_NAME" ]] || refuse "container $id has foreign Compose project $project"
  [[ "$worktree_project" == "$COMPOSE_PROJECT_NAME" && "$worktree_id" == "$WORKTREE_ID" && "$worktree_path" == "$WORKTREE_ROOT" ]] || \
    refuse "container $id lacks exact Moneyrows ownership labels"
  [[ "$service" == "dev" || "$service" == "mock-oidc" ]] || refuse "container $id has unexpected service $service"
  if ! mount="$(docker inspect --format '{{range .Mounts}}{{if eq .Destination "/app"}}{{.Source}}{{end}}{{end}}' "$id")"; then
    refuse "could not inspect container $id mounts"
  fi
  [[ -n "$mount" ]] || refuse "container $id has no /app checkout bind mount"
  [[ -d "$mount" ]] || refuse "container $id bind source does not exist: $mount"
  mount="$(cd -- "$mount" && pwd -P)" || refuse "could not canonicalize container $id bind source"
  [[ "$mount" == "$WORKTREE_ROOT" ]] || refuse "container $id belongs to $mount, not $WORKTREE_ROOT"
done

# Volumes are checked even when no container exists. In particular, an
# orphaned or foreign volume can never be removed merely because its name
# resembles this project's name.
for name in "${!volumes[@]}"; do
  [[ "$name" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || refuse "unexpected volume name: $name"
  if ! labels="$(docker volume inspect --format '{{index .Labels "com.docker.compose.project"}}|{{index .Labels "moneyrows.worktree.project"}}|{{index .Labels "moneyrows.worktree.id"}}|{{index .Labels "moneyrows.worktree.path"}}' "$name")"; then
    refuse "could not inspect volume $name"
  fi
  IFS='|' read -r project worktree_project worktree_id worktree_path <<< "$labels"
  [[ "$worktree_project" == "$COMPOSE_PROJECT_NAME" && "$worktree_id" == "$WORKTREE_ID" && "$worktree_path" == "$WORKTREE_ROOT" ]] || \
    refuse "volume $name lacks exact Moneyrows ownership labels"
  [[ "$project" == "" || "$project" == "<no value>" || "$project" == "$COMPOSE_PROJECT_NAME" ]] || \
    refuse "volume $name has foreign Compose project $project"
done

# Networks are optional cleanup, but are subject to the same preflight. Do
# not remove a network with an endpoint outside the approved container set.
for id in "${!networks[@]}"; do
  if ! labels="$(docker network inspect --format '{{index .Labels "com.docker.compose.project"}}|{{index .Labels "moneyrows.worktree.project"}}|{{index .Labels "moneyrows.worktree.id"}}|{{index .Labels "moneyrows.worktree.path"}}' "$id")"; then
    refuse "could not inspect network $id"
  fi
  IFS='|' read -r project worktree_project worktree_id worktree_path <<< "$labels"
  [[ "$worktree_project" == "$COMPOSE_PROJECT_NAME" && "$worktree_id" == "$WORKTREE_ID" && "$worktree_path" == "$WORKTREE_ROOT" ]] || \
    refuse "network $id lacks exact Moneyrows ownership labels"
  [[ "$project" == "" || "$project" == "<no value>" || "$project" == "$COMPOSE_PROJECT_NAME" ]] || \
    refuse "network $id has foreign Compose project $project"
  if ! connected="$(docker network inspect --format '{{range $id, $c := .Containers}}{{$id}} {{end}}' "$id")"; then
    refuse "could not inspect network $id endpoints"
  fi
  for endpoint in $connected; do
    [[ -n "${containers[$endpoint]+present}" ]] || refuse "network $id has foreign endpoint $endpoint"
  done
done

# All checks passed. Delete by Docker-returned identity, never by a fixed or
# user-supplied name, and never with Compose's orphan/volume shortcuts.
for id in "${!containers[@]}"; do
  docker rm -f "$id" >/dev/null || refuse "could not remove container $id"
done
for name in "${!volumes[@]}"; do
  docker volume rm "$name" >/dev/null || refuse "could not remove volume $name"
done
for id in "${!networks[@]}"; do
  docker network rm "$id" >/dev/null || refuse "could not remove network $id"
done

# Remove only the known generated files. rmdir deliberately fails rather than
# recursively deleting anything unexpected that appeared after preflight.
if [[ -d "$WORKTREE_ROOT/.run" ]]; then
  rm -f -- \
    "$WORKTREE_ROOT/.run/identity.mk" \
    "$WORKTREE_ROOT/.run/ports.env" \
    "$WORKTREE_ROOT/.run/tls/certs/ca.pem" \
    "$WORKTREE_ROOT/.run/tls/certs/app-cert.pem" \
    "$WORKTREE_ROOT/.run/tls/certs/app-key.pem" \
    "$WORKTREE_ROOT/.run/tls/certs/oidc-cert.pem" \
    "$WORKTREE_ROOT/.run/tls/certs/oidc-key.pem"
  rmdir -- "$WORKTREE_ROOT/.run/tls/certs" \
    "$WORKTREE_ROOT/.run/tls" "$WORKTREE_ROOT/.run" 2>/dev/null || true
fi
if [[ -f "$WORKTREE_ROOT/.env" && ! -L "$WORKTREE_ROOT/.env" ]]; then
  rm -f -- "$WORKTREE_ROOT/.env"
fi
printf 'Destroyed only verified resources for %s (%s). Shared pnpm store %s was preserved.\n' \
  "$COMPOSE_PROJECT_NAME" "$WORKTREE_ROOT" "$PNPM_STORE_VOLUME"
