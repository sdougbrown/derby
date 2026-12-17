#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [ "${DERBY_SKIP_IOS_XCFRAMEWORK:-0}" != "1" ]; then
  scripts/build-ios-xcframework.sh >&2
fi
SCHEME=${DERBY_XCODE_SCHEME:-DerbyRune}
# Name without an OS lets Xcode choose the installed simulator runtime.
DESTINATION=${DERBY_XCODE_DESTINATION:-platform=iOS Simulator,name=iPhone 16 Pro}
xcodebuild test -project ios/Derby.xcodeproj -scheme "$SCHEME" -destination "$DESTINATION"
