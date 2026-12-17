# Company Records Service. Every check runs through a target here; CI calls the same
# targets, so a local run and CI apply the same flags.

-include .env

APP_NAME      ?= company-records
APP_ENV       ?= dev
GO            ?= go
BUILD_VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

export GOPRIVATE ?= github.com/BCBP-SOLUTIONS-FZC-LLC/*
export GONOSUMDB ?= github.com/BCBP-SOLUTIONS-FZC-LLC/*

# Docker socket for testcontainers-go (Docker Desktop on a Mac uses a user socket).
DOCKER_SOCKET := $(shell [ -S /Users/$(USER)/.docker/run/docker.sock ] && echo unix:///Users/$(USER)/.docker/run/docker.sock || echo unix:///var/run/docker.sock)
export DOCKER_HOST ?= $(DOCKER_SOCKET)

# Test tiers. Unit tests sit beside the code and need no tag or Docker. The
# postgres tier uses the integration tag and testcontainers (PostgreSQL 19).
TEST_POSTGRES_PKGS := ./test/postgres/...
TEST_POSTGRES_PARALLEL ?= 4
# make test-ci splits test/postgres into this many processes, each with its own container.
POSTGRES_SHARDS ?= 4
ALL_TEST_TAGS := integration

COVER_PKG_LIST := $(shell $(GO) list ./internal/... 2>/dev/null | grep -v -e /sqlcgen -e /port/mocks | tr '\n' ',' | sed 's/,$$//')
COVERAGE_THRESHOLD ?= 95

# The alert rules of LLD §7.4 and their promtool tests.
ALERTS_DIR := deploy/alerts

SCHEMA_GOV_IMAGE    ?= ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:0.5
SCHEMA_GOV_PLATFORM ?= linux/amd64

.PHONY: help
help:
	@echo "make setup             copy .env-example to .env and install the git hooks"
	@echo "make install-hooks     install the git hooks"
	@echo "make tidy | mod-verify  go mod tidy | go mod verify"
	@echo "make fmt | fmt-check   gofmt the tree | fail on unformatted files"
	@echo "make vet | lint        go vet | golangci-lint, each with and without the test tags"
	@echo "make arch-lint         enforce .go-arch-lint.yml (layering)"
	@echo "make sqlc | sqlc-check generate the query code | fail when it is stale"
	@echo "make mocks | generate  generate the port mocks | sqlc and mocks together"
	@echo "make platform-guards   the guard scans CI runs: platform libraries, test rules, go.mod, doc headings"
	@echo "make test              unit and postgres tiers"
	@echo "make test-unit         unit tests only (no Docker)"
	@echo "make test-postgres     schema, row-level security, trigger and repository tests (Docker)"
	@echo "make test-stable       repeat the tests changed since origin/main five times; -race on unit packages (Docker)"
	@echo "make test-ci           every tier with merged coverage; -race on unit packages"
	@echo "make cover-check-pkg   fail when a package is below $(COVERAGE_THRESHOLD)% (after test-ci)"
	@echo "make alerts-check      promtool check and test of the alert rules"
	@echo "make extract-schemas   write the event schemas from the AsyncAPI file"
	@echo "make schema-validate   validate the AsyncAPI file and event schemas"
	@echo "make vuln-check        govulncheck"
	@echo "make build             build server, jobs and migrate"
	@echo "make clean             remove bin and coverage output"
	@echo "make docker-up | down  start | stop the local stack"
	@echo "make dev-secrets       write the local secret files the stack and .env point at"
	@echo "make migrate           apply the outbox, audit and service migrations (reads .env)"
	@echo "make run               migrate, then start the server (reads .env)"
	@echo "make ci                the CI gate"

# ---------------------------------------------------------------- setup

.PHONY: setup
setup:
	@test -f .env || cp .env-example .env
	@$(MAKE) --no-print-directory install-hooks

.PHONY: install-hooks
install-hooks:
	@mkdir -p .git/hooks
	@cp .githooks/pre-commit .git/hooks/pre-commit && chmod +x .git/hooks/pre-commit
	@cp .githooks/pre-push .git/hooks/pre-push && chmod +x .git/hooks/pre-push
	@echo "git hooks installed"

# ---------------------------------------------------------------- go basics

.PHONY: tidy
tidy:
	$(GO) mod tidy

.PHONY: fmt
fmt:
	@gofmt -l -w $$(find . -name '*.go' -not -path './vendor/*')

.PHONY: fmt-check
fmt-check:
	@unformatted=$$(gofmt -l . 2>/dev/null); \
	if [ -n "$$unformatted" ]; then echo "unformatted files:"; echo "$$unformatted"; exit 1; fi
	@echo "gofmt: all files formatted"

.PHONY: vet
vet:
	$(GO) vet ./...
	$(GO) vet -tags=$(ALL_TEST_TAGS) ./...

.PHONY: lint
lint:
	$(GO) tool golangci-lint run ./...
	$(GO) tool golangci-lint run --build-tags=$(ALL_TEST_TAGS) ./...

.PHONY: arch-lint
arch-lint:
	bash .github/scripts/arch-lint.sh

.PHONY: mod-verify
mod-verify:
	$(GO) mod verify

.PHONY: vuln-check
vuln-check:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...

# ---------------------------------------------------------------- code generation

.PHONY: sqlc
sqlc:
	sqlc generate

.PHONY: sqlc-check
sqlc-check:
	sqlc diff

# Port mocks: one generated file per port file, never written by hand.
PORT_FILES := $(filter-out %_test.go,$(wildcard internal/core/port/*.go))

.PHONY: mocks
mocks:
	@rm -rf internal/core/port/mocks
	@for f in $(PORT_FILES); do \
		$(GO) tool mockgen -source=$$f -destination=internal/core/port/mocks/$$(basename $$f) -package=mocks || exit 1; \
	done

.PHONY: platform-guards
platform-guards:
	@bash .github/scripts/check-database-access.sh
	@bash .github/scripts/check-events-platform.sh
	@bash .github/scripts/check-forbidden-events-bypass.sh
	@bash .github/scripts/check-outbox-access.sh
	@bash .github/scripts/check-metric-naming.sh
	@bash .github/scripts/check-test-rules.sh
	@bash .github/scripts/check-go-mod.sh
	@bash .github/scripts/check-doc-headings.sh
	@bash .github/scripts/check-image-pins.sh

.PHONY: generate
generate: sqlc mocks

.PHONY: mocks-check
mocks-check:
	@rm -rf .mockcheck && cp -R internal/core/port/mocks .mockcheck
	@$(MAKE) --no-print-directory mocks
	@diff -r .mockcheck internal/core/port/mocks >/dev/null; s=$$?; rm -rf internal/core/port/mocks; \
		mv .mockcheck internal/core/port/mocks; [ $$s -eq 0 ] || (echo "port mocks are stale: run make mocks" && exit 1)

# ---------------------------------------------------------------- tests

.coverage:
	@mkdir -p .coverage

.PHONY: test-unit
test-unit:
	$(GO) test ./... -count=1 -timeout 180s

.PHONY: test-postgres
test-postgres:
	$(GO) test $(TEST_POSTGRES_PKGS) -tags=integration -count=1 -timeout 900s -parallel $(TEST_POSTGRES_PARALLEL)

.PHONY: test-stable
test-stable:
	@TEST_POSTGRES_PARALLEL=$(TEST_POSTGRES_PARALLEL) STABLE_TAGS=$(ALL_TEST_TAGS) bash .github/scripts/test-stable.sh

.PHONY: test
test:
	$(MAKE) --no-print-directory test-unit
	$(MAKE) --no-print-directory test-postgres

POSTGRES_SHARD_TARGETS := $(addprefix _test-postgres-shard-,$(shell seq 1 $(POSTGRES_SHARDS)))

# Routers built in tests start the platform tracer, whose default exporter would dial localhost:4317 for the whole run.
test-ci test-postgres test-stable: export OTEL_TRACES_EXPORTER ?= none

# The unit tier runs with the race detector; the Docker tier runs without it here to halve its time.
DOCKER_TIER_RACE ?=

.PHONY: _test-unit-ci _test-postgres-ci $(POSTGRES_SHARD_TARGETS)
_test-unit-ci: | .coverage
	$(GO) test ./... -race -count=1 -timeout 300s -coverpkg=$(COVER_PKG_LIST) -coverprofile=.coverage/unit.out
_test-postgres-ci: $(POSTGRES_SHARD_TARGETS)
$(POSTGRES_SHARD_TARGETS): _test-postgres-shard-%: | .coverage
	@GO=$(GO) RACE=$(DOCKER_TIER_RACE) COVERPKG=$(COVER_PKG_LIST) bash .github/scripts/test-postgres-shard.sh $* $(POSTGRES_SHARDS) .coverage/postgres-$*.out

.PHONY: test-ci
test-ci: | .coverage
	@rm -f .coverage/*.out
	$(MAKE) --no-print-directory -j$(shell echo $$(($(POSTGRES_SHARDS) + 2))) _test-unit-ci _test-postgres-ci
	python3 .github/scripts/merge_coverage.py .coverage/*.out > coverage.out

.PHONY: cover-check-pkg
cover-check-pkg:
	@test -f coverage.out || { echo "coverage.out is missing: run make test-ci"; exit 1; }
	python3 .github/scripts/cover_check_pkg.py coverage.out $(COVERAGE_THRESHOLD)

.PHONY: cover
cover: test-ci
	$(GO) tool cover -html=coverage.out

# ---------------------------------------------------------------- contracts and operations

.PHONY: alerts-check
alerts-check:
	promtool check rules $(ALERTS_DIR)/company_records_alerts.yaml
	promtool test rules $(ALERTS_DIR)/company_records_alerts_test.yaml

.PHONY: extract-schemas
extract-schemas:
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" -v "$(CURDIR)":/workspace "$(SCHEMA_GOV_IMAGE)" \
	  extract --asyncapi api/asyncapi.yaml --schema-dir internal/adapter/outbound/eventbus/schemas

.PHONY: schema-validate
schema-validate:
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" -v "$(CURDIR)":/workspace "$(SCHEMA_GOV_IMAGE)" \
	  validate --asyncapi api/asyncapi.yaml --schema-dir internal/adapter/outbound/eventbus/schemas

# ---------------------------------------------------------------- build and run

.PHONY: build
build:
	@mkdir -p bin
	$(GO) build -ldflags "-X github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot.BuildVersion=$(BUILD_VERSION)" -o bin/server ./cmd/server
	$(GO) build -ldflags "-X github.com/BCBP-SOLUTIONS-FZC-LLC/company-records/cmd/internal/boot.BuildVersion=$(BUILD_VERSION)" -o bin/jobs ./cmd/jobs
	$(GO) build -o bin/migrate ./cmd/migrate

.PHONY: docker-up
docker-up:
	docker compose up -d --wait

.PHONY: docker-down
docker-down:
	docker compose down

.PHONY: dev-secrets
dev-secrets:
	bash scripts/dev-secrets.sh

.PHONY: migrate
migrate:
	bash -c 'set -a && source .env && set +a && $(GO) run ./cmd/migrate'

.PHONY: run
run: migrate
	bash -c 'set -a && source .env && set +a && $(GO) run ./cmd/server'

.PHONY: clean
clean:
	rm -rf bin .coverage coverage.out

# ---------------------------------------------------------------- gates

.PHONY: check
check: fmt-check vet lint arch-lint platform-guards sqlc-check mocks-check test-unit

.PHONY: ci
ci: tidy fmt-check vet lint arch-lint platform-guards sqlc-check mocks-check test-ci cover-check-pkg alerts-check build
