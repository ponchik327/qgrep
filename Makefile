SHELL := /usr/bin/env bash
.DEFAULT_GOAL := help

# ---- versions (pinned, do not bump casually) --------------------------------
GOLANGCI_LINT_VERSION       := latest
MOCKERY_VERSION             := latest
GOFUMPT_VERSION             := latest
GOIMPORTS_VERSION           := latest
LEFTHOOK_VERSION            := latest
PROTOC_GEN_GO_VERSION       := latest
PROTOC_GEN_GO_GRPC_VERSION  := latest

# ---- paths ------------------------------------------------------------------
MODULE        := github.com/ponchik327/qgrep
ROOT_DIR      := $(shell pwd)
LOCAL_BIN     := $(ROOT_DIR)/bin
export PATH   := $(LOCAL_BIN):$(PATH)
export GOBIN  := $(LOCAL_BIN)

GOLANGCI_LINT      := $(LOCAL_BIN)/golangci-lint
MOCKERY            := $(LOCAL_BIN)/mockery
GOFUMPT            := $(LOCAL_BIN)/gofumpt
GOIMPORTS          := $(LOCAL_BIN)/goimports
LEFTHOOK           := $(LOCAL_BIN)/lefthook
PROTOC_GEN_GO      := $(LOCAL_BIN)/protoc-gen-go
PROTOC_GEN_GO_GRPC := $(LOCAL_BIN)/protoc-gen-go-grpc

# ---- helpers ----------------------------------------------------------------

# install-tool TOOL_BIN PACKAGE VERSION
# Installs only if the binary is missing or version differs (best-effort check).
define install-tool
	@mkdir -p $(LOCAL_BIN); \
	if [ -x "$(1)" ] && $(1) --version 2>/dev/null | grep -q "$(subst v,,$(3))"; then \
		echo ">> $$(basename $(1)) $(3) already installed"; \
	else \
		echo ">> installing $(2)@$(3)"; \
		GOBIN=$(LOCAL_BIN) go install $(2)@$(3); \
	fi
endef

# ---- tools ------------------------------------------------------------------
.PHONY: tools
tools: $(GOLANGCI_LINT) $(MOCKERY) $(GOFUMPT) $(GOIMPORTS) $(LEFTHOOK) $(PROTOC_GEN_GO) $(PROTOC_GEN_GO_GRPC) ## install all dev tools into ./bin

$(GOLANGCI_LINT):
	$(call install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))

$(MOCKERY):
	$(call install-tool,$(MOCKERY),github.com/vektra/mockery/v2,$(MOCKERY_VERSION))

$(GOFUMPT):
	$(call install-tool,$(GOFUMPT),mvdan.cc/gofumpt,$(GOFUMPT_VERSION))

$(GOIMPORTS):
	$(call install-tool,$(GOIMPORTS),golang.org/x/tools/cmd/goimports,$(GOIMPORTS_VERSION))

$(LEFTHOOK):
	$(call install-tool,$(LEFTHOOK),github.com/evilmartians/lefthook,$(LEFTHOOK_VERSION))

$(PROTOC_GEN_GO):
	$(call install-tool,$(PROTOC_GEN_GO),google.golang.org/protobuf/cmd/protoc-gen-go,$(PROTOC_GEN_GO_VERSION))

$(PROTOC_GEN_GO_GRPC):
	$(call install-tool,$(PROTOC_GEN_GO_GRPC),google.golang.org/grpc/cmd/protoc-gen-go-grpc,$(PROTOC_GEN_GO_GRPC_VERSION))

.PHONY: install-hooks
install-hooks: $(LEFTHOOK) ## install lefthook git hooks
	$(LEFTHOOK) install

# ---- format / lint ----------------------------------------------------------
.PHONY: fmt
fmt: $(GOFUMPT) $(GOIMPORTS) ## format code (gofumpt + goimports)
	$(GOFUMPT) -w .
	$(GOIMPORTS) -w -local $(MODULE) .

.PHONY: fmt-check
fmt-check: $(GOFUMPT) $(GOIMPORTS) ## fail if code is not formatted
	@out=$$($(GOFUMPT) -l .); \
	if [ -n "$$out" ]; then \
		echo "gofumpt: the following files need formatting:"; echo "$$out"; \
		echo "run 'make fmt'"; exit 1; \
	fi
	@out=$$($(GOIMPORTS) -l -local $(MODULE) .); \
	if [ -n "$$out" ]; then \
		echo "goimports: the following files need formatting:"; echo "$$out"; \
		echo "run 'make fmt'"; exit 1; \
	fi

.PHONY: lint
lint: $(GOLANGCI_LINT) ## run golangci-lint
	$(GOLANGCI_LINT) run ./...

# ---- generate ---------------------------------------------------------------
.PHONY: mocks
mocks: $(MOCKERY) $(GOIMPORTS) $(GOFUMPT) ## regenerate mocks (cleans old ones first, then formats)
	@find . -type d -name mocks -not -path './bin/*' -exec rm -rf {} + 2>/dev/null || true
	$(MOCKERY)
	@# Mockery's output is not gofumpt/goimports-canonical; normalise it so
	@# fmt-check stays green right after regeneration.
	@find . -type d -name mocks -not -path './bin/*' -print0 | \
		xargs -0 -I {} sh -c '$(GOFUMPT) -w {}; $(GOIMPORTS) -w -local $(MODULE) {}'

.PHONY: proto
proto: $(PROTOC_GEN_GO) $(PROTOC_GEN_GO_GRPC) ## generate Go code from .proto files (needs system protoc)
	@if ! command -v protoc >/dev/null 2>&1; then \
		echo "protoc not found in PATH. Install once:"; \
		echo "  Debian/Ubuntu: sudo apt install -y protobuf-compiler"; \
		echo "  macOS:         brew install protobuf"; \
		exit 1; \
	fi
	@mkdir -p internal/pb
	protoc \
		--plugin=protoc-gen-go=$(PROTOC_GEN_GO) \
		--plugin=protoc-gen-go-grpc=$(PROTOC_GEN_GO_GRPC) \
		--go_out=. --go_opt=module=$(MODULE) \
		--go-grpc_out=. --go-grpc_opt=module=$(MODULE) \
		proto/qgrep.proto

.PHONY: generate
generate: proto mocks ## run all code generation

# ---- test / build -----------------------------------------------------------
.PHONY: test
test: ## run tests with race detector
	go test -race -count=1 ./...

.PHONY: test-cover
test-cover: ## run tests with coverage report
	go test -race -count=1 -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "coverage report: coverage.html"

.PHONY: build
build: ## build qgrep binary
	go build -o $(LOCAL_BIN)/qgrep ./cmd/qgrep

.PHONY: demo
demo: build ## run the local demo
	@bash examples/demo.sh

.PHONY: bench
bench: build ## run comparative benchmark
	@bash benchmark/compare.sh

.PHONY: clean
clean: ## remove build artifacts (keeps tools)
	rm -f $(LOCAL_BIN)/qgrep coverage.out coverage.html

.PHONY: ci
ci: fmt-check lint test ## combined CI target

.PHONY: help
help: ## show this help
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)
