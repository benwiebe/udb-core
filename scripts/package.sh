#!/bin/sh
set -eu

prefix=$1
platform=$2
repo=$(cd "$(dirname "$0")/.." && pwd)
output="$repo/build/packages"
mkdir -p "$output"
stage=$(mktemp -d "$output/.udb.XXXXXX")
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/files"

install -m 755 "$prefix" "$stage/files/udb"
install -m 755 "$prefix-display" "$stage/files/udb-display"
files="udb udb-display"
case "$platform" in
    linux-*)
        install -m 755 "$prefix-core" "$stage/files/udb-core"
        files="$files udb-core"
        ;;
esac
cp "$repo/config.json.example" "$repo/LICENSE" "$stage/files/"
cat > "$stage/files/START_HERE.txt" <<'INSTRUCTIONS'
Keep the UDB executables together. Start the application with ./udb.

For a new install, copy config.json.example to config.json and edit it for
your setup. For an upgrade, keep your existing config.json. UDB looks for
config.json in the current working directory.

For a Pi with HUB75, run sudo ./udb. For browser preview on Linux or macOS,
set display.type to http, run ./udb as your normal user, and open
http://localhost:8080. Use Ctrl+C to stop. For systemd and hardware setup see
https://github.com/benwiebe/udb-core/blob/main/docs/SETUP.md

Open http://<pi-ip>:8081 to use the management UI on your home network.
Set management.listen to change the address or port, or set management.enabled
to false to disable it.
INSTRUCTIONS
(
    cd "$stage/files"
    zip -q "../bundle.zip" $files config.json.example LICENSE START_HERE.txt
)
archive="$output/udb-$platform.zip"
mv "$stage/bundle.zip" "$archive"
printf '%s\n' "$archive"
