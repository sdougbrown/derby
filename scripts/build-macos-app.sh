#!/usr/bin/env bash
# Build a self-contained macOS app bundle. derbyd sits beside derby, so the app
# can install and start the local service without a separate derbyd setup.
set -euo pipefail
if [ "$(uname -s)" != "Darwin" ]; then
  echo "build-macos-app.sh must run on macOS" >&2
  exit 1
fi
cd "$(dirname "$0")/.."
source scripts/shared-cache-env.sh
app="${1:-dist/Derby.app}"
case "$app" in
  /*) ;;
  *) app="$PWD/$app" ;;
esac
export GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
mkdir -p "$(dirname "$app")"
rm -rf "$app"
ready=0
trap 'if [ "$ready" -ne 1 ]; then rm -rf "$app"; fi' EXIT
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
echo "Building derbyd ..." >&2
go build -tags ts_omit_peerapiserver -o "$app/Contents/MacOS/derbyd" ./bridge/cmd/derbyd
version="$("$app/Contents/MacOS/derbyd" version)"
compact="$(printf '%s' "$version" | tr -d '[:space:]')"
if [ "$compact" != '{"has_peer_api_server":false}' ]; then
  echo "derbyd did not report a PeerAPI-free build: $version" >&2
  exit 1
fi
echo "Building Derby ..." >&2
derby=$(cd client && cargo build --release --locked -p derby-ui --bin derby --message-format=json-render-diagnostics |
  python3 -c 'import json, sys
for message in map(json.loads, sys.stdin):
    if (message["reason"] == "compiler-artifact" and message["target"]["name"] == "derby"
            and "bin" in message["target"]["kind"] and message["executable"]):
        print(message["executable"])')
if [[ ! -f "$derby" || ! -x "$derby" ]]; then
  echo "Cargo did not produce an executable derby binary: ${derby:-no artifact reported}" >&2
  exit 1
fi
cp "$derby" "$app/Contents/MacOS/derby"
chmod 755 "$app/Contents/MacOS/derby" "$app/Contents/MacOS/derbyd"
icon="client/crates/derby-ui/assets/AppIcon-macOS.png"
iconset="$app/Contents/Resources/AppIcon.iconset"
mkdir -p "$iconset"
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" "$icon" --out "$iconset/icon_${size}x${size}.png" >/dev/null
  double=$((size * 2))
  sips -z "$double" "$double" "$icon" --out "$iconset/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$iconset" -o "$app/Contents/Resources/AppIcon.icns"
rm -rf "$iconset"
cat > "$app/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key>
  <string>en</string>
  <key>CFBundleDisplayName</key>
  <string>Derby</string>
  <key>CFBundleExecutable</key>
  <string>derby</string>
  <key>CFBundleIconFile</key>
  <string>AppIcon</string>
  <key>CFBundleIdentifier</key>
  <string>com.sdougbrown.derby</string>
  <key>CFBundleInfoDictionaryVersion</key>
  <string>6.0</string>
  <key>CFBundleName</key>
  <string>Derby</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>CFBundleShortVersionString</key>
  <string>0.1.0</string>
  <key>CFBundleVersion</key>
  <string>1</string>
  <key>LSApplicationCategoryType</key>
  <string>public.app-category.developer-tools</string>
  <key>LSMinimumSystemVersion</key>
  <string>11.0</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
PLIST
printf 'APPL????' > "$app/Contents/PkgInfo"
if command -v codesign >/dev/null 2>&1; then
  codesign --force --sign - "$app/Contents/MacOS/derbyd"
  codesign --force --sign - "$app"
fi
ready=1
echo "Built $app" >&2
printf '%s\n' "$app"
