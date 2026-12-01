# Quipu build targets. Heavy work (build, test, web) runs on the remote build
# machine per CLAUDE.md; these targets are what you run there and in CI.

GO        ?= go
PKG       := github.com/evilgaoshu/quipu
# Version without the leading "v" (the same form as GoReleaser's {{.Version}}).
VERSION   ?= $(shell git describe --tags --dirty 2>/dev/null | sed 's/^v//' | grep . || echo dev)
COMMIT    ?= $(shell git rev-parse --short HEAD 2>/dev/null)
DATE      ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS   := -s -w \
	-X $(PKG)/internal/buildinfo.Version=$(VERSION) \
	-X $(PKG)/internal/buildinfo.Commit=$(COMMIT) \
	-X $(PKG)/internal/buildinfo.Date=$(DATE)
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

export CGO_ENABLED ?= 0

.PHONY: all build test race lint fmt vet web web-test web-e2e cross snapshot release-check contract upgrade-test upgrade-fixture docs clean

all: lint test build

## build: build bin/quipu for the host platform (pure Go, CGO_ENABLED=0)
build:
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/quipu ./cmd/quipu

## test: run all tests with the race detector (needs cgo for -race)
test:
	CGO_ENABLED=1 $(GO) test -race -count=1 ./...

## lint: gofmt check, go vet, and golangci-lint when installed
lint:
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	$(GO) vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run ./...; else echo "golangci-lint not installed; skipped"; fi

fmt:
	gofmt -w .

## contract: interface-freeze tests (REST vs docs/openapi.yaml, MCP and CLI snapshots); UPDATE=1 rewrites the snapshots
contract:
	$(GO) test -count=1 ./internal/contract $(if $(UPDATE),-update)

## upgrade-test: migrate databases made by every released version (committed fixtures, then fresh ones from GitHub Releases)
upgrade-test:
	$(GO) test -count=1 -run TestUpgradeFromReleasedVersions ./internal/store
	@root=$$(mktemp -d); \
	for v in $$(sed -e 's/#.*//' -e '/^[[:space:]]*$$/d' internal/store/testdata/released-versions.txt); do \
		bash internal/store/testdata/upgrade/release-fixture.sh $$v $$root || exit 1; \
	done; \
	QUIPU_UPGRADE_FIXTURES=$$root $(GO) test -count=1 -run TestUpgradeFromReleasedVersions ./internal/store

## upgrade-fixture: commit-ready fixture for a published release, e.g. make upgrade-fixture RELEASE=0.2.0
upgrade-fixture:
	@test -n "$(RELEASE)" || { echo "usage: make upgrade-fixture RELEASE=x.y.z"; exit 2; }
	bash internal/store/testdata/upgrade/release-fixture.sh $(RELEASE) internal/store/testdata/upgrade --gzip

## docs: build the documentation site into site/build/docs and check its links offline
docs:
	cd site/docsgen && $(GO) run . -repo ../.. -out ../build/docs

## web: build the React UI in web/ and copy it into internal/webui/dist for embedding
web:
	@if [ -f web/package.json ]; then \
		cd web && npm ci && npm run build && cd .. && \
		find internal/webui/dist -mindepth 1 ! -name .keep -delete && \
		cp -R web/dist/. internal/webui/dist/; \
	else \
		echo "web/ not present yet; the binary serves a placeholder page"; \
	fi

## web-test: type-check and unit-test the UI (Vitest + Testing Library, mock backend)
web-test:
	cd web && npm ci && npm run typecheck && npm test

## web-e2e: Playwright smoke test against the mock build (needs `npx playwright install chromium`)
web-e2e:
	cd web && npm ci && npm run build:mock && npm run e2e

## cross: cross-compile for every release platform into dist/
cross:
	@mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "build $$os/$$arch"; \
		GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o dist/quipu-$$os-$$arch$$ext ./cmd/quipu || exit 1; \
	done

## snapshot: full release build without publishing (GoReleaser: web UI, archives, checksums, SBOMs)
snapshot:
	goreleaser release --snapshot --clean --skip=sign

## release-check: validate .goreleaser.yaml
release-check:
	goreleaser check

# Real releases are cut by pushing a v* tag: .github/workflows/release.yml runs GoReleaser.

clean:
	rm -rf bin dist
