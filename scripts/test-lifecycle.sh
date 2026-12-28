#!/usr/bin/env bash
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/test-helpers.sh"

inner_env=(MONEYROWS_IN_CONTAINER=1 WORKTREE_ROOT=/host/checkout WORKTREE_ID=abc123def456
  COMPOSE_PROJECT_NAME=moneyrows-abc123def456 APP_HOST=moneyrows-abc123def456.localhost
  OIDC_HOST=moneyrows-abc123def456-oidc.localhost DEV_UID=1000 DEV_GID=1000
  PNPM_STORE_VOLUME=moneyrows-pnpm-store PNPM_STORE_DIR=/pnpm/store/1000)

make_checkout() {
  mkdir -p "$1/scripts"
  cp "$TEST_ROOT/Makefile" "$TEST_ROOT/compose.yaml" "$1/"
  cp "$TEST_ROOT/scripts/worktree-env.sh" "$TEST_ROOT/scripts/inner.mk" "$1/scripts/"
}

d="$TEST_TMP/env"
mkdir -p "$d/scripts"
cp "$TEST_ROOT/scripts/worktree-env.sh" "$d/scripts/"
printf 'FOREIGN_SETTING=keep-me\n' > "$d/.env"
cp "$d/.env" "$d/expected"
run_in "$d" bash -c 'bash scripts/worktree-env.sh --write-env; [[ $? -ne 0 ]] && cmp -s .env expected'
expect 'foreign .env is refused and preserved' ok

inner="$TEST_TMP/inner"
mkdir -p "$inner/scripts" "$inner/bin" "$inner/web"
cp "$TEST_ROOT/Makefile" "$TEST_ROOT/compose.yaml" "$inner/"
cp "$TEST_ROOT/scripts/worktree-env.sh" "$TEST_ROOT/scripts/inner.mk" \
  "$TEST_ROOT/scripts/setup-go-modules.sh" "$inner/scripts/"
cp "$TEST_ROOT/go.mod" "$TEST_ROOT/go.sum" "$inner/"
cat > "$inner/bin/fake" <<'EOF'
#!/usr/bin/env bash
name="$(basename "$0")"
log="FAKE_${name^^}_LOG"
printf '%s %s\n' "$name" "$*" >> "${!log}"
[[ "$name" != docker ]] || exit 97
EOF
for tool in docker pnpm go; do cp "$inner/bin/fake" "$inner/bin/$tool"; : > "$inner/$tool.log"; done
chmod +x "$inner/bin/"*
export FAKE_DOCKER_LOG="$inner/docker.log" FAKE_PNPM_LOG="$inner/pnpm.log" FAKE_GO_LOG="$inner/go.log"
run_in "$inner" env PATH="$inner/bin:$PATH" "${inner_env[@]}" bash -eo pipefail -c '
    make test-web
    for pair in setup:init reset:reset; do
      out="$(make -n "${pair%%:*}")"
      grep -q "dev-database ${pair##*:}" <<<"$out"
      if grep -qE "pnpm build|generate" <<<"$out"; then exit 1; fi
    done
    gen="$(make -n generate)"
    grep -q "generate\.sh" <<<"$gen"
    if grep -qE "go (run|build|test)|dev-database" <<<"$gen"; then exit 1; fi'
if [[ "$test_status" -eq 0 ]] && grep -q typecheck "$inner/pnpm.log" && ! grep -q dev-database "$inner/go.log" && \
   [[ ! -s "$inner/docker.log" && ! -e "$inner/.env" && ! -e "$inner/.run/identity.mk" ]]; then
  pass 'inner make test-web avoids Docker and host identity state'
else
  fail 'inner make test-web avoids Docker and host identity state'
fi

run_in "$inner" make -n test generate check reset
if [[ "$test_status" -eq 0 ]] && ! grep -qF 'make --no-print-directory setup' "$test_output"; then
  pass 'host quality targets avoid the inner setup that opens the development database'
else
  fail 'host quality targets avoid the inner setup that opens the development database'
fi

tls="$TEST_TMP/tls"
mkdir -p "$tls/scripts" "$TEST_TMP/tmp"
cp "$TEST_ROOT/scripts/worktree-env.sh" "$TEST_ROOT/scripts/tls-cert.sh" "$tls/scripts/"
source "$tls/scripts/worktree-env.sh"
run_in "$tls" env TMPDIR="$TEST_TMP/tmp" bash scripts/tls-cert.sh "$APP_HOST" "$OIDC_HOST" "$tls/.run/tls"
if [[ "$test_status" -ne 0 ]]; then
  fail 'TLS fixture generation failed'
else
  certs="$tls/.run/tls/certs"
  if [[ ! -e "$tls/.run/tls/private/ca-key.pem" && -z "$(find "$TEST_TMP/tmp" -mindepth 1 -print -quit)" ]]; then
    pass 'CA signing key is ephemeral and absent from the checkout'
  else
    fail 'CA signing key is ephemeral and absent from the checkout'
  fi
  san="$(openssl x509 -in "$certs/app-cert.pem" -noout -text 2>/dev/null)"
  if [[ "$san" == *"DNS:$APP_HOST"* && "$san" != *'DNS:localhost'* && "$san" != *'IP Address:127.0.0.1'* ]] && \
     openssl verify -CAfile "$certs/ca.pem" -verify_hostname "$APP_HOST" "$certs/app-cert.pem" >/dev/null 2>&1 && \
     ! openssl verify -CAfile "$certs/ca.pem" -verify_hostname wrong.localhost "$certs/app-cert.pem" >/dev/null 2>&1; then
    pass 'leaf SAN and openssl hostname verification are restricted to the intended name'
  else
    fail 'leaf SAN and openssl hostname verification are restricted to the intended name'
  fi
  before="$(sha256sum "$certs/app-cert.pem" "$certs/oidc-cert.pem")"
  run_in "$tls" env TMPDIR="$TEST_TMP/tmp" bash scripts/tls-cert.sh "$APP_HOST" "$OIDC_HOST" "$tls/.run/tls"
  if [[ "$test_status" -eq 0 && "$before" == "$(sha256sum "$certs/app-cert.pem" "$certs/oidc-cert.pem")" && ! -e "$tls/.run/tls/private/ca-key.pem" ]]; then
    pass 'valid certificates are reused without a retained CA key'
  else
    fail 'valid certificates are reused without a retained CA key'
  fi
fi

d="$TEST_TMP/clean"
mkdir -p "$d/scripts"
cp "$TEST_ROOT/scripts/clean.sh" "$d/scripts/"
cp "$TEST_ROOT/Makefile" "$TEST_ROOT/compose.yaml" "$d/"
mkdir -p "$d/bin" "$d/tmp" "$d/web/dist"
printf 'binary\n' > "$d/bin/moneyrows"
printf 'air output\n' > "$d/tmp/main"
printf 'vite output\n' > "$d/web/dist/index.html"
run_in "$d" env -u WORKTREE_ROOT -u INNER_ROOT bash -c 'bash scripts/clean.sh && [[ ! -e bin && ! -e tmp && ! -e web/dist ]]'
expect 'clean removes known outputs from verified root' ok

d="$TEST_TMP/clean-symlink"
mkdir -p "$d/scripts"
cp "$TEST_ROOT/scripts/clean.sh" "$d/scripts/"
cp "$TEST_ROOT/Makefile" "$TEST_ROOT/compose.yaml" "$d/"
mkdir -p "$TEST_TMP/foreign-dist"
printf 'foreign\n' > "$TEST_TMP/foreign-dist/important.txt"
ln -s "$TEST_TMP/foreign-dist" "$d/web"
run_in "$d" env -u WORKTREE_ROOT -u INNER_ROOT bash -c 'bash scripts/clean.sh; [[ $? -ne 0 && -f "$1" ]]' _ "$TEST_TMP/foreign-dist/important.txt"
expect 'clean refuses symlinked ancestor and preserves foreign target' ok

d="$TEST_TMP/clean-override"
mkdir -p "$d/scripts"
cp "$TEST_ROOT/scripts/clean.sh" "$d/scripts/"
cp "$TEST_ROOT/Makefile" "$TEST_ROOT/compose.yaml" "$d/"
run_in "$d" env WORKTREE_ROOT=/tmp/foreign bash scripts/clean.sh
expect 'clean refuses WORKTREE_ROOT environment override' fail 'REFUSING'

d="$TEST_TMP/storage"
mkdir -p "$d/scripts" "$d/bin"
cp "$TEST_ROOT/scripts/worktree-env.sh" "$TEST_ROOT/scripts/setup-storage.sh" "$d/scripts/"
cat > "$d/bin/docker" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
[[ "$1" == volume && "$2" == inspect ]] || exit 2
[[ "${@: -1}" == *_dev-data ]] || exit 1
[[ "$*" == *--format* ]] && printf 'foreign-project|foreign-id|/tmp/foreign\n'
exit 0
EOF
chmod +x "$d/bin/docker"
: > "$d/docker.log"
run_in "$d" env PATH="$d/bin:$PATH" FAKE_DOCKER_LOG="$d/docker.log" DOCKER_BIN=docker bash scripts/setup-storage.sh
if [[ "$test_status" -ne 0 ]] && grep -q 'REFUSING' "$test_output" && ! grep -qE '^(volume create|run )' "$d/docker.log"; then
  pass 'setup-storage refuses foreign volume with expected name before mutation'
else
  fail 'setup-storage refuses foreign volume with expected name before mutation'
fi

init="$TEST_TMP/init"
mkdir -p "$init/scripts"
cp "$TEST_ROOT/scripts/init-storage.sh" "$init/scripts/"

init_root() { mkdir -p "$1/data" "$1/go" "$1/app/web/node_modules" "$1/pnpm/store"; }
markers() {
  printf '%s\n' "$2" > "$1/data/.moneyrows-worktree"
  printf '%s\n' "$3" > "$1/data/.moneyrows-path"
}
init_env=(WORKTREE_ID=abc123def456 WORKTREE_ROOT=/tmp/this-checkout)

root="$init/mismatch"
init_root "$root"
markers "$root" foreign-worktree-id /tmp/foreign-checkout
printf 'precious\n' > "$root/data/important.db"
run_in "$root" env STORAGE_PREFIX="$root" "${init_env[@]}" DEV_UID=1000 DEV_GID=1000 bash "$init/scripts/init-storage.sh"
if [[ "$test_status" -ne 0 ]] && grep -q 'REFUSING' "$test_output" && \
   [[ "$(cat "$root/data/.moneyrows-worktree")" == foreign-worktree-id && -f "$root/data/important.db" ]]; then
  pass 'init-storage refuses mismatched worktree marker and preserves content'
else
  fail 'init-storage refuses mismatched worktree marker and preserves content'
fi

root="$init/symlink"
init_root "$root"
printf 'abc123def456\n' > "$init/symlink-target"
ln -s "$init/symlink-target" "$root/data/.moneyrows-worktree"
printf '/tmp/this-checkout\n' > "$root/data/.moneyrows-path"
run_in "$root" env STORAGE_PREFIX="$root" "${init_env[@]}" DEV_UID=1000 DEV_GID=1000 bash "$init/scripts/init-storage.sh"
expect 'init-storage refuses symlinked storage marker' fail 'REFUSING'

root="$init/repeat"
init_root "$root"
markers "$root" abc123def456 /tmp/this-checkout
run_in "$root" env STORAGE_PREFIX="$root" "${init_env[@]}" DEV_UID="$(id -u)" DEV_GID="$(id -g)" bash "$init/scripts/init-storage.sh"
if [[ "$test_status" -eq 0 && -d "$root/pnpm/store/$(id -u)" ]]; then
  pass 'init-storage repeat creates pnpm UID store and succeeds'
else
  fail 'init-storage repeat creates pnpm UID store and succeeds'
fi

root="$init/nonempty"
init_root "$root"
printf 'foreign\n' > "$root/data/foreign.db"
run_in "$root" env STORAGE_PREFIX="$root" "${init_env[@]}" DEV_UID="$(id -u)" DEV_GID="$(id -g)" bash "$init/scripts/init-storage.sh"
if [[ "$test_status" -ne 0 ]] && grep -q 'REFUSING' "$test_output" && \
   [[ -f "$root/data/foreign.db" && ! -e "$root/data/.moneyrows-worktree" ]]; then
  pass 'init-storage refuses non-empty data volume without markers'
else
  fail 'init-storage refuses non-empty data volume without markers'
fi

d="$TEST_TMP/symlink-run"
mkdir -p "$d/scripts" "$TEST_TMP/external-run"
cp "$TEST_ROOT/scripts/worktree-env.sh" "$d/scripts/"
ln -s "$TEST_TMP/external-run" "$d/.run"
run_in "$d" bash -c 'bash scripts/worktree-env.sh --write-make; [[ $? -ne 0 && ! -e "$1" ]]' _ "$TEST_TMP/external-run/identity.mk"
expect 'worktree-env refuses symlinked .run before writing identity.mk' ok

guard="$TEST_TMP/entry-guard"
make_checkout "$guard"
mkdir -p "$TEST_TMP/entry-sentinel"
printf 'precious\n' > "$TEST_TMP/entry-sentinel/important.db"
for target in web bin; do
  ln -s "$TEST_TMP/entry-sentinel" "$guard/$target"
  run_in "$guard" bash -c 'make help; [[ $? -ne 0 && -f "$1" ]]' _ "$TEST_TMP/entry-sentinel/important.db"
  expect "host Makefile refuses symlinked $target at parse time" ok 'symlinked build output'
  rm -f "$guard/$target"
done

iguard="$TEST_TMP/inner-guard"
make_checkout "$iguard"
ln -s "$TEST_TMP/entry-sentinel" "$iguard/tmp"
run_in "$iguard" env "${inner_env[@]}" bash -c 'make help; [[ $? -ne 0 && -f "$1" ]]' _ "$TEST_TMP/entry-sentinel/important.db"
expect 'inner Makefile refuses symlinked tmp at parse time' ok 'symlinked build output'
rm -f "$iguard/tmp"
run_in "$iguard" env "${inner_env[@]}" make check-ci
expect 'inner make refuses the host-only check-ci target' fail 'host lifecycle target'

finish lifecycle
