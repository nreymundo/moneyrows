INNER_ROOT := $(_WT_MAKEFILE_DIR)
_INNER_IDENTITY_VARS := WORKTREE_ROOT WORKTREE_ID COMPOSE_PROJECT_NAME APP_HOST OIDC_HOST DEV_UID DEV_GID PNPM_STORE_DIR
_INNER_MISSING_IDENTITY := $(foreach v,$(_INNER_IDENTITY_VARS),$(if $(strip $($(v))),,$(v)))
ifneq ($(strip $(_INNER_MISSING_IDENTITY)),)
$(error Missing injected container identity: $(strip $(_INNER_MISSING_IDENTITY)); run make setup on the host)
endif

ifneq ($(strip $(_SYMLINK_CHECK)),)
$(error Refusing symlinked build output path(s): $(strip $(_SYMLINK_CHECK)); remove the symlink(s) and rerun)
endif

.PHONY: help
help: ## Show commands available inside the development container.
	@$(_HELP)

##@ Setup
.PHONY: setup reset dependencies web-build
setup: dependencies ## Install frozen dependencies and initialize missing development storage; idempotent while services run.
	@cd "$(INNER_ROOT)" && go run ./scripts/dev-database init

reset: dependencies ## Destroy and reinitialize this worktree's development database. DEV-ONLY, DESTRUCTIVE.
	@cd "$(INNER_ROOT)" && go run ./scripts/dev-database reset

dependencies:
	@bash "$(INNER_ROOT)/scripts/setup-go-modules.sh"
	@cd "$(INNER_ROOT)/web" && pnpm --store-dir "$(PNPM_STORE_DIR)" install --frozen-lockfile

web-build: dependencies ## Build ignored Vite assets before Go embedding or tests.
	@cd "$(INNER_ROOT)/web" && pnpm build

_INNER_GO_SOURCES = $$(find cmd internal scripts -name '*.go' -not -path '*/generated/*' -not -path '*/db/*') tools.go $$(find web -maxdepth 1 -name '*.go')

##@ Quality
.PHONY: fmt _check-format lint test test-go test-web test-race
.PHONY: test-vite-guard test-generation test-setup-go-modules generate check-generated check-compatibility _vet check
fmt: web-build ## Apply formatting and safe fixes inside the development image.
	@cd "$(INNER_ROOT)" && gofmt -w $(_INNER_GO_SOURCES)
	@cd "$(INNER_ROOT)" && golangci-lint run --fix ./...
	@cd "$(INNER_ROOT)/web" && pnpm exec prettier --write "src/**/*.{ts,tsx,css}" "*.{json,ts,html,mjs}" "{scripts,e2e}/*.mjs"
	@cd "$(INNER_ROOT)/web" && pnpm lint:fix

_check-format: dependencies ## Verify formatting without changing tracked sources.
	@cd "$(INNER_ROOT)" && unformatted="$$(gofmt -l $(_INNER_GO_SOURCES))"; if [ -n "$$unformatted" ]; then printf "Unformatted Go files:\n%s\n" "$$unformatted" >&2; exit 1; fi
	@cd "$(INNER_ROOT)/web" && pnpm exec prettier --check "src/**/*.{ts,tsx,css}" "*.{json,ts,html,mjs}" "{scripts,e2e}/*.mjs"

lint: web-build ## Run Go and frontend lint without modifying tracked sources.
	@cd "$(INNER_ROOT)" && golangci-lint run ./...
	@cd "$(INNER_ROOT)/web" && pnpm lint

test: test-go test-web ## Run Go tests and frontend type checks.

test-go: web-build ## Run Go tests after building the embedded frontend.
	@cd "$(INNER_ROOT)" && go test ./...

test-web: dependencies ## Run strict frontend type checks and unit tests directly inside the container.
	@cd "$(INNER_ROOT)/web" && pnpm typecheck
	@cd "$(INNER_ROOT)/web" && pnpm test

test-race: web-build ## Run Go tests with the race detector.
	@cd "$(INNER_ROOT)" && go test -race ./...

test-vite-guard: dependencies ## Verify the real Vite build refuses symlinked dist output.
	@bash "$(INNER_ROOT)/scripts/test-vite-guard.sh"

test-generation: dependencies ## Exercise generation, validation and drift detection on synthetic fixtures.
	@bash "$(INNER_ROOT)/scripts/test-generation.sh"

test-setup-go-modules: dependencies ## Verify dependency setup never mutates tracked module files.
	@bash "$(INNER_ROOT)/scripts/test-setup-go-modules.sh"

generate: dependencies ## Explicitly regenerate all OpenAPI and sqlc outputs after contract changes.
	@bash "$(INNER_ROOT)/scripts/generate.sh"

check-generated: dependencies ## Validate contracts and detect generation drift without modifying tracked sources.
	@bash "$(INNER_ROOT)/scripts/check-generated.sh"

check-compatibility: dependencies ## Compare automation with the latest published OpenAPI contract.
	@cd "$(INNER_ROOT)" && node --test web/scripts/check-compatibility.test.mjs
	@cd "$(INNER_ROOT)" && node web/scripts/check-compatibility.mjs

_vet: web-build ## Run Go vet without modifying module files.
	@cd "$(INNER_ROOT)" && go vet ./...

check: dependencies _check-format lint test test-vite-guard test-generation test-setup-go-modules check-generated build _vet ## Run inner formatting, lint, tests, validation, drift and production build.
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

.PHONY: dev urls status logs stop image destroy check-ci test-destroy-guard test-lifecycle test-image-smoke test-e2e
dev urls status logs stop image destroy check-ci test-destroy-guard test-lifecycle test-image-smoke test-e2e:
	@echo "error: $(MAKECMDGOALS) is a host lifecycle target; run it on the host through Compose" >&2; exit 1
