#!/usr/bin/env bash
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/test-helpers.sh"

write_sqlc() {
  local dir="$1" out="$2"
  shift 2
  {
    printf 'version: "2"\nsql:\n  - engine: sqlite\n    schema: schema.sql\n    queries: queries/\n    gen:\n      go:\n        package: db\n'
    if [[ "$out" != - ]]; then
      printf '        out: %s\n' "$out"
    fi
    if (( $# )); then
      printf '%s\n' "$@"
    fi
  } > "$dir/sqlc.yaml"
}

make_fixture() {
  local dir="$1"
  mkdir -p "$dir/scripts" "$dir/api" "$dir/web/src" "$dir/web/scripts" "$dir/internal" "$dir/queries"
  cp "$TEST_ROOT/scripts/"{generate.sh,check-generated.sh,generated-paths.conf} "$dir/scripts/"
  cp "$TEST_ROOT/redocly.yaml" "$dir/redocly.yaml"
  cp "$TEST_ROOT/web/package.json" "$dir/web/package.json"
  cp "$TEST_ROOT/web/scripts/validate-generator-configs.mjs" "$dir/web/scripts/"
  ln -s "$TEST_ROOT/web/node_modules" "$dir/web/node_modules"
  cat > "$dir/api/openapi.yaml" <<'EOF'
openapi: 3.1.0
info: {title: Synthetic Fixture API, version: 0.0.0}
servers:
  - url: https://fixture.invalid
security: []
paths:
  /widgets:
    get:
      operationId: listWidgets
      summary: List widgets
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema: {type: array, items: {$ref: "#/components/schemas/Widget"}}
components:
  schemas:
    Widget:
      type: object
      required: [id, name]
      properties:
        id: {type: string, format: uuid}
        name: {type: string}
EOF
  printf 'package: generated\noutput: internal/httpapi/generated/types.gen.go\ngenerate:\n  - types\n' > "$dir/api/oapi-codegen.yaml"
  write_sqlc "$dir" internal/db
  printf 'CREATE TABLE widgets (\n  id TEXT PRIMARY KEY,\n  name TEXT NOT NULL\n) STRICT;\n' > "$dir/schema.sql"
  printf -- '-- name: ListWidgets :many\nSELECT id, name FROM widgets ORDER BY name;\n' > "$dir/queries/widgets.sql"
  printf 'module fixture.invalid/moneyrows-generation\n\ngo 1.27.0\n' > "$dir/go.mod"
}

make_sentinel() {
  SENTINEL="$TEST_TMP/sentinel-$1"
  mkdir -p "$SENTINEL"
  printf 'precious\n' > "$SENTINEL/important.txt"
  SENTINEL_BEFORE="$(snapshot "$SENTINEL")"
}

sentinel_intact() {
  [[ -f "$SENTINEL/important.txt" && "$SENTINEL_BEFORE" == "$(snapshot "$SENTINEL")" ]]
}

expect_sentinel() {
  local label="$1" pattern="$2"
  if [[ "$test_status" -ne 0 ]] && sentinel_intact && grep -qiE "$pattern" "$test_output"; then
    pass "$label"
  else
    fail "$label"
  fi
}

snapshot() { (cd "$1" && find . -type f -exec sha256sum {} + | sort); }

copy_variant() {
  VARIANT="$TEST_TMP/$1"
  cp -r "${2:-$generated}" "$VARIANT"
}

sentinel_variant() {
  copy_variant "$1" "${2:-$generated}"
  make_sentinel "$1"
}

pristine="$TEST_TMP/pristine"
make_fixture "$pristine"

generated="$TEST_TMP/generated"
cp -r "$pristine" "$generated"
run_in "$generated" bash scripts/generate.sh
if [[ "$test_status" -eq 0 && \
      -f "$generated/internal/httpapi/generated/types.gen.go" && \
      -f "$generated/internal/db/db.go" && \
      -f "$generated/internal/db/models.go" && \
      -f "$generated/internal/db/widgets.sql.go" && \
      -f "$generated/web/src/api/generated/types.ts" ]] && \
   grep -q Widget "$generated/web/src/api/generated/types.ts"; then
  pass 'generate produces Go, sqlc and TypeScript outputs from synthetic contracts'
else
  fail 'generate produces Go, sqlc and TypeScript outputs from synthetic contracts'
fi

before="$(snapshot "$generated")"
run_in "$generated" bash scripts/check-generated.sh
expect 'check-generated passes on a freshly generated fixture' ok
if [[ "$before" == "$(snapshot "$generated")" ]]; then
  pass 'check-generated leaves every tracked source byte-identical'
else
  fail 'check-generated leaves every tracked source byte-identical'
fi

copy_variant drift-changed
sed -i 's/required: \[id, name\]/required: [id]/' "$VARIANT/api/openapi.yaml"
run_in "$VARIANT" bash scripts/check-generated.sh
expect 'check-generated detects changed generated sources' fail 'changed.*types\.gen\.go'

copy_variant drift-missing
printf 'package db\n' > "$VARIANT/internal/db/handwritten.go"
run_in "$VARIANT" bash scripts/check-generated.sh
expect 'check-generated detects missing generated sources' fail 'missing.*handwritten\.go'

copy_variant drift-new
printf -- '-- name: CountWidgets :one\nSELECT count(*) FROM widgets;\n' > "$VARIANT/queries/extra.sql"
run_in "$VARIANT" bash scripts/check-generated.sh
expect 'check-generated detects new generated sources' fail 'new.*extra\.sql\.go'

copy_variant drift-invalid-openapi
sed -i -e '/^servers:$/d' -e '/url: https:\/\/fixture\.invalid/d' "$VARIANT/api/openapi.yaml"
run_in "$VARIANT" bash scripts/check-generated.sh
expect 'check-generated fails on an invalid OpenAPI contract' fail 'validat|lint'

copy_variant drift-invalid-sql
printf -- '\n-- name: BadWidgetQuery :one\nSELECT nope FROM widgets;\n' >> "$VARIANT/queries/widgets.sql"
run_in "$VARIANT" bash scripts/check-generated.sh
expect 'check-generated fails on invalid SQL' fail

sentinel_variant drift-symlinked-dir
rm -rf "$VARIANT/internal/db"
ln -s "$SENTINEL" "$VARIANT/internal/db"
run_in "$VARIANT" bash scripts/check-generated.sh
expect_sentinel 'check-generated aborts on source-tree symlinks and never deletes through a symlinked generated directory' 'symlink'

copy_variant drift-symlink-file
printf 'precious\n' > "$TEST_TMP/sentinel-file.txt"
ln -s "$TEST_TMP/sentinel-file.txt" "$VARIANT/internal/db/evil-link.go"
run_in "$VARIANT" bash scripts/check-generated.sh
if [[ "$test_status" -ne 0 && -f "$TEST_TMP/sentinel-file.txt" ]] && ! grep -q sentinel-file "$test_output"; then
  pass 'check-generated collection never follows symlinks outside the tree'
else
  fail 'check-generated collection never follows symlinks outside the tree'
fi

sentinel_variant pattern-dotdot
printf '../../..%s\n' "$SENTINEL" > "$VARIANT/scripts/generated-paths.conf"
run_in "$VARIANT" bash scripts/check-generated.sh
expect_sentinel 'check-generated refuses ".." patterns and preserves the sentinel' 'unsafe pattern'

sentinel_variant pattern-absolute
printf '%s\n' "$SENTINEL" > "$VARIANT/scripts/generated-paths.conf"
run_in "$VARIANT" bash scripts/check-generated.sh
expect_sentinel 'check-generated refuses absolute path patterns and preserves the sentinel' 'unsafe pattern'

d="$TEST_TMP/no-contracts"
mkdir -p "$d/scripts" "$d/internal/httpapi/generated"
cp "$TEST_ROOT/scripts/"{generate.sh,check-generated.sh,generated-paths.conf} "$d/scripts/"
run_in "$d" bash scripts/generate.sh
expect 'generate reports missing contract inputs explicitly' ok 'note'
run_in "$d" bash scripts/check-generated.sh
expect 'check-generated passes when no contract inputs exist yet' ok
printf 'package generated\n' > "$d/internal/httpapi/generated/handwritten.go"
run_in "$d" bash scripts/check-generated.sh
expect 'check-generated flags hand-added files under generated paths' fail 'missing'

copy_variant reject-missing-oapi-config "$pristine"
rm "$VARIANT/api/oapi-codegen.yaml"
run_in "$VARIANT" bash scripts/generate.sh
expect 'generate fails when the OpenAPI generator config is missing' fail

i=0
while IFS='|' read -r out pattern label; do
  i=$((i + 1))
  copy_variant "reject-path-$i" "$pristine"
  write_sqlc "$VARIANT" "$out"
  run_in "$VARIANT" bash scripts/generate.sh
  if [[ "$test_status" -ne 0 && ! -e "$VARIANT/$out" ]] && grep -qiE "$pattern" "$test_output"; then
    pass "generate rejects $label"
  else
    fail "generate rejects $label"
  fi
done <<'EOF'
internal/store|declared generated path|generator outputs outside declared generated paths
internal/.example/db|ignored by the Go toolchain|dot-prefixed output components ignored by Go
internal/_example/db|ignored by the Go toolchain|underscore-prefixed output components ignored by Go
internal/my db|whitespace|whitespace in output paths
internal/testdata/db|testdata or vendor|testdata output components skipped by Go package patterns
internal/vendor/db|testdata or vendor|vendor output components skipped by Go package patterns
EOF

copy_variant reject-missing-gen-out "$pristine"
write_sqlc "$VARIANT" -
run_in "$VARIANT" bash scripts/generate.sh
expect 'generate rejects a missing sqlc gen.go.out output' fail 'gen.go.out is missing'

copy_variant reject-unsupported-mode "$pristine"
write_sqlc "$VARIANT" internal/db '      json:' '        out: internal/db'
run_in "$VARIANT" bash scripts/generate.sh
expect 'generate rejects unsupported sqlc output modes' fail 'only the go output'

copy_variant reject-output-overrides "$pristine"
write_sqlc "$VARIANT" internal/db '        output_models_path: internal/db/models' '        output_files_suffix: _gen'
run_in "$VARIANT" bash scripts/generate.sh
expect 'generate rejects sqlc output_* file overrides' fail 'output_'

copy_variant reject-entry-codegen "$pristine"
printf 'version: "2"\nsql:\n  - engine: sqlite\n    schema: schema.sql\n    queries: queries/\n    codegen:\n      out: internal/db\n      go:\n        package: db\n' > "$VARIANT/sqlc.yaml"
run_in "$VARIANT" bash scripts/generate.sh
expect 'generate rejects entry.codegen in sqlc.yaml' fail 'codegen'

sentinel_variant reject-absolute-sqlc "$pristine"
write_sqlc "$VARIANT" "$SENTINEL"
run_in "$VARIANT" bash scripts/generate.sh
expect_sentinel 'generate rejects absolute output paths in sqlc.yaml' 'absolute'

sentinel_variant reject-dotdot-sqlc "$pristine"
write_sqlc "$VARIANT" "../${SENTINEL##*/}"
run_in "$VARIANT" bash scripts/generate.sh
expect_sentinel 'generate rejects ".." output paths in sqlc.yaml' '\.\.'

sentinel_variant reject-absolute-oapi "$pristine"
printf 'package: generated\noutput: %s/types.gen.go\ngenerate:\n  - types\n' "$SENTINEL" > "$VARIANT/api/oapi-codegen.yaml"
run_in "$VARIANT" bash scripts/generate.sh
expect_sentinel 'generate rejects absolute output paths in oapi-codegen.yaml' 'absolute'

sentinel_variant reject-inline-yaml "$pristine"
printf 'version: "2"\nsql:\n  - engine: sqlite\n    schema: schema.sql\n    queries: queries/\n    gen: {go: {package: db, out: %s}}\n' "$SENTINEL" > "$VARIANT/sqlc.yaml"
run_in "$VARIANT" bash scripts/check-generated.sh
expect_sentinel 'check-generated rejects inline YAML output paths before generation' 'absolute'

sentinel_variant reject-symlinked-output "$pristine"
mkdir -p "$VARIANT/internal/example"
write_sqlc "$VARIANT" internal/example/db
ln -s "$SENTINEL" "$VARIANT/internal/example/db"
run_in "$VARIANT" bash scripts/generate.sh
expect_sentinel 'generate refuses symlinked output directories before any generator runs' 'symlink'

copy_variant reject-dangling-symlink "$pristine"
mkdir -p "$VARIANT/internal/example"
write_sqlc "$VARIANT" internal/example/db
ln -s "$TEST_TMP/nonexistent-target" "$VARIANT/internal/example/db"
run_in "$VARIANT" bash scripts/generate.sh
expect 'generate refuses dangling symlinks on generation paths' fail 'symlink'

sentinel_variant reject-symlinked-web-src "$pristine"
rm -rf "$VARIANT/web/src"
ln -s "$SENTINEL" "$VARIANT/web/src"
run_in "$VARIANT" bash scripts/generate.sh
expect_sentinel 'generate refuses a symlinked web/src before any generator runs' 'symlink'

copy_variant goos-excluded "$pristine"
printf 'package: generated\noutput: internal/httpapi/generated/types_windows.go\ngenerate:\n  - types\n' > "$VARIANT/api/oapi-codegen.yaml"
run_in "$VARIANT" bash scripts/generate.sh
if [[ "$test_status" -ne 0 || ! -f "$VARIANT/internal/httpapi/generated/types_windows.go" ]]; then
  fail 'check-generated fails on a regenerated Go source excluded from the build'
else
  run_in "$VARIANT" bash scripts/check-generated.sh
  if [[ "$test_status" -ne 0 ]] && grep -qiE 'not compiled.*types_windows\.go' "$test_output" && ! grep -qiE 'changed generated|missing generated|new generated' "$test_output"; then
    pass 'check-generated fails on a regenerated Go source excluded from the build'
  else
    fail 'check-generated fails on a regenerated Go source excluded from the build'
  fi
fi

finish generation
