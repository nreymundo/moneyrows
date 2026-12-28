# Moneyrows development lifecycle. Host targets use the pinned Compose image;
# only Docker lifecycle operations and shell regression tests run on the host.

SHELL := /bin/bash
.SHELLFLAGS := -euo pipefail -c

# Identity is derived from the canonical checkout path on the host, never from
# the environment. Command-line attempts to replace it fail before any recipe.
_IDENTITY_VARS := WORKTREE_ROOT WORKTREE_ID COMPOSE_PROJECT_NAME APP_HOST OIDC_HOST DEV_UID DEV_GID PNPM_STORE_VOLUME APP_PORT VITE_PORT OIDC_PORT GO_PORT _COMPOSE _WT_MAKEFILE_DIR _WT_IDENTITY_FILE INNER_ROOT
_IDENTITY_OVERRIDES := $(foreach v,$(_IDENTITY_VARS),$(if $(filter command line,$(origin $(v))),$(v)))
ifneq ($(strip $(_IDENTITY_OVERRIDES)),)
$(error Refusing to override derived worktree identity: $(strip $(_IDENTITY_OVERRIDES)))
endif

override _WT_MAKEFILE_DIR := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))

# The development image sets MONEYROWS_IN_CONTAINER=1. In that mode no host
# identity script, Docker command, or host lifecycle target is evaluated.
ifeq ($(MONEYROWS_IN_CONTAINER),1)
include $(_WT_MAKEFILE_DIR)/scripts/inner.mk
else

# Refuse a symlinked .run before any identity write can follow it.
ifeq ($(shell test -L "$(_WT_MAKEFILE_DIR)/.run" && echo yes),yes)
$(error Refusing symlinked .run directory; remove the symlink and rerun)
endif

# Refuse symlinked build output paths before any container build can write
# through them. The checkout is bind-mounted into the container, so a
# symlinked web, web/dist, tmp or bin on the host is equally symlinked
# inside and could redirect Vite's emptyOutDir or go build into persistent
# data volumes.
_HOST_SYMLINK_CHECK := $(shell \
	for path in "$(_WT_MAKEFILE_DIR)/web" "$(_WT_MAKEFILE_DIR)/web/dist" "$(_WT_MAKEFILE_DIR)/tmp" "$(_WT_MAKEFILE_DIR)/bin"; do \
		if [ -L "$$path" ]; then printf '%s\n' "$$path"; fi; \
	done)
ifneq ($(strip $(_HOST_SYMLINK_CHECK)),)
$(error Refusing symlinked build output path(s): $(strip $(_HOST_SYMLINK_CHECK)); remove the symlink(s) and rerun)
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

export WORKTREE_ROOT WORKTREE_ID COMPOSE_PROJECT_NAME APP_HOST OIDC_HOST
export DEV_UID DEV_GID PNPM_STORE_VOLUME

override _COMPOSE := docker compose --project-name "$(COMPOSE_PROJECT_NAME)" --project-directory "$(WORKTREE_ROOT)" --file "$(WORKTREE_ROOT)/compose.yaml"
_RUN_DEV = $(_COMPOSE) run --rm --no-deps dev make --no-print-directory

.DEFAULT_GOAL := help

##@ General

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_-]+:.*?##/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)

##@ Setup

# Host preparation never opens the development database: it generates TLS
# material, builds the development image and preflights the isolated volumes.
.PHONY: _host-prepare
_host-prepare:
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --write-env
	@bash "$(WORKTREE_ROOT)/scripts/tls-cert.sh" "$(APP_HOST)" "$(OIDC_HOST)" "$(WORKTREE_ROOT)/.run/tls"
	@$(_COMPOSE) build dev
	@bash "$(WORKTREE_ROOT)/scripts/setup-storage.sh"

.PHONY: prepare
prepare: _host-prepare ## Prepare host state and install frozen dependencies without opening development storage.
	@$(_RUN_DEV) dependencies

.PHONY: setup
setup: _host-prepare ## Install frozen dependencies and initialize missing development storage.
	@$(_RUN_DEV) setup
	@echo "Setup complete for $(COMPOSE_PROJECT_NAME). Run 'make dev' to start services."

.PHONY: web-build
web-build: prepare ## Build ignored Vite assets before Go embedding or tests.
	@$(_RUN_DEV) web-build

##@ Database

.PHONY: reset
reset: _host-prepare ## Destroy and reinitialize this worktree's development database (dev-only, destructive).
	@$(_RUN_DEV) reset

##@ Generation

.PHONY: generate
generate: prepare ## Regenerate committed OpenAPI and sqlc sources after contract changes.
	@$(_RUN_DEV) generate

.PHONY: sqlc-vet
sqlc-vet: prepare ## Validate SQL queries against the schema with sqlc vet.
	@$(_RUN_DEV) sqlc-vet

##@ Development

.PHONY: dev
dev: setup web-build ## Start Air, Vite HMR and mock OIDC; wait for real HTTPS/proxy readiness.
	@$(_COMPOSE) up -d
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --assign
	@bash "$(WORKTREE_ROOT)/scripts/dev-ready.sh"
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --urls

.PHONY: urls
urls: ## Print addresses from the actual Docker port assignments.
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --urls

.PHONY: status
status: ## Report Compose service state.
	@$(_COMPOSE) ps

.PHONY: logs
logs: ## Follow development service logs.
	@$(_COMPOSE) logs -f

.PHONY: stop
stop: ## Stop services while preserving dependencies and data.
	@$(_COMPOSE) stop
	@echo "Services stopped; isolated data and dependencies preserved."

##@ Quality

.PHONY: fmt
fmt: prepare ## Apply formatting and safe lint fixes inside the development image.
	@$(_RUN_DEV) fmt

.PHONY: lint
lint: prepare ## Run Go and frontend lint inside the development image.
	@$(_RUN_DEV) lint

.PHONY: check-generated
check-generated: prepare ## Validate contracts and detect generation drift without modifying tracked sources.
	@$(_RUN_DEV) check-generated

.PHONY: _check-format
_check-format: prepare ## Verify formatting without changing tracked sources.
	@$(_RUN_DEV) _check-format

.PHONY: test
test: prepare ## Run Go tests and frontend type checks inside the development image.
	@$(_RUN_DEV) test

.PHONY: test-go
test-go: prepare ## Run Go tests after building the embedded frontend.
	@$(_RUN_DEV) test-go

.PHONY: test-web
test-web: prepare ## Run strict frontend type checks inside the development image.
	@$(_RUN_DEV) test-web

.PHONY: test-race
test-race: prepare ## Run Go tests with the race detector.
	@$(_RUN_DEV) test-race

.PHONY: _vet
_vet: prepare ## Run Go vet without modifying module files.
	@$(_RUN_DEV) _vet

.PHONY: test-destroy-guard
test-destroy-guard: ## Exercise destroy refusal in a disposable fake-Docker checkout.
	@bash "$(WORKTREE_ROOT)/scripts/test-destroy-guard.sh"

.PHONY: test-lifecycle
test-lifecycle: ## Exercise inner Make, env ownership and TLS regressions.
	@bash "$(WORKTREE_ROOT)/scripts/test-lifecycle.sh"

.PHONY: test-image-smoke
test-image-smoke: ## Smoke-test the production image on loopback with a read-only root.
	@bash "$(WORKTREE_ROOT)/scripts/test-image-smoke.sh"

.PHONY: check
check: prepare ## Run inner quality checks and host-only safety regressions.
	@$(_RUN_DEV) check
	@bash "$(WORKTREE_ROOT)/scripts/test-destroy-guard.sh"
	@bash "$(WORKTREE_ROOT)/scripts/test-lifecycle.sh"
	@bash "$(WORKTREE_ROOT)/scripts/test-ci-aggregate.sh"
	@echo "All applicable checks passed; tracked sources were not formatted by this target."

.PHONY: check-ci
check-ci: check ## Reproduce every CI check locally, including race tests and the production image smoke test.
	@$(_RUN_DEV) test-race
	@bash "$(WORKTREE_ROOT)/scripts/test-image-smoke.sh"
	@echo "All CI-equivalent checks passed."

##@ Build

.PHONY: build
build: prepare ## Build the production executable with embedded frontend assets.
	@$(_RUN_DEV) build

.PHONY: image
image: ## Build the production OCI image from the host.
	@docker build --target production --tag "moneyrows:local-$(WORKTREE_ID)" "$(WORKTREE_ROOT)"
	@echo "Built moneyrows:local-$(WORKTREE_ID)"

##@ Cleanup

.PHONY: clean
clean: ## Remove ignored build outputs while preserving data and dependencies.
	@bash "$(WORKTREE_ROOT)/scripts/clean.sh"

.PHONY: destroy
destroy: ## Remove only positively identified resources for this checkout.
	@bash "$(WORKTREE_ROOT)/scripts/destroy.sh"

endif
