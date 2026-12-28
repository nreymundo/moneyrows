# Commands that run directly inside the pinned development image. The parent
# Makefile includes this file only when MONEYROWS_IN_CONTAINER=1; identity is
# injected by Compose and is never derived from the container's filesystem.

INNER_ROOT := $(_WT_MAKEFILE_DIR)
_INNER_IDENTITY_VARS := WORKTREE_ROOT WORKTREE_ID COMPOSE_PROJECT_NAME APP_HOST OIDC_HOST DEV_UID DEV_GID PNPM_STORE_DIR
_INNER_MISSING_IDENTITY := $(foreach v,$(_INNER_IDENTITY_VARS),$(if $(strip $($(v))),,$(v)))
ifneq ($(strip $(_INNER_MISSING_IDENTITY)),)
$(error Missing injected container identity: $(strip $(_INNER_MISSING_IDENTITY)); run make setup on the host)
endif

# Refuse symlinked build output paths before any recipe can write through
# them. Vite's emptyOutDir and go build both follow symlinks; a symlinked
# web, web/dist, tmp or bin could redirect deletion or writes into persistent
# data volumes. Check at Make parse time so every target is covered.
_INNER_SYMLINK_CHECK := $(shell \
	for path in "$(INNER_ROOT)/web" "$(INNER_ROOT)/web/dist" "$(INNER_ROOT)/tmp" "$(INNER_ROOT)/bin"; do \
		if [ -L "$$path" ]; then printf '%s\n' "$$path"; fi; \
	done)
ifneq ($(strip $(_INNER_SYMLINK_CHECK)),)
$(error Refusing symlinked build output path(s): $(strip $(_INNER_SYMLINK_CHECK)); remove the symlink(s) and rerun)
endif

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show commands available inside the development container.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_-]+:.*?##/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

##@ Setup

.PHONY: setup
setup: dependencies ## Install frozen dependencies and initialize missing development storage; idempotent while services run.
	@cd "$(INNER_ROOT)" && go run ./scripts/dev-database init

.PHONY: dependencies
dependencies:
	@bash "$(INNER_ROOT)/scripts/setup-go-modules.sh"
	@cd "$(INNER_ROOT)/web" && pnpm --store-dir "$(PNPM_STORE_DIR)" install --frozen-lockfile

.PHONY: web-build
web-build: dependencies ## Build ignored Vite assets before Go embedding or tests.
	@cd "$(INNER_ROOT)/web" && pnpm build

##@ Database

# The dev-only helper verifies the /data worktree markers before using the
# production connection, migration and lock code. It needs no frontend build.

.PHONY: reset
reset: dependencies ## Destroy and reinitialize this worktree's development database. DEV-ONLY, DESTRUCTIVE.
	@cd "$(INNER_ROOT)" && go run ./scripts/dev-database reset

##@ Generation

# Generation and vet read the schema and queries directly; they open no
# database and compile no Go, so they also regenerate missing generated output.

.PHONY: generate
generate: ## Regenerate committed OpenAPI and sqlc sources.
	@bash "$(INNER_ROOT)/scripts/generate.sh"
	@echo "Generated sources updated; review and commit them separately from handwritten changes."

.PHONY: sqlc-vet
sqlc-vet: ## Validate SQL queries against the schema with sqlc vet.
	@cd "$(INNER_ROOT)" && sqlc vet

# Go source files exempt from generated directories (see
# scripts/generated-paths.conf and .gitattributes): generated sources are
# compiled and vetted but never formatted or style-linted. The web directory
# is covered at its top level only (web/*.go); generated TypeScript lives
# under web/src/api/generated and contains no Go sources.
_INNER_GO_SOURCES = $$(find cmd internal scripts -name '*.go' -not -path '*/generated/*' -not -path '*/db/*') tools.go $$(find web -maxdepth 1 -name '*.go')

##@ Quality

.PHONY: fmt
fmt: web-build ## Apply formatting and safe fixes inside the development image, excluding generated Go.
	@cd "$(INNER_ROOT)" && gofmt -w $(_INNER_GO_SOURCES)
	@cd "$(INNER_ROOT)" && golangci-lint run --fix ./...
	@cd "$(INNER_ROOT)/web" && pnpm exec prettier --write "src/**/*.{ts,tsx,css}" "*.{json,ts,html,mjs}" "scripts/*.mjs"
	@cd "$(INNER_ROOT)/web" && pnpm lint:fix

.PHONY: _check-format
_check-format: dependencies ## Verify formatting without changing tracked sources, excluding generated Go.
	@cd "$(INNER_ROOT)" && unformatted="$$(gofmt -l $(_INNER_GO_SOURCES))"; if [ -n "$$unformatted" ]; then printf "Unformatted Go files:\n%s\n" "$$unformatted" >&2; exit 1; fi
	@cd "$(INNER_ROOT)/web" && pnpm exec prettier --check "src/**/*.{ts,tsx,css}" "*.{json,ts,html,mjs}" "scripts/*.mjs"

.PHONY: lint
lint: web-build ## Run Go and frontend lint without modifying tracked sources.
	@cd "$(INNER_ROOT)" && golangci-lint run ./...
	@cd "$(INNER_ROOT)/web" && pnpm lint

.PHONY: test
test: test-go test-web ## Run Go tests and frontend type checks.

.PHONY: test-go
test-go: web-build ## Run Go tests after building the embedded frontend.
	@cd "$(INNER_ROOT)" && go test ./...

.PHONY: test-web
test-web: dependencies ## Run strict frontend type checks directly inside the container.
	@cd "$(INNER_ROOT)/web" && pnpm typecheck

.PHONY: test-race
test-race: web-build ## Run Go tests with the race detector.
	@cd "$(INNER_ROOT)" && go test -race ./...

.PHONY: test-vite-guard
test-vite-guard: dependencies ## Verify the real Vite build refuses symlinked dist output.
	@bash "$(INNER_ROOT)/scripts/test-vite-guard.sh"

.PHONY: test-generation
test-generation: dependencies ## Exercise generation, validation and drift detection on synthetic fixtures.
	@bash "$(INNER_ROOT)/scripts/test-generation.sh"

.PHONY: test-setup-go-modules
test-setup-go-modules: dependencies ## Verify dependency setup never mutates tracked module files.
	@bash "$(INNER_ROOT)/scripts/test-setup-go-modules.sh"

.PHONY: check-generated
check-generated: dependencies ## Validate contracts and detect generation drift without modifying tracked sources.
	@bash "$(INNER_ROOT)/scripts/check-generated.sh"

.PHONY: _vet
_vet: web-build ## Run Go vet without modifying module files.
	@cd "$(INNER_ROOT)" && go vet ./...

.PHONY: check
check: dependencies _check-format lint test test-vite-guard test-generation test-setup-go-modules check-generated build _vet sqlc-vet ## Run inner formatting, lint, tests, validation, drift, SQL validation and production build.
	@echo "All inner checks passed; host lifecycle regressions run through the host make check target."

##@ Build

.PHONY: build
build: web-build ## Build the production executable with embedded frontend assets.
	@mkdir -p "$(INNER_ROOT)/bin"
	@cd "$(INNER_ROOT)" && CGO_ENABLED=0 go build -trimpath -o "$(INNER_ROOT)/bin/moneyrows" ./cmd/moneyrows
	@echo "Built $(INNER_ROOT)/bin/moneyrows"

##@ Cleanup

.PHONY: clean
clean: ## Remove ignored build outputs while preserving data and dependencies.
	@env -u WORKTREE_ROOT -u INNER_ROOT bash "$(INNER_ROOT)/scripts/clean.sh"

# Docker and host trust lifecycle operations are deliberately unavailable in
# the inner image. Fail explicitly rather than looking for a Docker socket.
.PHONY: dev urls status logs stop image destroy check-ci test-destroy-guard test-lifecycle test-image-smoke
dev urls status logs stop image destroy check-ci test-destroy-guard test-lifecycle test-image-smoke:
	@echo "error: $(MAKECMDGOALS) is a host lifecycle target; run it on the host through Compose" >&2; exit 1
