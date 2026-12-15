#!/usr/bin/env bash
# Build the native derbyd helper if needed and launch the Rune desktop client.
set -euo pipefail
cd "$(dirname "$0")/.."
export GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
umask 077
base="${DERBY_BASE:-$HOME/.derby-v2}"
mkdir -p "$base"
chmod 700 "$base"
echo "Building derbyd into $base/derbyd ..." >&2
go build -tags ts_omit_peerapiserver -o "$base/derbyd" ./bridge/cmd/derbyd
if [ "$(uname -s)" = "Darwin" ]; then
  cfg="$HOME/Library/Application Support/derby/local-service.json"
else
  cfg="${XDG_CONFIG_HOME:-$HOME/.config}/derby/local-service.json"
fi
if [ -f "$cfg" ] && [ -x "$base/config/service-v2/derbyd" ]; then
  echo "Updating the local Derby service ..." >&2
  "$base/derbyd" --config "$cfg" service update --binary "$base/derbyd" >/dev/null
fi
cd client
exec env DERBY_DERYBD="$base/derbyd" cargo run --release --locked -p derby-ui --bin derby "$@"
