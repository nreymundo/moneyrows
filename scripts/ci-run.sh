#!/usr/bin/env bash
# Run inner Make targets in the pinned development image with the same injected
# identity Compose uses locally, but with synthetic CI values. The workflow uses
# this so CI executes the exact commands contributors run through `make` on the
# host. When CI_CACHE_DIR is set, persistent Go and pnpm caches from the runner
# are mounted into the container.
#
# Usage: ci-run.sh <image> <make-target>...

set -euo pipefail

image="${1:?usage: ci-run.sh <image> <make-target>...}"
shift

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"

store_dir=/tmp/pnpm-store
go_dir=/tmp/go
mounts=()
if [[ -n "${CI_CACHE_DIR:-}" ]]; then
  mkdir -p "$CI_CACHE_DIR/pnpm-store" "$CI_CACHE_DIR/go"
  store_dir=/pnpm/store
  go_dir=/go
  mounts+=(--volume "$CI_CACHE_DIR/pnpm-store:/pnpm/store")
  mounts+=(--volume "$CI_CACHE_DIR/go:/go")
fi

docker run --rm \
  --user "$(id -u):$(id -g)" \
  --volume "$root:/app" \
  "${mounts[@]}" \
  --env MONEYROWS_IN_CONTAINER=1 \
  --env WORKTREE_ROOT=/app \
  --env WORKTREE_ID=ci \
  --env COMPOSE_PROJECT_NAME=moneyrows-ci \
  --env APP_HOST=moneyrows-ci.localhost \
  --env OIDC_HOST=moneyrows-ci-oidc.localhost \
  --env DEV_UID="$(id -u)" \
  --env DEV_GID="$(id -g)" \
  --env PNPM_STORE_DIR="$store_dir" \
  --env HOME=/tmp/home \
  --env PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin \
  --env GOPATH="$go_dir" \
  --env GOMODCACHE="$go_dir/pkg/mod" \
  --env GOCACHE="$go_dir/build" \
  --env GOFLAGS=-mod=readonly \
  --env PNPM_HOME=/tmp/pnpm \
  --env COREPACK_HOME=/usr/local/share/corepack \
  --env COREPACK_ENABLE_DOWNLOAD_PROMPT=0 \
  "$image" make --no-print-directory "$@"
