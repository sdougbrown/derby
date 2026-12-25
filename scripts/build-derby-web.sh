#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/shared-cache-env.sh
cd client
export GOTOOLCHAIN=auto

# Use Cargo's checkout, including its pinned loader and font handling. Rune
# checks the installed wasm-bindgen CLI against this workspace's Cargo.lock.
rune=$(cargo metadata --format-version 1 --locked --filter-platform wasm32-unknown-unknown |
    python3 -c 'import json, pathlib, sys
manifest = next(p["manifest_path"] for p in json.load(sys.stdin)["packages"] if p["name"] == "rune")
print(pathlib.Path(manifest).parents[2])')
mkdir -p "$CARGO_TARGET_DIR"
out=$(mktemp -d "$CARGO_TARGET_DIR/web.XXXXXXXX")
trap 'rm -rf "$out"' EXIT
bash "$rune/scripts/web-build.sh" derby-ui --dual-gpu --out "$out"
cp web/* "$out/"
cp ../ios/DerbyApp/Assets.xcassets/AppIcon.appiconset/AppIcon.png "$out/icon.png"
sed -i 's|<title>Rune</title>|<title>Derby</title><link rel="icon" href="/icon.png"><link rel="manifest" href="/derby.webmanifest">|;
    s|await bootRune();|await import("./share.js"); await bootRune();|' "$out/index.html"
grep -q '<title>Derby</title>' "$out/index.html"
grep -q 'share.js' "$out/index.html"
cp -R crates/derby-theme/assets/fonts "$out/derby-fonts"
rm -rf "$CARGO_TARGET_DIR/derby-web"
mv "$out" "$CARGO_TARGET_DIR/derby-web"
