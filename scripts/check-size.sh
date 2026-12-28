#!/usr/bin/env bash
set -euo pipefail

diff_args=()
if [[ "${1:-}" == "--staged" ]]; then
  diff_args=(--cached)
  shift
fi

base="${1:?usage: check-size.sh [--staged] <base-revision> [budget], run from the repository root}"
budget="${2:-1500}"
if ! [[ "$budget" =~ ^[1-9][0-9]{0,3}$ ]] || (( budget > 1500 )); then
  printf 'error: budget must be an integer between 1 and 1500, got %s\n' "$budget" >&2
  exit 2
fi

script_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)"
cd -- "$(git rev-parse --show-toplevel)"

merge_base="$(git merge-base -- "$base" HEAD)"

count_added() {
  git diff "${diff_args[@]}" --numstat --no-renames "$merge_base" -- "$@" | awk '{sum += $1} END {print sum+0}'
}

excludes=( ':(exclude)*.md' ':(exclude)go.sum' ':(exclude)web/pnpm-lock.yaml' )

if (( ${#diff_args[@]} == 0 )); then
  tmp_index="$(mktemp)"
  trap 'rm -f -- "$tmp_index"' EXIT
  cp -- "$(git rev-parse --git-path index)" "$tmp_index"
  export GIT_INDEX_FILE="$tmp_index"
  git add -N -- .
fi

total="$(count_added . "${excludes[@]}")"

patterns=()
while IFS= read -r pattern; do
  case "$pattern" in '' | '#'*) continue ;; esac
  patterns+=(":(glob)$pattern/**")
done < "$script_dir/generated-paths.conf"
generated="$(count_added "${patterns[@]}" "${excludes[@]}")"

printf 'change size: %d gross added lines (generated: %d) of budget %d\n' "$total" "$generated" "$budget"
if (( total > budget )); then
  printf 'error: change size %d exceeds budget %d; simplify the diff before expanding it\n' "$total" "$budget" >&2
  exit 1
fi
if (( total == budget )); then
  printf 'change size exactly at budget: passes, but stop expanding here\n'
elif (( total * 4 >= budget * 3 )); then
  printf 'change size at %d%% of budget: inspect the diff and simplify before expanding\n' "$((total * 100 / budget))"
fi
