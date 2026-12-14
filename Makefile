SHELL := /bin/sh

GO ?= go
VERSION ?= 0.1.0
BIN := bin/portrait
DIST := dist

DEV_DATA_DIR ?= .dev-data
DEV_UI_ADDR ?= 127.0.0.1:17080
DEV_MESH_ADDR ?= 127.0.0.1:17081
DEV_BRIDGE_ADDR ?= 127.0.0.1:17082
DEV_UI_PASSWORD ?= portrait
DEV_WEB_PORT ?= 5173
DEV_TUN ?= 0

.PHONY: dev dev-web dev-backend web-build build build-all macos-app test clean

dev:
	@PORTRAIT_DEV_DATA_DIR="$(DEV_DATA_DIR)" PORTRAIT_DEV_UI_ADDR="$(DEV_UI_ADDR)" \
		PORTRAIT_DEV_MESH_ADDR="$(DEV_MESH_ADDR)" PORTRAIT_DEV_BRIDGE_ADDR="$(DEV_BRIDGE_ADDR)" \
		PORTRAIT_DEV_UI_PASSWORD="$(DEV_UI_PASSWORD)" PORTRAIT_DEV_WEB_PORT="$(DEV_WEB_PORT)" \
		PORTRAIT_DEV_TUN="$(DEV_TUN)" ./build/dev.sh

dev-web:
	cd web && PORTRAIT_DEV_PROXY="http://$(DEV_UI_ADDR)" pnpm dev --port $(DEV_WEB_PORT) --strictPort

dev-backend:
	@PORTRAIT_DEV_DATA_DIR="$(DEV_DATA_DIR)" PORTRAIT_DEV_UI_ADDR="$(DEV_UI_ADDR)" \
		PORTRAIT_DEV_MESH_ADDR="$(DEV_MESH_ADDR)" PORTRAIT_DEV_UI_PASSWORD="$(DEV_UI_PASSWORD)" \
		PORTRAIT_DEV_TUN="$(DEV_TUN)" ./build/dev.sh --backend-only

web-build:
	cd web && { pnpm install --frozen-lockfile || pnpm install; } && pnpm build

build: web-build
	CGO_ENABLED=0 $(GO) build -tags purego -trimpath -ldflags "-s -w -X portrait/internal/buildinfo.Version=$(VERSION)" -o $(BIN) ./cmd/portrait

build-all: web-build
	@mkdir -p $(DIST)
	@set -e; for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do \
		os=$${target%/*}; arch=$${target#*/}; ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		echo "building $(DIST)/portrait-$$os-$$arch$$ext"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -tags purego -trimpath -ldflags "-s -w -X portrait/internal/buildinfo.Version=$(VERSION)" -o "$(DIST)/portrait-$$os-$$arch$$ext" ./cmd/portrait; \
	done

macos-app:
	sh ./build/package-macos-app.sh

test: web-build
	$(GO) test -race -tags purego ./...

clean:
	rm -rf $(BIN) $(DIST) build/.dev
