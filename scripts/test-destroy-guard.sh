#!/usr/bin/env bash
# Isolated regression tests for scripts/destroy.sh. Every make destroy invocation
# below targets a temporary fixture and a fake Docker executable, never this checkout.

set -euo pipefail

REPO_ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)"
fixture="$(mktemp -d /tmp/moneyrows-destroy-guard.XXXXXX)"
trap 'rm -rf -- "$fixture"' EXIT
[[ "$fixture" != "$REPO_ROOT" ]]

mkdir -p "$fixture/scripts" "$fixture/bin" "$fixture/other-checkout"
cp "$REPO_ROOT/Makefile" "$REPO_ROOT/compose.yaml" "$fixture/"
cp "$REPO_ROOT/scripts/worktree-env.sh" "$REPO_ROOT/scripts/destroy.sh" "$fixture/scripts/"
bash "$fixture/scripts/worktree-env.sh" --write-env >/dev/null

# shellcheck source=/dev/null
source "$fixture/scripts/worktree-env.sh"
export FAKE_PROJECT="$COMPOSE_PROJECT_NAME"
export FAKE_ID="$WORKTREE_ID"
export FAKE_ROOT="$WORKTREE_ROOT"
export FAKE_OTHER_ROOT="$fixture/other-checkout"
export FAKE_DOCKER_LOG="$fixture/docker.log"

valid_container=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
valid_network=cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc
valid_volume=moneyrows-valid_data

cat > "$fixture/bin/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
cmd="${1:-}"
shift || true
valid_container=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
foreign_container=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
valid_network=cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc
valid_volume=moneyrows-valid_data
foreign_volume=moneyrows-foreign_data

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

case "$cmd" in
  ps)
    filter="$(filter_value "$@")"
    case "$FAKE_SCENARIO" in
      valid|wrong-mount)
        case "$filter" in
          *com.docker.compose.project*|*moneyrows.worktree.project*) printf '%s\n' "$valid_container" ;;
        esac
        ;;
      foreign-container)
        case "$filter" in
          *com.docker.compose.project*) printf '%s\n' "$foreign_container" ;;
        esac
        ;;
    esac
    ;;
  inspect)
    format="${1:-}"
    if [[ "$format" == "--format" ]]; then format="${2:-}"; fi
    id="${@: -1}"
    if [[ "$format" == *'.Mounts'* ]]; then
      if [[ "$FAKE_SCENARIO" == "wrong-mount" ]]; then
        printf '%s' "$FAKE_OTHER_ROOT"
      else
        printf '%s' "$FAKE_ROOT"
      fi
    elif [[ "$FAKE_SCENARIO" == "foreign-container" ]]; then
      printf '%s|foreign|foreign|/tmp/foreign|dev\n' "$FAKE_PROJECT"
    else
      printf '%s|%s|%s|%s|dev\n' "$FAKE_PROJECT" "$FAKE_PROJECT" "$FAKE_ID" "$FAKE_ROOT"
    fi
    ;;
  volume)
    subcommand="${1:-}"
    shift || true
    case "$subcommand" in
      ls)
        filter="$(filter_value "$@")"
        case "$FAKE_SCENARIO" in
          valid|wrong-mount|foreign-container)
            case "$filter" in
              *com.docker.compose.project*|*moneyrows.worktree.project*|*moneyrows.worktree.id*) printf '%s\n' "$valid_volume" ;;
            esac
            ;;
          foreign-volume)
            case "$filter" in
              *com.docker.compose.project*) printf '%s\n' "$foreign_volume" ;;
            esac
            ;;
        esac
        ;;
      inspect)
        if [[ "$FAKE_SCENARIO" == "foreign-volume" ]]; then
          printf '%s|foreign|foreign|/tmp/foreign\n' "$FAKE_PROJECT"
        else
          printf '%s|%s|%s|%s\n' "$FAKE_PROJECT" "$FAKE_PROJECT" "$FAKE_ID" "$FAKE_ROOT"
        fi
        ;;
      rm)
        ;;
      *)
        printf 'unexpected fake docker volume command: %s\n' "$subcommand" >&2
        exit 2
        ;;
    esac
    ;;
  network)
    subcommand="${1:-}"
    shift || true
    case "$subcommand" in
      ls)
        filter="$(filter_value "$@")"
        if [[ "$FAKE_SCENARIO" == "valid" || "$FAKE_SCENARIO" == "wrong-mount" ]]; then
          case "$filter" in
            *com.docker.compose.project*|*moneyrows.worktree.project*) printf '%s\n' "$valid_network" ;;
          esac
        fi
        ;;
      inspect)
        format="${1:-}"
    if [[ "$format" == "--format" ]]; then format="${2:-}"; fi
        if [[ "$format" == *'.Containers'* ]]; then
          printf '%s ' "$valid_container"
        else
          printf '%s|%s|%s|%s\n' "$FAKE_PROJECT" "$FAKE_PROJECT" "$FAKE_ID" "$FAKE_ROOT"
        fi
        ;;
      rm)
        ;;
      *)
        printf 'unexpected fake docker network command: %s\n' "$subcommand" >&2
        exit 2
        ;;
    esac
    ;;
  rm)
    ;;
  *)
    printf 'unexpected fake docker command: %s\n' "$cmd" >&2
    exit 2
    ;;
esac
EOF
chmod +x "$fixture/bin/docker"

failures=0
run_case() {
  local scenario="$1"
  local expected="$2"
  local output="$fixture/output-$scenario.txt"
  local actual
  : > "$FAKE_DOCKER_LOG"
  mkdir -p "$fixture/.run"
  bash "$fixture/scripts/worktree-env.sh" --write-env >/dev/null
  set +e
  (cd "$fixture" && \
    FAKE_SCENARIO="$scenario" DOCKER_BIN=docker PATH="$fixture/bin:$PATH" \
      make destroy) >"$output" 2>&1
  actual=$?
  set -e
  if [[ "$expected" == "success" && "$actual" -eq 0 ]] || \
     [[ "$expected" == "refusal" && "$actual" -ne 0 ]]; then
    printf 'PASS: %s (exit %s)\n' "$scenario" "$actual"
  else
    printf 'FAIL: %s expected %s, got exit %s\n' "$scenario" "$expected" "$actual" >&2
    cat "$output" >&2
    failures=$((failures + 1))
  fi
}

assert_no_removal() {
  local scenario="$1"
  if grep -E '^(rm -f|volume rm|network rm)' "$FAKE_DOCKER_LOG" >/dev/null; then
    printf 'FAIL: %s issued a destructive Docker call\n' "$scenario" >&2
    cat "$FAKE_DOCKER_LOG" >&2
    failures=$((failures + 1))
  fi
}

run_case empty success
run_case foreign-container refusal
assert_no_removal foreign-container
run_case foreign-volume refusal
assert_no_removal foreign-volume
run_case wrong-mount refusal
assert_no_removal wrong-mount

# Command-line identity and internal path overrides are rejected by the real
# Makefile before the recipe can invoke even the fake Docker binary.
for override in COMPOSE_PROJECT_NAME=foreign _WT_MAKEFILE_DIR=/tmp; do
  : > "$FAKE_DOCKER_LOG"
  output="$fixture/output-override-${override%%=*}.txt"
  set +e
  (cd "$fixture" && FAKE_SCENARIO=valid DOCKER_BIN=docker PATH="$fixture/bin:$PATH" \
    make destroy "$override") >"$output" 2>&1
  override_status=$?
  set -e
  if [[ "$override_status" -ne 0 ]] && grep -q 'Refusing to override derived worktree identity' "$output" && [[ ! -s "$FAKE_DOCKER_LOG" ]]; then
    printf 'PASS: command-line override %s refused before Docker\n' "$override"
  else
    printf 'FAIL: command-line override %s was not safely refused\n' "$override" >&2
    cat "$output" >&2
    failures=$((failures + 1))
  fi
done

run_case valid success
if ! grep -F "rm -f $valid_container" "$FAKE_DOCKER_LOG" >/dev/null || \
   ! grep -F "volume rm $valid_volume" "$FAKE_DOCKER_LOG" >/dev/null || \
   ! grep -F "network rm $valid_network" "$FAKE_DOCKER_LOG" >/dev/null; then
  printf 'FAIL: valid cleanup did not remove exactly the verified fixture resources\n' >&2
  cat "$FAKE_DOCKER_LOG" >&2
  failures=$((failures + 1))
fi
if grep -F 'moneyrows-pnpm-store' "$FAKE_DOCKER_LOG" >/dev/null; then
  printf 'FAIL: shared pnpm store appeared in a Docker mutation\n' >&2
  failures=$((failures + 1))
fi

# Foreign files must survive both setup and destroy. In particular, an env file
# with matching identity lines plus unrelated settings is still foreign, and an
# unexpected .run entry must prevent blanket cleanup before Docker mutations.
run_preservation_case() {
  local kind="$1"
  local output="$fixture/output-preserve-$kind.txt"
  local status
  rm -f -- "$fixture/.env"
  rm -rf -- "$fixture/.run"
  bash "$fixture/scripts/worktree-env.sh" --write-env >/dev/null
  mkdir -p "$fixture/.run"
  case "$kind" in
    env)
      printf 'FOREIGN_SETTING=keep-me\n' >> "$fixture/.env"
      cp "$fixture/.env" "$fixture/expected-env"
      ;;
    run)
      printf 'keep-me\n' > "$fixture/.run/foreign.txt"
      cp "$fixture/.run/foreign.txt" "$fixture/expected-run"
      ;;
  esac
  : > "$FAKE_DOCKER_LOG"
  set +e
  (cd "$fixture" && FAKE_SCENARIO=valid DOCKER_BIN=docker PATH="$fixture/bin:$PATH" \
    make destroy) >"$output" 2>&1
  status=$?
  set -e
  if [[ "$status" -ne 0 ]] && \
     [[ "$kind" != env || -f "$fixture/.env" ]] && \
     [[ "$kind" != run || -f "$fixture/.run/foreign.txt" ]] && \
     { [[ "$kind" != env ]] || cmp -s "$fixture/.env" "$fixture/expected-env"; } && \
     { [[ "$kind" != run ]] || cmp -s "$fixture/.run/foreign.txt" "$fixture/expected-run"; }; then
    printf 'PASS: foreign %s is refused and preserved\n' "$kind"
  else
    printf 'FAIL: foreign %s was not preserved\n' "$kind" >&2
    cat "$output" >&2
    failures=$((failures + 1))
  fi
  assert_no_removal "preserve-$kind"
}

run_preservation_case env
run_preservation_case run

if [[ "$failures" -ne 0 ]]; then
  printf '%s destroy guard test(s) failed\n' "$failures" >&2
  exit 1
fi
printf 'All isolated destroy guard tests passed; no real Docker resources were used.\n'
