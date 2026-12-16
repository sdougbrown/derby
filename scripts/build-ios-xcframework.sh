#!/usr/bin/env bash
# Build Derby's Rust client for iOS device and Apple Silicon simulator and
# package it as the RuneView XCFramework consumed by ios/RuneView.
set -euo pipefail
cd "$(dirname "$0")/.."
if [ "$(uname -s)" != "Darwin" ]; then
  echo "build-ios-xcframework.sh must run on macOS" >&2
  exit 1
fi
profile="${DERBY_IOS_PROFILE:-release}"
targets="${DERBY_IOS_TARGETS:-aarch64-apple-ios aarch64-apple-ios-sim}"
out="${DERBY_IOS_OUT:-ios/RuneView/RuneView.xcframework}"
export IPHONEOS_DEPLOYMENT_TARGET="${IPHONEOS_DEPLOYMENT_TARGET:-15.0}"
cargo_args=(--manifest-path client/Cargo.toml --locked -p derby-ios --lib)
if [ "$profile" = "release" ]; then
  cargo_args+=(--release)
fi
for target in $targets; do
  echo "Building derby-ios ($target, $profile, iOS $IPHONEOS_DEPLOYMENT_TARGET)..." >&2
  cargo build "${cargo_args[@]}" --target "$target"
done
stage="$(mktemp -d "${TMPDIR:-/tmp}/derby-ios-lib.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
headers="$stage/headers"
mkdir -p "$headers"
cp ios/RuneView/Sources/CRuneView/include/RuneView.h ios/Include/DerbyView.h "$headers/"
cat > "$headers/module.modulemap" <<'MM'
module RuneViewBinary {
    header "DerbyView.h"
    header "RuneView.h"
    export *
    link framework "UIKit"
    link framework "UniformTypeIdentifiers"
    link framework "PhotosUI"
    link framework "QuartzCore"
    link framework "Metal"
    link framework "CoreText"
    link framework "CoreGraphics"
    link framework "CoreFoundation"
    link framework "Foundation"
    link framework "Network"
}
MM
args=()
for target in $targets; do
  case "$target" in
    aarch64-apple-ios)
      args+=(-library "client/target/$target/$profile/libderby_ios.a" -headers "$headers")
      ;;
    aarch64-apple-ios-sim)
      args+=(-library "client/target/$target/$profile/libderby_ios.a" -headers "$headers")
      ;;
    *)
      echo "Unsupported iOS target: $target" >&2
      exit 1
      ;;
  esac
done
mkdir -p "$(dirname "$out")"
rm -rf "$out"
xcodebuild -create-xcframework "${args[@]}" -output "$out" >/dev/null
echo "Built $out" >&2
