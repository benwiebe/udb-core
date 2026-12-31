#!/bin/sh
set -eu

prefix=$1
platform=$2
repo=$(cd "$(dirname "$0")/.." && pwd)
output=${UDB_PACKAGE_DIR:-"$repo/build/packages"}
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
python3 "$repo/scripts/release-artifacts.py" notices "$prefix" "$platform" "$stage/files/THIRD_PARTY_NOTICES"
cat > "$stage/files/START_HERE.txt" <<'INSTRUCTIONS'
Keep the UDB executables together. Start the application with ./udb.

For a new install, copy config.json.example to config.json and edit it for
your setup. For an upgrade, keep your existing config.json. UDB looks for
config.json in the current working directory.

For a Pi with HUB75, run sudo ./udb. For browser preview on Linux or macOS,
set display.type to http, run ./udb as your normal user, and open
http://localhost:8080. Set display.listen to share the unauthenticated preview
on a specific network address. Use Ctrl+C to stop. For systemd and hardware setup see
https://github.com/benwiebe/udb-core/blob/main/docs/SETUP.md

Open http://<pi-ip>:8081 to use the management UI on your home network. By
default, anyone who can reach it can operate UDB. Set management.listen to a
specific IP and port (for example 127.0.0.1:8081), or set management.enabled
to false to disable it. Add management.allowedOrigins for a local DNS name or
reverse proxy. Optional management.basicAuth uses a username and password in
your private config.json. Plain HTTP exposes credentials and traffic; use HTTPS
or an encrypted tunnel on less trusted networks. See docs/SETUP.md online.
INSTRUCTIONS
(
    cd "$stage/files"
    zip -qr "../bundle.zip" $files config.json.example LICENSE START_HERE.txt THIRD_PARTY_NOTICES
)
archive="$output/udb-$platform.zip"
mv "$stage/bundle.zip" "$archive"
printf '%s\n' "$archive"
