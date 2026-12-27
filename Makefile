# Moneyrows development lifecycle. Host targets use the pinned Compose image;
# only Docker lifecycle operations and shell regression tests run on the host.

SHELL := /bin/bash
.SHELLFLAGS := -euo pipefail -c

# Identity is derived from the canonical checkout path on the host, never from
# the environment. Command-line attempts to replace it fail before any recipe.
_IDENTITY_VARS := WORKTREE_ROOT WORKTREE_ID COMPOSE_PROJECT_NAME APP_HOST OIDC_HOST DEV_UID DEV_GID PNPM_STORE_VOLUME APP_PORT VITE_PORT OIDC_PORT GO_PORT _COMPOSE _WT_MAKEFILE_DIR _WT_IDENTITY_FILE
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

override _WT_IDENTITY_FILE := $(_WT_MAKEFILE_DIR)/.run/identity.mk
$(shell bash "$(_WT_MAKEFILE_DIR)/scripts/worktree-env.sh" --write-make)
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

.PHONY: setup
setup: ## Install frozen dependencies and initialize isolated development storage.
	@bash "$(WORKTREE_ROOT)/scripts/worktree-env.sh" --write-env
	@bash "$(WORKTREE_ROOT)/scripts/tls-cert.sh" "$(APP_HOST)" "$(OIDC_HOST)" "$(WORKTREE_ROOT)/.run/tls"
	@docker volume inspect "$(PNPM_STORE_VOLUME)" >/dev/null 2>&1 || \
		docker volume create --label moneyrows.shared=pnpm-store "$(PNPM_STORE_VOLUME)" >/dev/null
	@shared_label="$$(docker volume inspect --format '{{index .Labels "moneyrows.shared"}}' "$(PNPM_STORE_VOLUME)")"; \
		[ "$$shared_label" = "pnpm-store" ] || { echo "error: $(PNPM_STORE_VOLUME) is not the Moneyrows shared pnpm store" >&2; exit 1; }
	@$(_COMPOSE) build dev
	@$(_COMPOSE) run --rm --no-deps --user 0 dev bash -c ' \
		mkdir -p /go /data /app/web/node_modules /app/bin /app/tmp "/pnpm/store/$$DEV_UID" /tmp/home /tmp/pnpm; \
		printf "%s\n" "$$WORKTREE_ID" > /data/.moneyrows-worktree; \
		printf "%s\n" "$$WORKTREE_ROOT" > /data/.moneyrows-path; \
		chown -R "$$DEV_UID:$$DEV_GID" /go /data /app/web/node_modules /app/bin /app/tmp "/pnpm/store/$$DEV_UID" /tmp/home /tmp/pnpm'
	@$(_RUN_DEV) setup
	@echo "Setup complete for $(COMPOSE_PROJECT_NAME). Run 'make dev' to start services."

.PHONY: web-build
web-build: setup ## Build ignored Vite assets before Go embedding or tests.
	@$(_RUN_DEV) web-build

##@ Development

.PHONY: dev
dev: web-build ## Start Air, Vite HMR and mock OIDC; wait for real HTTPS/proxy readiness.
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
fmt: setup ## Apply Go and Prettier formatting inside the development image.
	@$(_RUN_DEV) fmt

.PHONY: _check-format
_check-format: setup ## Verify formatting without changing tracked sources.
	@$(_RUN_DEV) _check-format

.PHONY: test
test: setup ## Run Go tests and frontend type checks inside the development image.
	@$(_RUN_DEV) test

.PHONY: test-go
test-go: setup ## Run Go tests after building the embedded frontend.
	@$(_RUN_DEV) test-go

.PHONY: test-web
test-web: setup ## Run strict frontend type checks inside the development image.
	@$(_RUN_DEV) test-web

.PHONY: test-race
test-race: setup ## Run Go tests with the race detector.
	@$(_RUN_DEV) test-race

.PHONY: _vet
_vet: setup ## Run Go vet without modifying module files.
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
check: setup ## Run inner quality checks and host-only safety regressions.
	@$(_RUN_DEV) check
	@bash "$(WORKTREE_ROOT)/scripts/test-destroy-guard.sh"
	@bash "$(WORKTREE_ROOT)/scripts/test-lifecycle.sh"
	@echo "All applicable checks passed; tracked sources were not formatted by this target."

##@ Build

.PHONY: build
build: setup ## Build the production executable with embedded frontend assets.
	@$(_RUN_DEV) build

.PHONY: image
image: ## Build the production OCI image from the host.
	@docker build --target production --tag "moneyrows:local-$(WORKTREE_ID)" "$(WORKTREE_ROOT)"
	@echo "Built moneyrows:local-$(WORKTREE_ID)"

##@ Cleanup

.PHONY: clean
clean: ## Remove ignored build outputs while preserving data and dependencies.
	@for path in bin tmp web/dist; do \
		[ ! -L "$(WORKTREE_ROOT)/$$path" ] || { echo "error: refusing symlink $(WORKTREE_ROOT)/$$path" >&2; exit 1; }; \
	done
	@rm -rf -- "$(WORKTREE_ROOT)/bin" "$(WORKTREE_ROOT)/tmp" "$(WORKTREE_ROOT)/web/dist"
	@echo "Build outputs removed; development data preserved."

.PHONY: destroy
destroy: ## Remove only positively identified resources for this checkout.
	@bash "$(WORKTREE_ROOT)/scripts/destroy.sh"

endif
