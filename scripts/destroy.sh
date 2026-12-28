#!/usr/bin/env bash

set -euo pipefail

requested_project="${COMPOSE_PROJECT_NAME-}"
requested_root="${WORKTREE_ROOT-}"
requested_id="${WORKTREE_ID-}"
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

check_run_contents() {
  local run="$WORKTREE_ROOT/.run" path relative tmp
  [[ -e "$run" ]] || return 0
  [[ -d "$run" && ! -L "$run" ]] || refuse ".run must be a real directory"
  tmp="$(mktemp)" || refuse "could not create temporary file"
  if ! find "$run" -mindepth 1 -print0 > "$tmp"; then
    rm -f "$tmp"
    refuse "could not list .run contents; refusing to proceed"
  fi
  while IFS= read -r -d '' path; do
    relative="${path#"$run"/}"
    [[ ! -L "$path" ]] || { rm -f "$tmp"; refuse ".run contains a symlink: $relative"; }
    case "$relative" in
      identity.mk|ports.env|tls|tls/certs|\
      tls/certs/ca.pem|tls/certs/app-cert.pem|tls/certs/app-key.pem|\
      tls/certs/oidc-cert.pem|tls/certs/oidc-key.pem) ;;
      *) rm -f "$tmp"; refuse "unexpected .run content: $relative" ;;
    esac
  done < "$tmp"
  rm -f "$tmp"
}
check_run_contents

command -v "$DOCKER_BIN" >/dev/null 2>&1 || refuse "Docker executable not found: $DOCKER_BIN"
docker() { command "$DOCKER_BIN" "$@"; }

declare -A containers=() volumes=() networks=()

collect_by_label() {
  local -n arr="$1"
  local id_pattern="$2"
  shift 2
  local output entry
  if ! output="$(docker "$@")"; then
    refuse "could not list resources: $*"
  fi
  while IFS= read -r entry; do
    [[ -z "$entry" ]] && continue
    [[ -z "$id_pattern" || "$entry" =~ $id_pattern ]] || refuse "unexpected ID: $entry"
    arr["$entry"]=1
  done <<< "$output"
}

project_labels=(
  "com.docker.compose.project=$COMPOSE_PROJECT_NAME"
  "moneyrows.worktree.project=$COMPOSE_PROJECT_NAME"
)
for label in "${project_labels[@]}"; do
  collect_by_label containers '^[0-9a-f]{12,64}$' \
    ps -a --no-trunc --filter "label=$label" --format '{{.ID}}'
done
for label in "${project_labels[@]}" "moneyrows.worktree.id=$WORKTREE_ID"; do
  collect_by_label volumes '' \
    volume ls --filter "label=$label" --format '{{.Name}}'
done
for label in "${project_labels[@]}"; do
  collect_by_label networks '' \
    network ls --filter "label=$label" --format '{{.ID}}'
done

preflight_ownership() {
  local resource="$1" name="$2" labels project worktree_project worktree_id worktree_path
  if ! labels="$(docker "$resource" inspect --format '{{index .Labels "com.docker.compose.project"}}|{{index .Labels "moneyrows.worktree.project"}}|{{index .Labels "moneyrows.worktree.id"}}|{{index .Labels "moneyrows.worktree.path"}}' "$name")"; then
    refuse "could not inspect $resource $name"
  fi
  IFS='|' read -r project worktree_project worktree_id worktree_path <<< "$labels"
  [[ "$worktree_project" == "$COMPOSE_PROJECT_NAME" && "$worktree_id" == "$WORKTREE_ID" && "$worktree_path" == "$WORKTREE_ROOT" ]] || \
    refuse "$resource $name lacks exact Moneyrows ownership labels"
  [[ "$project" == "" || "$project" == "<no value>" || "$project" == "$COMPOSE_PROJECT_NAME" ]] || \
    refuse "$resource $name has foreign Compose project $project"
}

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

for name in "${!volumes[@]}"; do
  [[ "$name" =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || refuse "unexpected volume name: $name"
  preflight_ownership volume "$name"
done

for id in "${!networks[@]}"; do
  preflight_ownership network "$id"
  if ! connected="$(docker network inspect --format '{{range $id, $c := .Containers}}{{$id}} {{end}}' "$id")"; then
    refuse "could not inspect network $id endpoints"
  fi
  for endpoint in $connected; do
    [[ -n "${containers[$endpoint]+present}" ]] || refuse "network $id has foreign endpoint $endpoint"
  done
done

for id in "${!containers[@]}"; do
  docker rm -f "$id" >/dev/null || refuse "could not remove container $id"
done
for name in "${!volumes[@]}"; do
  docker volume rm "$name" >/dev/null || refuse "could not remove volume $name"
done
for id in "${!networks[@]}"; do
  docker network rm "$id" >/dev/null || refuse "could not remove network $id"
done

if [[ -d "$WORKTREE_ROOT/.run" ]]; then
  rm -f -- "$WORKTREE_ROOT/.run"/{identity.mk,ports.env,tls/certs/{ca.pem,app-cert.pem,app-key.pem,oidc-cert.pem,oidc-key.pem}}
  rmdir -- "$WORKTREE_ROOT/.run/tls/certs" "$WORKTREE_ROOT/.run/tls" "$WORKTREE_ROOT/.run" 2>/dev/null || true
fi
if [[ -f "$WORKTREE_ROOT/.env" && ! -L "$WORKTREE_ROOT/.env" ]]; then
  rm -f -- "$WORKTREE_ROOT/.env"
fi
printf 'Destroyed only verified resources for %s (%s). Shared pnpm store %s was preserved.\n' \
  "$COMPOSE_PROJECT_NAME" "$WORKTREE_ROOT" "$PNPM_STORE_VOLUME"
