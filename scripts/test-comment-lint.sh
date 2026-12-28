#!/usr/bin/env bash
set -euo pipefail
source "$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)/test-helpers.sh"
command -v pre-commit >/dev/null 2>&1 || { printf 'error: pre-commit must be on PATH\n' >&2; exit 1; }
fixture="$TEST_TMP/fix"
mkdir -p "$fixture/scripts"
cp "$TEST_ROOT/.pre-commit-config.yaml" "$fixture/"
cp "$TEST_ROOT/scripts/comment-lint.py" "$TEST_ROOT/scripts/generated-paths.conf" "$fixture/scripts/"
git -C "$fixture" init -q
cat > "$fixture/Makefile" <<'EOF'
ESCAPED := one\#two
REFERENCED := $(shell printf p#q)
##@ Section
target: ## Documentation.
	@echo '# recipe literal'
	-printf '%s\n' "# recipe data"
	+printf '%s\n' '# recipe data'
EOF
cat > "$fixture/script.sh" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' '#literal' https://example.com/#fragment
cat <<'INNER'
#!/usr/bin/env bash
printf '%s\n' '#inner'
INNER
cat <<'END'
# data heading
END
bash -c 'printf "%s\n" "# direct literal"'
/bin/sh -c 'printf "%s\n" "# absolute literal"'
run_in "$inner" env PATH="$inner/bin:$PATH" "${inner_env[@]}" bash -eo pipefail -c 'printf "%s\n" "# wrapped literal"'
run_in "$d" env -u WORKTREE_ROOT -u INNER_ROOT bash -c 'printf "%s\n" "# env -u literal"'
EOF
printf 'package fixture\n\n//go:embed data.txt\nvar data string\n' > "$fixture/directive.go"
printf -- '-- name: ListThings :many\nSELECT 1;\n' > "$fixture/query.sql"
git -C "$fixture" add -A
run_in "$fixture" pre-commit run comment-lint --all-files
expect 'accepts shebangs, directives, escaped/literal hashes, URLs and data heredocs' ok
printf 'SHELL := /bin/bash # use bash\nhelp:\n\t@# Show all commands.\n\t-# Ignore errors.\n\t+# Always run.\n$(shell bash "$(_WT_MAKEFILE_DIR)/scripts/worktree-env.sh" --write-make # refresh identity)\n' > "$fixture/extra.mk"
printf '%s\n' '#!/usr/bin/env bash' "cat <<'INNER'" '#!/usr/bin/env bash' '# parse the filter' "printf '%s\\n' ok" 'INNER' \
  "/bin/sh <<'DIRECT'" '# direct interpreter' 'DIRECT' > "$fixture/heredoc.sh"
cat > "$fixture/literal.sh" <<'EOF'
bash -c '# direct prose'
/bin/sh -eo pipefail -c '
# absolute prose
printf "%s\n" ok
'
run_in "$inner" env PATH="$inner/bin:$PATH" "${inner_env[@]}" bash -eo pipefail -c '
  # wrapped prose
  make test-web
'
run_in "$d" env -u WORKTREE_ROOT -u INNER_ROOT bash -c '# env -u prose'
echo bash -c '# echo data'
printf '%s\n' bash -c '# printf data'
EOF
printf '<style>/* block prose */</style>\n<script>// line prose</script>\n' > "$fixture/page.html"
printf 'package fixture\n\n// prose comment\nvar X = 1\n' > "$fixture/main.go"
git -C "$fixture" add -A
run_in "$fixture" pre-commit run comment-lint --all-files
expect 'rejects prose comments' fail
grep -E '^[A-Za-z0-9_.-]+:[0-9]+: ' "$test_output" | sort > "$TEST_TMP/actual"
printf '%s\n' 'extra.mk:1: # use bash' 'extra.mk:3: # Show all commands.' 'extra.mk:4: # Ignore errors.' 'extra.mk:5: # Always run.' 'extra.mk:6: # refresh identity' \
  'heredoc.sh:4: # parse the filter' 'heredoc.sh:8: # direct interpreter' \
  'literal.sh:1: # direct prose' 'literal.sh:3: # absolute prose' 'literal.sh:7: # wrapped prose' 'literal.sh:10: # env -u prose' \
  'main.go:3: // prose comment' 'page.html:1: /* block prose */' 'page.html:2: // line prose' | sort > "$TEST_TMP/expected"
cmp -s "$TEST_TMP/actual" "$TEST_TMP/expected" && pass 'exact diagnostics' || fail 'exact diagnostics'
finish 'comment lint'
