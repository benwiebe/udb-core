#!/bin/sh

REPO_ROOT=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
LIB_DIR="$REPO_ROOT/build/libs/rpi-rgb-led-matrix"

set -e
sh "$REPO_ROOT/scripts/checkout_matrix_library.sh" "$LIB_DIR"
make -C "$LIB_DIR/lib" -j
