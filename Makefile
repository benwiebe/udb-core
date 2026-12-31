OUTPUT    := udb
REPO_ROOT := $(abspath $(dir $(lastword $(MAKEFILE_LIST))))
LIB_DIR   := $(REPO_ROOT)/build/libs/rpi-rgb-led-matrix
UNAME_S   := $(shell uname -s)

# The Linux display host links the pinned matrix library. Core does not.
ifeq ($(UNAME_S),Linux)
MATRIX_ENV = CGO_CFLAGS="-O2 -g -I$(LIB_DIR)/include" \
	CGO_LDFLAGS="$(LIB_DIR)/lib/librgbmatrix.a -lstdc++ -lm"
endif

# Space-separated list of plugin module paths (with optional @version) to include.
# When set, plugin_imports.go is regenerated before building.
# When unset, whatever is already in plugin_imports.go is used.
#
# Examples:
#   make build PLUGINS="github.com/benwiebe/udb-plugin-nhl"
#   make build PLUGINS="github.com/benwiebe/udb-plugin-nhl@v1.2.0 github.com/benwiebe/udb-plugin-weather"
PLUGINS ?=

# ── Cross-compilation targets ─────────────────────────────────────────────────
# Requires Zig: brew install zig
#
# Pi 3 / Pi 4 / Pi 5 / Pi Zero 2 W  →  make build-pi   (arm64, 64-bit OS)
# Pi Zero / Pi Zero W                →  make build-pi-zero  (armv6, 32-bit OS)
#
# PLUGINS= works the same as for the native build target.

ZIG_TARGET_ARM64 := aarch64-linux-gnu
ZIG_TARGET_ARMV6 := arm-linux-gnueabihf
ZIG_CPU_ARMV6 := arm1176jzf_s

LIB_DIR_ARM64 := $(REPO_ROOT)/build/libs/rpi-rgb-led-matrix-$(ZIG_TARGET_ARM64)
LIB_DIR_ARMV6 := $(REPO_ROOT)/build/libs/rpi-rgb-led-matrix-$(ZIG_TARGET_ARMV6)
PI_ENV = GOOS=linux $(PI_ARCH) CGO_ENABLED=1 \
	CC="zig cc -target $(PI_TARGET) $(PI_CPU)" \
	CXX="zig c++ -target $(PI_TARGET) $(PI_CPU)"
PI_CFLAGS = -O2 -g -fno-sanitize=all
PI_MATRIX_ENV = CGO_CFLAGS="$(PI_CFLAGS) -I$(PI_LIB_DIR)/include" \
	CGO_LDFLAGS="$(PI_LIB_DIR)/lib/librgbmatrix.a -lstdc++ -lm"

.PHONY: all build build-pi build-pi-arm64 build-pi-zero \
        build-web package package-pi package-pi-zero package-source \
        test clean deps tidy setup-lib \
        setup-cross-lib-arm64 setup-cross-lib-armv6 \
        fmt vet

all: tidy deps build

# ── Native build ──────────────────────────────────────────────────────────────

build: setup-lib
ifneq ($(PLUGINS),)
	./scripts/build-with-plugins.sh $(PLUGINS)
endif
ifeq ($(UNAME_S),Linux)
	go build -v $(CORE_FLAGS) -o $(OUTPUT)-core ./cmd/udb-core
	go build -v -o $(OUTPUT) ./cmd/udb
else
	go build -v $(CORE_FLAGS) -o $(OUTPUT) ./cmd/udb-core
endif
	$(MATRIX_ENV) go build -v -o $(OUTPUT)-display ./cmd/udb-display

test: setup-lib
	$(MATRIX_ENV) go test -v ./...

# Clone and compile the rpi-rgb-led-matrix C library (Linux only).
# The script is idempotent: skips cloning if the repo is already present.
setup-lib:
ifeq ($(UNAME_S),Linux)
	./scripts/setup_matrix_library.sh
else
	@echo "Skipping LED matrix library setup (not Linux)"
endif

# ── Cross-compile for Raspberry Pi ───────────────────────────────────────────

# Pi 3, Pi 4, Pi 5, Pi Zero 2 W — 64-bit arm64 OS (most common modern target)
build-pi: build-pi-arm64

build-pi-arm64: PI_ARCH = GOARCH=arm64
build-pi-arm64: PI_TARGET = $(ZIG_TARGET_ARM64)
build-pi-arm64: PI_LIB_DIR = $(LIB_DIR_ARM64)
build-pi-arm64: setup-cross-lib-arm64
ifneq ($(PLUGINS),)
	./scripts/build-with-plugins.sh $(PLUGINS)
endif
	$(PI_ENV) CGO_CFLAGS="$(PI_CFLAGS)" go build -v $(CORE_FLAGS) -o $(OUTPUT)-linux-arm64-core ./cmd/udb-core
	$(PI_ENV) CGO_CFLAGS="$(PI_CFLAGS)" go build -v -o $(OUTPUT)-linux-arm64 ./cmd/udb
	$(PI_ENV) $(PI_MATRIX_ENV) go build -v -o $(OUTPUT)-linux-arm64-display ./cmd/udb-display

# Pi Zero / Pi Zero W — 32-bit ARMv6 OS
build-pi-zero: PI_ARCH = GOARCH=arm GOARM=6
build-pi-zero: PI_TARGET = $(ZIG_TARGET_ARMV6)
build-pi-zero: PI_CPU = -mcpu=$(ZIG_CPU_ARMV6)
build-pi-zero: PI_LIB_DIR = $(LIB_DIR_ARMV6)
build-pi-zero: setup-cross-lib-armv6
ifneq ($(PLUGINS),)
	./scripts/build-with-plugins.sh $(PLUGINS)
endif
	$(PI_ENV) CGO_CFLAGS="$(PI_CFLAGS)" go build -v $(CORE_FLAGS) -o $(OUTPUT)-linux-armv6-core ./cmd/udb-core
	$(PI_ENV) CGO_CFLAGS="$(PI_CFLAGS)" go build -v -o $(OUTPUT)-linux-armv6 ./cmd/udb
	$(PI_ENV) $(PI_MATRIX_ENV) go build -v -o $(OUTPUT)-linux-armv6-display ./cmd/udb-display

setup-cross-lib-arm64:
	./scripts/setup-cross-compile-lib.sh $(ZIG_TARGET_ARM64)

setup-cross-lib-armv6:
	./scripts/setup-cross-compile-lib.sh $(ZIG_TARGET_ARMV6) $(ZIG_CPU_ARMV6)

# ── Transferable bundles ─────────────────────────────────────────────────────

HOST_PLATFORM := $(shell go env GOOS)-$(shell go env GOARCH)
BUNDLE_STAGE := $(REPO_ROOT)/build/package-artifacts
SOURCE_REF ?= HEAD

build-web:
	npm --prefix web ci --no-audit --no-fund
	npm --prefix web run build

package: build-web
	mkdir -p "$(BUNDLE_STAGE)/$(HOST_PLATFORM)"
	$(MAKE) build CORE_FLAGS=-tags=webui OUTPUT="$(BUNDLE_STAGE)/$(HOST_PLATFORM)/udb"
	sh ./scripts/package.sh "$(BUNDLE_STAGE)/$(HOST_PLATFORM)/udb" "$(HOST_PLATFORM)"

package-pi: build-web
	mkdir -p "$(BUNDLE_STAGE)/pi"
	$(MAKE) build-pi CORE_FLAGS=-tags=webui OUTPUT="$(BUNDLE_STAGE)/pi/udb"
	sh ./scripts/package.sh "$(BUNDLE_STAGE)/pi/udb-linux-arm64" linux-arm64

package-pi-zero: build-web
	mkdir -p "$(BUNDLE_STAGE)/pi-zero"
	$(MAKE) build-pi-zero CORE_FLAGS=-tags=webui OUTPUT="$(BUNDLE_STAGE)/pi-zero/udb"
	sh ./scripts/package.sh "$(BUNDLE_STAGE)/pi-zero/udb-linux-armv6" linux-armv6

package-source:
	sh ./scripts/checkout_matrix_library.sh "$(LIB_DIR_ARM64)"
	python3 ./scripts/release-artifacts.py source "$(SOURCE_REF)"

# ── Utilities ─────────────────────────────────────────────────────────────────

deps:
	go mod download
	go mod verify

tidy:
	go mod tidy

fmt:
	go fmt ./...

vet: setup-lib
	$(MATRIX_ENV) go vet ./...

clean:
	rm -f $(OUTPUT) $(OUTPUT)-core $(OUTPUT)-display \
		$(OUTPUT)-linux-arm64 $(OUTPUT)-linux-arm64-core $(OUTPUT)-linux-arm64-display \
		$(OUTPUT)-linux-armv6 $(OUTPUT)-linux-armv6-core $(OUTPUT)-linux-armv6-display
	rm -rf ./build/ ./internal/management/dist/
