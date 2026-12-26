.PHONY: build release-binaries eval test test-integration test-e2e test-all vet lint vulncheck docker-build docker-smoke helm-lint helm-smoke up up-ollama down run-punkd run-mcp

# PostgreSQL used by the integration and end-to-end targets: the docker compose service (`make up`).
DB_URL ?= postgres://punkrecords:punkrecords@localhost:5432/punkrecords?sslmode=disable

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS ?= -X github.com/vss96/punk-records/internal/version.Version=$(VERSION)

build:
	go build -ldflags "$(LDFLAGS)" -o bin/punkd ./cmd/punkd
	go build -ldflags "$(LDFLAGS)" -o bin/punk-mcp ./cmd/punk-mcp
	go build -ldflags "$(LDFLAGS)" -o bin/punk ./cmd/punk

vet:
	go vet -tags e2e ./...

# Pinned so an upstream release can't turn CI red without a change here; bump deliberately.
GOLANGCI_LINT_VERSION ?= v2.16.0
GOVULNCHECK_VERSION ?= v1.11.0
# Build the tools with the toolchain go.mod selects, not whatever Go is installed (`go run pkg@version` ignores go.mod).
GO_TOOLCHAIN := $(shell awk '/^toolchain /{print $$2}' go.mod)
TOOL_GO = GOTOOLCHAIN=$(or $(GO_TOOLCHAIN),auto) go

lint:
	$(TOOL_GO) run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION) run ./...

vulncheck:
	$(TOOL_GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) -tags e2e ./...

# Domain, service, transport, and memory-store contract tests, including rapid property tests. No database needed.
test:
	go test -race -v ./...

# The store contract (examples + model-based property test) against PostgreSQL + pgvector.
test-integration:
	TEST_DATABASE_URL=$${TEST_DATABASE_URL:-$(DB_URL)} go test -race -count=1 -v ./internal/store/postgres/...

# Builds and runs the real punkd and punk-mcp binaries against the memory store.
# Set TEST_DATABASE_URL to run the same scenario against PostgreSQL too.
test-e2e:
	go test -tags e2e -count=1 -v ./e2e/...

# Scores search quality with the model selected by punkd's EMBEDDING_* variables (docs/testing.md).
# EVAL_FLAGS=-misses also lists what was not found first.
eval:
	@go run ./cmd/punk-eval $(EVAL_FLAGS)

# Every layer, with PostgreSQL. Run `make up` first.
test-all: vet test test-integration
	TEST_DATABASE_URL=$${TEST_DATABASE_URL:-$(DB_URL)} go test -tags e2e -count=1 -v ./e2e/...

# The punkd image, as CI and the release workflow build it.
IMAGE ?= punk-records:dev

docker-build:
	docker build -t $(IMAGE) .

# Runs the image on the memory store and drives it over REST. Run `make docker-build` first.
docker-smoke:
	scripts/docker-smoke-test.sh $(IMAGE)

# Lints and renders the Helm chart with each set of values in its ci/ directory. Needs helm, not a cluster.
helm-lint:
	scripts/helm-lint.sh

# Installs the chart with the image in a throwaway kind cluster. Run `make docker-build` first.
helm-smoke:
	scripts/helm-smoke-test.sh $(IMAGE)

up:
	docker compose up -d postgres

up-ollama:
	docker compose --profile ollama up -d

down:
	docker compose --profile full --profile ollama down

release-binaries:
	./scripts/build-release.sh

run-punkd:
	go run ./cmd/punkd

run-mcp:
	go run ./cmd/punk-mcp
