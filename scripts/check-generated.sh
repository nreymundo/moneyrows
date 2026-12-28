#!/usr/bin/env bash

set -euo pipefail
shopt -s globstar nullglob

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
tmp="$(mktemp -d /tmp/moneyrows-check-generated.XXXXXX)"
tmp="$(realpath "$tmp")"
trap 'rm -rf -- "$tmp"' EXIT
copy="$tmp/tree"
work="$tmp/work"
mkdir -p "$copy" "$work"
failures=0

fail() {
  printf 'FAIL: %s\n' "$*" >&2
  failures=$((failures + 1))
}

validate_pattern() {
  local pattern="$1" component
  case "$pattern" in '' | /*) return 1 ;; esac
  IFS='/' read -ra components <<< "$pattern"
  for component in "${components[@]}"; do
    case "$component" in '' | ..) return 1 ;; esac
  done
  printf '%s\n' "$pattern"
}

resolve_within() {
  local base="$1" path="$2" resolved
  resolved="$(realpath -m -- "$path")"
  case "$resolved" in
    "$base"/*) printf '%s\n' "$resolved" ;;
    *) return 1 ;;
  esac
}

tar -C "$root" \
  --exclude='./.git' --exclude='./.run' --exclude='./.env' \
  --exclude='./.pnpm-store' --exclude='./bin' --exclude='./tmp' \
  --exclude='./web/dist' --exclude='./web/node_modules' \
  -cf - . | tar -C "$copy" -xf -

if [[ -d "$root/web/node_modules" ]]; then
  cp -rH --reflink=auto "$root/web/node_modules" "$copy/web/node_modules"
fi

symlinks="$(find "$copy" -path "$copy/web/node_modules" -prune -o -type l -print)"
if [[ -n "$symlinks" ]]; then
  printf 'error: symlinks are not allowed in the source tree (outside installed dependencies):\n%s\n' "$symlinks" >&2
  exit 1
fi

patterns=()
while IFS= read -r raw_pattern; do
  case "$raw_pattern" in '' | '#'*) continue ;; esac
  if pattern="$(validate_pattern "$raw_pattern")"; then
    patterns+=("$pattern")
  else
    fail "unsafe pattern in generated-paths.conf: $raw_pattern"
  fi
done < "$copy/scripts/generated-paths.conf"

if [[ -f "$copy/api/openapi.yaml" ]]; then
  (cd "$copy" && ./web/node_modules/.bin/redocly lint api/openapi.yaml) || \
    fail 'OpenAPI contract validation failed (redocly lint)'
else
  printf 'note: no api/openapi.yaml yet (contract content owned by #11); skipping OpenAPI validation\n'
fi
if [[ -f "$copy/sqlc.yaml" ]]; then
  (cd "$copy" && sqlc vet) || fail 'SQL validation failed (sqlc vet)'
else
  printf 'note: no sqlc.yaml yet (schema content owned by #12); skipping SQL validation\n'
fi

for pattern in "${patterns[@]}"; do
  for dir in "$copy"/$pattern; do
    [[ -e "$dir" ]] || continue
    if ! resolve_within "$copy" "$dir" >/dev/null; then
      fail "refusing to remove path outside the disposable copy: $dir"
      continue
    fi
    rm -rf -- "$dir"
  done
done

regenerated=1
if ! (cd "$copy" && bash scripts/generate.sh); then
  fail 'regeneration failed in the disposable copy'
  regenerated=0
fi

collect_to_file() {
  local base="$1" output="$2" pattern dir resolved
  : > "$output"
  for pattern in "${patterns[@]}"; do
    for dir in "$base"/$pattern; do
      [[ -d "$dir" ]] || continue
      if ! resolved="$(resolve_within "$base" "$dir")"; then
        fail "refusing to collect path outside the tree: $dir"
        continue
      fi
      find -P "$resolved" -type f >> "$output"
    done
  done
}

if [[ "$regenerated" -eq 1 ]]; then
  collect_to_file "$root" "$work/root-files"
  collect_to_file "$copy" "$work/copy-files"

  while IFS= read -r file; do
    rel="${file#"$root"/}"
    if [[ ! -f "$copy/$rel" ]]; then
      fail "missing generated source (committed but not regenerated): $rel"
    elif ! cmp -s "$file" "$copy/$rel"; then
      fail "changed generated source (run make generate): $rel"
    fi
  done < "$work/root-files"

  while IFS= read -r file; do
    rel="${file#"$copy"/}"
    [[ -f "$root/$rel" ]] || fail "new generated source (not committed; run make generate): $rel"
  done < "$work/copy-files"

  grep '\.go$' "$work/copy-files" > "$work/copy-go" || true
  if [[ -s "$work/copy-go" ]]; then
    if ! (cd "$copy" && go list -e -f '{{range .GoFiles}}{{$.Dir}}/{{.}}{{"\n"}}{{end}}' ./internal/...) \
      > "$work/listed-go" 2> "$work/go-list.stderr"; then
      printf 'note: go list reported errors while listing compiled Go files (dependency errors are checked by tests and builds):\n' >&2
      cat "$work/go-list.stderr" >&2
    fi
    while IFS= read -r file; do
      if ! grep -qxF -- "$file" "$work/listed-go"; then
        fail "regenerated Go source is not compiled by any package (excluded by filename, build tags, an ignored package or a nested module): ${file#"$copy"/}"
      fi
    done < "$work/copy-go"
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
