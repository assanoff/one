.DEFAULT_GOAL := help

GO ?= go

# Dev tool versions (override to pin, e.g. GOFUMPT=mvdan.cc/gofumpt@v0.9.0).
GOLANGCI ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest
GOFUMPT  ?= mvdan.cc/gofumpt@latest

# VERSION is the tag `make release` cuts, and what `one version` of make build
# and make install prints. Empty: the version Go records itself (the tag of a
# clean checkout of it, else a pseudo-version).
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

# ------------------------------------------------------- versions & releasing
#
# Thin wrappers over scripts/release.sh, which reads VERSION, FORCE, ORIGIN and
# BRANCH from the environment; run it directly for the same result:
#   scripts/release.sh changes
# A release is a vX.Y.Z tag pushed to origin; the binary is
# go install github.com/assanoff/one@vX.Y.Z. The script refuses a dirty tree, a
# commit not on origin/master, a version that is not one step up and a release
# without changes (FORCE=1), and runs make check before it tags.
RELEASE := scripts/release.sh

.PHONY: version
version: ## The latest released version
	@$(RELEASE) version

.PHONY: changes
changes: ## The commits since the latest release
	@$(RELEASE) changes

# feat: is a minor step, a ! or BREAKING CHANGE a major one (minor below v1),
# anything else a patch.
.PHONY: release-suggest
release-suggest: ## The version the commits since the last tag call for
	@$(RELEASE) suggest

.PHONY: release
release: ## Tag and push VERSION: make release VERSION=v0.1.0
	@$(RELEASE) release

.PHONY: release-auto
release-auto: ## Tag and push the version release-suggest prints
	@$(RELEASE) auto

.PHONY: release-patch
release-patch: ## Tag and push the next patch version
	@$(RELEASE) bump patch

.PHONY: release-minor
release-minor: ## Tag and push the next minor version
	@$(RELEASE) bump minor

# From v2 on the module path needs a /vN suffix.
.PHONY: release-major
release-major: ## Tag and push the next major version
	@$(RELEASE) bump major

# The release gates, runnable on their own to see what a release would say
# before cutting one.
.PHONY: check-clean check-pushed check-version check-changes
check-clean: ## Release gate: nothing uncommitted
	@$(RELEASE) $@

check-pushed: ## Release gate: HEAD is on origin/master
	@$(RELEASE) $@

check-version: ## Release gate: VERSION is one step above the latest tag
	@$(RELEASE) $@

check-changes: ## Release gate: commits since the latest tag
	@$(RELEASE) $@
