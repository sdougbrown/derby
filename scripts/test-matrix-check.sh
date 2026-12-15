#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

tmp="$(mktemp "${TMPDIR:-/tmp}/derby-test-matrix.XXXXXX")"
trap 'rm -f "$tmp"' EXIT

go run ./scripts/generate_test_matrix.go >"$tmp"
grep -q '^- `derby/' "$tmp" || { echo 'missing extension coverage' >&2; exit 1; }
if ! cmp -s docs/test-matrix.md "$tmp"; then
  echo "docs/test-matrix.md is stale; run: go run ./scripts/generate_test_matrix.go > docs/test-matrix.md" >&2
  diff -u docs/test-matrix.md "$tmp" || true
  exit 1
fi
