
# --- Variables ---
SHELL := /bin/bash
BINARY_NAME ?= rankr
BUILD_DIR ?= bin
BUF_VERSION ?= v1.56.0
DEFAULT_GO_VERSION ?= $(shell awk '$$1 == "go" { print $$2; exit }' go.mod)
DEFAULT_GO_IMAGE_NAME ?= golang
DEFAULT_GO_IMAGE_VERSION ?= ${DEFAULT_GO_VERSION}-alpine
DEFAULT_AIR_VERSION ?= v1.66.1
DEFAULT_BRANCH ?= main
PROTO_BREAKING_REF ?= origin/$(DEFAULT_BRANCH)
PROTOC_GEN_GO_VERSION ?= v1.34.2
PROTOC_GEN_GO_GRPC_VERSION ?= v1.5.1
GITLEAKS_VERSION ?= v8.30.1
GOVULNCHECK_VERSION ?= v1.1.4
# Keep in sync with the golangci-lint version in .github/workflows/ci.yml
GOLANGCI_LINT_VERSION ?= v2.4.0
DOCKER_COMPOSE ?= docker compose
INFRA_SCRIPT := ./deploy/script/start_infrastructure.sh
INFRA_SCRIPT_PROD := ./deploy/script/start_infrastructure_prod.sh
SERVICES := auth contributor leaderboardscoring leaderboardstat notification project realtime task userprofile webhook
SERVICES_V1 := auth contributor project leaderboardscoring leaderboardstat webhook
INFRA_V1 := postgres redis nats openresty
DEV_WAIT_TIMEOUT ?= 20
FORCE ?=

export DEFAULT_GO_IMAGE_NAME DEFAULT_GO_IMAGE_VERSION DEFAULT_AIR_VERSION

# ====================================================================================
# General Go Commands
# ====================================================================================
.PHONY: test test-integration build clean mod-tidy lint install-linter help

# --- Agentic gate (see AGENTS.md) ---
.PHONY: check check-all arch-lint ci install-govulncheck install-gitleaks
BASE ?= origin/main

check: ## Gate for a change: gofmt, vet, race tests and build on packages changed vs $(BASE)
	@BASE=$(BASE) ./scripts/check.sh

check-all: lint ## Same checks on every package (red until the baseline issue is fixed)
	@test -z "$$(gofmt -l $$(git ls-files '*.go' | grep -v '^protobuf/golang/'))" || (gofmt -l $$(git ls-files '*.go' | grep -v '^protobuf/golang/'); exit 1)
	go vet ./...
	go test -race -short -count=1 ./...
	go build ./...

ci: check-all test-integration
	echo "Validating protobuf files..."
	@make proto-lint && make proto-breaking
	echo "Running vulnerability checks..."
	govulncheck ./...
	echo "Running gitleaks checks..."
	gitleaks detect --verbose --redact

arch-lint: ## Architecture rules (#285): no cross-app imports, no math/rand outside tests (depguard, see .golangci.yml)
	golangci-lint run --enable-only depguard ./...

start: build
	$(BUILD_DIR)/$(BINARY_NAME)

test:
	go test -v ./...

test-integration:
	go test -race -v -timeout 5m -count=1 ./leaderboardscoringapp/test/...

build:
	go build ./...

clean:
	rm -rf $(BUILD_DIR)/

mod-tidy:
	go mod tidy

lint:
	golangci-lint run

install-linter:
	GOTOOLCHAIN=go$(DEFAULT_GO_VERSION) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

install-govulncheck:
	GOTOOLCHAIN=go$(DEFAULT_GO_VERSION) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

install-gitleaks:
	GOTOOLCHAIN=go$(DEFAULT_GO_VERSION) go install github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)


# ====================================================================================
# Protobuf Commands
# ====================================================================================
.PHONY: proto-setup proto-setup-full proto-gen proto-lint proto-breaking proto-clean proto-format proto-deps proto-validate
.PHONY: install-protoc-plugins install-buf install-buf-force
.PHONY: proto-bsr-push proto-bsr-push-create proto-bsr-info proto-bsr-login proto-bsr-whoami update-buf-version

proto-setup: install-buf
	@echo "Setting up Buf for Rankr project..."
	@if [ ! -f "protobuf/buf.yaml" ]; then \
	   echo "Initializing Buf configuration..."; \
	   cd protobuf && buf mod init; \
	fi
	@echo "Updating protobuf dependencies..."
	cd protobuf && buf dep update
	@echo "Linting protobuf files..."
	buf lint
	@echo "Buf setup complete!"

proto-setup-full: proto-setup install-protoc-plugins
	@echo "Generating Go code from protobuf..."
	buf generate
	@echo "Full Buf setup complete!"

proto-gen:
	@echo "Generating protobuf code..."
	buf generate

proto-lint:
	@echo "Linting protobuf files..."
	buf lint

proto-breaking:
	@echo "Checking for breaking changes..."
	@if git rev-parse --git-dir > /dev/null 2>&1; then \
	   echo "Git repository found, checking against $(PROTO_BREAKING_REF)..."; \
	   buf breaking --against '.git#ref=$(PROTO_BREAKING_REF)'; \
	else \
	   echo "No Git repository found. Skipping breaking change check."; \
	fi

proto-clean:
	@echo "Cleaning generated protobuf files..."
	find protobuf/golang -type f \( -name "*.pb.go" -o -name "*_grpc.pb.go" \) -print -delete || true

proto-format:
	@echo "Formatting protobuf files..."
	buf format -w

proto-deps:
	@echo "Updating protobuf dependencies..."
	cd protobuf && buf dep update

proto-validate:
	@echo "Validating protobuf files..."
	buf lint
	@if git rev-parse --git-dir > /dev/null 2>&1; then \
	   echo "Git repository found, checking for breaking changes..."; \
	   buf breaking --against '.git#ref=$(PROTO_BREAKING_REF)'; \
	else \
	   echo "No Git repository found. Skipping breaking change check."; \
	fi

# BSR (Buf Schema Registry) targets
proto-bsr-push:
	@echo "Pushing protobuf module to BSR..."
	cd protobuf && buf push

proto-bsr-push-create:
	@echo "Pushing protobuf module to BSR (create if not exists)..."
	cd protobuf && buf push --create

proto-bsr-info:
	@echo "Getting BSR module info..."
	cd protobuf && buf push --info

proto-bsr-login:
	@echo "Logging into BSR..."
	buf registry login

proto-bsr-whoami:
	@echo "Checking BSR login status..."
	buf registry whoami

update-buf-version:
	@echo "Updating Buf version to $(BUF_VERSION)..."
	sed -i 's/version: .*/version: $(BUF_VERSION)/' protobuf/buf.yaml

install-protoc-plugins:
	@echo "Installing protoc plugins..."
	@if ! command -v protoc-gen-go &> /dev/null; then \
	   echo "Installing protoc-gen-go..."; \
	   go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION); \
	else \
	   echo "protoc-gen-go is already installed"; \
	fi
	@if ! command -v protoc-gen-go-grpc &> /dev/null; then \
	   echo "Installing protoc-gen-go-grpc..."; \
	   go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION); \
	else \
	   echo "protoc-gen-go-grpc is already installed"; \
	fi

install-buf:
	@echo "Installing Buf $(BUF_VERSION)..."
	@if command -v buf &> /dev/null && buf --version &> /dev/null; then \
	   CURRENT_VERSION=$$(buf --version | sed 's/^v//'); \
	   EXPECTED_VERSION=$$(echo "$(BUF_VERSION)" | sed 's/^v//'); \
	   if [ "$$CURRENT_VERSION" = "$$EXPECTED_VERSION" ]; then \
	      echo "Buf $(BUF_VERSION) is already installed"; \
	   else \
	      echo "Buf version mismatch. Expected $(BUF_VERSION), found $$CURRENT_VERSION. Reinstalling..."; \
	      $(MAKE) install-buf-force; \
	   fi; \
	else \
	   echo "Buf not found, installing $(BUF_VERSION)..."; \
	   $(MAKE) install-buf-force; \
	fi

install-buf-force:
	@echo "Force installing Buf $(BUF_VERSION)..."
	@if command -v curl &> /dev/null; then \
	   ARCHIVE="/tmp/buf-$(BUF_VERSION).tar.gz"; \
	   curl -sSL "https://github.com/bufbuild/buf/releases/download/$(BUF_VERSION)/buf-$$(uname -s)-$$(uname -m).tar.gz" -o $$ARCHIVE && \
	   tar -xzf $$ARCHIVE -C /tmp && \
	   chmod +x /tmp/buf/bin/buf && \
	   sudo mv /tmp/buf/bin/buf /usr/local/bin/buf && \
	   rm -rf $$ARCHIVE /tmp/buf && \
	   echo "Buf $(BUF_VERSION) installed successfully"; \
else \
	   echo "curl not found. Please install Buf manually."; \
	   exit 1; \
	fi

# ====================================================================================
# Infrastructure Commands
# ====================================================================================
.PHONY: infra-up infra-down infra-logs
.PHONY: infra-up-base infra-up-postgres infra-up-redis infra-up-nats infra-up-emqx infra-up-openresty

infra-up:
	@echo "Starting shared infrastructure..."
	bash $(INFRA_SCRIPT) up-all

infra-down:
	@echo "Stopping shared infrastructure..."
	bash $(INFRA_SCRIPT) down-all

infra-logs:
	@echo "Showing logs for infrastructure stack..."
	bash $(INFRA_SCRIPT) logs-all

infra-up-base:
	@echo "Starting infrastructure base network and volumes..."
	bash $(INFRA_SCRIPT) up-base

infra-up-postgres:
	@echo "Starting infrastructure PostgreSQL..."
	bash $(INFRA_SCRIPT) up-postgres

infra-up-redis:
	@echo "Starting infrastructure Redis..."
	bash $(INFRA_SCRIPT) up-redis

infra-up-nats:
	@echo "Starting infrastructure NATS..."
	bash $(INFRA_SCRIPT) up-nats

infra-up-emqx:
	@echo "Starting infrastructure EMQX..."
	bash $(INFRA_SCRIPT) up-emqx

infra-up-openresty:
	@echo "Starting infrastructure OpenResty..."
	bash $(INFRA_SCRIPT) up-openresty

# ====================================================================================
# Production Infrastructure Commands
# ====================================================================================
.PHONY: infra-up-prod infra-down-prod infra-logs-prod infra-status-prod

infra-up-prod:
	@echo "Starting production infrastructure..."
	bash $(INFRA_SCRIPT_PROD) up-all

infra-down-prod:
	@echo "Stopping production infrastructure..."
	bash $(INFRA_SCRIPT_PROD) down-all

infra-logs-prod:
	@echo "Showing production infrastructure logs..."
	bash $(INFRA_SCRIPT_PROD) logs-all

infra-status-prod:
	@echo "Showing production infrastructure status..."
	bash $(INFRA_SCRIPT_PROD) status

# Complete production startup (infrastructure + services)
up-prod:
	$(MAKE) infra-up-prod
	@echo "Waiting for infrastructure to be ready..."
	@sleep 10
	@echo "Starting all production services..."
	$(MAKE) services-up-prod
	@echo "All production services are up!"

# Complete production shutdown
down-prod:
	$(MAKE) services-down-prod
	$(MAKE) infra-down-prod
	@echo "All production services stopped!"

# Production status
status-prod:
	@echo "Production container status:"
	@docker ps -a --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}" | grep -E "prod|shared-|NAMES"

# ====================================================================================
# Service Commands
# ====================================================================================
.PHONY: $(SERVICES:%=start-%-app-dev) \
	$(SERVICES:%=start-and-wait-%-app-dev) \
	$(SERVICES:%=start-%-app-dev-log) \
	$(SERVICES:%=stop-%-app-dev) \
	docker-build-dev

define SERVICE_template
start-$(1)-app-dev:
	@echo "Starting $(1) service..."
	cd deploy/$(1)/development && PROJECT_ROOT=$(CURDIR) $(DOCKER_COMPOSE) up -d

start-and-wait-$(1)-app-dev:
	@echo "Starting $(1) service and waiting up to $(DEV_WAIT_TIMEOUT)s..."
	@cd deploy/$(1)/development && \
		PROJECT_ROOT=$(CURDIR) $(DOCKER_COMPOSE) up -d \
			--wait \
			--wait-timeout $(DEV_WAIT_TIMEOUT) || \
		( echo "⚠️  $(1) did not become healthy within $(DEV_WAIT_TIMEOUT)s." && exit 1 )

start-$(1)-app-dev-log:
	@echo "Starting $(1) service with logs..."
	cd deploy/$(1)/development && PROJECT_ROOT=$(CURDIR) $(DOCKER_COMPOSE) up

stop-$(1)-app-dev:
	@echo "Stopping $(1) service..."
	cd deploy/$(1)/development && PROJECT_ROOT=$(CURDIR) $(DOCKER_COMPOSE) down
endef

$(foreach svc,$(SERVICES),$(eval $(call SERVICE_template,$(svc))))

docker-build-dev:
	@if [ "$(FORCE)" = "1" ] || ! docker image inspect rankr-go-dev:$(DEFAULT_GO_IMAGE_VERSION) >/dev/null 2>&1; then \
		echo "Building development image..."; \
		docker build \
			--build-arg GO_IMAGE_NAME=$(DEFAULT_GO_IMAGE_NAME) \
			--build-arg GO_IMAGE_VERSION=$(DEFAULT_GO_IMAGE_VERSION) \
			--build-arg AIR_VERSION=$(DEFAULT_AIR_VERSION) \
			-t rankr-go-dev:$(DEFAULT_GO_IMAGE_VERSION) \
			-f deploy/development/Dockerfile . && \
		echo "✅ Development image built!"; \
	else \
		echo "✅ Development image already exists: rankr-go-dev:$(DEFAULT_GO_IMAGE_VERSION) (set FORCE=1 to rebuild)"; \
	fi

.PHONY: services-up services-down services-logs

# All services commands
services-up:
	@echo "Starting all application services..."
	$(MAKE) docker-build-dev
	@for svc in $(SERVICES); do \
		$(MAKE) start-$$svc-app-dev; \
	done
	@echo "✅ All services are up!"

services-down:
	@echo "Stopping all application services..."
	@for svc in $(SERVICES); do \
		$(MAKE) stop-$$svc-app-dev; \
	done
	@echo "✅ All services stopped!"

services-logs:
	@echo "Showing all services logs..."
	@trap 'for job in $$(jobs -p); do kill $$job 2>/dev/null || true; done' SIGINT SIGTERM EXIT; \
	for svc in $(SERVICES); do \
		( \
			echo ""; \
			echo ">>> $$svc logs"; \
			cd deploy/$$svc/development && $(DOCKER_COMPOSE) logs -f \
		) & \
	done; \
	wait

.PHONY: up down logs restart up-v1
# Complete startup (infrastructure + services)
up:
	$(MAKE) infra-up
	@echo "Waiting for infrastructure to be ready..."
	@sleep 10
	@echo "Starting all services..."
	$(MAKE) services-up
	@echo "✅ All services are up!"

# Complete shutdown
down:
	$(MAKE) services-down
	$(MAKE) infra-down
	@echo "✅ All services stopped!"

# Show logs for everything
logs:
	@echo "Showing logs..."
	$(MAKE) infra-logs

# Restart everything
restart: down
	@sleep 2
	$(MAKE) up

# Show status of all containers
status:
	@echo "Container status:"
	@docker ps -a --format "table {{.Names}}\t{{.Status}}\t{{.Ports}}" | grep -E "rankr|NAMES"

# Startup v1 setup (infrastructure + services)
up-v1:
	$(MAKE) infra-up-base
	@set -e; \
	for infra in $(INFRA_V1); do \
		$(MAKE) infra-up-$$infra; \
	done
	@echo "Waiting for infrastructure to be ready..."
	@sleep 10
	@echo "Starting all v1 application services..."
	$(MAKE) docker-build-dev
	@failed=0; for svc in $(SERVICES_V1); do $(MAKE) start-and-wait-$$svc-app-dev || failed=1; done; \
	if [ $$failed -eq 0 ]; then echo "✅ All v1 services are up!"; else \
	echo "⚠️  Not all v1 services became healthy within $(DEV_WAIT_TIMEOUT)s each (containers are still running)."; exit 1; fi

# ====================================================================================
# Production Docker Build Commands
# ====================================================================================
.PHONY: $(SERVICES:%=docker-build-%-prod) docker-build-all-prod vendor

DOCKER_REGISTRY ?=
IMAGE_TAG ?= latest

vendor:
	@echo "Updating vendor dependencies..."
	go mod vendor

# ====================================================================================
# Production Service Commands
# ====================================================================================
.PHONY: $(SERVICES:%=start-%-app-prod) $(SERVICES:%=start-%-app-prod-log) $(SERVICES:%=stop-%-app-prod)

define SERVICE_PROD_template
start-$(1)-app-prod:
	@echo "Starting $(1) production service..."
	cd deploy/$(1)/production && PROJECT_ROOT=$(CURDIR) $(DOCKER_COMPOSE) --env-file $(CURDIR)/deploy/.env.production up -d --build

start-$(1)-app-prod-log:
	@echo "Starting $(1) production service with logs..."
	cd deploy/$(1)/production && PROJECT_ROOT=$(CURDIR) $(DOCKER_COMPOSE) --env-file $(CURDIR)/deploy/.env.production up --build

stop-$(1)-app-prod:
	@echo "Stopping $(1) production service..."
	cd deploy/$(1)/production && PROJECT_ROOT=$(CURDIR) $(DOCKER_COMPOSE) --env-file $(CURDIR)/deploy/.env.production down
endef

$(foreach svc,$(SERVICES),$(eval $(call SERVICE_PROD_template,$(svc))))

services-up-prod:
	@echo "Starting all production services..."
	@for svc in $(SERVICES); do \
		$(MAKE) start-$$svc-app-prod; \
	done
	@echo "All production services are up!"

services-down-prod:
	@echo "Stopping all production services..."
	@for svc in $(SERVICES); do \
		$(MAKE) stop-$$svc-app-prod; \
	done
	@echo "All production services stopped!"

define DOCKER_PROD_template
docker-build-$(1)-prod:
	@echo "Building production image for $(1)..."
	docker build -t $(if $(DOCKER_REGISTRY),$(DOCKER_REGISTRY)/)rankr-$(1):$(IMAGE_TAG) \
		-f deploy/$(1)/production/Dockerfile .
endef

$(foreach svc,$(SERVICES),$(eval $(call DOCKER_PROD_template,$(svc))))

docker-build-all-prod:
	@echo "Building all production images..."
	@set -e; \
	for svc in $(SERVICES); do \
		$(MAKE) docker-build-$$svc-prod; \
	done
	@echo "All production images built!"

# ====================================================================================
# Help
# ====================================================================================
.PHONY: help

help:
	@echo "Available targets:"
	@echo ""
	@echo "  Infrastructure (Development):"
	@echo "    infra-up              - Start all infrastructure services"
	@echo "    infra-down            - Stop all infrastructure services"
	@echo "	  infra-up-base			- Setup base volumes and networks"
	@echo "    infra-up-postgres     - Start PostgreSQL only"
	@echo "    infra-up-redis        - Start Redis only"
	@echo "    infra-up-nats         - Start NATS only"
	@echo "    infra-up-emqx         - Start EMQX only"
	@echo "	  infra-up-openresty		- Start OpenResty only"
	@echo "    infra-logs            - Tail infrastructure logs"
	@echo ""
	@echo "  Infrastructure (Production):"
	@echo "    infra-up-prod         - Start production infrastructure"
	@echo "    infra-down-prod       - Stop production infrastructure"
	@echo "    infra-logs-prod       - Tail production infrastructure logs"
	@echo "    infra-status-prod     - Show production infrastructure status"
	@echo ""
	@echo "  Services Development ($(SERVICES)):"
	@echo "    DEFAULT_GO_IMAGE_NAME=golang DEFAULT_GO_IMAGE_VERSION=1.25-alpine DEFAULT_AIR_VERSION=latest"
	@echo "                              Set shared development Docker defaults (service overrides remain possible)"
	@echo "    docker-build-dev             - Build the shared development Go/Air image (skipped if image exists; FORCE=1 to rebuild)"
	@echo "    DEV_WAIT_TIMEOUT=120        - Seconds for start-and-wait-* health wait (default 20)"
	@echo "    start-<service>-app-dev      - Start a single service (e.g. make start-auth-app-dev)"
	@echo "    start-<service>-app-dev-log  - Start a service and attach logs"
	@echo "    stop-<service>-app-dev       - Stop a single service"
	@echo "    services-up                  - Start every service listed above"
	@echo "    services-down                - Stop every service listed above"
	@echo "    services-logs                - Tail logs for every service (Ctrl+C to stop)"
	@echo ""
	@echo "  Services Production:"
	@echo "    start-<service>-app-prod     - Start a single prod service (e.g. make start-auth-app-prod)"
	@echo "    start-<service>-app-prod-log - Start a prod service and attach logs"
	@echo "    stop-<service>-app-prod      - Stop a single prod service"
	@echo "    services-up-prod             - Start all production services"
	@echo "    services-down-prod           - Stop all production services"
	@echo ""
	@echo "  Protobuf:"
	@echo "    proto-setup           - Setup Buf for project"
	@echo "    proto-setup-full      - Setup Buf and generate code"
	@echo "    proto-gen             - Generate protobuf code"
	@echo "    proto-lint            - Lint protobuf files"
	@echo "    proto-breaking        - Check for breaking changes"
	@echo "    proto-clean           - Clean generated protobuf files"
	@echo "    proto-format          - Format protobuf files"
	@echo "    proto-deps            - Update protobuf dependencies"
	@echo "    proto-validate        - Validate protobuf files"
	@echo ""
	@echo "CI:"
	@echo "    ci                    - Full slow CI gate (check-all, test-integration, proto, govulncheck, gitleaks)"
	@echo "    test-integration      - Run testcontainers integration tests (Docker required)"
	@echo "    install-govulncheck   - Install govulncheck to GOPATH/bin"
	@echo "    install-gitleaks      - Install gitleaks to GOPATH/bin"
	@echo ""
	@echo "  Build & Development:"
	@echo "    build                 - Build all Go packages"
	@echo "    test                  - Run tests"
	@echo "    clean                 - Clean build artifacts"
	@echo "    mod-tidy              - Tidy go modules"
	@echo "    lint                  - Run linter"
	@echo "    arch-lint             - Run architecture rules (depguard only)"
	@echo "    install-linter        - Install linter"
	@echo "    install-protoc-plugins - Install protoc plugins"
	@echo "    install-buf           - Install Buf"
	@echo ""
	@echo "  Docker:"
	@echo "    services-up           - Start all services"
	@echo "    services-down         - Stop all services"
	@echo "    services-logs         - Show logs for all services"
	@echo ""
	@echo "  Production Docker:"
	@echo "    vendor                        - Update vendor dependencies"
	@echo "    docker-build-<service>-prod   - Build production image (e.g. make docker-build-auth-prod)"
	@echo "    docker-build-all-prod         - Build all production images"
	@echo "    IMAGE_TAG=v1.0.0              - Set image tag (default: latest)"
	@echo "    DOCKER_REGISTRY=gcr.io/myproj - Set registry prefix"
	@echo ""
	@echo "  Utilities:"
	@echo "    up                    - Start infrastructure and services (dev)"
	@echo "    up-v1						- Start v1 infrastructure and services (dev)"
	@echo "    down                  - Stop infrastructure and services (dev)"
	@echo "    up-prod               - Start infrastructure and services (prod)"
	@echo "    down-prod             - Stop infrastructure and services (prod)"
	@echo "    logs                  - Show logs"
	@echo "    restart               - Restart everything"
	@echo "    status                - Show container status (dev)"
	@echo "    status-prod           - Show container status (prod)"
