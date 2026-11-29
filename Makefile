# Divvy build tasks: one binary with the UI embedded.
#
# web/dist is committed and embedded, so the Go build produces a runnable
# single executable without Node. `make build` also hides the console window
# on Windows. Rebuild the UI after editing web/src and commit web/dist.

WEB_DIR := web
EXE     := $(shell go env GOEXE)
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDVARS  := -s -w -X main.version=$(VERSION)
LDVARS_WINDOWS := -s -w -H=windowsgui -X main.version=$(VERSION)

ifeq ($(OS),Windows_NT)
HOST_LD := $(LDVARS_WINDOWS)
else
HOST_LD := $(LDVARS)
endif

.PHONY: help web-install web-build build build-debug build-windows test test-race vet fmt clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
	| awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

$(WEB_DIR)/node_modules: $(WEB_DIR)/package-lock.json
	cd $(WEB_DIR) && npm ci

web-install: $(WEB_DIR)/node_modules ## Install web dependencies (npm ci)

web-build: $(WEB_DIR)/node_modules ## Rebuild the UI into web/dist
	cd $(WEB_DIR) && npm run build

build: ## Build the single executable into bin/divvy (native window; no console)
	go build -trimpath -ldflags "$(HOST_LD)" -o bin/divvy$(EXE) ./cmd/divvy

build-debug: ## Build a console-visible executable for troubleshooting
	go build -trimpath -ldflags "$(LDVARS)" -o bin/divvy-debug$(EXE) ./cmd/divvy

build-windows: ## Cross-build the single exe into bin/divvy.exe (amd64, no console)
	GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDVARS_WINDOWS)" -o bin/divvy.exe ./cmd/divvy

test: ## Run Go tests
	go test ./... -count=1

test-race: ## Run Go tests with the race detector
	go test -race ./... -count=1

vet: ## Run go vet
	go vet ./...

fmt: ## Check gofmt on tracked files
	@unformatted=$$(gofmt -l $$(git ls-files '*.go')); \
	if [ -n "$$unformatted" ]; then echo "$$unformatted"; exit 1; fi

clean: ## Remove build output and web dependencies
	rm -rf bin $(WEB_DIR)/node_modules $(WEB_DIR)/.vite
