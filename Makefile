SHELL := /usr/bin/env bash
.PHONY: bootstrap dev check test e2e build image clean

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS := -s -w \
	-X modora.local/server/internal/config.Version=$(VERSION) \
	-X modora.local/server/internal/config.Commit=$(COMMIT) \
	-X modora.local/server/internal/config.BuildTime=$(BUILD_TIME)

bootstrap:
	@command -v go >/dev/null || (echo "missing go" >&2; exit 1)
	@command -v node >/dev/null || (echo "missing node" >&2; exit 1)
	@command -v pnpm >/dev/null || (echo "missing pnpm" >&2; exit 1)
	go mod download
	(cd web && pnpm install --frozen-lockfile)
	mkdir -p data

dev:
	mkdir -p data
	@set -euo pipefail; \
	if [ -z "$${MODORA_KEY_FILE:-}" ] && [ ! -e data/dev.key ]; then \
		umask 077; openssl rand -hex 32 > data/dev.key; \
	fi; \
	MODORA_KEY_FILE="$${MODORA_KEY_FILE:-data/dev.key}" MODORA_DB="$${MODORA_DB:-data/modora.db}" go run ./cmd/modora migrate; \
	trap 'kill 0' EXIT INT TERM; \
	MODORA_KEY_FILE="$${MODORA_KEY_FILE:-data/dev.key}" MODORA_DB="$${MODORA_DB:-data/modora.db}" MODORA_LISTEN="$${MODORA_LISTEN:-127.0.0.1:8765}" go run ./cmd/modora serve & \
	(cd web && pnpm dev) & \
	wait

check:
	@unformatted=$$(gofmt -l cmd internal migrations); \
	if [ -n "$$unformatted" ]; then \
		echo "Go files need gofmt:" >&2; \
		echo "$$unformatted" >&2; \
		exit 1; \
	fi
	go vet ./...
	(cd web && pnpm check)

test:
	go test ./...
	(cd web && pnpm test)

e2e:
	$(MAKE) build
	(cd web && pnpm test:e2e)

build:
	(cd web && pnpm build)
	rm -rf internal/webui/dist
	mkdir -p internal/webui/dist
	cp -R web/dist/. internal/webui/dist/
	mkdir -p bin
	CGO_ENABLED=0 go build -tags embed_webui -trimpath -ldflags "$(LDFLAGS)" -o bin/modora ./cmd/modora

image:
	docker build \
		--build-arg VERSION="$(VERSION)" \
		--build-arg COMMIT="$(COMMIT)" \
		--build-arg BUILD_TIME="$(BUILD_TIME)" \
		-t "modora:$(COMMIT)" \
		.

clean:
	rm -rf bin internal/webui/dist web/dist
