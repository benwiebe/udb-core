#!/bin/sh
set -eu
root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
if [ "$#" -ne 1 ]; then
    echo "usage: $0 OUTPUT_CORE_BINARY" >&2
    exit 2
fi
case "$1" in /*) output=$1 ;; *) output=$(pwd)/$1 ;; esac
tmp=$(mktemp -d "${TMPDIR:-/tmp}/udb-benchmark.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
cat > "$tmp/plugin_imports.go" <<'EOF'
package main
import (
 _ "github.com/benwiebe/udb-plugin-samples"
 _ "github.com/benwiebe/udb-plugin-temporal/v2"
 _ "github.com/benwiebe/udb-plugin-hockey"
 _ "github.com/benwiebe/udb-plugin-flights"
 _ "github.com/benwiebe/udb-core/internal/benchmarkfixture"
)
EOF
python3 - "$root" "$tmp" <<'PY'
import json, os, sys
root, tmp = sys.argv[1:]
with open(os.path.join(tmp, 'overlay.json'), 'w', encoding='utf-8') as out:
    json.dump({'Replace': {os.path.join(root, 'cmd/udb-core/plugin_imports.go'):
                           os.path.join(tmp, 'plugin_imports.go')}}, out)
PY
cd "$root"
make build-web
go build -tags=webui -overlay "$tmp/overlay.json" -o "$output" ./cmd/udb-core
