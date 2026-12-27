#!/usr/bin/env bash
# Canonical per-checkout identity and Docker-assigned development addresses.
# Source this file for shell variables, or execute it with --make, --write-env,
# --assign, or --urls. No host Go, Node.js, or pnpm installation is required.

set -euo pipefail

_wt_script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
WORKTREE_ROOT="$(cd -- "$_wt_script_dir/.." && pwd -P)"
WORKTREE_ID="$(printf '%s' "$WORKTREE_ROOT" | sha256sum | cut -c1-12)"
COMPOSE_PROJECT_NAME="moneyrows-${WORKTREE_ID}"
APP_HOST="moneyrows-${WORKTREE_ID}.localhost"
OIDC_HOST="moneyrows-${WORKTREE_ID}-oidc.localhost"
DEV_UID="$(id -u)"
DEV_GID="$(id -g)"
PNPM_STORE_VOLUME="moneyrows-pnpm-store"

_wt_error() {
  printf 'error: %s\n' "$*" >&2
  return 1
}

_wt_validate_identity() {
  case "$WORKTREE_ROOT" in
    *[[:space:]]*|*'#'*|*'$'*)
      _wt_error "checkout path must not contain whitespace, #, or \$ (got: $WORKTREE_ROOT)"
      ;;
  esac
  if (( DEV_UID == 0 || DEV_GID == 0 )); then
    _wt_error "run Make targets as a non-root host user so checkout outputs are not root-owned"
  fi
}

_wt_compose() {
  docker compose \
    --project-name "$COMPOSE_PROJECT_NAME" \
    --project-directory "$WORKTREE_ROOT" \
    --file "$WORKTREE_ROOT/compose.yaml" \
    "$@"
}

_wt_load_saved_assignments() {
  local file="$WORKTREE_ROOT/.run/ports.env"
  local key value
  [[ -f "$file" ]] || return 0
  while IFS='=' read -r key value; do
    case "$key" in
      APP_PORT|GO_PORT|OIDC_PORT)
        [[ "$value" =~ ^[0-9]+$ ]] || _wt_error "invalid $key in $file"
        (( value >= 1 && value <= 65535 )) || _wt_error "invalid $key in $file"
        printf -v "$key" '%s' "$value"
        ;;
    esac
  done < "$file"
}

_wt_env_content() {
  printf '%s\n' \
    "COMPOSE_PROJECT_NAME=$COMPOSE_PROJECT_NAME" \
    "WORKTREE_ROOT=$WORKTREE_ROOT" \
    "WORKTREE_ID=$WORKTREE_ID" \
    "APP_HOST=$APP_HOST" \
    "OIDC_HOST=$OIDC_HOST" \
    "DEV_UID=$DEV_UID" \
    "DEV_GID=$DEV_GID" \
    "PNPM_STORE_VOLUME=$PNPM_STORE_VOLUME"
}

_wt_env_owned() {
  local file="$WORKTREE_ROOT/.env"
  [[ -f "$file" && ! -L "$file" ]] || return 1
  cmp -s "$file" <(_wt_env_content)
}

_wt_write_env() {
  local tmp file="$WORKTREE_ROOT/.env"
  _wt_validate_identity
  [[ ! -L "$WORKTREE_ROOT/.run" ]] || _wt_error "refusing symlinked .run directory"
  if [[ -e "$file" || -L "$file" ]]; then
    _wt_env_owned || _wt_error "refusing to overwrite non-owned $file"
  fi
  mkdir -p "$WORKTREE_ROOT/.run"
  tmp="$(mktemp "$WORKTREE_ROOT/.run/env.tmp.XXXXXX")"
  trap 'rm -f -- "$tmp"' RETURN
  _wt_env_content > "$tmp"
  mv -f -- "$tmp" "$file"
  trap - RETURN
  printf 'Wrote %s\n' "$file"
}

_wt_port_for() {
  local service="$1"
  local container_port="$2"
  local output
  if ! output="$(_wt_compose port "$service" "$container_port" 2>/dev/null | tr -d '\r' | head -n 1)"; then
    _wt_error "could not read the Docker port assignment for $service/$container_port; run make dev"
  fi
  if [[ ! "$output" =~ ^127\.0\.0\.1:([0-9]+)$ ]]; then
    _wt_error "expected a 127.0.0.1 dynamic port for $service/$container_port, got: ${output:-<empty>}"
  fi
  printf '%s' "${BASH_REMATCH[1]}"
}

_wt_assign() {
  local tmp
  _wt_validate_identity
  [[ ! -L "$WORKTREE_ROOT/.run" ]] || _wt_error "refusing symlinked .run directory"
  APP_PORT="$(_wt_port_for dev 5173)"
  GO_PORT="$(_wt_port_for dev 8080)"
  OIDC_PORT="$(_wt_port_for mock-oidc 9099)"
  if [[ "$APP_PORT" == "$GO_PORT" || "$APP_PORT" == "$OIDC_PORT" || "$GO_PORT" == "$OIDC_PORT" ]]; then
    _wt_error "Docker returned duplicate development port assignments"
  fi
  mkdir -p "$WORKTREE_ROOT/.run"
  tmp="$(mktemp "$WORKTREE_ROOT/.run/ports.env.tmp.XXXXXX")"
  trap 'rm -f -- "$tmp"' RETURN
  printf '%s\n' \
    "APP_PORT=$APP_PORT" \
    "GO_PORT=$GO_PORT" \
    "OIDC_PORT=$OIDC_PORT" > "$tmp"
  mv -f -- "$tmp" "$WORKTREE_ROOT/.run/ports.env"
  trap - RETURN
  printf 'Assigned app=%s backend=%s oidc=%s\n' "$APP_PORT" "$GO_PORT" "$OIDC_PORT"
}

_wt_urls() {
  _wt_validate_identity
  # Refresh assignments whenever services are running: recreate can assign
  # different host ports even though an older ports.env is still present.
  if _wt_compose ps -q 2>/dev/null | grep -q .; then
    _wt_assign >/dev/null
  elif [[ ! -f "$WORKTREE_ROOT/.run/ports.env" ]]; then
    _wt_error "no port assignments found; run make setup && make dev"
  fi
  _wt_load_saved_assignments
  : "${APP_PORT:?missing APP_PORT; run make dev}"
  : "${GO_PORT:?missing GO_PORT; run make dev}"
  : "${OIDC_PORT:?missing OIDC_PORT; run make dev}"
  printf 'App (Vite): https://%s:%s\n' "$APP_HOST" "$APP_PORT"
  printf 'Mock OIDC:  https://%s:%s\n' "$OIDC_HOST" "$OIDC_PORT"
  printf 'Go backend: http://127.0.0.1:%s\n' "$GO_PORT"
  printf 'CA certificate: %s\n' "$WORKTREE_ROOT/.run/tls/certs/ca.pem"
}

_wt_make_assignments() {
  printf 'override WORKTREE_ROOT := %s\n' "$WORKTREE_ROOT"
  printf 'override WORKTREE_ID := %s\n' "$WORKTREE_ID"
  printf 'override COMPOSE_PROJECT_NAME := %s\n' "$COMPOSE_PROJECT_NAME"
  printf 'override APP_HOST := %s\n' "$APP_HOST"
  printf 'override OIDC_HOST := %s\n' "$OIDC_HOST"
  printf 'override DEV_UID := %s\n' "$DEV_UID"
  printf 'override DEV_GID := %s\n' "$DEV_GID"
  printf 'override PNPM_STORE_VOLUME := %s\n' "$PNPM_STORE_VOLUME"
}

_wt_make() {
  _wt_validate_identity
  _wt_make_assignments
}

_wt_write_make() {
  local tmp
  _wt_validate_identity
  [[ ! -L "$WORKTREE_ROOT/.run" ]] || _wt_error "refusing symlinked .run directory"
  mkdir -p "$WORKTREE_ROOT/.run"
  tmp="$(mktemp "$WORKTREE_ROOT/.run/identity.mk.tmp.XXXXXX")"
  trap 'rm -f -- "$tmp"' RETURN
  _wt_make_assignments > "$tmp"
  mv -f -- "$tmp" "$WORKTREE_ROOT/.run/identity.mk"
  trap - RETURN
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  case "${1:-}" in
    --make) _wt_make ;;
    --write-make) _wt_write_make ;;
    --write-env) _wt_write_env ;;
    --assign) _wt_assign ;;
    --urls) _wt_urls ;;
    *)
      printf 'usage: %s --make|--write-make|--write-env|--assign|--urls\n' "$0" >&2
      exit 2
      ;;
  esac
else
  _wt_load_saved_assignments
fi
