.DEFAULT_GOAL := help

GO ?= go

# Dev tool versions (override to pin, e.g. GOFUMPT=mvdan.cc/gofumpt@v0.9.0).
GOLANGCI ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
GOFUMPT  ?= mvdan.cc/gofumpt@latest

# VERSION is what `one version` of make build and make install prints. Empty:
# the version Go records itself (the tag of a clean checkout of it, else a
# pseudo-version). Releases are cut by rel, see .rel.yaml.
VERSION ?=
LDFLAGS := $(if $(VERSION),-ldflags "-X github.com/assanoff/one/cmd.Version=$(VERSION)")

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

.PHONY: build
build: ## Build one into ./bin
	$(GO) build $(LDFLAGS) -o bin/ .

.PHONY: install
install: ## go install one into GOBIN
	$(GO) install $(LDFLAGS) .

.PHONY: test
test: ## Run the tests (short, race, coverage)
	$(GO) test -race -short -cover ./...

.PHONY: vet
vet: ## go vet
	$(GO) vet ./...

.PHONY: lint
lint: ## golangci-lint
	$(GO) run $(GOLANGCI) run ./...

.PHONY: fmt
fmt: ## Format the code with gofumpt
	$(GO) run $(GOFUMPT) -w .

.PHONY: fmt-check
fmt-check: ## Fail if a file is not formatted
	@out=$$($(GO) run $(GOFUMPT) -l .); if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

.PHONY: check
check: fmt-check vet lint test ## Everything a commit must pass

.PHONY: clean
clean: ## Remove the built binary
	rm -rf bin
