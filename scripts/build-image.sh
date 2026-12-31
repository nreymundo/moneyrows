#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.."
revision="$(git rev-parse HEAD)"
version="${3:-${revision:0:12}}"
docker buildx build --load --provenance=false --target production --tag "$1" \
  ${2:+--platform="linux/$2"} --build-arg REVISION="$revision" --build-arg VERSION="$version" .
