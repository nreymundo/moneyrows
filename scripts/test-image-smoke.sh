#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
tmp="$(mktemp -d /tmp/moneyrows-image-smoke.XXXXXX)"
image="moneyrows-smoke:$$-$(date +%s)"
container_id=""

cleanup() {
  [[ -z "$container_id" ]] || docker rm -f "$container_id" >/dev/null 2>&1 || true
  docker image rm "$image" >/dev/null 2>&1 || true
  rm -rf -- "$tmp"
}
trap cleanup EXIT

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

run_args=(--read-only --tmpfs /tmp)

expect_fail() {
  local code="$1" id status logs
  shift
  id="$(docker run -d "$@")"
  status="$(timeout 15 docker wait "$id" 2>/dev/null)" || status="timeout"
  logs="$(docker logs "$id" 2>&1 || true)"
  docker rm -f "$id" >/dev/null 2>&1 || true
  [[ "$status" =~ ^[1-9][0-9]*$ ]] || fail "$code: exit $status"
  if ! grep -qF "\"code\":\"$code\"" <<<"$logs" || \
     grep -qE '/data/|moneyrows\.db|SELECT |INSERT |CREATE |PRAGMA |ALTER |DROP ' <<<"$logs"; then
    fail "$code: unsanitized output: $logs"
  fi
}

loopback_port() {
  local line
  line="$(docker port "$container_id" "$1/tcp" | tr -d '\r' | head -n 1)"
  [[ "$line" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || fail "$2 port is not loopback-only: $line"
  printf '%s' "${BASH_REMATCH[1]}"
}

exit_zero() {
  [[ "$(docker inspect --format '{{.State.ExitCode}}' "$container_id")" == '0' ]] || fail "$1"
}

printf 'Building %s\n' "$image"
docker build --target production --tag "$image" "$ROOT" >/dev/null

mkdir -p "$tmp/data" && chmod 0777 "$tmp/data"

expect_fail database_missing "${run_args[@]}" --volume "$tmp/data:/data" "$image" serve
[[ ! -e "$tmp/data/moneyrows.db" ]] || fail 'serve created a database file'
docker run --rm "${run_args[@]}" --volume "$tmp/data:/data" "$image" init >/dev/null || fail 'init failed'
[[ -f "$tmp/data/moneyrows.db" ]] || fail 'init did not create the database'
expect_fail database_exists "${run_args[@]}" --volume "$tmp/data:/data" "$image" init
expect_fail storage_invalid "${run_args[@]}" --volume "$tmp/data:/data:ro" "$image" serve
mkdir -p "$tmp/ro" && chmod 0777 "$tmp/ro"
docker run --rm "${run_args[@]}" --user "$(id -u):$(id -g)" --volume "$tmp/ro:/data" "$image" init >/dev/null ||
  fail 'init in a user-writable directory failed'
rm -f "$tmp/ro/moneyrows.db.lock" "$tmp/ro/moneyrows.db-wal" "$tmp/ro/moneyrows.db-shm"
chmod 0444 "$tmp/ro/moneyrows.db"
expect_fail storage_invalid "${run_args[@]}" --volume "$tmp/ro:/data" "$image" serve
printf 'PASS: missing, existing, read-only mount and read-only file refusals fail closed\n'

container_id="$(docker run -d \
  "${run_args[@]}" \
  --volume "$tmp/data:/data" \
  --publish 127.0.0.1::8080 \
  --publish 127.0.0.1::9090 \
  "$image")"
[[ "$container_id" =~ ^[0-9a-f]{12,64}$ ]] || fail "unexpected container ID: $container_id"

port="$(loopback_port 8080 smoke)"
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
  fail 'production server did not become ready'
fi

probes_port="$(loopback_port 9090 probes)"
for endpoint in startup live ready; do
  code="$(curl --silent --noproxy '*' -o /dev/null -w '%{http_code}' "http://127.0.0.1:$probes_port/health/$endpoint")"
  [[ "$code" == 200 ]] || fail "/health/$endpoint returned $code"
done
code="$(curl --silent --noproxy '*' -o /dev/null -w '%{http_code}' "$base/health/ready")"
[[ "$code" == 404 ]] || fail "/health/ready on main listener returned $code"
printf 'PASS: probes return 200 on :9090 and are absent from the main listener\n'

expect_fail database_locked "${run_args[@]}" --volume "$tmp/data:/data" "$image" serve
printf 'PASS: competing replica fails sanitized on the held lock\n'

grep -q 'Moneyrows' "$tmp/index.html" || fail 'served index does not mention Moneyrows'
js_path="$(grep -oE 'src="[^"]+\.js"' "$tmp/index.html" | head -n 1 | cut -d'"' -f2)"
css_path="$(grep -oE 'href="[^"]+\.css"' "$tmp/index.html" | head -n 1 | cut -d'"' -f2)"
[[ -n "$js_path" && -n "$css_path" ]] || fail 'built index does not reference hashed JS and CSS assets'

curl --silent --show-error --fail --noproxy '*' "$base$js_path" -o "$tmp/app.js" || fail 'JS asset request failed'
curl --silent --show-error --fail --noproxy '*' "$base$css_path" -o "$tmp/app.css" || fail 'CSS asset request failed'
grep -Eq 'Moneyrows|createRoot|react' "$tmp/app.js" || fail 'served JavaScript is not the application bundle'
grep -Eq 'font-family|#root|main' "$tmp/app.css" || fail 'served CSS is not the application stylesheet'
if grep -qi '<!doctype html>' "$tmp/app.js" || grep -qi '<!doctype html>' "$tmp/app.css"; then
  fail 'an asset request returned the SPA HTML fallback'
fi
printf 'PASS: embedded index, real JavaScript, and real CSS are served\n'

for path in /api/v1/categories /auth/login; do
  code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$base$path")"
  [[ "$code" == 501 ]] || fail "$path returned $code"
done
code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$base/entry")"
[[ "$code" == 200 ]] || fail "/entry returned $code"
curl --silent --show-error --fail --noproxy '*' -I "$base/" -o "$tmp/headers.txt" || fail 'HEAD request failed'
grep -qi 'content-security-policy' "$tmp/headers.txt" || fail 'security headers missing'
printf 'PASS: reserved routes, SPA fallback, and security headers\n'

[[ "$(docker inspect --format '{{.Config.User}}' "$container_id")" == 65532:65532 &&
   "$(docker inspect --format '{{.HostConfig.ReadonlyRootfs}}' "$container_id")" == true ]] ||
  fail 'container is not non-root with a read-only rootfs'
docker export "$container_id" > "$tmp/rootfs.tar"
tar -tf "$tmp/rootfs.tar" > "$tmp/rootfs-files.txt"
grep -Eq '(^|/)etc/ssl/certs/ca-certificates.crt$' "$tmp/rootfs-files.txt" || fail 'CA certificates missing from rootfs'
grep -Eq '(^|/)usr/share/zoneinfo/UTC$' "$tmp/rootfs-files.txt" || fail 'UTC timezone data missing from rootfs'
if grep -Eq '(^|/)(air|node|pnpm|sqlc|oapi-codegen)$|scripts/mock-oidc|cmd/import|web/node_modules|fixtures' "$tmp/rootfs-files.txt"; then
  fail 'development or excluded files are present in the production rootfs'
fi
printf 'PASS: non-root read-only rootfs contains CA/timezone data and no development tools\n'

docker stop --time 40 "$container_id" >/dev/null
exit_zero 'graceful shutdown did not exit zero'
docker start "$container_id" >/dev/null
port="$(loopback_port 8080 restarted)"
curl --silent --show-error --fail --noproxy '*' --retry 10 --retry-connrefused --retry-delay 1 --max-time 3 \
  "http://127.0.0.1:$port/" -o /dev/null || {
  docker logs "$container_id" >&2 || true
  fail 'restarted server did not become ready'
}
docker stop --time 40 "$container_id" >/dev/null
exit_zero 'second shutdown did not exit zero'
docker rm "$container_id" >/dev/null
container_id=""
printf 'PASS: graceful shutdown and restart exited zero; smoke container removed by created ID\n'
printf 'All production image smoke tests passed.\n'
