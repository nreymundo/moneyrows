#!/usr/bin/env bash
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/test-helpers.sh"

fixture="$TEST_TMP/destroy-guard"
[[ "$fixture" != "$TEST_ROOT" ]]

mkdir -p "$fixture/scripts" "$fixture/bin" "$fixture/other-checkout"
cp "$TEST_ROOT/Makefile" "$TEST_ROOT/compose.yaml" "$fixture/"
cp "$TEST_ROOT/scripts/worktree-env.sh" "$TEST_ROOT/scripts/destroy.sh" "$fixture/scripts/"
bash "$fixture/scripts/worktree-env.sh" --write-env >/dev/null
source "$fixture/scripts/worktree-env.sh"
export FAKE_PROJECT="$COMPOSE_PROJECT_NAME" FAKE_ID="$WORKTREE_ID" FAKE_ROOT="$WORKTREE_ROOT"
export FAKE_OTHER_ROOT="$fixture/other-checkout" FAKE_DOCKER_LOG="$fixture/docker.log"
export FAKE_CONTAINER=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
export FAKE_FOREIGN_CONTAINER=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
export FAKE_NETWORK=cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc
export FAKE_VOLUME=moneyrows-valid_data FAKE_FOREIGN_VOLUME=moneyrows-foreign_data

cat > "$fixture/bin/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
filter_value() {
  local filter=""
  while [[ $# -gt 0 ]]; do
    if [[ "$1" == "--filter" ]]; then
      filter="$2"
      shift 2
    else
      shift
    fi
  done
  printf '%s' "$filter"
}
case "${1:-} ${2:-}" in
  "ps -a")
    filter="$(filter_value "$@")"
    case "$FAKE_SCENARIO" in
      valid|wrong-mount)
        case "$filter" in
          "label=com.docker.compose.project=$FAKE_PROJECT"|"label=moneyrows.worktree.project=$FAKE_PROJECT") printf '%s\n' "$FAKE_CONTAINER" ;;
        esac ;;
      foreign-container)
        if [[ "$filter" == "label=com.docker.compose.project=$FAKE_PROJECT" ]]; then printf '%s\n' "$FAKE_FOREIGN_CONTAINER"; fi ;;
    esac ;;
  "inspect --format")
    if [[ "$*" == *'.Mounts'* ]]; then
      if [[ "$FAKE_SCENARIO" == wrong-mount ]]; then printf '%s' "$FAKE_OTHER_ROOT"; else printf '%s' "$FAKE_ROOT"; fi
    elif [[ "$FAKE_SCENARIO" == foreign-container ]]; then
      printf '%s|foreign|foreign|/tmp/foreign|dev\n' "$FAKE_PROJECT"
    else
      printf '%s|%s|%s|%s|dev\n' "$FAKE_PROJECT" "$FAKE_PROJECT" "$FAKE_ID" "$FAKE_ROOT"
    fi ;;
  "volume ls")
    filter="$(filter_value "$@")"
    case "$FAKE_SCENARIO" in
      valid|wrong-mount|foreign-container)
        case "$filter" in
          "label=com.docker.compose.project=$FAKE_PROJECT"|"label=moneyrows.worktree.project=$FAKE_PROJECT"|"label=moneyrows.worktree.id=$FAKE_ID") printf '%s\n' "$FAKE_VOLUME" ;;
        esac ;;
      foreign-volume)
        if [[ "$filter" == "label=com.docker.compose.project=$FAKE_PROJECT" ]]; then printf '%s\n' "$FAKE_FOREIGN_VOLUME"; fi ;;
    esac ;;
  "volume inspect")
    if [[ "$FAKE_SCENARIO" == foreign-volume ]]; then
      printf '%s|foreign|foreign|/tmp/foreign\n' "$FAKE_PROJECT"
    else
      printf '%s|%s|%s|%s\n' "$FAKE_PROJECT" "$FAKE_PROJECT" "$FAKE_ID" "$FAKE_ROOT"
    fi ;;
  "network ls")
    filter="$(filter_value "$@")"
    case "$FAKE_SCENARIO" in
      valid|wrong-mount)
        case "$filter" in
          "label=com.docker.compose.project=$FAKE_PROJECT"|"label=moneyrows.worktree.project=$FAKE_PROJECT") printf '%s\n' "$FAKE_NETWORK" ;;
        esac ;;
    esac ;;
  "network inspect")
    if [[ "$*" == *'.Containers'* ]]; then
      printf '%s ' "$FAKE_CONTAINER"
    else
      printf '%s|%s|%s|%s\n' "$FAKE_PROJECT" "$FAKE_PROJECT" "$FAKE_ID" "$FAKE_ROOT"
    fi ;;
  "volume rm"|"network rm"|"rm -f") ;;
  *)
    printf 'unexpected fake docker command: %s\n' "$*" >&2
    exit 2
    ;;
esac
EOF
chmod +x "$fixture/bin/docker"

run_destroy() {
  local scenario="$1"
  shift
  : > "$FAKE_DOCKER_LOG"
  run_in "$fixture" env FAKE_SCENARIO="$scenario" DOCKER_BIN=docker PATH="$fixture/bin:$PATH" make destroy "$@"
}

assert_no_removal() {
  if grep -E '^(rm -f|volume rm|network rm)' "$FAKE_DOCKER_LOG" >/dev/null; then
    printf 'FAIL: %s issued a destructive Docker call\n' "$1" >&2
    cat "$FAKE_DOCKER_LOG" >&2
    test_failures=$((test_failures + 1))
  fi
}

run_case() {
  local scenario="$1" expected="$2"
  bash "$fixture/scripts/worktree-env.sh" --write-env >/dev/null
  run_destroy "$scenario"
  if [[ "$expected" == success && "$test_status" -eq 0 ]]; then
    pass "$scenario (exit $test_status)"
  elif [[ "$expected" == refusal && "$test_status" -ne 0 ]] && grep -q 'REFUSING' "$test_output"; then
    pass "$scenario (exit $test_status)"
  else
    fail "$scenario expected $expected, got exit $test_status"
  fi
  if [[ "${3:-}" == no-removal ]]; then
    assert_no_removal "$scenario"
  fi
}

run_case empty success
run_case foreign-container refusal no-removal
run_case foreign-volume refusal no-removal
run_case wrong-mount refusal no-removal

for override in COMPOSE_PROJECT_NAME=foreign _WT_MAKEFILE_DIR=/tmp; do
  bash "$fixture/scripts/worktree-env.sh" --write-env >/dev/null
  run_destroy valid "$override"
  if [[ "$test_status" -ne 0 ]] && grep -q 'Refusing to override derived worktree identity' "$test_output" && [[ ! -s "$FAKE_DOCKER_LOG" ]]; then
    pass "command-line override $override refused before Docker"
  else
    fail "command-line override $override was not safely refused"
  fi
done

run_case valid success
if ! grep -F "rm -f $FAKE_CONTAINER" "$FAKE_DOCKER_LOG" >/dev/null || \
   ! grep -F "volume rm $FAKE_VOLUME" "$FAKE_DOCKER_LOG" >/dev/null || \
   ! grep -F "network rm $FAKE_NETWORK" "$FAKE_DOCKER_LOG" >/dev/null; then
  fail 'valid cleanup did not remove exactly the verified fixture resources'
elif grep -F 'moneyrows-pnpm-store' "$FAKE_DOCKER_LOG" >/dev/null; then
  fail 'shared pnpm store appeared in a Docker mutation'
else
  pass 'valid cleanup removed exactly the verified fixture resources'
fi

run_preservation_case() {
  local kind="$1" preserved
  rm -f -- "$fixture/.env"
  rm -rf -- "$fixture/.run"
  bash "$fixture/scripts/worktree-env.sh" --write-env >/dev/null
  if [[ "$kind" == env ]]; then
    printf 'FOREIGN_SETTING=keep-me\n' >> "$fixture/.env"
    preserved="$fixture/.env"
  else
    printf 'keep-me\n' > "$fixture/.run/foreign.txt"
    preserved="$fixture/.run/foreign.txt"
  fi
  cp "$preserved" "$fixture/expected-preserved"
  run_destroy valid
  if [[ "$test_status" -ne 0 ]] && grep -q 'REFUSING' "$test_output" && cmp -s "$preserved" "$fixture/expected-preserved"; then
    pass "foreign $kind is refused and preserved"
  else
    fail "foreign $kind was not preserved"
  fi
  assert_no_removal "preserve-$kind"
}

run_preservation_case env
run_preservation_case run

finish 'destroy guard'
