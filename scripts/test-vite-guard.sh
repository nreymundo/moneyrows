#!/usr/bin/env bash
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/test-helpers.sh"

web="$TEST_TMP/web"
sentinel="$TEST_TMP/sentinel"
mkdir -p "$web" "$sentinel"
printf 'precious data\n' > "$sentinel/important.db"
cp "$TEST_ROOT/web/vite.config.ts" "$web/"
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
ln -s "$TEST_ROOT/web/node_modules" "$web/node_modules"

ln -s "$sentinel" "$web/dist"
run_in "$web" env -u VITE_TLS_CERT -u VITE_TLS_KEY "$TEST_ROOT/web/node_modules/.bin/vite" build
if [[ "$test_status" -ne 0 ]] && grep -q 'symlink' "$test_output" && [[ -f "$sentinel/important.db" ]]; then
  pass 'vite build refuses symlinked dist and preserves the sentinel target'
else
  fail 'vite build refuses symlinked dist and preserves the sentinel target'
fi
rm -f "$web/dist"

ln -s "$TEST_TMP/nonexistent-target" "$web/dist"
run_in "$web" env -u VITE_TLS_CERT -u VITE_TLS_KEY "$TEST_ROOT/web/node_modules/.bin/vite" build
expect 'vite build refuses dangling symlinked dist' fail 'symlink'
rm -f "$web/dist"

run_in "$web" env -u VITE_TLS_CERT -u VITE_TLS_KEY "$TEST_ROOT/web/node_modules/.bin/vite" build
if [[ "$test_status" -eq 0 && -f "$web/dist/index.html" ]]; then
  pass 'vite build succeeds with a real dist directory'
else
  fail 'vite build succeeds with a real dist directory'
fi

finish 'vite guard'
