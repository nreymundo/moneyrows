#!/usr/bin/env bash

set -euo pipefail

source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/worktree-env.sh"
: "${APP_PORT:?run make dev to assign ports}"
: "${GO_PORT:?run make dev to assign ports}"
: "${OIDC_PORT:?run make dev to assign ports}"

ca="$WORKTREE_ROOT/.run/tls/certs/ca.pem"
[[ -s "$ca" ]] || { echo 'error: development CA is missing; run make setup' >&2; exit 1; }
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

app_url="https://$APP_HOST:$APP_PORT"
oidc_url="https://$OIDC_HOST:$OIDC_PORT"
app_tls=(--cacert "$ca" --resolve "$APP_HOST:$APP_PORT:127.0.0.1")
oidc_tls=(--cacert "$ca" --resolve "$OIDC_HOST:$OIDC_PORT:127.0.0.1")
common_curl=(curl --silent --show-error --noproxy '*' --connect-timeout 2 --max-time 5)

fetch() {
  local want="$1" url="$2" output="$3" code; shift 3
  code="$("${common_curl[@]}" "$@" -o "$output" -w '%{http_code}' "$url" 2>/dev/null)" || return 1
  [[ "$code" == "$want" ]]
}

check_app() {
  fetch 200 "$app_url/" "$tmp/app.html" "${app_tls[@]}" &&
    grep -q 'Moneyrows' "$tmp/app.html" && grep -q '/@vite/client' "$tmp/app.html"
}

check_vite_client() {
  fetch 200 "$app_url/@vite/client" "$tmp/vite-client.js" "${app_tls[@]}" &&
    grep -qi 'websocket' "$tmp/vite-client.js"
}

check_backend() {
  fetch 200 "http://127.0.0.1:$GO_PORT/" "$tmp/backend.html" &&
    grep -q 'Moneyrows' "$tmp/backend.html"
}

check_oidc() {
  local compact
  fetch 200 "$oidc_url/.well-known/openid-configuration" "$tmp/oidc.json" "${oidc_tls[@]}" || return 1
  compact="$(tr -d '[:space:]' < "$tmp/oidc.json")"
  [[ "$compact" == *"\"issuer\":\"$oidc_url\""* && "$compact" == *"\"authorization_endpoint\":\"$oidc_url/authorize\""* ]]
}

check_proxy() {
  local path
  for path in /api/v1/categories /auth/login; do
    fetch 501 "$app_url$path" "$tmp/proxy.txt" "${app_tls[@]}" || return 1
    grep -q 'not implemented' "$tmp/proxy.txt" || return 1
  done
}

for ((attempt = 1; attempt <= 90; attempt++)); do
  if check_app && check_vite_client && check_backend && check_oidc && check_proxy; then
    printf 'Ready: trusted app HTTPS, Vite HMR client, Air backend, matching OIDC discovery, and API/auth proxy.\n'
    exit 0
  fi
  sleep 1
done

echo 'error: development services did not pass readiness checks' >&2
_wt_compose logs --no-color --tail=100 >&2 || true
exit 1
