#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache go test -race ./...
