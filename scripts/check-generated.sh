#!/usr/bin/env bash
# Non-mutating contract validation and generation drift detection. Validates
# the OpenAPI contract with the pinned Redocly CLI and the SQL schema and
# queries with sqlc vet, then regenerates every generated source in a
# disposable copy and compares it with the checkout: changed, missing and new
# generated files all fail. The checkout itself is never written to; run
# `make generate` explicitly to update generated sources.
#
# With no contract inputs yet (content owned by #11/#12) the validation steps
# are skipped with an explicit note, but any file under a generated path that
# the generators do not produce is still reported as drift.
#
# Safety: generated-paths.conf patterns are validated as relative paths without
# ".." components before use. Every removal target is resolved with realpath
# and refused unless it stays inside the disposable copy. File collection
# never follows symlinks (find -P). The frontend dependency tree is copied
# into the disposable tree rather than symlinked, so regeneration cannot
# write back into the checkout through a link.
#
# Generation containment: after copying, any symlink in the source tree
# (outside installed dependencies) aborts the check before any generator runs,
# so a generator can never write through a link into an external directory.
# Generator configs are validated by scripts/generate.sh before any generator
# runs (web/scripts/validate-generator-configs.mjs, parsing the YAML with the
# pinned js-yaml dependency): only the supported outputs are accepted — sqlc
# v2 Go output under internal/**/db and an oapi-codegen .go output under
# internal/httpapi/generated, the directories declared in
# scripts/generated-paths.conf. Absolute paths, ".." escapes, missing outputs
# and undeclared directories are rejected before generation, so regeneration
# cannot write outside the declared generated paths.
#
# Compile participation: when regeneration produced Go sources, the check asks
# the Go toolchain which files it actually compiles (go list -e GoFiles for
# ./internal/... inside the disposable copy) and fails if any regenerated Go
# source is not selected — whether excluded by filename (GOOS/GOARCH suffix),
# build tags, an ignored package or a nested module — so generated code cannot
# silently never build. -e tolerates dependency resolution errors, which the
# tests and builds check separately; file selection does not depend on them.

set -euo pipefail
# Generated path patterns use ** like the .gitattributes patterns they mirror.
shopt -s globstar nullglob

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
tmp="$(mktemp -d /tmp/moneyrows-check-generated.XXXXXX)"
# Canonicalize the copy root so path strings compare exactly with the absolute
# paths go list reports ($.Dir) even when a temp ancestor is a symlink.
tmp="$(realpath "$tmp")"
work="$(mktemp -d /tmp/moneyrows-check-generated-work.XXXXXX)"
trap 'rm -rf -- "$tmp" "$work"' EXIT
failures=0

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  failures=$((failures + 1))
}

# Validate one generated-paths.conf pattern: it must be a non-empty relative
# path whose every component is a safe name (no "..", no absolute path, no
# empty component from leading/trailing/double slashes). Prints the pattern
# on success; returns 1 on an unsafe pattern.
validate_pattern() {
  local pattern="$1" component
  case "$pattern" in
    '' | /*) return 1 ;;
  esac
  IFS='/' read -ra components <<< "$pattern"
  for component in "${components[@]}"; do
    case "$component" in
      '' | ..) return 1 ;;
    esac
  done
  printf '%s\n' "$pattern"
}

# Resolve a path and verify it stays inside the given base directory. Prints
# the resolved path on success; returns 1 if the path escapes the base (for
# example through a symlinked ancestor).
resolve_within() {
  local base="$1" path="$2" resolved
  resolved="$(realpath -m -- "$path")"
  case "$resolved" in
    "$base"/*) printf '%s\n' "$resolved" ;;
    *) return 1 ;;
  esac
}

# Copy the checkout to a disposable directory, excluding local state and build
# outputs (mirroring .gitignore). The checkout is never written to.
tar -C "$root" \
  --exclude='./.git' --exclude='./.run' --exclude='./.env' \
  --exclude='./.pnpm-store' --exclude='./bin' --exclude='./tmp' \
  --exclude='./web/dist' --exclude='./web/node_modules' \
  -cf - . | tar -C "$tmp" -xf -

# Generation and validation resolve the pinned frontend tools through the
# installed dependency tree. Copy it into the disposable tree (never symlink:
# a link would let a generator write back into the checkout's volumes).
# -H dereferences a top-level symlink (some setups and the test fixtures link
# node_modules) while preserving the internal pnpm symlinks. reflink=auto
# keeps the copy cheap on filesystems with copy-on-write.
if [[ -d "$root/web/node_modules" ]]; then
  cp -rH --reflink=auto "$root/web/node_modules" "$tmp/web/node_modules"
fi

# Safety: abort before any validation or generation if the copied source tree
# contains a symlink outside installed dependencies. A generator must never
# write through a symlink into an external directory. Installed dependencies
# (web/node_modules) are excluded: they are copied above and pnpm uses
# internal symlinks legitimately.
symlinks="$(find "$tmp" -path "$tmp/web/node_modules" -prune -o -type l -print)"
if [[ -n "$symlinks" ]]; then
  printf 'error: symlinks are not allowed in the source tree (outside installed dependencies):\n%s\n' "$symlinks" >&2
  exit 1
fi

# Validate contract inputs with the pinned validators inside the copy.
if [[ -f "$tmp/api/openapi.yaml" ]]; then
  # Run from the copy root so the redocly.yaml there applies to the lint.
  if ! (cd "$tmp" && ./web/node_modules/.bin/redocly lint api/openapi.yaml); then
    fail 'OpenAPI contract validation failed (redocly lint)'
  fi
else
  printf 'note: no api/openapi.yaml yet (contract content owned by #11); skipping OpenAPI validation\n'
fi
if [[ -f "$tmp/sqlc.yaml" ]]; then
  if ! (cd "$tmp" && sqlc vet); then
    fail 'SQL validation failed (sqlc vet)'
  fi
else
  printf 'note: no sqlc.yaml yet (schema content owned by #12); skipping SQL validation\n'
fi

# Remove the copied generated outputs so the copy holds only what regeneration
# produces; this is what makes missing and new detection meaningful. Every
# pattern is validated and every match is resolved and confirmed inside the
# disposable copy before removal, so a hostile or accidental pattern cannot
# delete outside it.
while IFS= read -r raw_pattern; do
  case "$raw_pattern" in '' | '#'*) continue ;; esac
  if ! pattern="$(validate_pattern "$raw_pattern")"; then
    fail "unsafe pattern in generated-paths.conf: $raw_pattern"
    continue
  fi
  for dir in "$tmp"/$pattern; do
    [[ -e "$dir" ]] || continue
    if ! resolve_within "$tmp" "$dir" >/dev/null; then
      fail "refusing to remove path outside the disposable copy: $dir"
      continue
    fi
    rm -rf -- "$dir"
  done
done < "$tmp/scripts/generated-paths.conf"

# Regenerate inside the copy only. scripts/generate.sh validates the generator
# configs before running any generator, so regeneration cannot write outside
# the declared generated paths.
regenerated=1
if ! (cd "$tmp" && bash scripts/generate.sh); then
  fail 'regeneration failed in the disposable copy'
  regenerated=0
fi

# Print every file under the generated paths of the tree rooted at $1 into the
# file at $2. Patterns are validated as above; find -P never follows symlinks,
# so a symlinked generated directory cannot pull files from outside the tree.
# Results go to a file rather than process substitution so fail() calls inside
# this function propagate to the script's failure count.
collect_to_file() {
  local base="$1" output="$2" raw_pattern pattern dir resolved
  : > "$output"
  while IFS= read -r raw_pattern; do
    case "$raw_pattern" in '' | '#'*) continue ;; esac
    if ! pattern="$(validate_pattern "$raw_pattern")"; then
      fail "unsafe pattern in generated-paths.conf: $raw_pattern"
      continue
    fi
    for dir in "$base"/$pattern; do
      [[ -d "$dir" ]] || continue
      if ! resolved="$(resolve_within "$base" "$dir")"; then
        fail "refusing to collect path outside the tree: $dir"
        continue
      fi
      find -P "$resolved" -type f >> "$output"
    done
  done < "$base/scripts/generated-paths.conf"
}

if [[ "$regenerated" -eq 1 ]]; then
  collect_root="$work/collect-root"
  collect_tmp="$work/collect-tmp"
  collect_to_file "$root" "$collect_root"
  collect_to_file "$tmp" "$collect_tmp"

  while IFS= read -r file; do
    rel="${file#"$root"/}"
    if [[ ! -f "$tmp/$rel" ]]; then
      fail "missing generated source (committed but not regenerated): $rel"
    elif ! cmp -s "$file" "$tmp/$rel"; then
      fail "changed generated source (run make generate): $rel"
    fi
  done < "$collect_root"

  while IFS= read -r file; do
    rel="${file#"$tmp"/}"
    if [[ ! -f "$root/$rel" ]]; then
      fail "new generated source (not committed; run make generate): $rel"
    fi
  done < "$collect_tmp"

  # Compile participation: every regenerated Go source must be selected by
  # the Go toolchain for a package build. go list reports the GoFiles each
  # package under internal actually compiles, so a generated source excluded
  # by filename (GOOS/GOARCH suffix), build tags, an ignored package or a
  # nested module fails here instead of silently never building. -e tolerates
  # dependency errors (tests and builds check those separately); file
  # selection does not depend on them.
  regenerated_go="$work/regenerated-go"
  grep '\.go$' "$collect_tmp" > "$regenerated_go" || true
  if [[ -s "$regenerated_go" ]]; then
    selected_go="$work/selected-go"
    if ! (cd "$tmp" && go list -e -f '{{range .GoFiles}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}' ./internal/...) \
      > "$selected_go" 2> "$work/go-list.stderr"; then
      printf 'note: go list reported errors while listing compiled Go files (dependency errors are checked by tests and builds):\n' >&2
      cat "$work/go-list.stderr" >&2
    fi
    while IFS= read -r file; do
      if ! grep -qxF -- "$file" "$selected_go"; then
        fail "regenerated Go source is not compiled by any package (excluded by filename, build tags, an ignored package or a nested module): ${file#"$tmp"/}"
      fi
    done < "$regenerated_go"
  fi
fi

if [[ "$failures" -ne 0 ]]; then
  exit 1
fi

if [[ ! -f "$root/api/openapi.yaml" && ! -f "$root/sqlc.yaml" ]]; then
  printf 'No contract inputs yet (owned by #11/#12); no generated sources to verify.\n'
else
  printf 'Contract validation passed; generated sources match the pinned generators.\n'
fi
