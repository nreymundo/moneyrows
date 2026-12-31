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

auth_args=(--volume "$ROOT/scripts/mock-oidc/client-secret:/run/secret:ro" --env MONEYROWS_PUBLIC_URL=https://moneyrows-smoke.invalid
  --env MONEYROWS_OIDC_ISSUER=https://127.0.0.1:1 --env MONEYROWS_OIDC_CLIENT_ID=moneyrows-dev --env MONEYROWS_OIDC_CLIENT_SECRET_FILE=/run/secret)

expect_fail() {
  local code="$1" id status logs
  shift
  id="$(docker run -d "$@")"
  status="$(timeout 15 docker wait "$id" 2>/dev/null)" || status="timeout"
  logs="$(docker logs "$id" 2>&1 || true)"
  docker rm -f "$id" >/dev/null 2>&1 || true
  [[ "$status" =~ ^[1-9][0-9]*$ ]] || fail "$code: exit $status"
  if grep -qF '"msg":"serving"' <<<"$logs"; then
    fail "$code: started serving before refusal"
  fi
  if ! grep -qF "\"code\":\"$code\"" <<<"$logs" || \
     grep -qE '/data/|moneyrows\.db|SELECT |INSERT |CREATE |PRAGMA |ALTER |DROP |snapshot\.db|metadata\.json|totals_cents|private-fixture' <<<"$logs"; then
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
revision="$(git -C "$ROOT" rev-parse HEAD)"
version="${2:-${revision:0:12}}"
case "$(uname -m)" in
  x86_64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  *) fail 'unsupported architecture' ;;
esac
arch="${1:-$arch}"
[[ "$arch" == amd64 || "$arch" == arm64 ]] || fail 'unsupported target'
run_args+=(--platform "linux/$arch")
bash "$ROOT/scripts/build-image.sh" "$image" "$arch" "$version"
metadata="$(docker image inspect --format '{{.Os}}/{{.Architecture}} {{index .Config.Labels "org.opencontainers.image.source"}} {{index .Config.Labels "org.opencontainers.image.revision"}} {{index .Config.Labels "org.opencontainers.image.version"}}' "$image")"
[[ "$metadata" == "linux/$arch https://github.com/nreymundo/moneyrows $revision $version" ]] ||
  fail "unexpected production image metadata: $metadata"

mkdir -p "$tmp/data" && chmod 0777 "$tmp/data"

expect_fail database_missing "${run_args[@]}" "${auth_args[@]}" --volume "$tmp/data:/data" "$image" serve
[[ ! -e "$tmp/data/moneyrows.db" ]] || fail 'serve created a database file'
docker run --rm "${run_args[@]}" --volume "$tmp/data:/data" "$image" init >/dev/null || fail 'init failed'
[[ -f "$tmp/data/moneyrows.db" ]] || fail 'init did not create the database'
expect_fail database_exists "${run_args[@]}" --volume "$tmp/data:/data" "$image" init
expect_fail startup_failed "${run_args[@]}" --volume "$tmp/data:/data" "$image" serve
expect_fail storage_invalid "${run_args[@]}" "${auth_args[@]}" --volume "$tmp/data:/data:ro" "$image" serve
mkdir -p "$tmp/ro" && chmod 0777 "$tmp/ro"
docker run --rm "${run_args[@]}" --user "$(id -u):$(id -g)" --volume "$tmp/ro:/data" "$image" init >/dev/null ||
  fail 'init in a user-writable directory failed'
snapshot_args=(--read-only --user "$(id -u):$(id -g)")
expect_fail backup_failed "${snapshot_args[@]}" --volume "$tmp/ro:/data" --tmpfs /output:size=16k,mode=1777 "$image" backup stopped /output/full
docker run --rm "${snapshot_args[@]}" --volume "$tmp/ro:/data" "$image" backup stopped /data/stopped
python3 - "$tmp/ro/moneyrows.db" <<'PY'
import sqlite3, sys

with sqlite3.connect(sys.argv[1]) as db:
    db.execute("INSERT INTO schema_migrations SELECT max(version)+1, 'private-fixture', 1 FROM schema_migrations")
PY
expect_fail database_invalid "${snapshot_args[@]}" "${auth_args[@]}" --volume "$tmp/ro:/data" "$image" serve
rm -f "$tmp/ro/moneyrows.db.lock" "$tmp/ro/moneyrows.db.maintenance" "$tmp/ro/moneyrows.db-wal" "$tmp/ro/moneyrows.db-shm"
chmod 0444 "$tmp/ro/moneyrows.db"
expect_fail storage_invalid "${run_args[@]}" "${auth_args[@]}" --volume "$tmp/ro:/data" "$image" serve
printf 'PASS: missing, existing, unconfigured, read-only mount and read-only file refusals fail closed\n'

rm -f "$tmp/data/moneyrows.db"{,-wal,-shm}
python3 - "$tmp/data/moneyrows.db" "$ROOT/internal/database/migrations/0001_schema_migrations.sql" <<'PY'
import hashlib
import sqlite3
import sys
from pathlib import Path

db = sqlite3.connect(sys.argv[1])
db.execute("PRAGMA journal_mode=WAL")
script = Path(sys.argv[2]).read_bytes()
db.executescript(script.decode())
db.execute("INSERT INTO schema_migrations VALUES (1, ?, 1)", (hashlib.sha256(script).hexdigest(),))
db.commit()
db.close()
PY
chmod 0666 "$tmp/data/moneyrows.db"

container_id="$(docker run -d \
  "${run_args[@]}" \
  "${auth_args[@]}" \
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
docker logs "$container_id" > "$tmp/server-logs.txt" 2>&1
grep -qF '"msg":"migrations applied"' "$tmp/server-logs.txt" || fail 'startup skipped pending migrations'
grep -qF "\"version\":\"$version\"" "$tmp/server-logs.txt" || fail "stamped version $version missing from logs"

code="$(curl --silent --noproxy '*' -o "$tmp/metrics.txt" -w '%{http_code}' "http://127.0.0.1:$probes_port/metrics")"
[[ "$code" == 200 ]] || fail "/metrics on probes listener returned $code"
for family in moneyrows_http_requests_total moneyrows_sqlite_operations_total go_sql_open_connections process_cpu_seconds_total; do
  grep -q "$family" "$tmp/metrics.txt" || fail "metrics family $family missing"
done
code="$(curl --silent --noproxy '*' -o /dev/null -w '%{http_code}' "$base/metrics")"
[[ "$code" == 404 ]] || fail "/metrics on main listener returned $code"
grep -qF "moneyrows_build_info{version=\"$version\"}" "$tmp/metrics.txt" || fail "stamped version $version missing from metrics"
printf 'PASS: metrics are served only on the private probes listener with stamped version\n'

expect_fail database_locked "${run_args[@]}" "${auth_args[@]}" --volume "$tmp/data:/data" "$image" serve
printf 'PASS: competing replica fails sanitized on the held lock\n'

docker exec "$container_id" /moneyrows backup live /tmp/live
docker exec "$container_id" /moneyrows validate /tmp/live
cp -r "$tmp/ro/stopped" "$tmp/copy"
validate=("${snapshot_args[@]}" --tmpfs /tmp --volume "$tmp/copy:/copy:ro" "$image" validate /copy)
docker run --rm "${validate[@]}"
for fault in integrity foreign_key history incompatible totals; do
  printf 'Checking rejection: %s\n' "$fault"
  python3 - "$tmp/copy" "$fault" <<'PY'
import hashlib, json, pathlib, shutil, sqlite3, sys

directory, fault = pathlib.Path(sys.argv[1]), sys.argv[2]
db, metadata = directory / "snapshot.db", directory / "metadata.json"
original = directory.parent / "ro" / "stopped"
shutil.copyfile(original / db.name, db)
manifest = json.loads((original / metadata.name).read_text())
conn = sqlite3.connect(db)
if fault == "integrity":
    conn.executescript("PRAGMA ignore_check_constraints=ON; INSERT INTO categories VALUES ('bad','expense','private-fixture','x',1,1,NULL)")
    manifest["counts"]["categories"] = 1
elif fault == "foreign_key":
    conn.executescript("PRAGMA foreign_keys=OFF; INSERT INTO transactions VALUES (printf('%036d',1),'expense',1,'EUR','2026-01-01',printf('%036d',2),printf('%036d',3),'',1,1,1,1)")
    manifest["counts"]["trash"] = 1
elif fault == "history":
    conn.executescript("UPDATE schema_migrations SET checksum='private-fixture'")
elif fault == "incompatible":
    conn.executescript("ALTER TABLE browser_sessions DROP COLUMN csrf_token")
else:
    manifest["totals_cents"]["expense"] = 123456
conn.close()
manifest["cutoff_and_database_sha256"] = hashlib.sha256(manifest["cutoff"].encode() + db.read_bytes()).hexdigest()
metadata.write_text(json.dumps(manifest, separators=(",", ":")))
PY
  expect_fail snapshot_invalid "${validate[@]}"
done
printf 'PASS: live and stopped backups and standalone validation on a read-only mount\n'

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

code="$(curl --silent --show-error --noproxy '*' -o "$tmp/session.json" -w '%{http_code}' "$base/api/v1/session")"
[[ "$code" == 401 ]] && grep -q '"code":"unauthorized"' "$tmp/session.json" || fail 'anonymous session is not a 401 problem detail'
code="$(curl --silent --show-error --noproxy '*' -o /dev/null -D "$tmp/login.headers" -w '%{http_code}' "$base/auth/login?return_to=/")"
[[ "$code" == 302 ]] && grep -qi '^location: /sign-in-failed?return_to=%2F' "$tmp/login.headers" || fail 'sign-in did not fail safely to manual retry'
printf 'PASS: session API denies anonymous requests and sign-in fails safely to manual retry\n'
code="$(curl --silent --show-error --noproxy '*' -o /dev/null -w '%{http_code}' "$base/entry")"
[[ "$code" == 200 ]] || fail "/entry returned $code"
curl --silent --show-error --fail --noproxy '*' -I "$base/" -o "$tmp/headers.txt" || fail 'HEAD request failed'
grep -qi 'content-security-policy' "$tmp/headers.txt" || fail 'security headers missing'
printf 'PASS: session and sign-in routes, SPA fallback, and security headers\n'

[[ "$(docker inspect --format '{{.Config.User}}' "$container_id")" == 65532:65532 &&
   "$(docker inspect --format '{{.HostConfig.ReadonlyRootfs}}' "$container_id")" == true ]] ||
  fail 'container is not non-root with a read-only rootfs'
docker export "$container_id" > "$tmp/rootfs.tar"
tar -xOf "$tmp/rootfs.tar" moneyrows > "$tmp/moneyrows"
file "$tmp/moneyrows" | grep -q 'statically linked' || fail 'production executable is not static'
tar -tf "$tmp/rootfs.tar" > "$tmp/rootfs-files.txt"
grep -Eq '(^|/)etc/ssl/certs/ca-certificates.crt$' "$tmp/rootfs-files.txt" || fail 'CA certificates missing from rootfs'
grep -Eq '(^|/)usr/share/zoneinfo/UTC$' "$tmp/rootfs-files.txt" || fail 'UTC timezone data missing from rootfs'
if grep -Eq '(^|/)(sh|bash|go|gcc|git|air|node|pnpm|sqlc|oapi-codegen)$|scripts/mock-oidc|cmd/import|web/node_modules|fixtures' "$tmp/rootfs-files.txt"; then
  fail 'development or excluded files are present in the production rootfs'
fi
printf 'PASS: non-root read-only rootfs contains CA/timezone data and no development tools\n'

docker stop --time 40 "$container_id" >/dev/null
exit_zero 'graceful shutdown did not exit zero'
docker start "$container_id" >/dev/null
port="$(loopback_port 8080 restarted)"
curl --silent --show-error --fail --noproxy '*' --retry 10 --retry-all-errors --retry-delay 1 --max-time 3 \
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

archive="${3:-$tmp/image.tar}"
docker save --output "$archive" "$image"
mode=review
if [[ -n "${2:-}" ]]; then mode=release; fi
bash "$ROOT/scripts/scan-image.sh" "$archive" "$mode"
