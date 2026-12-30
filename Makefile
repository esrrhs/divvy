# Divvy build tasks: one binary with a built-in desktop UI.
# `make build` also hides the console window on Windows.

EXE     := $(shell go env GOEXE)
VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDVARS  := -s -w -X main.version=$(VERSION)
LDVARS_WINDOWS := -s -w -H=windowsgui -X main.version=$(VERSION)

ifeq ($(OS),Windows_NT)
HOST_LD := $(LDVARS_WINDOWS)
else
HOST_LD := $(LDVARS)
endif

.PHONY: help build build-debug build-windows test test-race vet fmt clean

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
	| awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

build: ## Build the single executable into bin/divvy (native window; no console)
	go build -trimpath -ldflags "$(HOST_LD)" -o bin/divvy$(EXE) ./cmd/divvy
	@./scripts/sign-macos.sh bin/divvy$(EXE) com.esrrhs.divvy

build-debug: ## Build a console-visible executable for troubleshooting
	go build -trimpath -ldflags "$(LDVARS)" -o bin/divvy-debug$(EXE) ./cmd/divvy
	@./scripts/sign-macos.sh bin/divvy-debug$(EXE) com.esrrhs.divvy.debug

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

clean: ## Remove build output
	rm -rf bin
