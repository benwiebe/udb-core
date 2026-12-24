#!/bin/sh

REPO_ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
LIB_DIR="$REPO_ROOT/build/libs/rpi-rgb-led-matrix"

set -e
sh "$REPO_ROOT/scripts/checkout_matrix_library.sh" "$LIB_DIR"
make -C "$LIB_DIR/lib" -j
