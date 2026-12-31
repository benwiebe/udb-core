#!/bin/sh
set -eu

# Pin the header and library together for the hosted C binding.
revision=a8dd6854580b7e2b18d0f697cec94415dd8824cd
upstream=https://github.com/hzeller/rpi-rgb-led-matrix.git
directory=$1
repo=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
release_source="$repo/release-sources/rpi-rgb-led-matrix-$revision.tar"

if [ -f "$release_source" ] && [ ! -d "$directory/.git" ]; then
    mkdir -p "$directory"
    tar -xf "$release_source" -C "$directory"
    exit 0
fi

if [ ! -d "$directory/.git" ]; then
    mkdir -p "$directory"
    git -C "$directory" init --quiet
    git -C "$directory" remote add origin "$upstream"
fi

if ! git -C "$directory" cat-file -e "$revision^{commit}" 2>/dev/null; then
    git -C "$directory" fetch --depth=1 "$upstream" "$revision"
fi

if [ "$(git -C "$directory" rev-parse --verify HEAD 2>/dev/null || true)" != "$revision" ]; then
    git -C "$directory" checkout --detach "$revision"
fi
