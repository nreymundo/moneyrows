SHELL := /bin/bash
.SHELLFLAGS := -euo pipefail -c

_IDENTITY_VARS := WORKTREE_ROOT WORKTREE_ID COMPOSE_PROJECT_NAME APP_HOST OIDC_HOST DEV_UID DEV_GID PNPM_STORE_VOLUME APP_PORT VITE_PORT OIDC_PORT GO_PORT _COMPOSE _WT_MAKEFILE_DIR _WT_IDENTITY_FILE INNER_ROOT
_IDENTITY_OVERRIDES := $(foreach v,$(_IDENTITY_VARS),$(if $(filter command line,$(origin $(v))),$(v)))
ifneq ($(strip $(_IDENTITY_OVERRIDES)),)
$(error Refusing to override derived worktree identity: $(strip $(_IDENTITY_OVERRIDES)))
endif

override _WT_MAKEFILE_DIR := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))
_SYMLINK_CHECK = $(shell \
	for path in "$(_WT_MAKEFILE_DIR)/web" "$(_WT_MAKEFILE_DIR)/web/dist" "$(_WT_MAKEFILE_DIR)/tmp" "$(_WT_MAKEFILE_DIR)/bin"; do \
		if [ -L "$$path" ]; then printf '%s\n' "$$path"; fi; \
	done)
_HELP = awk 'BEGIN {FS = ":.*\#\#"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z0-9_-]+:.*?\#\#/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 } /^\#\#@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)
.DEFAULT_GOAL := help

ifeq ($(MONEYROWS_IN_CONTAINER),1)
include $(_WT_MAKEFILE_DIR)/scripts/inner.mk
else

ifeq ($(shell test -L "$(_WT_MAKEFILE_DIR)/.run" && echo yes),yes)
$(error Refusing symlinked .run directory; remove the symlink and rerun)
endif

ifneq ($(strip $(_SYMLINK_CHECK)),)
$(error Refusing symlinked build output path(s): $(strip $(_SYMLINK_CHECK)); remove the symlink(s) and rerun)
endif

override _WT_IDENTITY_FILE := $(_WT_MAKEFILE_DIR)/.run/identity.mk
$(shell bash "$(_WT_MAKEFILE_DIR)/scripts/worktree-env.sh" --write-make)
ifneq ($(.SHELLSTATUS),0)
$(error Could not generate worktree identity; fix the error above and rerun)
endif
include $(_WT_IDENTITY_FILE)
ifeq ($(WORKTREE_ID),)
$(error Could not derive worktree identity; run make from a valid checkout)
endif

export WORKTREE_ROOT WORKTREE_ID COMPOSE_PROJECT_NAME APP_HOST OIDC_HOST DEV_UID DEV_GID PNPM_STORE_VOLUME

override _COMPOSE := docker compose --project-name "$(COMPOSE_PROJECT_NAME)" --project-directory "$(WORKTREE_ROOT)" --file "$(WORKTREE_ROOT)/compose.yaml"
_RUN_DEV = $(_COMPOSE) run --rm --no-deps dev make --no-print-directory

##@ General
.PHONY: help
help: ## Show this help.
	@$(_HELP)

##@ Setup
.PHONY: _host-prepare prepare setup reset web-build
_host-prepare:
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --write-env
	@bash "$(WORKTREE_ROOT)/scripts/tls-cert.sh" "$(APP_HOST)" "$(OIDC_HOST)" "$(WORKTREE_ROOT)/.run/tls"
	@$(_COMPOSE) build dev
	@bash "$(WORKTREE_ROOT)/scripts/setup-storage.sh"

prepare: _host-prepare ## Prepare host state and install frozen dependencies without opening development storage.
	@$(_RUN_DEV) dependencies

setup: _host-prepare ## Install frozen dependencies and initialize missing development storage.
	@$(_RUN_DEV) setup
	@echo "Setup complete for $(COMPOSE_PROJECT_NAME). Run 'make dev' to start services."

reset: _host-prepare ## Destroy and reinitialize this worktree's development database (dev-only, destructive).
	@$(_RUN_DEV) reset

web-build: ## Build ignored Vite assets before Go embedding or tests.

##@ Development
.PHONY: dev urls status logs stop
dev: setup web-build ## Start Air, Vite HMR and mock OIDC; wait for real HTTPS/proxy readiness.
	@rm -f "$(WORKTREE_ROOT)/.run/ports.env"
	@$(_COMPOSE) up -d
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --assign
	@bash "$(WORKTREE_ROOT)/scripts/dev-ready.sh"
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --urls

urls: ## Print addresses from the actual Docker port assignments.
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --urls

status: ## Report Compose service state.
	@$(_COMPOSE) ps

logs: ## Follow development service logs.
	@$(_COMPOSE) logs -f

stop: ## Stop services while preserving dependencies and data.
	@$(_COMPOSE) stop
	@echo "Services stopped; isolated data and dependencies preserved."

##@ Quality
.PHONY: fmt lint generate check-generated check-compatibility _check-format test test-go test-web test-race _vet
.PHONY: test-destroy-guard test-lifecycle test-image-smoke test-e2e check check-ci
fmt: ## Apply formatting and safe lint fixes inside the development image.
lint: ## Run Go and frontend lint inside the development image.
generate: ## Explicitly regenerate OpenAPI and sqlc outputs after contract changes.
check-generated: ## Validate contracts and detect generation drift without modifying tracked sources.
check-compatibility: ## Compare automation with the latest published OpenAPI contract.
_check-format: ## Verify formatting without changing tracked sources.
test: ## Run Go tests and frontend type checks inside the development image.
test-go: ## Run Go tests after building the embedded frontend.
test-web: ## Run strict frontend type checks inside the development image.
test-race: ## Run Go tests with the race detector.
_vet: ## Run Go vet without modifying module files.

test-destroy-guard: ## Exercise destroy refusal in a disposable fake-Docker checkout.
	@bash "$(WORKTREE_ROOT)/scripts/test-destroy-guard.sh"

test-lifecycle: ## Exercise inner Make, env ownership and TLS regressions.
	@bash "$(WORKTREE_ROOT)/scripts/test-lifecycle.sh"

test-image-smoke: ## Smoke-test the production image on loopback with a read-only root.
	@bash "$(WORKTREE_ROOT)/scripts/test-image-smoke.sh"

test-e2e: build ## Run browser E2E journeys against the production build in a disposable trusted HTTPS container.
	@bash "$(WORKTREE_ROOT)/scripts/test-e2e.sh"

check: prepare ## Run inner quality checks and host-only safety regressions.
	@$(_RUN_DEV) check
	@cd "$(WORKTREE_ROOT)" && pre-commit run --all-files --show-diff-on-failure
	@bash "$(WORKTREE_ROOT)/scripts/test-comment-lint.sh"
	@bash "$(WORKTREE_ROOT)/scripts/test-destroy-guard.sh"
	@bash "$(WORKTREE_ROOT)/scripts/test-lifecycle.sh"
	@bash "$(WORKTREE_ROOT)/scripts/test-ci-aggregate.sh"
	@echo "All applicable checks passed; tracked sources were not formatted by this target."

check-ci: check ## Reproduce every CI check locally, including race tests and the production image smoke test.
	@$(_RUN_DEV) check-compatibility test-race
	@bash "$(WORKTREE_ROOT)/scripts/test-image-smoke.sh"
	@bash "$(WORKTREE_ROOT)/scripts/test-e2e.sh"
	@echo "All CI-equivalent checks passed."

##@ Build
.PHONY: build image
build: ## Build the production executable with embedded frontend assets.

web-build fmt lint generate check-generated check-compatibility _check-format test test-go test-web test-race _vet build: prepare
	@$(_RUN_DEV) $@

image: ## Build the production OCI image from the host.
	@docker build --target production --build-arg VERSION="$(shell git -C "$(WORKTREE_ROOT)" rev-parse --short HEAD 2>/dev/null || echo unknown)" --tag "moneyrows:local-$(WORKTREE_ID)" "$(WORKTREE_ROOT)"
	@echo "Built moneyrows:local-$(WORKTREE_ID)"

##@ Cleanup
.PHONY: clean destroy
clean: ## Remove ignored build outputs while preserving data and dependencies.
	@bash "$(WORKTREE_ROOT)/scripts/clean.sh"

destroy: ## Remove only positively identified resources for this checkout.
	@bash "$(WORKTREE_ROOT)/scripts/destroy.sh"

endif
