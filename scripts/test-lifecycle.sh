#!/usr/bin/env bash
# Focused regressions for the host/inner Make boundary, generated env ownership,
# and development certificate handling. All fixtures are disposable.

set -euo pipefail

REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
fixture="$(mktemp -d /tmp/moneyrows-lifecycle.XXXXXX)"
trap 'rm -rf -- "$fixture"' EXIT
failures=0

pass() {
  printf 'PASS: %s\n' "$1"
}

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

# A setup operation must not replace an unrelated .env file.
mkdir -p "$fixture/env/scripts"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$fixture/env/scripts/"
printf 'FOREIGN_SETTING=keep-me\n' > "$fixture/env/.env"
cp "$fixture/env/.env" "$fixture/env/expected"
set +e
(cd "$fixture/env" && bash scripts/worktree-env.sh --write-env) >"$fixture/env/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && cmp -s "$fixture/env/.env" "$fixture/env/expected"; then
  pass 'foreign .env is refused and preserved'
else
  fail 'foreign .env was overwritten or accepted'
  cat "$fixture/env/output" >&2
fi

# Direct inner make commands must use the injected identity and never call Docker
# or regenerate host state. Fake tools keep this regression host-independent.
mkdir -p "$fixture/inner/scripts" "$fixture/inner/bin" "$fixture/inner/web"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/inner/"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$fixture/inner/scripts/"
cp "$REPO_ROOT/scripts/inner.mk" "$fixture/inner/scripts/"
cp "$REPO_ROOT/scripts/setup-go-modules.sh" "$REPO_ROOT/scripts/generate.sh" "$fixture/inner/scripts/"
cp "$REPO_ROOT/go.mod" "$REPO_ROOT/go.sum" "$fixture/inner/"
cat > "$fixture/inner/bin/docker" <<'EOF'
#!/usr/bin/env bash
printf 'docker %s\n' "$*" >> "$FAKE_DOCKER_LOG"
exit 97
EOF
cat > "$fixture/inner/bin/pnpm" <<'EOF'
#!/usr/bin/env bash
printf 'pnpm %s\n' "$*" >> "$FAKE_PNPM_LOG"
exit 0
EOF
cat > "$fixture/inner/bin/go" <<'EOF'
#!/usr/bin/env bash
printf 'go %s\n' "$*" >> "$FAKE_GO_LOG"
exit 0
EOF
cat > "$fixture/inner/bin/sqlc" <<'EOF'
#!/usr/bin/env bash
printf 'sqlc %s\n' "$*" >> "$FAKE_SQLC_LOG"
exit 0
EOF
chmod +x "$fixture/inner/bin/"*
: > "$fixture/inner/docker.log"
: > "$fixture/inner/pnpm.log"
: > "$fixture/inner/go.log"
: > "$fixture/inner/sqlc.log"
set +e
(
  cd "$fixture/inner" && \
    PATH="$fixture/inner/bin:$PATH" \
    FAKE_DOCKER_LOG="$fixture/inner/docker.log" \
    FAKE_PNPM_LOG="$fixture/inner/pnpm.log" \
    FAKE_GO_LOG="$fixture/inner/go.log" \
    FAKE_SQLC_LOG="$fixture/inner/sqlc.log" \
    MONEYROWS_IN_CONTAINER=1 \
    WORKTREE_ROOT=/host/checkout \
    WORKTREE_ID=abc123def456 \
    COMPOSE_PROJECT_NAME=moneyrows-abc123def456 \
    APP_HOST=moneyrows-abc123def456.localhost \
    OIDC_HOST=moneyrows-abc123def456-oidc.localhost \
    DEV_UID=1000 DEV_GID=1000 \
    PNPM_STORE_VOLUME=moneyrows-pnpm-store \
    PNPM_STORE_DIR=/pnpm/store/1000 \
    make test-web
) >"$fixture/inner/output" 2>&1
status=$?
set -e
if [[ "$status" -eq 0 ]] && \
   grep -q 'typecheck' "$fixture/inner/pnpm.log" && \
   ! grep -q 'dev-database' "$fixture/inner/go.log" && \
   [[ ! -s "$fixture/inner/docker.log" ]] && \
   [[ ! -e "$fixture/inner/.env" && ! -e "$fixture/inner/.run/identity.mk" ]]; then
  pass 'inner make test-web avoids Docker, host identity state and the development database'
else
  fail 'inner make test-web crossed the host lifecycle boundary or opened the development database'
  cat "$fixture/inner/output" >&2
  printf '%s\n' '--- docker log ---' >&2
  cat "$fixture/inner/docker.log" >&2
  printf '%s\n' '--- go log ---' >&2
  cat "$fixture/inner/go.log" >&2
fi

# TLS signing keys must not remain in the checkout bind mount. Leaves contain
# only their intended DNS name and are checked with openssl verify's hostname
# verification, including a negative hostname case.
mkdir -p "$fixture/tls/scripts" "$fixture/tmp"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$REPO_ROOT/scripts/tls-cert.sh" "$fixture/tls/scripts/"
identity="$(bash "$fixture/tls/scripts/worktree-env.sh" --make)"
app_host="$(printf '%s\n' "$identity" | awk -F' := ' '/^override APP_HOST :=/{print $2}')"
oidc_host="$(printf '%s\n' "$identity" | awk -F' := ' '/^override OIDC_HOST :=/{print $2}')"
set +e
(
  cd "$fixture/tls" && TMPDIR="$fixture/tmp" \
    bash scripts/tls-cert.sh "$app_host" "$oidc_host" "$fixture/tls/.run/tls"
) >"$fixture/tls/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]]; then
  fail 'TLS fixture generation failed'
  cat "$fixture/tls/output" >&2
else
  certs="$fixture/tls/.run/tls/certs"
  if [[ ! -e "$fixture/tls/.run/tls/private/ca-key.pem" ]] && \
     ! find "$fixture/tmp" -mindepth 1 -print -quit | grep -q .; then
    pass 'CA signing key is ephemeral and absent from the checkout'
  else
    fail 'CA signing key or temporary signing material remains accessible'
  fi
  san="$(openssl x509 -in "$certs/app-cert.pem" -noout -text 2>/dev/null)"
  if [[ "$san" == *"DNS:$app_host"* && "$san" != *'DNS:localhost'* && "$san" != *'IP Address:127.0.0.1'* ]] && \
     openssl verify -CAfile "$certs/ca.pem" -verify_hostname "$app_host" "$certs/app-cert.pem" >/dev/null 2>&1 && \
     ! openssl verify -CAfile "$certs/ca.pem" -verify_hostname 'wrong.localhost' "$certs/app-cert.pem" >/dev/null 2>&1; then
    pass 'leaf SAN and openssl hostname verification are restricted to the intended name'
  else
    fail 'leaf SAN or hostname verification is too broad or invalid'
  fi
  before="$(sha256sum "$certs/app-cert.pem" "$certs/oidc-cert.pem")"
  (cd "$fixture/tls" && TMPDIR="$fixture/tmp" \
    bash scripts/tls-cert.sh "$app_host" "$oidc_host" "$fixture/tls/.run/tls") >/dev/null 2>&1
  after="$(sha256sum "$certs/app-cert.pem" "$certs/oidc-cert.pem")"
  if [[ "$before" == "$after" && ! -e "$fixture/tls/.run/tls/private/ca-key.pem" ]]; then
    pass 'valid certificates are reused without a retained CA key'
  else
    fail 'valid certificates were not reused without a CA key'
  fi
fi

# clean.sh must refuse symlinked ancestor paths and environment overrides,
# and must remove only known outputs from a verified checkout root.
mkdir -p "$fixture/clean/scripts" "$fixture/clean/bin" "$fixture/clean/tmp" "$fixture/clean/web/dist"
cp "$REPO_ROOT/scripts/clean.sh" "$fixture/clean/scripts/"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/clean/"
printf 'binary\n' > "$fixture/clean/bin/moneyrows"
printf 'air output\n' > "$fixture/clean/tmp/main"
printf 'vite output\n' > "$fixture/clean/web/dist/index.html"

# Valid cleanup removes only the known outputs. Unset identity variables that
# the parent Make process may have exported.
set +e
(cd "$fixture/clean" && env -u WORKTREE_ROOT -u INNER_ROOT bash scripts/clean.sh) >"$fixture/clean/output" 2>&1
status=$?
set -e
if [[ "$status" -eq 0 && ! -e "$fixture/clean/bin" && ! -e "$fixture/clean/tmp" && ! -e "$fixture/clean/web/dist" ]]; then
  pass 'clean removes known outputs from verified root'
else
  fail 'clean did not remove known outputs correctly'
  cat "$fixture/clean/output" >&2
fi

# A symlinked web ancestor must be refused even though web/dist is not itself
# a symlink; the foreign target must be preserved.
mkdir -p "$fixture/clean2/scripts" "$fixture/foreign-dist"
cp "$REPO_ROOT/scripts/clean.sh" "$fixture/clean2/scripts/"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/clean2/"
printf 'foreign\n' > "$fixture/foreign-dist/important.txt"
ln -s "$fixture/foreign-dist" "$fixture/clean2/web"
set +e
(cd "$fixture/clean2" && env -u WORKTREE_ROOT -u INNER_ROOT bash scripts/clean.sh) >"$fixture/clean2/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 && -f "$fixture/foreign-dist/important.txt" ]]; then
  pass 'clean refuses symlinked ancestor and preserves foreign target'
else
  fail 'clean followed a symlinked ancestor or destroyed foreign content'
  cat "$fixture/clean2/output" >&2
fi

# Environment overrides of the cleanup root must be refused.
mkdir -p "$fixture/clean3/scripts"
cp "$REPO_ROOT/scripts/clean.sh" "$fixture/clean3/scripts/"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/clean3/"
set +e
(cd "$fixture/clean3" && WORKTREE_ROOT=/tmp/foreign bash scripts/clean.sh) >"$fixture/clean3/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'REFUSING' "$fixture/clean3/output"; then
  pass 'clean refuses WORKTREE_ROOT environment override'
else
  fail 'clean accepted a WORKTREE_ROOT override'
  cat "$fixture/clean3/output" >&2
fi

# setup-storage.sh must refuse a foreign volume that has an expected name
# but wrong ownership labels, before any mutation.
mkdir -p "$fixture/storage/scripts" "$fixture/storage/bin"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$REPO_ROOT/scripts/setup-storage.sh" "$fixture/storage/scripts/"
cat > "$fixture/storage/bin/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
cmd="${1:-}"
shift || true
case "$cmd" in
  volume)
    subcommand="${1:-}"
    shift || true
    case "$subcommand" in
      inspect)
        # Last argument is the volume name.
        name="${@: -1}"
        if [[ "${FAKE_VOLUME_SCENARIO:-}" == "foreign" && "$name" == *"_dev-data" ]]; then
          # Foreign volume with an expected name: wrong labels.
          if [[ "$*" == *"--format"* ]]; then
            printf 'foreign-project|foreign-id|/tmp/foreign\n'
          fi
          exit 0
        fi
        if [[ "${FAKE_VOLUME_SCENARIO:-}" == "foreign" && "$name" == "moneyrows-pnpm-store" ]]; then
          if [[ "$*" == *"--format"* ]]; then
            printf 'not-pnpm-store\n'
          fi
          exit 0
        fi
        exit 1 # volume does not exist
        ;;
      create)
        exit 0
        ;;
      *)
        exit 2
        ;;
    esac
    ;;
  run)
    printf 'unexpected docker run in preflight-only scenario\n' >&2
    exit 2
    ;;
  *)
    exit 2
    ;;
esac
EOF
chmod +x "$fixture/storage/bin/docker"
: > "$fixture/storage/docker.log"

# Foreign private volume with expected name must be refused before any mutation.
set +e
(cd "$fixture/storage" && \
  PATH="$fixture/storage/bin:$PATH" \
  FAKE_DOCKER_LOG="$fixture/storage/docker.log" \
  FAKE_VOLUME_SCENARIO=foreign \
  DOCKER_BIN=docker \
  bash scripts/setup-storage.sh) >"$fixture/storage/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'REFUSING' "$fixture/storage/output" && \
   ! grep -qE '^(volume create|run )' "$fixture/storage/docker.log"; then
  pass 'setup-storage refuses foreign volume with expected name before mutation'
else
  fail 'setup-storage did not refuse a foreign volume safely'
  cat "$fixture/storage/output" >&2
  cat "$fixture/storage/docker.log" >&2
fi

# init-storage.sh must refuse mismatched /data markers and preserve content.
# STORAGE_PREFIX redirects the absolute container paths to a temp fixture.
mkdir -p "$fixture/init/scripts"
cp "$REPO_ROOT/scripts/init-storage.sh" "$fixture/init/scripts/"

# Mismatched worktree ID marker: refuse and preserve existing content.
mkdir -p "$fixture/init/root-mismatch/data" "$fixture/init/root-mismatch/go" \
  "$fixture/init/root-mismatch/app/web/node_modules" "$fixture/init/root-mismatch/pnpm/store"
printf 'foreign-worktree-id\n' > "$fixture/init/root-mismatch/data/.moneyrows-worktree"
printf '/tmp/foreign-checkout\n' > "$fixture/init/root-mismatch/data/.moneyrows-path"
printf 'precious\n' > "$fixture/init/root-mismatch/data/important.db"
set +e
(
  STORAGE_PREFIX="$fixture/init/root-mismatch" \
  WORKTREE_ID=abc123def456 \
  WORKTREE_ROOT=/tmp/this-checkout \
  DEV_UID=1000 DEV_GID=1000 \
  bash "$fixture/init/scripts/init-storage.sh"
) >"$fixture/init/mismatch-output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'REFUSING' "$fixture/init/mismatch-output" && \
   [[ "$(cat "$fixture/init/root-mismatch/data/.moneyrows-worktree")" == 'foreign-worktree-id' ]] && \
   [[ -f "$fixture/init/root-mismatch/data/important.db" ]]; then
  pass 'init-storage refuses mismatched worktree marker and preserves content'
else
  fail 'init-storage did not refuse mismatched markers safely'
  cat "$fixture/init/mismatch-output" >&2
fi

# Symlinked marker must be refused.
mkdir -p "$fixture/init/root-symlink/data" "$fixture/init/root-symlink/go" \
  "$fixture/init/root-symlink/app/web/node_modules" "$fixture/init/root-symlink/pnpm/store"
printf 'abc123def456\n' > "$fixture/init/symlink-target"
ln -s "$fixture/init/symlink-target" "$fixture/init/root-symlink/data/.moneyrows-worktree"
printf '/tmp/this-checkout\n' > "$fixture/init/root-symlink/data/.moneyrows-path"
set +e
(
  STORAGE_PREFIX="$fixture/init/root-symlink" \
  WORKTREE_ID=abc123def456 \
  WORKTREE_ROOT=/tmp/this-checkout \
  DEV_UID=1000 DEV_GID=1000 \
  bash "$fixture/init/scripts/init-storage.sh"
) >"$fixture/init/symlink-output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'REFUSING' "$fixture/init/symlink-output"; then
  pass 'init-storage refuses symlinked storage marker'
else
  fail 'init-storage accepted a symlinked marker'
  cat "$fixture/init/symlink-output" >&2
fi

# Matching markers on repeat: succeed, create the pnpm UID store, and not
# swallow chown errors. The fixture runs as the current user so chown to
# DEV_UID=current UID succeeds.
mkdir -p "$fixture/init/root-repeat/data" "$fixture/init/root-repeat/go" \
  "$fixture/init/root-repeat/app/web/node_modules" "$fixture/init/root-repeat/pnpm/store"
printf 'abc123def456\n' > "$fixture/init/root-repeat/data/.moneyrows-worktree"
printf '/tmp/this-checkout\n' > "$fixture/init/root-repeat/data/.moneyrows-path"
set +e
(
  STORAGE_PREFIX="$fixture/init/root-repeat" \
  WORKTREE_ID=abc123def456 \
  WORKTREE_ROOT=/tmp/this-checkout \
  DEV_UID="$(id -u)" DEV_GID="$(id -g)" \
  bash "$fixture/init/scripts/init-storage.sh"
) >"$fixture/init/repeat-output" 2>&1
status=$?
set -e
if [[ "$status" -eq 0 && -d "$fixture/init/root-repeat/pnpm/store/$(id -u)" ]]; then
  pass 'init-storage repeat creates pnpm UID store and succeeds'
else
  fail 'init-storage repeat failed or did not create pnpm UID store'
  cat "$fixture/init/repeat-output" >&2
fi

# Non-empty data directory without markers must be refused.
mkdir -p "$fixture/init/root-nonempty/data" "$fixture/init/root-nonempty/go" \
  "$fixture/init/root-nonempty/app/web/node_modules" "$fixture/init/root-nonempty/pnpm/store"
printf 'foreign\n' > "$fixture/init/root-nonempty/data/foreign.db"
set +e
(
  STORAGE_PREFIX="$fixture/init/root-nonempty" \
  WORKTREE_ID=abc123def456 \
  WORKTREE_ROOT=/tmp/this-checkout \
  DEV_UID="$(id -u)" DEV_GID="$(id -g)" \
  bash "$fixture/init/scripts/init-storage.sh"
) >"$fixture/init/nonempty-output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'REFUSING' "$fixture/init/nonempty-output" && \
   [[ -f "$fixture/init/root-nonempty/data/foreign.db" ]] && \
   [[ ! -e "$fixture/init/root-nonempty/data/.moneyrows-worktree" ]]; then
  pass 'init-storage refuses non-empty data volume without markers'
else
  fail 'init-storage initialized a non-empty data volume'
  cat "$fixture/init/nonempty-output" >&2
fi

# A symlinked .run directory must be refused by worktree-env.sh writes.
mkdir -p "$fixture/symlink/scripts" "$fixture/external-run"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$fixture/symlink/scripts/"
ln -s "$fixture/external-run" "$fixture/symlink/.run"
set +e
(cd "$fixture/symlink" && bash scripts/worktree-env.sh --write-make) >"$fixture/symlink/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 && ! -e "$fixture/external-run/identity.mk" ]]; then
  pass 'worktree-env refuses symlinked .run before writing identity.mk'
else
  fail 'worktree-env wrote through a symlinked .run'
  cat "$fixture/symlink/output" >&2
fi

# The host Makefile and inner.mk must refuse symlinked build output ancestors
# (web, tmp, bin) at parse time, before any recipe can write through them.
mkdir -p "$fixture/entry-guard/scripts" "$fixture/entry-sentinel"
printf 'precious\n' > "$fixture/entry-sentinel/important.db"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/entry-guard/"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$REPO_ROOT/scripts/inner.mk" \
  "$fixture/entry-guard/scripts/"

# Host Makefile: symlinked web ancestor must be refused before any recipe.
ln -s "$fixture/entry-sentinel" "$fixture/entry-guard/web"
set +e
(cd "$fixture/entry-guard" && make help) >"$fixture/entry-guard/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'symlinked build output' "$fixture/entry-guard/output" && [[ -f "$fixture/entry-sentinel/important.db" ]]; then
  pass 'host Makefile refuses symlinked web ancestor at parse time'
else
  fail 'host Makefile did not refuse symlinked web ancestor'
  cat "$fixture/entry-guard/output" >&2
fi
rm -f "$fixture/entry-guard/web"

# Host Makefile: symlinked bin must also be refused.
ln -s "$fixture/entry-sentinel" "$fixture/entry-guard/bin"
set +e
(cd "$fixture/entry-guard" && make help) >"$fixture/entry-guard/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'symlinked build output' "$fixture/entry-guard/output" && [[ -f "$fixture/entry-sentinel/important.db" ]]; then
  pass 'host Makefile refuses symlinked bin at parse time'
else
  fail 'host Makefile did not refuse symlinked bin'
  cat "$fixture/entry-guard/output" >&2
fi
rm -f "$fixture/entry-guard/bin"

# Inner Makefile: symlinked tmp must be refused at parse time.
mkdir -p "$fixture/inner-guard/scripts"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/inner-guard/"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$REPO_ROOT/scripts/inner.mk" \
  "$fixture/inner-guard/scripts/"
ln -s "$fixture/entry-sentinel" "$fixture/inner-guard/tmp"
set +e
(
  cd "$fixture/inner-guard" && \
    MONEYROWS_IN_CONTAINER=1 \
    WORKTREE_ROOT=/host/checkout \
    WORKTREE_ID=abc123def456 \
    COMPOSE_PROJECT_NAME=moneyrows-abc123def456 \
    APP_HOST=moneyrows-abc123def456.localhost \
    OIDC_HOST=moneyrows-abc123def456-oidc.localhost \
    DEV_UID=1000 DEV_GID=1000 \
    PNPM_STORE_VOLUME=moneyrows-pnpm-store \
    PNPM_STORE_DIR=/pnpm/store/1000 \
    make help
) >"$fixture/inner-guard/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'symlinked build output' "$fixture/inner-guard/output" && [[ -f "$fixture/entry-sentinel/important.db" ]]; then
  pass 'inner Makefile refuses symlinked tmp at parse time'
else
  fail 'inner Makefile did not refuse symlinked tmp'
  cat "$fixture/inner-guard/output" >&2
fi

# Direct inner setup and reset use the dev database helper without building
# frontend assets or regenerating sources first.
: > "$fixture/inner/go.log"
: > "$fixture/inner/pnpm.log"
set +e
(
  cd "$fixture/inner" && \
    PATH="$fixture/inner/bin:$PATH" \
    FAKE_DOCKER_LOG="$fixture/inner/docker.log" \
    FAKE_PNPM_LOG="$fixture/inner/pnpm.log" \
    FAKE_GO_LOG="$fixture/inner/go.log" \
    FAKE_SQLC_LOG="$fixture/inner/sqlc.log" \
    MONEYROWS_IN_CONTAINER=1 \
    WORKTREE_ROOT=/host/checkout \
    WORKTREE_ID=abc123def456 \
    COMPOSE_PROJECT_NAME=moneyrows-abc123def456 \
    APP_HOST=moneyrows-abc123def456.localhost \
    OIDC_HOST=moneyrows-abc123def456-oidc.localhost \
    DEV_UID=1000 DEV_GID=1000 \
    PNPM_STORE_VOLUME=moneyrows-pnpm-store \
    PNPM_STORE_DIR=/pnpm/store/1000 \
    make setup
) >"$fixture/inner/setup-output" 2>&1
status=$?
set -e
if [[ "$status" -eq 0 ]] && \
   grep -q 'run ./scripts/dev-database init' "$fixture/inner/go.log" && \
   ! grep -q 'build' "$fixture/inner/pnpm.log" && \
   ! grep -q 'sqlc generate' "$fixture/inner/go.log"; then
  pass 'inner setup initializes storage without web build or generation'
else
  fail 'inner setup did not initialize through the dev helper independently'
  cat "$fixture/inner/setup-output" >&2
  cat "$fixture/inner/go.log" >&2
fi

: > "$fixture/inner/go.log"
: > "$fixture/inner/pnpm.log"
set +e
(
  cd "$fixture/inner" && \
    PATH="$fixture/inner/bin:$PATH" \
    FAKE_DOCKER_LOG="$fixture/inner/docker.log" \
    FAKE_PNPM_LOG="$fixture/inner/pnpm.log" \
    FAKE_GO_LOG="$fixture/inner/go.log" \
    FAKE_SQLC_LOG="$fixture/inner/sqlc.log" \
    MONEYROWS_IN_CONTAINER=1 \
    WORKTREE_ROOT=/host/checkout \
    WORKTREE_ID=abc123def456 \
    COMPOSE_PROJECT_NAME=moneyrows-abc123def456 \
    APP_HOST=moneyrows-abc123def456.localhost \
    OIDC_HOST=moneyrows-abc123def456-oidc.localhost \
    DEV_UID=1000 DEV_GID=1000 \
    PNPM_STORE_VOLUME=moneyrows-pnpm-store \
    PNPM_STORE_DIR=/pnpm/store/1000 \
    make reset
) >"$fixture/inner/reset-output" 2>&1
status=$?
set -e
if [[ "$status" -eq 0 ]] && \
   grep -q 'run ./scripts/dev-database reset' "$fixture/inner/go.log" && \
   ! grep -q 'build' "$fixture/inner/pnpm.log"; then
  pass 'inner reset uses the locked dev helper without a web build'
else
  fail 'inner reset did not use the dev helper independently'
  cat "$fixture/inner/reset-output" >&2
  cat "$fixture/inner/go.log" >&2
fi

# Inner generation must open no database and compile no Go: it reads the
# schema and queries directly through scripts/generate.sh, so it also
# regenerates missing generated output. The fixture has no sqlc.yaml, so
# generate.sh skips SQL generation; the assertion is that no database is
# opened and no Go is compiled.
: > "$fixture/inner/go.log"
: > "$fixture/inner/pnpm.log"
: > "$fixture/inner/sqlc.log"
set +e
(
  cd "$fixture/inner" && \
    PATH="$fixture/inner/bin:$PATH" \
    FAKE_DOCKER_LOG="$fixture/inner/docker.log" \
    FAKE_PNPM_LOG="$fixture/inner/pnpm.log" \
    FAKE_GO_LOG="$fixture/inner/go.log" \
    FAKE_SQLC_LOG="$fixture/inner/sqlc.log" \
    MONEYROWS_IN_CONTAINER=1 \
    WORKTREE_ROOT=/host/checkout \
    WORKTREE_ID=abc123def456 \
    COMPOSE_PROJECT_NAME=moneyrows-abc123def456 \
    APP_HOST=moneyrows-abc123def456.localhost \
    OIDC_HOST=moneyrows-abc123def456-oidc.localhost \
    DEV_UID=1000 DEV_GID=1000 \
    PNPM_STORE_VOLUME=moneyrows-pnpm-store \
    PNPM_STORE_DIR=/pnpm/store/1000 \
    make generate
) >"$fixture/inner/generate-output" 2>&1
status=$?
set -e
if [[ "$status" -eq 0 ]] && \
   [[ ! -s "$fixture/inner/go.log" ]] && \
   [[ ! -s "$fixture/inner/pnpm.log" ]] && \
   ! grep -q 'dev-database' "$fixture/inner/go.log"; then
  pass 'inner generate opens no storage and compiles no Go'
else
  fail 'inner generate opened the development database or compiled Go'
  cat "$fixture/inner/generate-output" >&2
  cat "$fixture/inner/go.log" >&2
  cat "$fixture/inner/sqlc.log" >&2
fi

# Host quality, generation and reset targets must prepare host state and
# dependencies without invoking the inner setup that opens the development
# database, so they keep working while dev services hold the storage lock.
# Dry runs print the host recipes without executing them.
mkdir -p "$fixture/host/scripts"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/host/"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$REPO_ROOT/scripts/inner.mk" \
  "$REPO_ROOT/scripts/setup-storage.sh" "$REPO_ROOT/scripts/tls-cert.sh" \
  "$REPO_ROOT/scripts/init-storage.sh" "$fixture/host/scripts/"

host_dry_run() {
  (cd "$fixture/host" && make -n "$1") 2>&1
}

check_host_target() {
  local goal="$1" want="$2" not_want="$3" label="$4"
  local output status
  set +e
  output="$(host_dry_run "$goal")"
  status=$?
  set -e
  if [[ "$status" -eq 0 ]] && grep -q "$want" <<< "$output" && ! grep -q "$not_want" <<< "$output"; then
    pass "$label"
  else
    fail "$label"
    printf '%s\n' "$output" >&2
  fi
}

INNER_SETUP_INVOCATION='make --no-print-directory setup'
check_host_target setup 'make --no-print-directory setup' 'NEVER_MATCH' \
  'host setup invokes the inner setup that initializes missing storage'
check_host_target test 'make --no-print-directory test' "$INNER_SETUP_INVOCATION" \
  'host test prepares dependencies without invoking inner setup'
check_host_target generate 'make --no-print-directory generate' "$INNER_SETUP_INVOCATION" \
  'host generate prepares dependencies without invoking inner setup'
check_host_target check 'make --no-print-directory check' "$INNER_SETUP_INVOCATION" \
  'host check prepares dependencies without invoking inner setup'
check_host_target reset 'make --no-print-directory reset' "$INNER_SETUP_INVOCATION" \
  'host reset does not require the inner setup that migrates the existing database'

# Inner make must refuse the host-only check-ci target explicitly rather than
# looking for a Docker socket inside the development image.
mkdir -p "$fixture/inner-host-only/scripts"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/inner-host-only/"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$REPO_ROOT/scripts/inner.mk" \
  "$fixture/inner-host-only/scripts/"
set +e
(
  cd "$fixture/inner-host-only" && \
    MONEYROWS_IN_CONTAINER=1 \
    WORKTREE_ROOT=/host/checkout \
    WORKTREE_ID=abc123def456 \
    COMPOSE_PROJECT_NAME=moneyrows-abc123def456 \
    APP_HOST=moneyrows-abc123def456.localhost \
    OIDC_HOST=moneyrows-abc123def456-oidc.localhost \
    DEV_UID=1000 DEV_GID=1000 \
    PNPM_STORE_VOLUME=moneyrows-pnpm-store \
    PNPM_STORE_DIR=/pnpm/store/1000 \
    make check-ci
) >"$fixture/inner-host-only/output" 2>&1
status=$?
set -e
if [[ "$status" -ne 0 ]] && grep -q 'host lifecycle target' "$fixture/inner-host-only/output"; then
  pass 'inner make refuses the host-only check-ci target'
else
  fail 'inner make did not refuse the host-only check-ci target'
  cat "$fixture/inner-host-only/output" >&2
fi

if [[ "$failures" -ne 0 ]]; then
  printf '%s lifecycle regression(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'All focused lifecycle regressions passed.\n'
