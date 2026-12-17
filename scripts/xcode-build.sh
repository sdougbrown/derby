#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [ "${DERBY_SKIP_IOS_XCFRAMEWORK:-0}" != "1" ]; then
  scripts/build-ios-xcframework.sh >&2
fi
SCHEME=${DERBY_XCODE_SCHEME:-DerbyRune}
DESTINATION=${DERBY_XCODE_BUILD_DESTINATION:-generic/platform=iOS}
xcodebuild build -project ios/Derby.xcodeproj -scheme "$SCHEME" -destination "$DESTINATION" CODE_SIGNING_ALLOWED=NO
