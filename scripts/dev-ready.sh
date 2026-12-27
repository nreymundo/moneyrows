#!/usr/bin/env bash
# Wait for observable development readiness, including certificate validation
# and the Vite -> Go proxy. No insecure TLS flag is used.

set -euo pipefail

# shellcheck source=scripts/worktree-env.sh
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
app_resolve=(--resolve "$APP_HOST:$APP_PORT:127.0.0.1")
oidc_resolve=(--resolve "$OIDC_HOST:$OIDC_PORT:127.0.0.1")
common_curl=(curl --silent --show-error --noproxy '*' --connect-timeout 2 --max-time 5)

check_app() {
  local code
  code="$("${common_curl[@]}" --cacert "$ca" "${app_resolve[@]}" -o "$tmp/app.html" -w '%{http_code}' "$app_url/" 2>/dev/null)" || return 1
  [[ "$code" == 200 ]] && grep -q 'Moneyrows' "$tmp/app.html" && grep -q '/@vite/client' "$tmp/app.html"
}

check_vite_client() {
  local code
  code="$("${common_curl[@]}" --cacert "$ca" "${app_resolve[@]}" -o "$tmp/vite-client.js" -w '%{http_code}' "$app_url/@vite/client" 2>/dev/null)" || return 1
  [[ "$code" == 200 ]] && grep -qi 'websocket' "$tmp/vite-client.js"
}

check_backend() {
  local code
  code="$("${common_curl[@]}" -o "$tmp/backend.html" -w '%{http_code}' "http://127.0.0.1:$GO_PORT/" 2>/dev/null)" || return 1
  [[ "$code" == 200 ]] && grep -q 'Moneyrows' "$tmp/backend.html"
}

check_oidc() {
  local code compact expected
  code="$("${common_curl[@]}" --cacert "$ca" "${oidc_resolve[@]}" -o "$tmp/oidc.json" -w '%{http_code}' "$oidc_url/.well-known/openid-configuration" 2>/dev/null)" || return 1
  [[ "$code" == 200 ]] || return 1
  compact="$(tr -d '[:space:]' < "$tmp/oidc.json")"
  expected="\"issuer\":\"$oidc_url\""
  [[ "$compact" == *"$expected"* ]] && [[ "$compact" == *"\"authorization_endpoint\":\"$oidc_url/authorize\""* ]]
}

check_proxy() {
  local path code
  for path in /api/v1/categories /auth/login; do
    code="$("${common_curl[@]}" --cacert "$ca" "${app_resolve[@]}" -o "$tmp/proxy.txt" -w '%{http_code}' "$app_url$path" 2>/dev/null)" || return 1
    [[ "$code" == 501 ]] || return 1
    grep -q 'not implemented' "$tmp/proxy.txt" || return 1
  done
}

check_all() {
  check_app && check_vite_client && check_backend && check_oidc && check_proxy
}

for ((attempt = 1; attempt <= 90; attempt++)); do
  if check_all; then
    printf 'Ready: trusted app HTTPS, Vite HMR client, Air backend, matching OIDC discovery, and API/auth proxy.\n'
    exit 0
  fi
  sleep 1
done

echo 'error: development services did not pass readiness checks' >&2
_wt_compose logs --no-color --tail=100 >&2 || true
exit 1
