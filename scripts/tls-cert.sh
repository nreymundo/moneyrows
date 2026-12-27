#!/usr/bin/env bash
# Create a private per-checkout CA and leaf certificates for app and mock OIDC.
# The CA signing key exists only in a host temporary directory while signing.
# This never installs a CA or changes host/browser trust settings.

set -euo pipefail

# shellcheck source=scripts/worktree-env.sh
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/worktree-env.sh"

if [[ $# -ne 3 ]]; then
  printf 'usage: %s <app-host> <oidc-host> <checkout>/.run/tls\n' "$0" >&2
  exit 2
fi
app_host="$1"
oidc_host="$2"
out_dir="$3"
[[ "$app_host" == "$APP_HOST" && "$oidc_host" == "$OIDC_HOST" ]] || {
  printf 'REFUSING: certificate hostnames do not match this checkout\n' >&2
  exit 1
}
[[ "$out_dir" == "$WORKTREE_ROOT/.run/tls" ]] || {
  printf 'REFUSING: certificate output must be %s\n' "$WORKTREE_ROOT/.run/tls" >&2
  exit 1
}
[[ ! -L "$out_dir" ]] || {
  printf 'REFUSING: TLS output must not be a symlink\n' >&2
  exit 1
}

umask 077
certs="$out_dir/certs"
legacy_private="$out_dir/private"
mkdir -p "$certs"
[[ ! -L "$certs" ]] || {
  printf 'REFUSING: TLS certificate directory must not be a symlink\n' >&2
  exit 1
}

# The previous layout retained private/ca-key.pem inside the bind-mounted
# checkout. Accept only the known legacy files, and remove its CA key only when
# both the expected CA subject and public key prove that it is ours.
if [[ -e "$legacy_private" || -L "$legacy_private" ]]; then
  [[ -d "$legacy_private" && ! -L "$legacy_private" ]] || {
    printf 'REFUSING: legacy TLS private path is not a real directory\n' >&2
    exit 1
  }
  while IFS= read -r -d '' path; do
    relative="${path#"$legacy_private"/}"
    [[ ! -L "$path" ]] || {
      printf 'REFUSING: legacy TLS private path contains a symlink: %s\n' "$relative" >&2
      exit 1
    }
    case "$relative" in
      ca-key.pem|ca.srl|app.csr|oidc.csr|app.ext|oidc.ext|app-key.pem|oidc-key.pem) ;;
      *)
        printf 'REFUSING: unexpected legacy TLS private content: %s\n' "$relative" >&2
        exit 1
        ;;
    esac
  done < <(find "$legacy_private" -mindepth 1 -print0)

  if [[ -e "$legacy_private/ca-key.pem" ]]; then
    key_owned=0
    if [[ -f "$legacy_private/ca-key.pem" && -s "$certs/ca.pem" ]] && \
       openssl x509 -in "$certs/ca.pem" -noout -subject 2>/dev/null | \
         grep -F "Moneyrows development CA $WORKTREE_ID" >/dev/null 2>&1; then
      cert_public="$(openssl x509 -in "$certs/ca.pem" -pubkey -noout 2>/dev/null | \
        openssl pkey -pubin -outform DER 2>/dev/null | sha256sum | awk '{print $1}')" || true
      key_public="$(openssl pkey -in "$legacy_private/ca-key.pem" -pubout -outform DER 2>/dev/null | \
        sha256sum | awk '{print $1}')" || true
      if [[ -n "$cert_public" && "$cert_public" == "$key_public" ]]; then
        key_owned=1
      fi
    fi
    [[ "$key_owned" -eq 1 ]] || {
      printf 'REFUSING: legacy CA key cannot be verified as Moneyrows-owned; move it outside the checkout\n' >&2
      exit 1
    }
  fi
  rm -f -- "$legacy_private/ca-key.pem" "$legacy_private/ca.srl" \
    "$legacy_private/app.csr" "$legacy_private/oidc.csr" \
    "$legacy_private/app.ext" "$legacy_private/oidc.ext" \
    "$legacy_private/app-key.pem" "$legacy_private/oidc-key.pem"
  rmdir -- "$legacy_private" 2>/dev/null || true
fi

leaf_san_exact() {
  local cert="$1" host="$2" san
  san="$(openssl x509 -in "$cert" -noout -text 2>/dev/null | \
    awk '/Subject Alternative Name/{getline; gsub(/[[:space:]]/, ""); print; exit}')"
  [[ "$san" == "DNS:$host" ]]
}

certs_valid() {
  [[ -s "$certs/ca.pem" && -s "$certs/app-cert.pem" && -s "$certs/app-key.pem" && \
     -s "$certs/oidc-cert.pem" && -s "$certs/oidc-key.pem" ]] || return 1
  leaf_san_exact "$certs/app-cert.pem" "$app_host" || return 1
  leaf_san_exact "$certs/oidc-cert.pem" "$oidc_host" || return 1
  openssl x509 -in "$certs/ca.pem" -noout -checkend 0 >/dev/null 2>&1 || return 1
  openssl verify -CAfile "$certs/ca.pem" -verify_hostname "$app_host" \
    "$certs/app-cert.pem" >/dev/null 2>&1 || return 1
  openssl verify -CAfile "$certs/ca.pem" -verify_hostname "$oidc_host" \
    "$certs/oidc-cert.pem" >/dev/null 2>&1 || return 1
}

if certs_valid; then
  printf 'Reusing valid development certificates in %s\n' "$certs"
  printf 'Leaf certificates expire after 825 days; run make setup before expiry to rotate them.\n'
  exit 0
fi

# Keep the signing key outside the checkout for the entire generation operation.
tmp_base="${TMPDIR:-/tmp}"
mkdir -p "$tmp_base"
tmp_base="$(cd -- "$tmp_base" && pwd -P)"
case "$tmp_base" in
  "$WORKTREE_ROOT"|"$WORKTREE_ROOT"/*)
    printf 'REFUSING: TMPDIR must be outside the checkout so the CA key is never bind-mounted\n' >&2
    exit 1
    ;;
esac
tmp="$(mktemp -d "$tmp_base/moneyrows-tls.XXXXXX")"
trap 'rm -rf -- "$tmp"' EXIT

openssl req -x509 -newkey rsa:2048 -sha256 -nodes -days 3650 \
  -keyout "$tmp/ca-key.pem" \
  -out "$tmp/ca.pem" \
  -subj "/CN=Moneyrows development CA $WORKTREE_ID" \
  -addext 'basicConstraints=critical,CA:TRUE' \
  -addext 'keyUsage=critical,keyCertSign,cRLSign' \
  -addext 'subjectKeyIdentifier=hash' \
  2>/dev/null

make_leaf() {
  local name="$1"
  local host="$2"
  local csr="$tmp/$name.csr"
  local ext="$tmp/$name.ext"
  openssl req -new -newkey rsa:2048 -sha256 -nodes \
    -keyout "$tmp/$name-key.pem" \
    -out "$csr" \
    -subj "/CN=$host" \
    -addext "subjectAltName=DNS:$host" \
    2>/dev/null
  cat > "$ext" <<EOF
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:$host
EOF
  openssl x509 -req -sha256 -days 825 \
    -in "$csr" \
    -CA "$tmp/ca.pem" \
    -CAkey "$tmp/ca-key.pem" \
    -CAserial "$tmp/ca.srl" \
    -CAcreateserial \
    -extfile "$ext" \
    -out "$tmp/$name-cert.pem" \
    2>/dev/null
}

make_leaf app "$app_host"
make_leaf oidc "$oidc_host"

# Install only the public CA and the two leaf key/certificate pairs. The CA
# key, CSRs, extensions and serial file stay in tmp and are removed by the trap.
mv -f -- "$tmp/ca.pem" "$certs/ca.pem"
for name in app oidc; do
  mv -f -- "$tmp/$name-cert.pem" "$certs/$name-cert.pem"
  mv -f -- "$tmp/$name-key.pem" "$certs/$name-key.pem"
  chmod 0644 "$certs/$name-cert.pem"
  chmod 0600 "$certs/$name-key.pem"
done
chmod 0644 "$certs/ca.pem"

certs_valid
printf 'Generated development CA and certificates in %s\n' "$certs"
printf 'The CA signing key was discarded. Leaves expire after 825 days; run make setup before expiry to rotate them.\n'
printf 'No host trust settings were changed. Use --cacert %s for curl or import the CA manually in a browser.\n' "$certs/ca.pem"
