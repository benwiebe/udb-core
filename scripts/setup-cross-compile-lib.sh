#!/usr/bin/env bash
# setup-cross-compile-lib.sh — cross-compile rpi-rgb-led-matrix for a target
# triple using Zig as the C/C++ cross-compiler.
#
# Usage: scripts/setup-cross-compile-lib.sh <zig-target-triple> [cpu]
# Example: scripts/setup-cross-compile-lib.sh aarch64-linux-gnu
#
# The compiled library lands in build/libs/rpi-rgb-led-matrix-<target>/
# so it does not conflict with the native library built by setup_matrix_library.sh.
#
# Install Zig: brew install zig

set -euo pipefail

TARGET="${1:?Usage: $0 <zig-target-triple>}"
TARGET_CPU="${2:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
LIB_DIR="$REPO_ROOT/build/libs/rpi-rgb-led-matrix-$TARGET"

if ! command -v zig &>/dev/null; then
    echo "Error: zig is not installed. Install with: brew install zig" >&2
    exit 1
fi

sh "$SCRIPT_DIR/checkout_matrix_library.sh" "$LIB_DIR"

echo "Cross-compiling rpi-rgb-led-matrix for $TARGET..."
CPU_FLAG=""
if [ -n "$TARGET_CPU" ]; then
    CPU_FLAG="-mcpu=$TARGET_CPU"
fi

make -C "$LIB_DIR/lib" \
    CC="zig cc -target $TARGET $CPU_FLAG" \
    CXX="zig c++ -target $TARGET $CPU_FLAG" \
    AR="zig ar" \
    LTO_FLAGS="" \
    CPU_ARCH_FLAGS="" \
    -j

echo "Done: $LIB_DIR/lib/librgbmatrix.a"
