# Infer PROJECT_NAME and PROJECT_ORG from git remote or directory path (NEVER hardcode)
PROJECT_NAME := $(shell git remote get-url origin 2>/dev/null | sed -E 's|^git@([^:]+):|https://\1/|; s|\.git$$||' | sed -E 's|.*/||' || basename "$$(pwd)")
PROJECT_ORG := $(shell git remote get-url origin 2>/dev/null | sed -E 's|^git@([^:]+):|https://\1/|; s|\.git$$||' | sed -E 's|.*/([^/]+)/[^/]+$$|\1|' || basename "$$(dirname "$$(pwd)")")

# Local builds: explicit user override > non-empty release.txt > short commit id.
VERSION ?= $(shell v=; [ -r release.txt ] && v=$$(tr -d '[:space:]' < release.txt); if [ -n "$$v" ]; then echo "$$v"; else git rev-parse --short=7 HEAD 2>/dev/null || echo devel; fi)

# Build info — BUILD_EPOCH is the single captured time source; BUILD_DATE is derived from it
BUILD_EPOCH := $(shell date -u +%s)
BUILD_DATE := $(shell date -u -d @$(BUILD_EPOCH) +"%Y-%m-%dT%H:%M:%SZ" 2>/dev/null || date -u -r $(BUILD_EPOCH) +"%Y-%m-%dT%H:%M:%SZ")
COMMIT_ID := $(shell git rev-parse --short=7 HEAD 2>/dev/null || echo "N/A")

# Official site URL (OPTIONAL - never guess or assume)
# Sources (in order of precedence):
#   1. File: site.txt in project root (single line, URL only)
#   2. Environment variable: OFFICIAL_SITE=<url>
#   3. Empty (self-hosted projects - users must use --server flag)
# NEVER infer from project name, domain, or any other source
OFFICIAL_SITE := $(shell [ -f site.txt ] && head -n 1 site.txt || echo "$${OFFICIAL_SITE:-}")

# Linker flags to embed build info
LDFLAGS := -s -w \
	-X 'main.Version=$(VERSION)' \
	-X 'main.CommitID=$(COMMIT_ID)' \
	-X 'main.BuildEpoch=$(BUILD_EPOCH)' \
	-X 'main.OfficialSite=$(OFFICIAL_SITE)'

# Debug builds keep symbols and source locations while disabling optimization and inlining.
DEBUG_LDFLAGS := \
	-X 'main.Version=$(VERSION)' \
	-X 'main.CommitID=$(COMMIT_ID)' \
	-X 'main.BuildEpoch=$(BUILD_EPOCH)' \
	-X 'main.OfficialSite=$(OFFICIAL_SITE)'
DEBUG_GCFLAGS := all=-N -l

INTERNAL_NAME := $(shell awk '/^[[:space:]]*internal_name:/ {print $$2; exit}' IDEA.md)
ifeq ($(strip $(INTERNAL_NAME)),)
INTERNAL_NAME := $(PROJECT_NAME)
endif
TMP_ROOT ?= $(if $(strip $(TMPDIR)),$(TMPDIR),$(HOME)/.local/tmp)
PROJECT_TMP_DIR ?= $(TMP_ROOT)/$(PROJECT_ORG)/$(INTERNAL_NAME)
PROJECT_TMP_DIR := $(abspath $(PROJECT_TMP_DIR))
PROJECT_ROOT := $(abspath $(CURDIR))
ifneq ($(filter $(PROJECT_ROOT) $(PROJECT_ROOT)/%,$(PROJECT_TMP_DIR)),)
$(error PROJECT_TMP_DIR must be outside the project checkout)
endif
ifneq ($(notdir $(PROJECT_TMP_DIR)),$(INTERNAL_NAME))
$(error PROJECT_TMP_DIR must end in the project internal name $(INTERNAL_NAME))
endif
ifneq ($(notdir $(patsubst %/,%,$(dir $(PROJECT_TMP_DIR)))),$(PROJECT_ORG))
$(error PROJECT_TMP_DIR parent must be the project organization $(PROJECT_ORG))
endif
# Go caches and outputs stay under the project's stable temporary root.
GO_CACHE ?= $(PROJECT_TMP_DIR)/go/mod
GO_BUILD ?= $(PROJECT_TMP_DIR)/go/build
# Size cap for the project-scoped Go compile cache in megabytes.
GO_BUILD_MAX_MB ?= 20480
# Run inside the toolchain container before any build or test work.
TRIM_GO_BUILD = { [ $$(du -sm $$GOCACHE | cut -f1) -lt $(GO_BUILD_MAX_MB) ] || go clean -cache; }
BINDIR := $(PROJECT_TMP_DIR)/go/bin
RELDIR := $(PROJECT_TMP_DIR)/go/release

# Build targets (space-separated — consumed by shell for-loops; all 8 platforms)
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 freebsd/amd64 freebsd/arm64

# Docker - Set REGISTRY for your image registry when needed
REGISTRY ?= ghcr.io/$(PROJECT_ORG)/$(PROJECT_NAME)

# Resource caps keep one build from starving concurrent builds on the same host
DOCKER_MEM  ?= 8g
DOCKER_CPUS ?= 2
DOCKER_CPUSET ?=
DOCKER_TIMEOUT ?= 3600
GO_TEST_PARALLELISM ?= 1

# Every Go toolchain run shares these bounded resource and lifetime options.
GO_DOCKER_RUN := timeout -k 30 $(DOCKER_TIMEOUT) docker run --rm --no-healthcheck \
	--name $(PROJECT_NAME)-$$(tr -dc 'a-z0-9' </dev/urandom | head -c8) \
	--memory=$(DOCKER_MEM) --cpus=$(DOCKER_CPUS) \
	--user $$(id -u):$$(id -g) \
	$(if $(strip $(DOCKER_CPUSET)),--cpuset-cpus=$(DOCKER_CPUSET)) \
	-v $(PWD):/app \
	-v $(PROJECT_TMP_DIR):$(PROJECT_TMP_DIR) \
	-v $(GO_CACHE):/usr/local/share/go/pkg/mod \
	-v $(GO_BUILD):/usr/local/share/go/cache \
	$(if $(filter /%,$(BINDIR)),-v $(BINDIR):$(BINDIR)) \
	$(if $(filter /%,$(RELDIR)),-v $(RELDIR):$(RELDIR)) \
	-w /app \
	-e PROJECT_TMP_DIR=$(PROJECT_TMP_DIR) \
	-e GOMODCACHE=/usr/local/share/go/pkg/mod \
	-e GOCACHE=/usr/local/share/go/cache \
	-e CGO_ENABLED=0 \
	-e GOFLAGS=-buildvcs=false
GO_DOCKER := $(GO_DOCKER_RUN) casjaysdev/go:latest
# CGO_ENABLED=0 and GOFLAGS=-buildvcs=false are casjaysdev/go:latest defaults; set explicitly for clarity

.DEFAULT_GOAL := help
.PHONY: build release docker test lint clean help

# =============================================================================
# BUILD - Debug binaries for all platforms (via Docker with cached modules)
# =============================================================================
build: clean
	@umask 077; mkdir -p $(BINDIR) $(GO_CACHE) $(GO_BUILD)
	@echo "Building debug binaries, version $(VERSION)..."
	@$(GO_DOCKER_RUN) -e BUILD_LDFLAGS="$(DEBUG_LDFLAGS)" -e BUILD_GCFLAGS="$(DEBUG_GCFLAGS)" casjaysdev/go:latest sh -c ' \
		umask 077; set -e; $(TRIM_GO_BUILD); go mod tidy; go mod download; mkdir -p "$$PROJECT_TMP_DIR/runs"; API_RUN=$$(mktemp -d "$$PROJECT_TMP_DIR/runs/$(INTERNAL_NAME)-XXXXXX"); export TMPDIR="$$API_RUN"; cleanup_api() { if [ -n "$$API_RUN" ] && [ -d "$$API_RUN" ]; then rm -r -- "$$API_RUN"; fi; }; trap cleanup_api EXIT; mkdir "$$API_RUN/generated-api"; go run ./src/swagger/generate --output-dir "$$API_RUN/generated-api"; if ! cmp src/swagger/openapi.json "$$API_RUN/generated-api/openapi.json" || ! cmp src/graphql/schema.graphql "$$API_RUN/generated-api/schema.graphql"; then printf "API snapshot candidates retained at %s/generated-api/openapi.json and %s/generated-api/schema.graphql\\n" "$$API_RUN" "$$API_RUN"; trap - EXIT; exit 1; fi; \
		GOOS=$$(go env GOOS) GOARCH=$$(go env GOARCH) go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME) ./src; \
		if [ -d src/client ]; then GOOS=$$(go env GOOS) GOARCH=$$(go env GOARCH) go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME)-cli ./src/client; fi; \
		for platform in $(PLATFORMS); do \
			OS=$${platform%/*}; ARCH=$${platform#*/}; EXT=""; \
			if [ "$$OS" = "windows" ]; then EXT=".exe"; fi; \
			GOOS=$$OS GOARCH=$$ARCH go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME)-$$OS-$$ARCH$$EXT ./src; \
			if [ -d src/client ]; then GOOS=$$OS GOARCH=$$ARCH go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME)-cli-$$OS-$$ARCH$$EXT ./src/client; fi; \
		done'

	@echo "Build complete: $(BINDIR)/"

# =============================================================================
# RELEASE - Production binaries for all platforms, source archive and checksums
# =============================================================================
# Builds only; CI/CD owns tags and publishing.
release:
	@umask 077; mkdir -p $(RELDIR) $(GO_CACHE) $(GO_BUILD)
	@find $(RELDIR) -mindepth 1 -maxdepth 1 -exec rm -r -- {} +
	@echo "Building production binaries, version $(VERSION)..."
	@$(GO_DOCKER_RUN) -e BUILD_LDFLAGS="$(LDFLAGS)" casjaysdev/go:latest sh -c ' \
		umask 077; set -e; $(TRIM_GO_BUILD); go mod tidy; go mod download; mkdir -p "$$PROJECT_TMP_DIR/runs"; API_RUN=$$(mktemp -d "$$PROJECT_TMP_DIR/runs/$(INTERNAL_NAME)-XXXXXX"); export TMPDIR="$$API_RUN"; cleanup_api() { if [ -n "$$API_RUN" ] && [ -d "$$API_RUN" ]; then rm -r -- "$$API_RUN"; fi; }; trap cleanup_api EXIT; mkdir "$$API_RUN/generated-api"; go run ./src/swagger/generate --output-dir "$$API_RUN/generated-api"; if ! cmp src/swagger/openapi.json "$$API_RUN/generated-api/openapi.json" || ! cmp src/graphql/schema.graphql "$$API_RUN/generated-api/schema.graphql"; then printf "API snapshot candidates retained at %s/generated-api/openapi.json and %s/generated-api/schema.graphql\\n" "$$API_RUN" "$$API_RUN"; trap - EXIT; exit 1; fi; \
		for platform in $(PLATFORMS); do \
			OS=$${platform%/*}; ARCH=$${platform#*/}; EXT=""; \
			if [ "$$OS" = "windows" ]; then EXT=".exe"; fi; \
			GOOS=$$OS GOARCH=$$ARCH go build -buildvcs=false -trimpath -ldflags "$$BUILD_LDFLAGS" -o $(RELDIR)/$(PROJECT_NAME)-$$OS-$$ARCH$$EXT ./src; \
			if [ -d src/client ]; then GOOS=$$OS GOARCH=$$ARCH go build -buildvcs=false -trimpath -ldflags "$$BUILD_LDFLAGS" -o $(RELDIR)/$(PROJECT_NAME)-cli-$$OS-$$ARCH$$EXT ./src/client; fi; \
		done'
	@echo "$(VERSION)" > $(RELDIR)/version.txt
	@tar --exclude='.git' --exclude='.github' --exclude='.gitea' --exclude='.forgejo' --exclude='binaries' --exclude='releases' --exclude='*.tar.gz' -czf $(RELDIR)/$(PROJECT_NAME)-$(VERSION)-source.tar.gz .
	@cd $(RELDIR) && for file in *; do case "$$file" in sha256.txt|sha512.txt) continue ;; esac; sha256sum "$$file"; done > sha256.txt && for file in *; do case "$$file" in sha256.txt|sha512.txt) continue ;; esac; sha512sum "$$file"; done > sha512.txt
	@echo "Release build complete: $(RELDIR)/"

# =============================================================================
# DOCKER - Build the host-platform container image locally (set REGISTRY env var)
# =============================================================================
# Uses multi-stage Dockerfile - Go compilation happens inside Docker
# No pre-built binaries needed
docker:
	@echo "Building Docker image $(VERSION)..."

	# Ensure buildx is available
	@docker buildx version > /dev/null 2>&1 || (echo "docker buildx required" && exit 1)

	# Create/use the shared local builder
	@docker buildx create --name multiarch-builder --use 2>/dev/null || docker buildx use multiarch-builder

	# Load the host-platform image locally; CI/CD builds and publishes multi-architecture images
	@docker buildx build \
		-f docker/Dockerfile \
		--load \
		--build-arg VERSION="$(VERSION)" \
		--build-arg BUILD_DATE="$(BUILD_DATE)" \
		--build-arg BUILD_EPOCH="$(BUILD_EPOCH)" \
		--build-arg COMMIT_ID="$(COMMIT_ID)" \
		--build-arg PROJECT_ORG="$(PROJECT_ORG)" \
		--build-arg INTERNAL_NAME="$(INTERNAL_NAME)" \
		--build-arg OFFICIAL_SITE="$(OFFICIAL_SITE)" \
		-t $(REGISTRY):$(VERSION) \
		-t $(REGISTRY):latest \
		.
	@PROJECT_TMP_DIR="$(PROJECT_TMP_DIR)" ./tests/image.sh "$(REGISTRY):$(VERSION)"

	@echo "Docker build complete: $(REGISTRY):$(VERSION)"

# =============================================================================
# LINT - Static analysis and format checks in Docker, no tests
# =============================================================================
lint:
	@umask 077; mkdir -p $(GO_CACHE) $(GO_BUILD)
	@$(GO_DOCKER) sh -c "go mod download && go vet ./... && staticcheck ./... && if ls tests/*.sh >/dev/null 2>&1; then shellcheck tests/*.sh && shfmt -d -i 2 -ci tests/*.sh; fi"

# =============================================================================
# TEST - Run all tests with coverage enforcement (via Docker)
# =============================================================================
test:
	@umask 077; mkdir -p $(GO_CACHE) $(GO_BUILD) $(PROJECT_TMP_DIR)/runs
	@echo "Running tests with coverage..."
	@set -eu; \
	NETWORK="$(PROJECT_NAME)-test-$$(tr -dc 'a-z0-9' </dev/urandom | head -c8)"; \
	docker network create "$$NETWORK" >/dev/null; \
	trap 'docker network rm "$$NETWORK" >/dev/null 2>&1 || true' EXIT INT TERM; \
	$(GO_DOCKER_RUN) --network "$$NETWORK" casjaysdev/go:latest sh -c ' \
		umask 077; set -e; \
		$(TRIM_GO_BUILD); \
		mkdir -p "$$PROJECT_TMP_DIR/runs"; \
		COVDIR=; API_SNAPSHOT_MISMATCH=0; \
		cleanup() { status=$$?; if [ -n "$$COVDIR" ] && [ -d "$$COVDIR" ]; then if [ "$$status" -eq 0 ] || [ "$$API_SNAPSHOT_MISMATCH" -eq 0 ]; then rm -r -- "$$COVDIR"; else printf "API snapshot candidates retained at %s/generated-api/openapi.json and %s/generated-api/schema.graphql\\n" "$$COVDIR" "$$COVDIR"; fi; fi; }; \
		trap cleanup EXIT; \
		trap "exit 130" INT; \
		trap "exit 143" TERM; \
		COVDIR=$$(mktemp -d "$$PROJECT_TMP_DIR/runs/$(INTERNAL_NAME)-XXXXXX"); export TMPDIR="$$COVDIR"; \
		chmod 0700 "$$COVDIR"; \
		mkdir "$$COVDIR/data"; \
		mkdir "$$COVDIR/generated-api"; go run ./src/swagger/generate --output-dir "$$COVDIR/generated-api"; if ! cmp src/swagger/openapi.json "$$COVDIR/generated-api/openapi.json" || ! cmp src/graphql/schema.graphql "$$COVDIR/generated-api/schema.graphql"; then API_SNAPSHOT_MISMATCH=1; exit 1; fi; \
		go mod download; go vet ./...; staticcheck ./...; GOMEMLIMIT=4GiB govulncheck ./...; \
		if ls tests/*.sh >/dev/null 2>&1; then shellcheck tests/*.sh; shfmt -d -i 2 -ci tests/*.sh; fi; \
		echo "Running unit tests, including the pure-Go embedded CSS architecture lint gate..."; \
		env -u PROJECT_TMP_DIR TMPDIR="$$COVDIR" go test -p $(GO_TEST_PARALLELISM) -timeout 30m -cover ./... -args -test.gocoverdir="$$COVDIR/data"; \
		go tool covdata textfmt -i="$$COVDIR/data" -o="$$COVDIR/coverage.out"; \
		COVERAGE=$$(go tool cover -func="$$COVDIR/coverage.out" | awk "/^total:/ {print \$$3}" | sed "s/%//"); \
		echo "Coverage: $$COVERAGE%"; \
		if [ "$$(awk -v c="$$COVERAGE" "BEGIN {print (c < 60)}")" = "1" ]; then echo "ERROR: Coverage is $$COVERAGE%, must be >= 60%" >&2; exit 1; fi; \
		echo "Tests complete - Coverage: $$COVERAGE% (>= 60% required)"'
	@echo "Running the binary checks (start, --help, --version, CLI)..."
	@VERSION="$(VERSION)" ./tests/run_tests.sh

# =============================================================================
# CLEAN - Remove build artifacts
# =============================================================================
clean:
	@if [ -d "$(BINDIR)" ]; then rm -r -- "$(BINDIR)"; fi
	@if [ -d "$(RELDIR)" ]; then rm -r -- "$(RELDIR)"; fi

# The help target is the default and does not build anything.
help:
	@echo "Targets:"
	@echo "  build    Debug binaries for all platforms to $(BINDIR)/"
	@echo "  test     Lint, vulnerability scan, unit tests, and binary checks"
	@echo "  lint     Go vet, staticcheck, and shell lint without tests"
	@echo "  release  Production binaries, source archive, and checksums to $(RELDIR)/"
	@echo "  docker   Build the host-platform container image locally (no push)"
	@echo "  clean    Remove $(BINDIR)/ and $(RELDIR)/"
	@echo "  help     List available targets"
