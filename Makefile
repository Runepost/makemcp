# Development, versioning and release tasks for makemcp itself.
# Run `make help` for the list of targets.

BINARY    := makemcp
PKG       := ./cmd/makemcp
DIST      := dist
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

# The VERSION file is the single source of truth (see `make help`).
VERSION := $(shell cat VERSION 2>/dev/null | tr -d '[:space:]')
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
TAGGED  := $(shell git describe --exact-match --tags HEAD 2>/dev/null)

# A build of exactly the commit tagged v$(VERSION) is a release build and
# carries the plain version. Anything else is marked as a development build.
# Override with BUILD_VERSION=... if needed.
ifndef BUILD_VERSION
ifeq ($(TAGGED),v$(VERSION))
BUILD_VERSION := $(VERSION)
else
BUILD_VERSION := $(VERSION)-dev+$(COMMIT)
endif
endif

LDFLAGS := -s -w -X main.version=$(BUILD_VERSION)
GOBUILD := CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)'

.PHONY: all build install test race cover vet lint fmt check-fmt tidy \
	dist clean version bump-patch bump-minor bump-major set-version \
	check-release release help

all: fmt vet test build ## Format, vet, test and build

# --- Build ---------------------------------------------------------------

build: ## Build bin/makemcp for this machine
	$(GOBUILD) -o bin/$(BINARY) $(PKG)

install: ## Install makemcp into GOBIN
	CGO_ENABLED=0 go install -trimpath -ldflags '$(LDFLAGS)' $(PKG)

dist: ## Build release archives and checksums for linux and darwin (amd64, arm64) into dist/
	@mkdir -p $(DIST)/.stage
	@rm -f $(DIST)/*.tar.gz $(DIST)/checksums.txt
	@for t in $(PLATFORMS); do \
		os=$${t%/*}; arch=$${t#*/}; \
		name=$(BINARY)_$(BUILD_VERSION)_$${os}_$${arch}; \
		echo "building $$name"; \
		mkdir -p $(DIST)/.stage/$$name; \
		GOOS=$$os GOARCH=$$arch $(GOBUILD) -o $(DIST)/.stage/$$name/$(BINARY) $(PKG) || exit 1; \
		cp README.md LICENSE $(DIST)/.stage/$$name/; \
		tar -czf $(DIST)/$$name.tar.gz -C $(DIST)/.stage $$name || exit 1; \
	done
	@rm -rf $(DIST)/.stage
	@cd $(DIST) && shasum -a 256 *.tar.gz > checksums.txt
	@echo; cat $(DIST)/checksums.txt

# --- Quality -------------------------------------------------------------

test: ## Run unit tests
	go test ./...

race: ## Run tests with the race detector, uncached (what CI runs)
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

# --- Versioning ----------------------------------------------------------

version: ## Print the version from VERSION and the version a build would embed
	@echo "VERSION file:  $(VERSION)"
	@echo "build version: $(BUILD_VERSION)"

bump-patch: ## Bump X.Y.Z -> X.Y.(Z+1) and roll the changelog
	@scripts/version.sh bump patch

bump-minor: ## Bump X.Y.Z -> X.(Y+1).0 and roll the changelog
	@scripts/version.sh bump minor

bump-major: ## Bump X.Y.Z -> (X+1).0.0 and roll the changelog
	@scripts/version.sh bump major

set-version: ## Set an explicit version: make set-version V=1.2.3
	@test -n "$(V)" || { echo "usage: make set-version V=X.Y.Z"; exit 1; }
	@scripts/version.sh set $(V)

check-release: ## Verify the repository is ready to be released
	@test "$$(git rev-parse --abbrev-ref HEAD)" = "main" || { echo "release from main (on $$(git rev-parse --abbrev-ref HEAD))"; exit 1; }
	@test -z "$$(git status --porcelain --untracked-files=no | grep -v -e ' VERSION$$' -e ' CHANGELOG.md$$')" \
		|| { echo "working tree has changes besides VERSION and CHANGELOG.md:"; git status --short; exit 1; }
	@! git rev-parse -q --verify refs/tags/v$(VERSION) >/dev/null || { echo "tag v$(VERSION) already exists; bump the version first"; exit 1; }
	@scripts/version.sh notes $(VERSION) >/dev/null
	@echo "ready to release v$(VERSION)"

release: check-release race ## Commit VERSION/CHANGELOG if changed and create the annotated tag v$(VERSION)
	@git add VERSION CHANGELOG.md
	@git diff --cached --quiet || git commit -q -m "Release v$(VERSION)"
	@git tag -a v$(VERSION) -m "makemcp v$(VERSION)"
	@echo
	@echo "Created tag v$(VERSION). Publish it with:"
	@echo "  git push origin main v$(VERSION)"
	@echo "The Release workflow then builds the binaries and creates the GitHub release."

# --- Housekeeping --------------------------------------------------------

clean: ## Remove build output
	go clean
	rm -rf bin $(DIST)
	rm -f coverage.out

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-14s %s\n", $$1, $$2}'
