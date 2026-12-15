#!/usr/bin/env bash
# Build the native derbyd helper if needed and launch the Rune desktop client.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
umask 077
base="${DERBY_BASE:-$HOME/.derby-v2}"
mkdir -p "$base"
chmod 700 "$base"
if [ ! -x "$base/derbyd" ]; then
  echo "Building derbyd into $base/derbyd ..." >&2
  go build -tags ts_omit_peerapiserver -o "$base/derbyd" ./bridge/cmd/derbyd
fi
cd client
exec env DERBY_DERYBD="$base/derbyd" cargo run --release --locked -p derby-ui --bin derby "$@"
