#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
DESTINATION=${DERBY_XCODE_DESTINATION:-platform=iOS Simulator,name=iPhone 16 Pro,OS=18.2}
xcodebuild test -project ios/Derby.xcodeproj -scheme DerbyApp -destination "$DESTINATION" CODE_SIGNING_ALLOWED=NO
