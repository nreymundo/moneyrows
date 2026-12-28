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
	@cd "$(INNER_ROOT)" && go mod download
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
generate: ## Regenerate committed sqlc sources.
	@cd "$(INNER_ROOT)" && sqlc generate
	@echo "Generated sources updated; review and commit them separately from handwritten changes."

.PHONY: sqlc-vet
sqlc-vet: ## Validate SQL queries against the schema with sqlc vet.
	@cd "$(INNER_ROOT)" && sqlc vet

##@ Quality

.PHONY: fmt
fmt: dependencies ## Apply Go and Prettier formatting inside the development image, excluding generated Go.
	@cd "$(INNER_ROOT)" && find cmd internal scripts -type f -name '*.go' ! -path '*/internal/db/*' ! -path '*/generated/*' -print0 | xargs -0 -r gofmt -w
	@cd "$(INNER_ROOT)" && gofmt -w tools.go web/*.go
	@cd "$(INNER_ROOT)/web" && pnpm exec prettier --write "src/**/*.{ts,tsx,css}" "*.{json,ts,html}"

.PHONY: _check-format
_check-format: dependencies ## Verify formatting without changing tracked sources, excluding generated Go.
	@cd "$(INNER_ROOT)" && unformatted="$$(find cmd internal scripts -type f -name '*.go' ! -path '*/internal/db/*' ! -path '*/generated/*' -print0 | xargs -0 -r gofmt -l; gofmt -l tools.go web/*.go)"; if [ -n "$$unformatted" ]; then printf "Unformatted Go files:\n%s\n" "$$unformatted" >&2; exit 1; fi
	@cd "$(INNER_ROOT)/web" && pnpm exec prettier --check "src/**/*.{ts,tsx,css}" "*.{json,ts,html}"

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

.PHONY: _vet
_vet: web-build ## Run Go vet without modifying module files.
	@cd "$(INNER_ROOT)" && go vet ./...

.PHONY: check
check: dependencies _check-format test test-vite-guard build _vet sqlc-vet ## Run inner formatting, tests, vet, SQL validation and production build.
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
.PHONY: dev urls status logs stop image destroy test-destroy-guard test-lifecycle test-image-smoke
dev urls status logs stop image destroy test-destroy-guard test-lifecycle test-image-smoke:
	@echo "error: $(MAKECMDGOALS) is a host lifecycle target; run it on the host through Compose" >&2; exit 1
