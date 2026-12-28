#!/usr/bin/env bash
# Smoke-test the minimal production image without exposing a non-loopback port
# or removing a pre-existing fixed-name container/image. Covers the durable
# database lifecycle from issue #29: sanitized fail-closed startup, explicit
# initialization, overwrite/read-only/competing-replica refusal, private probes,
# and graceful shutdown that releases the storage lock.

set -euo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
tmp="$(mktemp -d /tmp/moneyrows-image-smoke.XXXXXX)"
image="moneyrows-smoke:$$-$(date +%s)"
container_id=""
extra_container_id=""

cleanup() {
  if [[ -n "$container_id" ]]; then
    docker rm -f "$container_id" >/dev/null 2>&1 || true
  fi
  if [[ -n "$extra_container_id" ]]; then
    docker rm -f "$extra_container_id" >/dev/null 2>&1 || true
  fi
  docker image rm "$image" >/dev/null 2>&1 || true
  rm -rf -- "$tmp"
}
trap cleanup EXIT

wait_for_exit() {
  local id="$1" status
  for ((attempt = 1; attempt <= 10; attempt++)); do
    status="$(docker inspect --format '{{.State.Status}}' "$id" 2>/dev/null || true)"
    [[ "$status" == "exited" ]] && return 0
    sleep 1
  done
  return 1
}

assert_sanitized_failure() {
  local id="$1" expected_code="$2" log_file="$3"
  docker logs "$id" >"$log_file" 2>&1 || true
  if ! grep -q "\"code\":\"$expected_code\"" "$log_file"; then
    printf 'FAIL: expected sanitized error code %s\n' "$expected_code" >&2
    cat "$log_file" >&2
    return 1
  fi
  if grep -Eq '/data/|moneyrows\.db|SELECT |INSERT |PRAGMA |CREATE TABLE' "$log_file"; then
    printf 'FAIL: container log leaked a storage path or SQL\n' >&2
    cat "$log_file" >&2
    return 1
  fi
}

printf 'Building %s\n' "$image"
docker build --target production --tag "$image" "$ROOT" >/dev/null

# Writable disposable storage for /data. The production image runs as
# 65532:65532 with a read-only root filesystem; /data must be a writable
# mount. World-writable permissions let the non-root container write without
# host root; production operators provision ownership deliberately.
mkdir -p "$tmp/data"
chmod 0777 "$tmp/data"

# --- Phase 1: serve fails closed without a database -----------------------
printf 'Phase 1: serve refuses missing database\n'
container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data" \
  --publish 127.0.0.1::8080 \
  --publish 127.0.0.1::9090 \
  "$image" serve)"
[[ "$container_id" =~ ^[0-9a-f]{12,64}$ ]]

# The container must exit nonzero within a few seconds; it must not start
# serving or expose raw storage details.
if ! wait_for_exit "$container_id"; then
  docker logs "$container_id" >&2 || true
  printf 'FAIL: serve without a database did not exit; it must fail closed\n' >&2
  exit 1
fi
exit_code="$(docker inspect --format '{{.State.ExitCode}}' "$container_id")"
if [[ "$exit_code" == "0" ]]; then
  docker logs "$container_id" >&2 || true
  printf 'FAIL: serve without a database exited zero; it must exit nonzero\n' >&2
  exit 1
fi
assert_sanitized_failure "$container_id" database_missing "$tmp/missing.log"
# The database file must not have been created.
if [[ -f "$tmp/data/moneyrows.db" ]]; then
  printf 'FAIL: serve created a database file; normal startup must never create storage\n' >&2
  exit 1
fi
docker rm "$container_id" >/dev/null
container_id=""
printf 'PASS: serve exits nonzero without a database and creates no storage\n'

# --- Phase 2: explicit init creates the database ---------------------------
printf 'Phase 2: explicit init creates the database\n'
docker run --rm \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data" \
  "$image" init >/dev/null
[[ -f "$tmp/data/moneyrows.db" ]] || {
  printf 'FAIL: init did not create the database file\n' >&2
  exit 1
}
printf 'PASS: init created the database at /data/moneyrows.db\n'

# --- Phase 3: init refuses overwrite ---------------------------------------
printf 'Phase 3: init refuses overwrite\n'
extra_container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data" \
  "$image" init)"
[[ "$extra_container_id" =~ ^[0-9a-f]{12,64}$ ]]
if ! wait_for_exit "$extra_container_id"; then
  printf 'FAIL: second init did not exit; it must refuse to overwrite\n' >&2
  exit 1
fi
[[ "$(docker inspect --format '{{.State.ExitCode}}' "$extra_container_id")" != "0" ]]
assert_sanitized_failure "$extra_container_id" database_exists "$tmp/overwrite.log"
docker rm "$extra_container_id" >/dev/null
extra_container_id=""
printf 'PASS: init refuses to overwrite an existing database with sanitized output\n'

# --- Phase 4: read-only storage fails sanitized -----------------------------
printf 'Phase 4: serve refuses read-only storage\n'
extra_container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data:ro" \
  --publish 127.0.0.1::8080 \
  --publish 127.0.0.1::9090 \
  "$image" serve)"
[[ "$extra_container_id" =~ ^[0-9a-f]{12,64}$ ]]
if ! wait_for_exit "$extra_container_id"; then
  printf 'FAIL: serve on read-only storage did not exit\n' >&2
  exit 1
fi
[[ "$(docker inspect --format '{{.State.ExitCode}}' "$extra_container_id")" != "0" ]]
assert_sanitized_failure "$extra_container_id" storage_invalid "$tmp/read-only.log"
docker rm "$extra_container_id" >/dev/null
extra_container_id=""
printf 'PASS: read-only storage exits nonzero with sanitized output\n'

# --- Phase 4b: non-writable database file with a writable directory --------
printf 'Phase 4b: serve refuses a non-writable database file\n'
# SQLite mode=rw silently falls back to read-only on write-protected files, so
# the image must prove writer capability itself. Initialize as the host user so
# the host can restrict the file; the serve container still runs as the
# image's non-root user 65532 with a writable directory.
mkdir -p "$tmp/data-ro-file"
chmod 0777 "$tmp/data-ro-file"
docker run --rm \
  --read-only \
  --tmpfs /tmp \
  --user "$(id -u):$(id -g)" \
  --volume "$tmp/data-ro-file:/data" \
  "$image" init >/dev/null
[[ -f "$tmp/data-ro-file/moneyrows.db" ]] || {
  printf 'FAIL: host-user init did not create the database file\n' >&2
  exit 1
}
chmod 0444 "$tmp/data-ro-file/moneyrows.db"
rm -f "$tmp/data-ro-file/moneyrows.db.lock"
before="$(sha256sum "$tmp/data-ro-file/moneyrows.db")"
extra_container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data-ro-file:/data" \
  --publish 127.0.0.1::8080 \
  --publish 127.0.0.1::9090 \
  "$image" serve)"
[[ "$extra_container_id" =~ ^[0-9a-f]{12,64}$ ]]
if ! wait_for_exit "$extra_container_id"; then
  printf 'FAIL: serve on a non-writable database file did not exit\n' >&2
  exit 1
fi
[[ "$(docker inspect --format '{{.State.ExitCode}}' "$extra_container_id")" != "0" ]]
assert_sanitized_failure "$extra_container_id" storage_invalid "$tmp/read-only-file.log"
after="$(sha256sum "$tmp/data-ro-file/moneyrows.db")"
[[ "$before" == "$after" ]] || {
  printf 'FAIL: serve modified the non-writable database file before refusing it\n' >&2
  exit 1
}
docker rm "$extra_container_id" >/dev/null
extra_container_id=""
printf 'PASS: non-writable database file with writable directory exits nonzero, sanitized, and unmodified\n'

# --- Phase 5: serve with initialized database, probes, shutdown ------------
printf 'Phase 5: serve, probes, and graceful shutdown\n'
container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data" \
  --publish 127.0.0.1::8080 \
  --publish 127.0.0.1::9090 \
  "$image" serve)"
[[ "$container_id" =~ ^[0-9a-f]{12,64}$ ]]

port_line="$(docker port "$container_id" 8080/tcp | tr -d '\r' | head -n 1)"
[[ "$port_line" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || {
  printf 'FAIL: smoke port is not loopback-only: %s\n' "$port_line" >&2
  exit 1
}
port="${BASH_REMATCH[1]}"
base="http://127.0.0.1:$port"

probes_port_line="$(docker port "$container_id" 9090/tcp | tr -d '\r' | head -n 1)"
[[ "$probes_port_line" =~ ^127\.0\.0\.1:([0-9]+)$ ]] || {
  printf 'FAIL: probes port is not loopback-only: %s\n' "$probes_port_line" >&2
  exit 1
}
probes_port="${BASH_REMATCH[1]}"
probes_base="http://127.0.0.1:$probes_port"
printf 'Created container %s on %s (probes %s)\n' "$container_id" "$base" "$probes_base"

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

# --- Probes on the private :9090 listener ----------------------------------
for endpoint in startup live ready; do
  code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$probes_base/health/$endpoint")"
  [[ "$code" == 200 ]] || {
    printf 'FAIL: /health/%s returned %s, expected 200\n' "$endpoint" "$code" >&2
    exit 1
  }
done
# Probes must not be reachable on the main :8080 listener.
code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$base/health/ready")"
[[ "$code" == 404 ]] || {
  printf 'FAIL: /health/ready on main listener returned %s, expected 404\n' "$code" >&2
  exit 1
}
printf 'PASS: probes return 200 on :9090 and are absent from the main listener\n'

# A competing replica must fail on the held lock without affecting the first.
printf 'Competing replica refuses the held storage lock\n'
extra_container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data" \
  --publish 127.0.0.1::8080 \
  --publish 127.0.0.1::9090 \
  "$image" serve)"
[[ "$extra_container_id" =~ ^[0-9a-f]{12,64}$ ]]
if ! wait_for_exit "$extra_container_id"; then
  printf 'FAIL: competing replica did not exit on lock contention\n' >&2
  exit 1
fi
[[ "$(docker inspect --format '{{.State.ExitCode}}' "$extra_container_id")" != "0" ]]
assert_sanitized_failure "$extra_container_id" database_locked "$tmp/competing.log"
docker rm "$extra_container_id" >/dev/null
extra_container_id=""
code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$probes_base/health/ready")"
[[ "$code" == 200 ]]
printf 'PASS: competing replica fails sanitized while the lock holder stays ready\n'

# --- Existing static asset and header checks -------------------------------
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

# --- Image hygiene checks ---------------------------------------------------
[[ "$(docker inspect --format '{{.Config.User}}' "$container_id")" == '65532:65532' ]]
[[ "$(docker inspect --format '{{.HostConfig.ReadonlyRootfs}}' "$container_id")" == 'true' ]]
docker export "$container_id" > "$tmp/rootfs.tar"
tar -tf "$tmp/rootfs.tar" > "$tmp/rootfs-files.txt"
grep -Eq '(^|/)etc/ssl/certs/ca-certificates.crt$' "$tmp/rootfs-files.txt"
grep -Eq '(^|/)usr/share/zoneinfo/UTC$' "$tmp/rootfs-files.txt"
if grep -Eq '(^|/)(air|node|pnpm|sqlc|oapi-codegen)$|scripts/mock-oidc|scripts/dev-database|cmd/import|web/node_modules|fixtures' "$tmp/rootfs-files.txt"; then
  printf 'FAIL: development or excluded files are present in the production rootfs\n' >&2
  grep -E '(^|/)(air|node|pnpm|sqlc|oapi-codegen)$|scripts/mock-oidc|scripts/dev-database|cmd/import|web/node_modules|fixtures' "$tmp/rootfs-files.txt" >&2
  exit 1
fi
printf 'PASS: non-root read-only rootfs contains CA/timezone data and no development tools\n'

# --- Graceful shutdown releases the storage lock ---------------------------
docker stop --time 40 "$container_id" >/dev/null
[[ "$(docker inspect --format '{{.State.ExitCode}}' "$container_id")" == '0' ]]
docker rm "$container_id" >/dev/null
container_id=""
printf 'PASS: graceful shutdown exited zero; smoke container removed by created ID\n'

# After shutdown the lock must be released: a fresh serve must start cleanly.
printf 'Phase 6: lock released after shutdown\n'
container_id="$(docker run -d \
  --read-only \
  --tmpfs /tmp \
  --volume "$tmp/data:/data" \
  --publish 127.0.0.1::8080 \
  "$image" serve)"
[[ "$container_id" =~ ^[0-9a-f]{12,64}$ ]]
restarted=0
for ((attempt = 1; attempt <= 15; attempt++)); do
  status="$(docker inspect --format '{{.State.Status}}' "$container_id")"
  if [[ "$status" == "running" ]]; then
    port_line="$(docker port "$container_id" 8080/tcp | tr -d '\r' | head -n 1)"
    if [[ "$port_line" =~ ^127\.0\.0\.1:([0-9]+)$ ]]; then
      if curl --silent --show-error --fail --noproxy '*' --max-time 3 "http://127.0.0.1:${BASH_REMATCH[1]}/" -o /dev/null 2>/dev/null; then
        restarted=1
        break
      fi
    fi
  fi
  if [[ "$status" == "exited" ]]; then
    break
  fi
  sleep 1
done
if [[ "$restarted" -ne 1 ]]; then
  docker logs "$container_id" >&2 || true
  printf 'FAIL: serve after shutdown did not start; the storage lock may not have been released\n' >&2
  exit 1
fi
docker stop --time 40 "$container_id" >/dev/null
docker rm "$container_id" >/dev/null
container_id=""
printf 'PASS: storage lock released after shutdown; restart succeeds\n'

printf 'All production image smoke tests passed.\n'
