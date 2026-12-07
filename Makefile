APP = ynab
PREFIX ?= /usr/local
BINDIR ?= $(PREFIX)/bin

# reported by `ynab --version`; a linked worktree has no .git directory Go
# could read the revision from, so it is stamped here
VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short=7 HEAD 2>/dev/null)
LDFLAGS := -X github.com/mittwald/cli-kit/buildinfo.Version=$(VERSION) -X github.com/mittwald/cli-kit/buildinfo.Commit=$(COMMIT)

.DEFAULT_GOAL := build
.PHONY: help build install test race vet lint fmt spec

help: ## Show the targets
	@awk 'BEGIN {FS = ":.*## "}; /^[a-zA-Z0-9_.-]+:.*## / {printf "%-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build ./bin/ynab
	mkdir -p ./bin
	go build -ldflags "$(LDFLAGS)" -o ./bin/$(APP) ./cmd/$(APP)

install: build ## Install the binary to $(BINDIR)
	test -d $(BINDIR) || install -d $(BINDIR)
	install -m 0755 ./bin/$(APP) $(BINDIR)/$(APP)

test: ## Run the tests
	go test ./...

race: ## Run the tests with the race detector
	go test -race ./...

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint
	golangci-lint run ./...

fmt: ## Format the code
	gofmt -w cmd internal

spec: ## Fetch the current OpenAPI spec; `make test` then names operations the client lacks
	curl -sSfL -o internal/ynab/testdata/openapi.yaml https://api.ynab.com/papi/open_api_spec.yaml
