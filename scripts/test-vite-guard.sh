#!/usr/bin/env bash
# Regression: the Vite build must refuse a symlinked dist (including a dangling
# one) before emptyOutDir can delete through it into a persistent volume. Runs
# inside the development image against the real Vite binary and the real
# web/vite.config.ts; all fixtures are disposable and local to this script.

set -euo pipefail

REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
fixture="$(mktemp -d /tmp/moneyrows-vite-guard.XXXXXX)"
trap 'rm -rf -- "$fixture"' EXIT
failures=0

pass() {
  printf 'PASS: %s\n' "$1"
}

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

web="$fixture/web"
sentinel="$fixture/sentinel"
mkdir -p "$web" "$sentinel"
printf 'precious data\n' > "$sentinel/important.db"
cp "$REPO_ROOT/web/vite.config.ts" "$web/"
cat > "$web/index.html" <<'EOF'
<!doctype html>
<html lang="en">
  <head>
    <meta charset="UTF-8" />
    <title>vite guard fixture</title>
  </head>
  <body></body>
</html>
EOF
# Resolve the config's vite and plugin-react imports through the real
# installed dependency tree.
ln -s "$REPO_ROOT/web/node_modules" "$web/node_modules"

run_vite_build() {
  # TLS material is irrelevant to the build guard; unset it so the fixture
  # does not depend on the /tls mount. Run the real installed Vite binary
  # from the fixture working directory.
  (cd "$web" && env -u VITE_TLS_CERT -u VITE_TLS_KEY \
    "$REPO_ROOT/web/node_modules/.bin/vite" build) 2>&1
}

# A symlinked dist pointing at a sentinel directory must be refused before
# Vite empties it, and the sentinel target must survive.
ln -s "$sentinel" "$web/dist"
set +e
output="$(run_vite_build)"
status=$?
set -e
if [[ "$status" -ne 0 && "$output" == *"symlink"* && -f "$sentinel/important.db" ]]; then
  pass 'vite build refuses symlinked dist and preserves the sentinel target'
else
  fail 'vite build did not refuse symlinked dist or sentinel was harmed'
  printf '%s\n' "$output" >&2
fi
rm -f "$web/dist"

# A dangling symlinked dist must also be refused (fail closed).
ln -s "$fixture/nonexistent-target" "$web/dist"
set +e
output="$(run_vite_build)"
status=$?
set -e
if [[ "$status" -ne 0 && "$output" == *"symlink"* ]]; then
  pass 'vite build refuses dangling symlinked dist'
else
  fail 'vite build accepted a dangling symlinked dist'
  printf '%s\n' "$output" >&2
fi
rm -f "$web/dist"

# A legitimate build without a symlinked dist must succeed.
set +e
output="$(run_vite_build)"
status=$?
set -e
if [[ "$status" -eq 0 && -f "$web/dist/index.html" ]]; then
  pass 'vite build succeeds with a real dist directory'
else
  fail 'vite build failed with a legitimate real directory'
  printf '%s\n' "$output" >&2
fi

if [[ "$failures" -ne 0 ]]; then
  printf '%s vite guard regression(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'All vite guard regressions passed.\n'
