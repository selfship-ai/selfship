.PHONY: build run dev test lint tidy clean release release-snapshot ui

BINARY := selfship
BRIDGE := selfship-bridge
MAIN   := ./cmd/selfship
DIST   := dist

# Version: read from VERSION file (single source of truth).
# For dev builds (not on a git tag), append commit hash + dirty flag.
# GoReleaser overrides version with the git tag during CI release.
VERSION ?= $(shell cat VERSION 2>/dev/null || echo 0.0.0-dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

# If HEAD is not exactly on a git tag, append commit + dirty for traceability.
GIT_TAG := $(shell git describe --tags --exact-match 2>/dev/null)
ifeq ($(strip $(GIT_TAG)),)
  DIRTY := $(shell git diff --quiet 2>/dev/null || echo "-dirty")
  VERSION := $(VERSION)-g$(COMMIT)$(DIRTY)
endif

LDFLAGS := -s -w \
	-X github.com/selfship-ai/selfship/internal/version.Version=$(VERSION) \
	-X github.com/selfship-ai/selfship/internal/version.Commit=$(COMMIT) \
	-X github.com/selfship-ai/selfship/internal/version.Date=$(DATE)

build: ui
	go build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY) $(MAIN)
	go build -ldflags "$(LDFLAGS)" -o $(DIST)/$(BRIDGE) ./cmd/selfship-bridge

run: build
	./$(DIST)/$(BINARY) start

# Rebuilds dist/selfship on change and restarts it against ~/.selfship.
dev:
	./scripts/dev.sh

test: ui
	go test ./...

# templ generates Go. The Tailwind standalone executable compiles daisyUI CSS.
# Neither step uses Node.
ui:
	./scripts/ui.sh

tidy:
	go mod tidy

clean:
	rm -rf $(DIST)

# Requires: https://goreleaser.com/install/
release:
	goreleaser release --clean

release-snapshot:
	goreleaser release --snapshot --clean
