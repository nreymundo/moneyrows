#!/usr/bin/env bash
# Explicitly regenerate every committed generated source from its contract
# input using the pinned tools preinstalled in the development image. Run via
# `make generate` after changing a contract, and commit the outputs in a
# separate commit from handwritten changes (see AGENTS.md). Generated
# directories are listed in scripts/generated-paths.conf and collapsed in
# reviews via .gitattributes; they are never hand-edited.
#
# Contract input conventions (content owned by the API contract slice #11 and
# the persistence slice #12):
#   api/openapi.yaml       OpenAPI contract; must exist together with
#   api/oapi-codegen.yaml  oapi-codegen config whose output paths are relative
#                          to the repository root (this script runs from there)
#   sqlc.yaml              sqlc config for the SQL schema and queries
# TypeScript API types are generated from api/openapi.yaml into
# web/src/api/generated/types.ts with the pinned openapi-typescript dependency.
#
# Before any generator runs, the configs are validated with the pinned js-yaml
# dependency (web/scripts/validate-generator-configs.mjs): only the supported
# outputs are accepted — sqlc v2 Go output under internal/**/db and an
# oapi-codegen .go output under internal/httpapi/generated, the directories
# declared in scripts/generated-paths.conf. Absolute paths, ".." escapes,
# missing outputs, other plugins or output modes and undeclared directories
# are rejected so a config cannot redirect generation outside them.

set -euo pipefail

root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
cd "$root"

if [[ -f sqlc.yaml || -f api/oapi-codegen.yaml ]]; then
  node "$root/web/scripts/validate-generator-configs.mjs" "$root"
fi

if [[ -f api/openapi.yaml || -f api/oapi-codegen.yaml ]]; then
  if [[ ! -f api/openapi.yaml || ! -f api/oapi-codegen.yaml ]]; then
    printf 'error: api/openapi.yaml and api/oapi-codegen.yaml must exist together\n' >&2
    exit 1
  fi
  oapi-codegen --config api/oapi-codegen.yaml api/openapi.yaml
  (cd web && pnpm exec openapi-typescript ../api/openapi.yaml --output src/api/generated/types.ts)
else
  printf 'note: no api/openapi.yaml yet (contract content owned by #11); skipping OpenAPI generation\n'
fi

if [[ -f sqlc.yaml ]]; then
  sqlc generate
else
  printf 'note: no sqlc.yaml yet (schema content owned by #12); skipping SQL generation\n'
fi
