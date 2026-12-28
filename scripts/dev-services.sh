#!/usr/bin/env bash
set -euo pipefail

cd /app
: "${WORKTREE_ID:?missing worktree identity}"
: "${WORKTREE_ROOT:?missing checkout path}"
: "${PNPM_STORE_DIR:?missing pnpm store}"

[[ -f /data/.moneyrows-worktree && -f /data/.moneyrows-path ]] || {
  echo 'error: development data is not initialized; run make setup' >&2
  exit 1
}
[[ "$(cat /data/.moneyrows-worktree)" == "$WORKTREE_ID" ]] || {
  echo 'error: development data belongs to a different worktree' >&2
  exit 1
}
[[ "$(cat /data/.moneyrows-path)" == "$WORKTREE_ROOT" ]] || {
  echo 'error: development data belongs to a different checkout path' >&2
  exit 1
}

for path in /app/web /app/web/dist /app/tmp /app/bin; do
  [[ ! -L "$path" ]] || {
    echo "error: refusing symlinked build output path: $path" >&2
    exit 1
  }
done

ports_file=/app/.run/ports.env
for ((attempt = 1; attempt <= 180; attempt++)); do [[ -s "$ports_file" ]] && break; sleep 0.5; done
[[ -s "$ports_file" ]] || { echo 'error: run make dev on the host to assign ports' >&2; exit 1; }
source /app/scripts/worktree-env.sh --ports-only "$ports_file"
: "${APP_PORT:?}" "${OIDC_PORT:?}"
export MONEYROWS_PUBLIC_URL="https://${APP_HOST}:${APP_PORT}" MONEYROWS_OIDC_ISSUER="https://${OIDC_HOST}:${OIDC_PORT}"
node -e 'const net = require("net");
net.createServer((c) => { const u = net.connect(9099, "mock-oidc");
u.on("error", () => c.destroy()); c.on("error", () => u.destroy()); c.pipe(u).pipe(c); }).listen(Number(process.argv[1]), "127.0.0.1");' "$OIDC_PORT" &

mkdir -p /app/bin /app/tmp /tmp/home /tmp/pnpm
cd /app/web
pnpm --store-dir "$PNPM_STORE_DIR" install --frozen-lockfile
pnpm build
cd /app
bash /app/scripts/setup-go-modules.sh

air -c /app/.air.toml &
air_pid=$!
pnpm --dir /app/web dev &
vite_pid=$!

shutdown() {
  local status=$?
  trap - EXIT INT TERM
  kill -TERM "$air_pid" "$vite_pid" 2>/dev/null || true
  wait "$air_pid" 2>/dev/null || true
  wait "$vite_pid" 2>/dev/null || true
  exit "$status"
}
trap 'shutdown' EXIT INT TERM

set +e
wait -n "$air_pid" "$vite_pid"
status=$?
set -e
printf 'development process exited (status %s); stopping the other process\n' "$status" >&2
exit "$status"
