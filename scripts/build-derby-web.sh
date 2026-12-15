#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../client"
export GOTOOLCHAIN=auto

# Use Cargo's checkout, including its pinned loader and font handling. Rune
# checks the installed wasm-bindgen CLI against this workspace's Cargo.lock.
rune=$(cargo metadata --format-version 1 --locked --filter-platform wasm32-unknown-unknown |
    python3 -c 'import json, pathlib, sys
manifest = next(p["manifest_path"] for p in json.load(sys.stdin)["packages"] if p["name"] == "rune")
print(pathlib.Path(manifest).parents[2])')
mkdir -p target
out=$(mktemp -d "$PWD/target/web.XXXXXXXX")
trap 'rm -rf "$out"' EXIT
bash "$rune/scripts/web-build.sh" derby-ui --dual-gpu --out "$out"
sed -i 's|<title>Rune</title>|<title>Derby</title><link rel="icon" href="data:,">|' "$out/index.html"
grep -q '<title>Derby</title>' "$out/index.html"
cp -R crates/derby-theme/assets/fonts "$out/derby-fonts"
rm -rf target/derby-web
mv "$out" target/derby-web
