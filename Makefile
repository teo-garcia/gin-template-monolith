.PHONY: help dev build start start-prod tools lint lint-check lint-sync format format-check \
        test test-integration coverage coverage-integration check db-migrate db-deploy \
        db-rollback db-seed db-version docker-dev docker-build clean

# Pinned so a Renovate bump to the linter is a reviewable change, not a
# surprise diff in CI.
GOLANGCI_LINT_VERSION ?= v2.15.0

BIN_DIR      := $(CURDIR)/bin
GOLANGCI_LINT := $(BIN_DIR)/golangci-lint
GOLANGCI_LINT_CACHE ?= $(CURDIR)/.cache/golangci-lint
LINT_CONFIG  := .golangci.yml
LINT_OVERLAY := golangci.overrides.yml
BINARY       := $(BIN_DIR)/api

export GOLANGCI_LINT_CACHE

ENV_FILE ?= .env
# Export the env file into the recipe's environment without leaking it into
# make's own variables.
RUN_WITH_ENV = set -a; [ ! -f "$(ENV_FILE)" ] || . "./$(ENV_FILE)"; set +a;

GO_LDFLAGS := -s -w

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-18s\033[0m %s\n", $$1, $$2}'

## --- Run -------------------------------------------------------------------

dev: ## Start the API with the local env file
	@$(RUN_WITH_ENV) go run ./cmd/api

build: ## Build the production binary into ./bin
	go build -trimpath -ldflags "$(GO_LDFLAGS)" -o $(BINARY) ./cmd/api

start: build ## Run the production binary
	@$(RUN_WITH_ENV) exec $(BINARY)

start-prod: start ## Alias for start

## --- Quality ---------------------------------------------------------------

$(GOLANGCI_LINT): Makefile go.mod
	GOBIN=$(BIN_DIR) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

tools: $(GOLANGCI_LINT) ## Install pinned dev tools into ./bin

# Lint and format settings come from golangci-config-shared. The generated file
# is gitignored build output; put repo-specific rules in $(LINT_OVERLAY).
$(LINT_CONFIG): go.mod $(wildcard $(LINT_OVERLAY))
	go tool golangci-config-path --out $(LINT_CONFIG) --overlay $(LINT_OVERLAY)

lint-sync: ## Regenerate .golangci.yml from golangci-config-shared
	@rm -f $(LINT_CONFIG)
	@$(MAKE) --no-print-directory $(LINT_CONFIG)

lint: lint-check ## Alias for lint-check

lint-check: $(GOLANGCI_LINT) $(LINT_CONFIG) ## Run linters
	$(GOLANGCI_LINT) run --enable forbidigo --config $(LINT_CONFIG) ./...

format: $(GOLANGCI_LINT) $(LINT_CONFIG) ## Apply gofumpt + gci
	$(GOLANGCI_LINT) fmt --config $(LINT_CONFIG) ./...

format-check: $(GOLANGCI_LINT) $(LINT_CONFIG) ## Verify formatting without writing
	$(GOLANGCI_LINT) fmt --diff --config $(LINT_CONFIG) ./...

## --- Test ------------------------------------------------------------------

# Canonical test and coverage flags come from gotest-config-shared, so the
# runner never drifts from the portfolio contract.
GOTEST_ARGS = $(shell go tool gotest-config-path --args)

test: ## Run unit tests (no infrastructure required)
	go test -race -shuffle=on ./...

# Only the explicit integration targets may load a database address. CI sets
# TEST_DATABASE_URL directly. A local .env.test uses the app's DATABASE_URL.
LOAD_TEST_DB = set -eu; unset DATABASE_URL; \
	if [ -z "$${TEST_DATABASE_URL:-}" ]; then \
		test -s .env.test || { echo "Set TEST_DATABASE_URL or configure .env.test" >&2; exit 1; }; \
		. ./.env.test; export TEST_DATABASE_URL="$${DATABASE_URL:?Missing DATABASE_URL in .env.test}"; \
	fi;

test-integration: ## Run tests against a dedicated PostgreSQL test database
	@$(LOAD_TEST_DB) go test -count=1 -race -tags=integration ./...

# Each package's test binary writes its own copy of every block under
# -coverpkg=./..., so the profile holds the same block many times. gotest-cover
# sums raw blocks, which would inflate the denominator and report a fraction of
# the real figure, so the duplicates are merged (counts summed) first.
# TODO: drop the merge once gotest-config-shared merges duplicate blocks itself.

# gotest-cover applies the exclusions Go cannot express (cmd mains, seed,
# migrations, generated code, tests), then writes the text, lcov, and html
# reporters the portfolio coverage contract requires.
coverage: ## Run unit coverage without a database
coverage-integration: ## Include the PostgreSQL repository in coverage
coverage: COVER_TEST = go test
coverage-integration: COVER_TEST = @$(LOAD_TEST_DB) go test -tags=integration
coverage coverage-integration:
	@mkdir -p coverage
	$(COVER_TEST) $(GOTEST_ARGS)
	@awk 'NR==1 {print; next} {k=$$1" "$$2; if (!(k in c)) o[++n]=k; c[k]+=$$3} END {for (i=1;i<=n;i++) print o[i], c[o[i]]}' \
		coverage/coverage.out > coverage/coverage.merged && mv coverage/coverage.merged coverage/coverage.out
	go tool gotest-cover

check: lint-check format-check test coverage ## Single CI gate: lint + format + test + coverage

## --- Database --------------------------------------------------------------

db-migrate: ## Apply pending migrations locally
	@$(RUN_WITH_ENV) go run ./cmd/migrate up

db-deploy: ## Apply pending migrations (pre-deploy step; idempotent)
	@$(RUN_WITH_ENV) go run ./cmd/migrate up

db-rollback: ## Roll back all migrations (local/test only)
	@$(RUN_WITH_ENV) go run ./cmd/migrate down

db-version: ## Print the current schema version
	@$(RUN_WITH_ENV) go run ./cmd/migrate version

db-seed: ## Load deterministic sample data
	@$(RUN_WITH_ENV) go run ./cmd/seed

## --- Docker ----------------------------------------------------------------

docker-dev: ## Start the full development stack
	docker compose up --build

docker-build: ## Build the production image
	docker build -f docker/Dockerfile -t gin-template-monolith .

clean: ## Remove build artifacts
	rm -rf bin coverage $(LINT_CONFIG)
