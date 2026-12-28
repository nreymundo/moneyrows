#!/usr/bin/env bash
# Smoke-test the minimal production image without exposing a non-loopback port
# or removing a pre-existing fixed-name container/image.

set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
tmp="$(mktemp -d /tmp/moneyrows-image-smoke.XXXXXX)"
image="moneyrows-smoke:$$-$(date +%s)"
container_id=""

cleanup() {
  if [[ -n "$container_id" ]]; then
    docker rm -f "$container_id" >/dev/null 2>&1 || true
  fi
  docker image rm "$image" >/dev/null 2>&1 || true
  rm -rf -- "$tmp"
}
trap cleanup EXIT

# expect_fail <code> [args...]: nonzero exit within 15s, exact code, no path or SQL leaks.
expect_fail() {
  local code="$1" id status logs; shift
  id="$(docker run -d "$@")"
  status="$(timeout 15 docker wait "$id" 2>/dev/null)" || status="timeout"
  logs="$(docker logs "$id" 2>&1 || true)"
  docker rm -f "$id" >/dev/null 2>&1 || true
  [[ "$status" =~ ^[1-9][0-9]*$ ]] || { printf 'FAIL: %s: exit %s\n' "$code" "$status" >&2; exit 1; }
  grep -qF "\"code\":\"$code\"" <<<"$logs" && ! grep -qE '/data/|moneyrows\.db|SELECT |INSERT |CREATE |PRAGMA |ALTER |DROP ' <<<"$logs" ||
    { printf 'FAIL: %s: unsanitized output: %s\n' "$code" "$logs" >&2; exit 1; }
}

printf 'Building %s\n' "$image"
docker build --target production --tag "$image" "$ROOT" >/dev/null

# Disposable writable /data for the non-root image with a read-only rootfs.
mkdir -p "$tmp/data" && chmod 0777 "$tmp/data"

expect_fail database_missing --read-only --tmpfs /tmp --volume "$tmp/data:/data" "$image" serve
[[ ! -e "$tmp/data/moneyrows.db" ]] || { printf 'FAIL: serve created a database file\n' >&2; exit 1; }
docker run --rm --read-only --tmpfs /tmp --volume "$tmp/data:/data" "$image" init >/dev/null &&
  [[ -f "$tmp/data/moneyrows.db" ]] || { printf 'FAIL: init did not create the database\n' >&2; exit 1; }
expect_fail database_exists --read-only --tmpfs /tmp --volume "$tmp/data:/data" "$image" init
expect_fail storage_invalid --read-only --tmpfs /tmp --volume "$tmp/data:/data:ro" "$image" serve
# A read-only file in a writable directory isolates the file-level refusal.
mkdir -p "$tmp/ro" && chmod 0777 "$tmp/ro"
docker run --rm --read-only --tmpfs /tmp --user "$(id -u):$(id -g)" --volume "$tmp/ro:/data" "$image" init >/dev/null
rm -f "$tmp/ro/moneyrows.db.lock" "$tmp/ro/moneyrows.db-wal" "$tmp/ro/moneyrows.db-shm"
chmod 0444 "$tmp/ro/moneyrows.db"
expect_fail storage_invalid --read-only --tmpfs /tmp --volume "$tmp/ro:/data" "$image" serve
printf 'PASS: missing, existing, read-only mount and read-only file refusals fail closed\n'

container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data" \
  --publish 127.0.0.1::8080 \
  --publish 127.0.0.1::9090 \
  "$image")"
[[ "$container_id" =~ ^[0-9a-f]{12,64}$ ]]

port_line="$(docker port "$container_id" 8080/tcp | tr -d '\r' | head -n 1)"
[[ "$port_line" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || {
  printf 'FAIL: smoke port is not loopback-only: %s\n' "$port_line" >&2
  exit 1
}
port="${BASH_REMATCH[1]}"
base="http://127.0.0.1:$port"
printf 'Created container %s on %s\n' "$container_id" "$base"

ready=0
for ((attempt = 1; attempt <= 30; attempt++)); do
  if curl --silent --show-error --fail --noproxy '*' --max-time 3 "$base/" -o "$tmp/index.html" 2>/dev/null; then
    ready=1
    break
  fi
  sleep 1
done
if [[ "$ready" -ne 1 ]]; then
  docker logs "$container_id" >&2 || true
  printf 'FAIL: production server did not become ready\n' >&2
  exit 1
fi

probes_port_line="$(docker port "$container_id" 9090/tcp | tr -d '\r' | head -n 1)"
[[ "$probes_port_line" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || { printf 'FAIL: probes port is not loopback-only: %s\n' "$probes_port_line" >&2; exit 1; }
for endpoint in startup live ready; do
  code="$(curl --silent --noproxy '*' -o /dev/null -w '%{http_code}' "http://127.0.0.1:${BASH_REMATCH[1]}/health/$endpoint")"
  [[ "$code" == 200 ]] || { printf 'FAIL: /health/%s returned %s\n' "$endpoint" "$code" >&2; exit 1; }
done
code="$(curl --silent --noproxy '*' -o /dev/null -w '%{http_code}' "$base/health/ready")"
[[ "$code" == 404 ]] || { printf 'FAIL: /health/ready on main listener returned %s\n' "$code" >&2; exit 1; }
printf 'PASS: probes return 200 on :9090 and are absent from the main listener\n'

expect_fail database_locked --read-only --tmpfs /tmp --volume "$tmp/data:/data" "$image" serve
printf 'PASS: competing replica fails sanitized on the held lock\n'

grep -q 'Moneyrows' "$tmp/index.html"
js_path="$(grep -oE 'src="[^"]+\.js"' "$tmp/index.html" | head -n 1 | cut -d'"' -f2)"
css_path="$(grep -oE 'href="[^"]+\.css"' "$tmp/index.html" | head -n 1 | cut -d'"' -f2)"
[[ -n "$js_path" && -n "$css_path" ]] || {
  printf 'FAIL: built index does not reference hashed JS and CSS assets\n' >&2
  exit 1
}

curl --silent --show-error --fail --noproxy '*' "$base$js_path" -o "$tmp/app.js"
curl --silent --show-error --fail --noproxy '*' "$base$css_path" -o "$tmp/app.css"
grep -Eq 'Moneyrows|createRoot|react' "$tmp/app.js"
grep -Eq 'font-family|#root|main' "$tmp/app.css"
if grep -qi '<!doctype html>' "$tmp/app.js" || grep -qi '<!doctype html>' "$tmp/app.css"; then
  printf 'FAIL: an asset request returned the SPA HTML fallback\n' >&2
  exit 1
fi
printf 'PASS: embedded index, real JavaScript, and real CSS are served\n'

for path in /api/v1/categories /auth/login; do
  code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$base$path")"
  [[ "$code" == 501 ]]
done
code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$base/entry")"
[[ "$code" == 200 ]]
curl --silent --show-error --fail --noproxy '*' -I "$base/" -o "$tmp/headers.txt"
grep -qi 'content-security-policy' "$tmp/headers.txt"
printf 'PASS: reserved routes, SPA fallback, and security headers\n'

[[ "$(docker inspect --format '{{.Config.User}}' "$container_id")" == '65532:65532' ]]
[[ "$(docker inspect --format '{{.HostConfig.ReadonlyRootfs}}' "$container_id")" == 'true' ]]
docker export "$container_id" > "$tmp/rootfs.tar"
tar -tf "$tmp/rootfs.tar" > "$tmp/rootfs-files.txt"
grep -Eq '(^|/)etc/ssl/certs/ca-certificates.crt$' "$tmp/rootfs-files.txt"
grep -Eq '(^|/)usr/share/zoneinfo/UTC$' "$tmp/rootfs-files.txt"
if grep -Eq '(^|/)(air|node|pnpm|sqlc|oapi-codegen)$|scripts/mock-oidc|cmd/import|web/node_modules|fixtures' "$tmp/rootfs-files.txt"; then
  printf 'FAIL: development or excluded files are present in the production rootfs\n' >&2
  grep -E '(^|/)(air|node|pnpm|sqlc|oapi-codegen)$|scripts/mock-oidc|cmd/import|web/node_modules|fixtures' "$tmp/rootfs-files.txt" >&2
  exit 1
fi
printf 'PASS: non-root read-only rootfs contains CA/timezone data and no development tools\n'

docker stop --time 40 "$container_id" >/dev/null
[[ "$(docker inspect --format '{{.State.ExitCode}}' "$container_id")" == '0' ]]
# The same container restarts on its storage; the dynamic port is refreshed.
docker start "$container_id" >/dev/null
port_line="$(docker port "$container_id" 8080/tcp | tr -d '\r' | head -n 1)"
[[ "$port_line" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || { printf 'FAIL: restarted port is not loopback-only: %s\n' "$port_line" >&2; exit 1; }
curl --silent --show-error --fail --noproxy '*' --retry 10 --retry-connrefused --retry-delay 1 --max-time 3 "http://127.0.0.1:${BASH_REMATCH[1]}/" -o /dev/null ||
  { docker logs "$container_id" >&2; printf 'FAIL: restarted server did not become ready\n' >&2; exit 1; }
docker stop --time 40 "$container_id" >/dev/null
[[ "$(docker inspect --format '{{.State.ExitCode}}' "$container_id")" == '0' ]]
docker rm "$container_id" >/dev/null
container_id=""
printf 'PASS: graceful shutdown and restart exited zero; smoke container removed by created ID\n'
printf 'All production image smoke tests passed.\n'
