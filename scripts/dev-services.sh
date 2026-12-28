#!/usr/bin/env bash
# Run inside the development container as the host UID/GID.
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

# Refuse symlinked build output paths before any build writes through them.
# Vite's emptyOutDir, Air's tmp directory and go build all follow symlinks.
for path in /app/web /app/web/dist /app/tmp /app/bin; do
  [[ ! -L "$path" ]] || {
    echo "error: refusing symlinked build output path: $path" >&2
    exit 1
  }
done

mkdir -p /app/bin /app/tmp /tmp/home /tmp/pnpm
cd /app/web
pnpm --store-dir "$PNPM_STORE_DIR" install --frozen-lockfile
# Air also runs this build before every Go rebuild, so embed never uses stale
# or missing frontend output.
pnpm build
cd /app
# Guarded download: an incomplete manifest fails instead of rewriting the
# tracked module files through the /app bind mount.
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
