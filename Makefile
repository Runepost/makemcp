# Development tasks for makemcp itself.

BINARY  := makemcp
PKG     := ./cmd/makemcp
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: all build test race cover lint fmt vet check-fmt tidy install clean dist help

all: fmt vet test build ## Format, vet, test and build

build: ## Build bin/makemcp
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BINARY) $(PKG)

install: ## Install makemcp into GOBIN
	CGO_ENABLED=0 go install -trimpath -ldflags '$(LDFLAGS)' $(PKG)

test: ## Run unit tests
	go test ./...

race: ## Run tests with the race detector
	go test -race -count=1 ./...

cover: ## Write coverage.out and print a summary
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -n 1

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint (must be installed)
	golangci-lint run

fmt: ## Format all Go files
	gofmt -w .

check-fmt: ## Fail if any file needs formatting
	@test -z "$$(gofmt -l .)" || { echo "needs gofmt:"; gofmt -l .; exit 1; }

tidy: ## Tidy go.mod
	go mod tidy

dist: ## Cross-compile release binaries into dist/
	@mkdir -p dist
	@for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
		os=$${t%/*}; arch=$${t#*/}; \
		echo "building $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags '$(LDFLAGS)' \
			-o dist/$(BINARY)-$$os-$$arch $(PKG) || exit 1; \
	done

clean: ## Remove build output
	go clean
	rm -f coverage.out bin/$(BINARY)

help: ## Show this help
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'
