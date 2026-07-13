#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
DESTINATION=${DERBY_XCODE_BUILD_DESTINATION:-generic/platform=iOS}
xcodebuild build -project ios/Derby.xcodeproj -scheme DerbyApp -destination "$DESTINATION" CODE_SIGNING_ALLOWED=NO
