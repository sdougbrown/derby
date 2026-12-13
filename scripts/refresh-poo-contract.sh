#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 2 ]]; then
  echo "usage: $0 <poo-dir> <rev>" >&2
  exit 2
fi
poo_dir="$1"
rev="$(git -C "$poo_dir" rev-parse --verify --end-of-options "$2^{commit}")"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
mkdir -p "$root/.cache"
tmp="$(mktemp -d "$root/.cache/poo-contract.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
files=(poo-protocol-v1.schema.json conformance.ndjson intents.umpire.json)
git -C "$poo_dir" show "$rev:docs/public/schema/poo-protocol-v1.schema.json" >"$tmp/${files[0]}"
git -C "$poo_dir" show "$rev:docs/public/schema/fixtures/conformance.ndjson" >"$tmp/${files[1]}"
git -C "$poo_dir" show "$rev:client/base/intents.umpire.json" >"$tmp/${files[2]}"
go_version="$(git -C "$poo_dir" show "$rev:go.mod" | awk '$1 == "go" { print $2 }')"
[[ -n "$go_version" ]]

{
  printf '# Poo contract source\n\n'
  printf -- '- Repo: https://github.com/sdougbrown/poo\n'
  printf -- '- Commit: `%s`\n' "$rev"
  if [[ "$rev" == 9f157d7f7c4b214e117349e24c4ba83bcd2358a3 ]]; then
    printf -- '- Status: unreleased branch `feat/schema-flat-defs`, refresh on release\n'
  elif tag="$(git -C "$poo_dir" describe --exact-match --tags "$rev" 2>/dev/null)"; then
    printf -- '- Tag: `%s`\n' "$tag"
  fi
  printf -- '- Go version (from `go.mod`): `%s`\n' "$go_version"
  printf '\nSHA-256:\n\n```text\n'
  (cd "$tmp" && shasum -a 256 "${files[@]}")
  printf '```\n\nRefresh from the Derby root:\n\n```sh\n'
  printf 'scripts/refresh-poo-contract.sh <poo-dir> %s\n' "$rev"
  printf 'scripts/regen-derby-wire.sh\n```\n'
} >"$tmp/SOURCE.md"

mkdir -p "$root/contracts/poo"
for file in "${files[@]}" SOURCE.md; do
  mv "$tmp/$file" "$root/contracts/poo/$file"
done
