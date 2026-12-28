#!/usr/bin/env bash
# Regressions for explicit generation, non-mutating contract validation and
# generation drift detection. Runs inside the development image against the
# real pinned generators (oapi-codegen, sqlc, openapi-typescript, Redocly).
# Every fixture is a disposable synthetic project; no product schemas exist
# yet, so all contracts here are synthetic fixtures, never application data.

set -euo pipefail

REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
fixture="$(mktemp -d /tmp/moneyrows-generation.XXXXXX)"
trap 'rm -rf -- "$fixture"' EXIT
failures=0

pass() {
  printf 'PASS: %s\n' "$1"
}

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

# Build a disposable synthetic project with OpenAPI and SQL contract inputs.
# The widget contract is fixture data only and models no application concept.
make_fixture() {
  local dir="$1"
  mkdir -p "$dir/scripts" "$dir/api" "$dir/web/src" "$dir/web/scripts" "$dir/internal" "$dir/queries"
  cp "$REPO_ROOT/scripts/generate.sh" "$REPO_ROOT/scripts/check-generated.sh" \
    "$REPO_ROOT/scripts/generated-paths.conf" "$dir/scripts/"
  cp "$REPO_ROOT/redocly.yaml" "$dir/redocly.yaml"
  cp "$REPO_ROOT/web/package.json" "$dir/web/package.json"
  cp "$REPO_ROOT/web/scripts/validate-generator-configs.mjs" "$dir/web/scripts/"
  ln -s "$REPO_ROOT/web/node_modules" "$dir/web/node_modules"

  cat > "$dir/api/openapi.yaml" <<'EOF'
openapi: 3.1.0
info:
  title: Synthetic Fixture API
  version: 0.0.0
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
              schema:
                type: array
                items:
                  $ref: "#/components/schemas/Widget"
        "400":
          description: Bad request
components:
  schemas:
    Widget:
      type: object
      required: [id, name]
      properties:
        id:
          type: string
          format: uuid
        name:
          type: string
EOF
  cat > "$dir/api/oapi-codegen.yaml" <<'EOF'
package: generated
output: internal/httpapi/generated/types.gen.go
generate:
  - types
EOF
  cat > "$dir/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: internal/db
EOF
  cat > "$dir/schema.sql" <<'EOF'
CREATE TABLE widgets (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL
) STRICT;
EOF
  cat > "$dir/queries/widgets.sql" <<'EOF'
-- name: ListWidgets :many
SELECT id, name FROM widgets ORDER BY name;
EOF
  # A tiny module so the Go toolchain can list which generated sources it
  # actually compiles (scripts/check-generated.sh verifies that every
  # regenerated Go source participates in a package build).
  cat > "$dir/go.mod" <<'EOF'
module fixture.invalid/moneyrows-generation

go 1.27.0
EOF
}

run_script() {
  local dir="$1" script="$2"
  set +e
  (cd "$dir" && bash "scripts/$script") >"$fixture/output" 2>&1
  status=$?
  set -e
}

# 1. Explicit generation produces every declared output from synthetic inputs.
make_fixture "$fixture/f1"
run_script "$fixture/f1" generate.sh
if [[ "$status" -eq 0 && -f "$fixture/f1/internal/httpapi/generated/types.gen.go" && \
      -f "$fixture/f1/internal/db/db.go" && -f "$fixture/f1/internal/db/models.go" && \
      -f "$fixture/f1/internal/db/widgets.sql.go" && \
      -f "$fixture/f1/web/src/api/generated/types.ts" ]] && \
   grep -q 'Widget' "$fixture/f1/web/src/api/generated/types.ts"; then
  pass 'generate produces Go, sqlc and TypeScript outputs from synthetic contracts'
else
  fail 'generate did not produce the declared outputs'
  cat "$fixture/output" >&2
fi

# 2. Drift check passes on a freshly generated fixture.
run_script "$fixture/f1" check-generated.sh
if [[ "$status" -eq 0 ]]; then
  pass 'check-generated passes on a freshly generated fixture'
else
  fail 'check-generated failed on a clean fixture'
  cat "$fixture/output" >&2
fi

# 3. Drift check detects changed generated sources without regenerating.
make_fixture "$fixture/f3"
run_script "$fixture/f3" generate.sh
python3 - <<PY
path = "$fixture/f3/api/openapi.yaml"
s = open(path).read()
s = s.replace("""        name:
          type: string
""", """        name:
          type: string
        color:
          type: string
""")
open(path, "w").write(s)
PY
run_script "$fixture/f3" check-generated.sh
if [[ "$status" -ne 0 ]] && grep -qi 'changed' "$fixture/output" && \
   grep -q 'types.gen.go' "$fixture/output"; then
  pass 'check-generated detects changed generated sources'
else
  fail 'check-generated did not detect changed generated sources'
  cat "$fixture/output" >&2
fi

# 4. Drift check detects committed generated sources the generators no longer
# produce (a hand-added file under a generated path while generators run).
make_fixture "$fixture/f4"
run_script "$fixture/f4" generate.sh
printf 'package db\n' > "$fixture/f4/internal/db/handwritten.go"
run_script "$fixture/f4" check-generated.sh
if [[ "$status" -ne 0 ]] && grep -qi 'missing' "$fixture/output" && \
   grep -q 'handwritten.go' "$fixture/output"; then
  pass 'check-generated detects missing generated sources'
else
  fail 'check-generated did not detect a missing generated source'
  cat "$fixture/output" >&2
fi

# 5. Drift check detects new generated sources not yet committed.
make_fixture "$fixture/f5"
run_script "$fixture/f5" generate.sh
cat > "$fixture/f5/queries/extra.sql" <<'EOF'
-- name: CountWidgets :one
SELECT count(*) FROM widgets;
EOF
run_script "$fixture/f5" check-generated.sh
if [[ "$status" -ne 0 ]] && grep -qi 'new' "$fixture/output" && \
   grep -q 'extra.sql.go' "$fixture/output"; then
  pass 'check-generated detects new generated sources'
else
  fail 'check-generated did not detect a new generated source'
  cat "$fixture/output" >&2
fi

# 6. Drift check never modifies tracked sources or adds files to the checkout.
make_fixture "$fixture/f6"
run_script "$fixture/f6" generate.sh
before="$(cd "$fixture/f6" && find . -type f -exec sha256sum {} + | sort)"
run_script "$fixture/f6" check-generated.sh
status_check=$status
after="$(cd "$fixture/f6" && find . -type f -exec sha256sum {} + | sort)"
if [[ "$status_check" -eq 0 && "$before" == "$after" ]]; then
  pass 'check-generated leaves every tracked source byte-identical'
else
  fail 'check-generated modified tracked sources'
  diff <(printf '%s\n' "$before") <(printf '%s\n' "$after") >&2 || true
fi

# 7. Contract validation fails on an invalid OpenAPI document that the
# generators would still parse (removed servers violate the recommended rules).
make_fixture "$fixture/f7"
run_script "$fixture/f7" generate.sh
python3 - <<PY
path = "$fixture/f7/api/openapi.yaml"
s = open(path).read()
s = s.replace("""servers:
  - url: https://fixture.invalid
""", "")
open(path, "w").write(s)
PY
run_script "$fixture/f7" check-generated.sh
if [[ "$status" -ne 0 ]] && grep -qiE 'validat|lint' "$fixture/output"; then
  pass 'check-generated fails on an invalid OpenAPI contract'
else
  fail 'check-generated accepted an invalid OpenAPI contract'
  cat "$fixture/output" >&2
fi

# 8. SQL validation fails on a query that references a missing column.
make_fixture "$fixture/f8"
run_script "$fixture/f8" generate.sh
cat >> "$fixture/f8/queries/widgets.sql" <<'EOF'

-- name: BadWidgetQuery :one
SELECT nope FROM widgets;
EOF
run_script "$fixture/f8" check-generated.sh
if [[ "$status" -ne 0 ]]; then
  pass 'check-generated fails on invalid SQL'
else
  fail 'check-generated accepted invalid SQL'
  cat "$fixture/output" >&2
fi

# 9. A project without contract inputs is handled explicitly, and a
# hand-added file under a generated path is still drift (not a dummy pass).
mkdir -p "$fixture/f9/scripts" "$fixture/f9/internal/httpapi/generated"
cp "$REPO_ROOT/scripts/generate.sh" "$REPO_ROOT/scripts/check-generated.sh" \
  "$REPO_ROOT/scripts/generated-paths.conf" "$fixture/f9/scripts/"
run_script "$fixture/f9" generate.sh
if [[ "$status" -eq 0 ]] && grep -qi 'note' "$fixture/output"; then
  pass 'generate reports missing contract inputs explicitly'
else
  fail 'generate did not handle missing contract inputs explicitly'
  cat "$fixture/output" >&2
fi
run_script "$fixture/f9" check-generated.sh
if [[ "$status" -eq 0 ]]; then
  pass 'check-generated passes when no contract inputs exist yet'
else
  fail 'check-generated failed without contract inputs'
  cat "$fixture/output" >&2
fi
printf 'package generated\n' > "$fixture/f9/internal/httpapi/generated/handwritten.go"
run_script "$fixture/f9" check-generated.sh
if [[ "$status" -ne 0 ]] && grep -qi 'missing' "$fixture/output"; then
  pass 'check-generated flags hand-added files under generated paths'
else
  fail 'check-generated accepted a hand-added file under a generated path'
  cat "$fixture/output" >&2
fi

# 10. Generation fails loudly when a contract input lacks its generator config.
make_fixture "$fixture/f10"
rm "$fixture/f10/api/oapi-codegen.yaml"
run_script "$fixture/f10" generate.sh
if [[ "$status" -ne 0 ]]; then
  pass 'generate fails when the OpenAPI generator config is missing'
else
  fail 'generate accepted a contract without its generator config'
  cat "$fixture/output" >&2
fi

# 11. Safety: a generated-paths.conf pattern containing ".." is refused and
# cannot delete a sentinel outside the disposable copy.
make_fixture "$fixture/f11"
run_script "$fixture/f11" generate.sh
sentinel_dir="$fixture/sentinel-11"
mkdir -p "$sentinel_dir"
printf 'precious\n' > "$sentinel_dir/important.txt"
printf '../..%s\n' "$sentinel_dir" > "$fixture/f11/scripts/generated-paths.conf"
run_script "$fixture/f11" check-generated.sh
if [[ "$status" -ne 0 && -f "$sentinel_dir/important.txt" ]] && \
   grep -qi 'unsafe pattern' "$fixture/output"; then
  pass 'check-generated refuses ".." patterns and preserves the sentinel'
else
  fail 'check-generated did not refuse a ".." pattern or harmed the sentinel'
  cat "$fixture/output" >&2
fi

# 12. Safety: an absolute path pattern is refused and cannot delete a
# sentinel outside the disposable copy.
make_fixture "$fixture/f12"
run_script "$fixture/f12" generate.sh
sentinel_dir="$fixture/sentinel-12"
mkdir -p "$sentinel_dir"
printf 'precious\n' > "$sentinel_dir/important.txt"
printf '%s\n' "$sentinel_dir" > "$fixture/f12/scripts/generated-paths.conf"
run_script "$fixture/f12" check-generated.sh
if [[ "$status" -ne 0 && -f "$sentinel_dir/important.txt" ]] && \
   grep -qi 'unsafe pattern' "$fixture/output"; then
  pass 'check-generated refuses absolute path patterns and preserves the sentinel'
else
  fail 'check-generated did not refuse an absolute path pattern or harmed the sentinel'
  cat "$fixture/output" >&2
fi

# 13. Safety: a symlinked directory inside the checkout that a generated
# path pattern matches must not cause deletion outside the disposable copy.
# The symlink target (the sentinel) must survive.
make_fixture "$fixture/f13"
run_script "$fixture/f13" generate.sh
sentinel_dir="$fixture/sentinel-13"
mkdir -p "$sentinel_dir"
printf 'precious\n' > "$sentinel_dir/important.txt"
# Replace a generated directory in the fixture with a symlink to the sentinel.
rm -rf "$fixture/f13/internal/db"
ln -s "$sentinel_dir" "$fixture/f13/internal/db"
run_script "$fixture/f13" check-generated.sh
if [[ -f "$sentinel_dir/important.txt" ]]; then
  pass 'check-generated never deletes through a symlinked generated directory'
else
  fail 'check-generated deleted through a symlinked generated directory'
  cat "$fixture/output" >&2
fi

# 14. Safety: file collection never follows symlinks. A symlink inside a
# generated directory pointing outside the tree must not be collected as a
# generated file (find -P), so it cannot cause false drift or read outside.
make_fixture "$fixture/f14"
run_script "$fixture/f14" generate.sh
sentinel_file="$fixture/sentinel-14.txt"
printf 'precious\n' > "$sentinel_file"
# Plant a symlink inside a generated directory pointing at the sentinel.
ln -s "$sentinel_file" "$fixture/f14/internal/db/evil-link.go"
run_script "$fixture/f14" check-generated.sh
# The symlink is not a regular file, so find -P -type f skips it. The drift
# check may still fail (the symlink is an unexpected entry), but it must not
# report the sentinel's content as a generated file, and the sentinel must
# survive.
if [[ -f "$sentinel_file" ]] && ! grep -q 'sentinel-14' "$fixture/output"; then
  pass 'check-generated collection never follows symlinks outside the tree'
else
  fail 'check-generated collection followed a symlink outside the tree'
  cat "$fixture/output" >&2
fi

# 15. Safety: a symlink anywhere in the copied source tree (outside installed
# dependencies) aborts the check BEFORE any generator runs, so a generator
# cannot write through the link into an external directory. The external
# sentinel directory must remain byte-identical with no added files.
make_fixture "$fixture/f15"
run_script "$fixture/f15" generate.sh
sentinel_dir="$fixture/sentinel-15"
mkdir -p "$sentinel_dir"
printf 'precious\n' > "$sentinel_dir/important.txt"
sentinel_before="$(cd "$sentinel_dir" && find . -type f -exec sha256sum {} + | sort)"
# Replace a generated directory in the fixture with a symlink to the sentinel.
rm -rf "$fixture/f15/internal/db"
ln -s "$sentinel_dir" "$fixture/f15/internal/db"
run_script "$fixture/f15" check-generated.sh
sentinel_after="$(cd "$sentinel_dir" && find . -type f -exec sha256sum {} + | sort)"
if [[ "$status" -ne 0 && "$sentinel_before" == "$sentinel_after" ]] && \
   grep -qi 'symlink' "$fixture/output"; then
  pass 'check-generated aborts on source-tree symlinks before generation'
else
  fail 'check-generated did not abort on a source-tree symlink or harmed the sentinel'
  cat "$fixture/output" >&2
fi

# 16. Safety: a generator output outside the declared generated paths is
# rejected before any generator runs. sqlc.yaml is redirected to
# internal/store, which no pattern in generated-paths.conf declares, so
# generation must fail without creating the directory.
make_fixture "$fixture/f16"
cat > "$fixture/f16/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: internal/store
EOF
run_script "$fixture/f16" generate.sh
if [[ "$status" -ne 0 && ! -d "$fixture/f16/internal/store" ]] && \
   grep -q 'declared generated path' "$fixture/output"; then
  pass 'generate rejects generator outputs outside declared generated paths'
else
  fail 'generate accepted a generator output outside declared generated paths'
  cat "$fixture/output" >&2
fi

# 17. Safety: an absolute output path in sqlc.yaml is rejected before any
# generator runs, so nothing is written to the external directory.
make_fixture "$fixture/f17"
sentinel_dir="$fixture/sentinel-17"
mkdir -p "$sentinel_dir"
cat > "$fixture/f17/sqlc.yaml" <<EOF
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: $sentinel_dir
EOF
run_script "$fixture/f17" generate.sh
if [[ "$status" -ne 0 && -z "$(find "$sentinel_dir" -type f -print -quit)" ]] && \
   grep -qi 'absolute' "$fixture/output"; then
  pass 'generate rejects absolute output paths in sqlc.yaml'
else
  fail 'generate accepted an absolute output path in sqlc.yaml'
  cat "$fixture/output" >&2
fi

# 18. Safety: a ".." output path in sqlc.yaml is rejected before any generator
# runs, so nothing is written outside the project.
make_fixture "$fixture/f18"
sentinel_dir="$fixture/sentinel-18"
mkdir -p "$sentinel_dir"
cat > "$fixture/f18/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: ../sentinel-18
EOF
run_script "$fixture/f18" generate.sh
if [[ "$status" -ne 0 && -z "$(find "$sentinel_dir" -type f -print -quit)" ]] && \
   grep -q '\.\.' "$fixture/output"; then
  pass 'generate rejects ".." output paths in sqlc.yaml'
else
  fail 'generate accepted a ".." output path in sqlc.yaml'
  cat "$fixture/output" >&2
fi

# 19. Safety: an absolute output path in oapi-codegen.yaml is rejected before
# any generator runs, so nothing is written to the external directory.
make_fixture "$fixture/f19"
sentinel_dir="$fixture/sentinel-19"
mkdir -p "$sentinel_dir"
cat > "$fixture/f19/api/oapi-codegen.yaml" <<EOF
package: generated
output: $sentinel_dir/types.gen.go
generate:
  - types
EOF
run_script "$fixture/f19" generate.sh
if [[ "$status" -ne 0 && -z "$(find "$sentinel_dir" -type f -print -quit)" ]] && \
   grep -qi 'absolute' "$fixture/output"; then
  pass 'generate rejects absolute output paths in oapi-codegen.yaml'
else
  fail 'generate accepted an absolute output path in oapi-codegen.yaml'
  cat "$fixture/output" >&2
fi

# 20. Safety: a sqlc entry without a gen.go.out output is rejected before any
# generator runs.
make_fixture "$fixture/f20"
cat > "$fixture/f20/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
EOF
run_script "$fixture/f20" generate.sh
if [[ "$status" -ne 0 ]] && grep -q 'gen.go.out is missing' "$fixture/output"; then
  pass 'generate rejects a missing sqlc gen.go.out output'
else
  fail 'generate accepted a sqlc config without a gen.go.out output'
  cat "$fixture/output" >&2
fi

# 21. Safety: an output mode other than go is rejected before any generator
# runs.
make_fixture "$fixture/f21"
cat > "$fixture/f21/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: internal/db
      json:
        out: internal/db
EOF
run_script "$fixture/f21" generate.sh
if [[ "$status" -ne 0 ]] && grep -q 'only the go output' "$fixture/output"; then
  pass 'generate rejects unsupported sqlc output modes'
else
  fail 'generate accepted an unsupported sqlc output mode'
  cat "$fixture/output" >&2
fi

# 22. Safety: inline flow YAML cannot bypass output validation. The whole gen
# mapping sits on one line, so line-oriented extraction never sees the output
# path; the check must still reject the absolute path before any generator
# runs and leave the external sentinel untouched.
make_fixture "$fixture/f22"
sentinel_dir="$fixture/sentinel-22"
mkdir -p "$sentinel_dir"
cat > "$fixture/f22/sqlc.yaml" <<EOF
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen: {go: {package: db, out: $sentinel_dir}}
EOF
run_script "$fixture/f22" check-generated.sh
if [[ "$status" -ne 0 && -z "$(find "$sentinel_dir" -type f -print -quit)" ]] && \
   grep -qi 'absolute' "$fixture/output"; then
  pass 'check-generated rejects inline YAML output paths before generation'
else
  fail 'check-generated accepted an inline YAML output path'
  cat "$fixture/output" >&2
fi

# 23. Safety (HIGH): direct explicit generation (make generate) must refuse a
# symlinked output directory before any generator runs. internal/example/db is
# a symlink to an external sentinel; sqlc.yaml legitimately targets
# internal/example/db (matching internal/**/db), so only the symlink guard in
# generate.sh can stop sqlc from writing through the link. The sentinel must
# remain byte-identical with no added files.
make_fixture "$fixture/f23"
sentinel_dir="$fixture/sentinel-23"
mkdir -p "$sentinel_dir"
printf 'precious\n' > "$sentinel_dir/important.txt"
sentinel_before="$(cd "$sentinel_dir" && find . -type f -exec sha256sum {} + | sort)"
mkdir -p "$fixture/f23/internal/example"
ln -s "$sentinel_dir" "$fixture/f23/internal/example/db"
cat > "$fixture/f23/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: internal/example/db
EOF
run_script "$fixture/f23" generate.sh
sentinel_after="$(cd "$sentinel_dir" && find . -type f -exec sha256sum {} + | sort)"
if [[ "$status" -ne 0 && "$sentinel_before" == "$sentinel_after" ]] && \
   grep -qi 'symlink' "$fixture/output"; then
  pass 'generate refuses symlinked output directories before any generator runs'
else
  fail 'generate wrote through a symlinked output directory or harmed the sentinel'
  cat "$fixture/output" >&2
fi

# 24. Safety (HIGH): a dangling symlink on a generation path must also abort
# direct generation before any generator runs.
make_fixture "$fixture/f24"
mkdir -p "$fixture/f24/internal/example"
ln -s "$fixture/nonexistent-target" "$fixture/f24/internal/example/db"
cat > "$fixture/f24/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: internal/example/db
EOF
run_script "$fixture/f24" generate.sh
if [[ "$status" -ne 0 ]] && grep -qi 'symlink' "$fixture/output"; then
  pass 'generate refuses dangling symlinks on generation paths'
else
  fail 'generate accepted a dangling symlink on a generation path'
  cat "$fixture/output" >&2
fi

# 25. Safety (Medium): a symlinked web/src ancestor must abort direct
# generation before openapi-typescript writes through it.
make_fixture "$fixture/f25"
sentinel_dir="$fixture/sentinel-25"
mkdir -p "$sentinel_dir"
printf 'precious\n' > "$sentinel_dir/important.txt"
sentinel_before="$(cd "$sentinel_dir" && find . -type f -exec sha256sum {} + | sort)"
rm -rf "$fixture/f25/web/src"
ln -s "$sentinel_dir" "$fixture/f25/web/src"
run_script "$fixture/f25" generate.sh
sentinel_after="$(cd "$sentinel_dir" && find . -type f -exec sha256sum {} + | sort)"
if [[ "$status" -ne 0 && "$sentinel_before" == "$sentinel_after" ]] && \
   grep -qi 'symlink' "$fixture/output"; then
  pass 'generate refuses a symlinked web/src before any generator runs'
else
  fail 'generate wrote through a symlinked web/src or harmed the sentinel'
  cat "$fixture/output" >&2
fi

# 26-30. Safety (Medium): the validator rejects output path components the Go
# toolchain never compiles, so generated sources there would silently never
# build: dot/underscore-prefixed directories (ignored by Go), whitespace
# (ambiguous in shells and tools), and testdata/vendor directories (skipped
# by go ./... package patterns). Each row is "out path|error pattern|label".
invalid_output_paths=(
  'internal/.example/db|ignored by the Go toolchain|dot-prefixed output components ignored by Go'
  'internal/_example/db|ignored by the Go toolchain|underscore-prefixed output components ignored by Go'
  'internal/my db|whitespace|whitespace in output paths'
  'internal/testdata/db|testdata or vendor|testdata output components skipped by Go package patterns'
  'internal/vendor/db|testdata or vendor|vendor output components skipped by Go package patterns'
)
case_number=26
for row in "${invalid_output_paths[@]}"; do
  IFS='|' read -r out pattern label <<< "$row"
  dir="$fixture/f$case_number"
  make_fixture "$dir"
  cat > "$dir/sqlc.yaml" <<EOF
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: $out
EOF
  run_script "$dir" generate.sh
  if [[ "$status" -ne 0 && ! -d "$dir/$out" ]] && \
     grep -qi "$pattern" "$fixture/output"; then
    pass "generate rejects $label"
  else
    fail "generate accepted $label"
    cat "$fixture/output" >&2
  fi
  case_number=$((case_number + 1))
done

# 31. Safety (Medium): the validator rejects sqlc gen.go output_* overrides
# that redirect generated files (output_models_path, output_files_suffix,
# output_*_file_name).
make_fixture "$fixture/f31"
cat > "$fixture/f31/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    gen:
      go:
        package: db
        out: internal/db
        output_models_path: internal/db/models
        output_files_suffix: _gen
EOF
run_script "$fixture/f31" generate.sh
if [[ "$status" -ne 0 ]] && grep -qi 'output_*' "$fixture/output"; then
  pass 'generate rejects sqlc output_* file overrides'
else
  fail 'generate accepted sqlc output_* file overrides'
  cat "$fixture/output" >&2
fi

# 32. Safety (Medium): the validator rejects entry.codegen (only gen.go is
# supported).
make_fixture "$fixture/f32"
cat > "$fixture/f32/sqlc.yaml" <<'EOF'
version: "2"
sql:
  - engine: sqlite
    schema: schema.sql
    queries: queries/
    codegen:
      out: internal/db
      go:
        package: db
EOF
run_script "$fixture/f32" generate.sh
if [[ "$status" -ne 0 ]] && grep -qi 'codegen' "$fixture/output"; then
  pass 'generate rejects entry.codegen in sqlc.yaml'
else
  fail 'generate accepted entry.codegen in sqlc.yaml'
  cat "$fixture/output" >&2
fi

# 33. Spec (Medium): a regenerated Go source the toolchain never compiles
# must fail the drift check even when regeneration is byte-identical to the
# committed outputs. The oapi-codegen output is renamed to a GOOS-suffixed
# filename (types_windows.go): the config validator accepts it (the directory
# is declared and its components are compilable), but the Linux toolchain
# excludes the file from every package build, so the generated types would
# silently never compile. Explicit generation succeeds; only the drift check
# catches it.
make_fixture "$fixture/f33"
cat > "$fixture/f33/api/oapi-codegen.yaml" <<'EOF'
package: generated
output: internal/httpapi/generated/types_windows.go
generate:
  - types
EOF
run_script "$fixture/f33" generate.sh
if [[ "$status" -ne 0 || ! -f "$fixture/f33/internal/httpapi/generated/types_windows.go" ]]; then
  fail 'generate did not produce the GOOS-suffixed output'
  cat "$fixture/output" >&2
else
  run_script "$fixture/f33" check-generated.sh
  if [[ "$status" -ne 0 ]] && grep -qi 'not compiled' "$fixture/output" && \
     grep -q 'types_windows.go' "$fixture/output" && \
     ! grep -qiE 'changed generated|missing generated|new generated' "$fixture/output"; then
    pass 'check-generated fails on a regenerated Go source excluded from the build'
  else
    fail 'check-generated accepted a regenerated Go source excluded from the build'
    cat "$fixture/output" >&2
  fi
fi

if [[ "$failures" -ne 0 ]]; then
  printf '%s generation regression(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'All generation regressions passed.\n'
