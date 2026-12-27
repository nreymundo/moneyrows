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
chmod +x "$fixture/inner/bin/"*
: > "$fixture/inner/docker.log"
: > "$fixture/inner/pnpm.log"
: > "$fixture/inner/go.log"
set +e
(
  cd "$fixture/inner" && \
    PATH="$fixture/inner/bin:$PATH" \
    FAKE_DOCKER_LOG="$fixture/inner/docker.log" \
    FAKE_PNPM_LOG="$fixture/inner/pnpm.log" \
    FAKE_GO_LOG="$fixture/inner/go.log" \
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
   [[ ! -s "$fixture/inner/docker.log" ]] && \
   [[ ! -e "$fixture/inner/.env" && ! -e "$fixture/inner/.run/identity.mk" ]]; then
  pass 'inner make test-web avoids Docker and host identity state'
else
  fail 'inner make test-web crossed the host lifecycle boundary'
  cat "$fixture/inner/output" >&2
  printf '%s\n' '--- docker log ---' >&2
  cat "$fixture/inner/docker.log" >&2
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

if [[ "$failures" -ne 0 ]]; then
  printf '%s lifecycle regression(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'All focused lifecycle regressions passed.\n'
