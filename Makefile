# monitaurus build targets. Everything here is also what CI runs, so a green
# `make ci` locally means a green pipeline.

GO ?= go
GOLANGCI_LINT ?= golangci-lint
GORELEASER ?= goreleaser

BINARY := monitaurus
PKG := ./cmd/monitaurus

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS := -s -w \
	-X main.Version=$(VERSION) \
	-X main.Commit=$(COMMIT) \
	-X main.Date=$(DATE)

export CGO_ENABLED = 0

.PHONY: all
all: build

.PHONY: build
build: ## compile the binary into the repository root
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) $(PKG)

.PHONY: install
install: ## install the binary into $(GOBIN) (or $(GOPATH)/bin)
	CGO_ENABLED=0 $(GO) install -trimpath -ldflags '$(LDFLAGS)' $(PKG)

.PHONY: test
test: ## run the test suite
	$(GO) test ./...

.PHONY: race
race: ## run the test suite under the race detector (needs cgo)
	CGO_ENABLED=1 $(GO) test -race ./...

.PHONY: vet
vet: ## run go vet
	$(GO) vet ./...

.PHONY: lint
lint: ## run golangci-lint
	$(GOLANGCI_LINT) run

.PHONY: tidy
tidy: ## check that go.mod/go.sum are tidy
	$(GO) mod tidy
	git diff --exit-code -- go.mod go.sum

.PHONY: ci
ci: build vet race lint tidy ## everything CI checks

.PHONY: release-dry
release-dry: ## build a full snapshot release without publishing or docker
	$(GORELEASER) release --snapshot --clean --skip=publish,docker

.PHONY: release-dry-docker
release-dry-docker: ## same, but also build the container images (needs a docker daemon)
	$(GORELEASER) release --snapshot --clean --skip=publish

.PHONY: check-release
check-release: ## validate .goreleaser.yaml against the v2 schema
	# Non-gating: `brews` is deprecated in favour of `homebrew_casks`, but a
	# cask has no `test` block, so we keep the formula until that is fixed
	# upstream. Everything else must stay clean.
	-$(GORELEASER) check

.PHONY: docker-build
docker-build: ## build the scratch image from a freshly cross-compiled linux binary
	CGO_ENABLED=0 GOOS=linux $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) $(PKG)
	docker build -t $(BINARY):$(VERSION) .

.PHONY: clean
clean: ## remove build output
	rm -rf dist $(BINARY)

.PHONY: help
help: ## list the targets
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) \
		| awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-22s\033[0m %s\n", $$1, $$2}'
