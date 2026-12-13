.PHONY: help install format format-check lint typecheck test precommit build openapi \
	dev-build dev-up dev-seed dev-down dev-reset dev-ps dev-logs dev-tunnel-url

YARN ?= corepack yarn
# Base for format-check: only files changed since it are checked, so legacy
# unformatted files do not block unrelated work.
BASE ?= $(shell git merge-base HEAD origin/main 2>/dev/null || git merge-base HEAD main 2>/dev/null)

help: ## Show this help message
	@grep -E '^[a-zA-Z0-9_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

install: ## Install backend and frontend dependencies
	cd backend && go mod download
	cd frontend && $(YARN) install --frozen-lockfile

format: ## gofmt Go files changed since BASE
	@files=$$(git diff --name-only --diff-filter=d $(BASE) -- 'backend/*.go'; git ls-files --others --exclude-standard -- 'backend/*.go'); \
	[ -z "$$files" ] || gofmt -w $$files

format-check: ## Fail if Go files changed since BASE are not gofmt-clean
	@files=$$(git diff --name-only --diff-filter=d $(BASE) -- 'backend/*.go'; git ls-files --others --exclude-standard -- 'backend/*.go'); \
	bad=$$([ -z "$$files" ] || gofmt -l $$files); \
	if [ -n "$$bad" ]; then echo "Not gofmt-clean:"; echo "$$bad"; exit 1; fi

lint: ## go vet + eslint
	cd backend && go vet ./...
	cd frontend && npx eslint --max-warnings=0 src

typecheck: ## TypeScript type check
	cd frontend && npx tsc --noEmit

test: ## Backend and frontend unit tests
	cd backend && go test ./...
	cd frontend && $(YARN) test

openapi: ## Regenerate docs/openapi.json and the frontend's API types from the huma operations
	cd backend && go run ./cmd/openapi ../docs/openapi.json
	cd frontend && $(YARN) openapi

precommit: format-check lint typecheck test ## All checks except E2E

build: ## Build backend binary and frontend bundle
	cd backend && go build -o meerkat .
	cd frontend && REACT_APP_API_URL= $(YARN) build

# --- Dev stage: Meerkat in Docker plus Baikal, Radicale, Nextcloud, Immich, Mailpit ---
# Guide: docs/development/dev-stack.md. Pick servers with PROFILES, e.g.
#   make dev-up PROFILES="carddav immich"     (all: carddav nextcloud immich tunnel)
PROFILES ?= carddav
DEV_COMPOSE = docker compose -f docker-compose.dev.yml
DEV_PROFILES = $(foreach p,$(PROFILES),--profile $(p))

dev-build: ## Build the dev stage's Meerkat image from the working tree
	scripts/dev-stack/build-image.sh

dev-up: dev-build ## Start the dev stage (PROFILES="carddav nextcloud immich tunnel") and seed it
	$(DEV_COMPOSE) $(DEV_PROFILES) up -d --no-build --wait
	scripts/dev-stack/seed.sh
	@echo "Meerkat http://localhost:7400 (demo / test_12345), Mailpit http://localhost:7425"

dev-seed: ## Seed the running dev stage again (idempotent)
	scripts/dev-stack/seed.sh

dev-down: ## Stop the dev stage, keep its data
	$(DEV_COMPOSE) --profile '*' down

dev-reset: ## Stop the dev stage and delete all of its data
	$(DEV_COMPOSE) --profile '*' down -v
	rm -f .dev-stack.env

dev-ps: ## Show the dev stage's services
	$(DEV_COMPOSE) --profile '*' ps

dev-logs: ## Follow dev stage logs (S=meerkat for one service)
	$(DEV_COMPOSE) --profile '*' logs -f $(S)

dev-tunnel-url: ## Print the public HTTPS URL of the tunnel profile
	@$(DEV_COMPOSE) --profile tunnel logs tunnel 2>&1 | grep -o 'https://[a-z0-9-]*\.trycloudflare\.com' | tail -1
