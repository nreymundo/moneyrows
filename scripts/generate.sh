#!/usr/bin/env bash

set -euo pipefail

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
cd "$root"

symlink_error() {
  printf 'error: symlinks are not allowed on generation paths (internal, web, web/src); remove them and rerun:\n%s\n' "$1" >&2
  exit 1
}
[[ ! -L web ]] || symlink_error web
for path in internal web/src; do
  [[ -e "$path" || -L "$path" ]] || continue
  links="$(find -P "$path" -type l -print -quit)"
  [[ -z "$links" ]] || symlink_error "$links"
done

if [[ -f sqlc.yaml || -f api/oapi-codegen.yaml ]]; then
  node "$root/web/scripts/validate-generator-configs.mjs" "$root"
fi

if [[ -f api/openapi.yaml && -f api/oapi-codegen.yaml ]]; then
  oapi-codegen --config api/oapi-codegen.yaml api/openapi.yaml
  (cd web && pnpm exec openapi-typescript ../api/openapi.yaml --output src/api/generated/types.ts)
elif [[ -f api/openapi.yaml || -f api/oapi-codegen.yaml ]]; then
  printf 'error: api/openapi.yaml and api/oapi-codegen.yaml must exist together\n' >&2
  exit 1
else
  printf 'note: no api/openapi.yaml yet (contract content owned by #11); skipping OpenAPI generation\n'
fi

if [[ -f sqlc.yaml ]]; then
  sqlc generate
else
  printf 'note: no sqlc.yaml yet (schema content owned by #12); skipping SQL generation\n'
fi
