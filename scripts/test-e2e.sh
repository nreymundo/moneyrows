#!/usr/bin/env bash
set -euo pipefail
root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
source "$root/scripts/worktree-env.sh"
work="$root/tmp/e2e"
[[ -f "$root/bin/moneyrows" ]] || { printf 'FAIL: bin/moneyrows missing; run make build first\n' >&2; exit 1; }
for path in "$root/tmp" "$work"; do
  [[ ! -L "$path" ]] || { printf 'FAIL: refusing symlinked path: %s\n' "$path" >&2; exit 1; }
done
rm -rf "$work" && mkdir -p "$work/data" "$work/artifacts" && touch "$work/mock.log" "$work/proxy.log"
bash "$root/scripts/tls-cert.sh" "$APP_HOST" "$OIDC_HOST" "$root/.run/tls" >/dev/null
docker run --rm --user "$(id -u):$(id -g)" --volume "$root:/app" --env HOME=/tmp --env GOCACHE=/tmp/go-build \
  "${DEV_IMAGE:-moneyrows-dev:${WORKTREE_ID}}" go build -o /app/tmp/e2e/mock-oidc ./scripts/mock-oidc
modules="$root/web/node_modules:/app/web/node_modules:ro"
if docker volume inspect "${COMPOSE_PROJECT_NAME}_dev-node-modules" >/dev/null 2>&1; then modules="${COMPOSE_PROJECT_NAME}_dev-node-modules:/app/web/node_modules:ro"; fi
docker run --rm -i --name "moneyrows-e2e-$$" --add-host "$APP_HOST:127.0.0.1" --add-host "$OIDC_HOST:127.0.0.1" --tmpfs /work/data --volume "$work:/work" \
  --env MONEYROWS_E2E_SERIAL \
  --volume "$root/.run/tls/certs:/tls:ro" --volume "$root:/app:ro" --volume "$modules" --env E2E_APP_HOST="$APP_HOST" --env E2E_OIDC_HOST="$OIDC_HOST" \
  --env HOST_UID="$(id -u)" --env HOST_GID="$(id -g)" "mcr.microsoft.com/playwright:v1.56.1-noble@sha256:f1e7e01021efd65dd1a2c56064be399f3e4de00fd021ac561325f2bfbb2b837a" bash -s <<'EOF'
set -euo pipefail
slots=3
if [[ "${MONEYROWS_E2E_SERIAL:-}" == 1 ]]; then slots=1; fi
oidc_url="https://${E2E_OIDC_HOST}:9443"
cp /tls/ca.pem /usr/local/share/ca-certificates/e2e.crt && chmod 0644 /usr/local/share/ca-certificates/e2e.crt && update-ca-certificates >/dev/null
apt-get update -qq && apt-get install -y -qq libnss3-tools >/dev/null
rm -rf /tmp/ff-profile && mkdir -p /tmp/ff-profile && certutil -N -d sql:/tmp/ff-profile --empty-password && certutil -A -d sql:/tmp/ff-profile -t CT,C,C -n e2e-ca -i /tls/ca.pem && chmod -R a+rX /tmp/ff-profile
urls=()
proxies=()
for ((i = 0; i < slots; i++)); do
  app_port=$((8080 + i))
  https_port=$((8443 + i))
  app_url="https://${E2E_APP_HOST}:${https_port}"
  urls+=("$app_url")
  proxies+=("${https_port}:${app_port}")
  MONEYROWS_DATABASE_PATH="/work/data/db-$i" /app/bin/moneyrows init
  env MONEYROWS_DATABASE_PATH="/work/data/db-$i" MONEYROWS_ADDR="127.0.0.1:${app_port}" MONEYROWS_PROBES_ADDR="127.0.0.1:$((9090 + i))" MONEYROWS_PUBLIC_URL="$app_url" \
    MONEYROWS_OIDC_ISSUER="$oidc_url" MONEYROWS_OIDC_CLIENT_ID=moneyrows-dev MONEYROWS_OIDC_CLIENT_SECRET_FILE=/app/scripts/mock-oidc/client-secret \
    SSL_CERT_FILE=/tls/ca.pem /app/bin/moneyrows serve >"/work/app-$i.log" 2>&1 &
done
env MOCK_OIDC_ADDR=127.0.0.1:9443 MOCK_OIDC_TLS_CERT=/tls/oidc-cert.pem MOCK_OIDC_TLS_KEY=/tls/oidc-key.pem /work/mock-oidc >/work/mock.log 2>&1 &
node - "${proxies[@]}" >/work/proxy.log 2>&1 <<'JS' &
const fs = require("node:fs"), http = require("node:http"), https = require("node:https");
const tls = { cert: fs.readFileSync("/tls/app-cert.pem"), key: fs.readFileSync("/tls/app-key.pem") };
for (const pair of process.argv.slice(2)) {
  const [listenPort, upPort] = pair.split(":");
  https.createServer(tls, (req, res) => {
    const up = http.request(new URL(req.url, `http://127.0.0.1:${upPort}`), { method: req.method, headers: req.headers }, (r) => {
      delete r.headers["transfer-encoding"];
      res.writeHead(r.statusCode, r.headers);
      r.pipe(res);
    });
    req.pipe(up);
  }).listen(Number(listenPort), "127.0.0.1");
}
JS
for url in "${urls[@]/%//}" "$oidc_url/.well-known/openid-configuration"; do
  curl -sf --retry 60 --retry-delay 1 --retry-connrefused --cacert /tls/ca.pem -o /dev/null "$url" || { tail -n 20 /work/*.log >&2; exit 1; }
done
base_urls="$(IFS=,; printf '%s' "${urls[*]}")"
setpriv --reuid="$HOST_UID" --regid="$HOST_GID" --clear-groups env HOME=/tmp NODE_EXTRA_CA_CERTS=/usr/local/share/ca-certificates/e2e.crt MONEYROWS_E2E_FIREFOX_PROFILE=/tmp/ff-profile \
  MONEYROWS_E2E_BASE_URLS="$base_urls" PLAYWRIGHT_BROWSERS_PATH=/ms-playwright \
  node /app/web/node_modules/@playwright/test/cli.js test --config /app/web/e2e/playwright.config.mjs
EOF
