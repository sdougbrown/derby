#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
test -z "$(find bridge -name '*.go' -type f -exec gofmt -l {} +)"
