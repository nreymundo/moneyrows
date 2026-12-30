#!/usr/bin/env bash
set -euo pipefail

tag="${1:?usage: attach-contract.sh <release-tag> <approved-commit-sha>}"
commit="${2:?missing approved commit SHA}"
repo=nreymundo/moneyrows
[[ "$tag" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+$ && "$commit" =~ ^[0-9a-f]{40}$ ]]
dir="$(mktemp -d)"
trap 'rm -rf "$dir"' EXIT
git show "$commit:api/openapi.yaml" > "$dir/openapi.yaml"
test -s "$dir/openapi.yaml"

draft="$(gh release view "$tag" --repo "$repo" --json isDraft,targetCommitish,assets \
  --jq 'select(.isDraft) | [.targetCommitish, ([.assets[] | select(.name == "openapi.yaml")] | length)] | join(" ")')"
case "$draft" in
  "$commit 0") gh release upload "$tag" "$dir/openapi.yaml" --repo "$repo" ;;
  "$commit 1") ;;
  *) echo "Expected a draft release targeting the approved commit" >&2; exit 1 ;;
esac
gh release download "$tag" --repo "$repo" --pattern openapi.yaml --output "$dir/attached.yaml"
cmp "$dir/openapi.yaml" "$dir/attached.yaml"
