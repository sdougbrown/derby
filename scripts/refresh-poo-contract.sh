#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
contract="$root/contracts/poo"
parity="$root/scripts/gen-intent-parity"
mkdir -p "$root/.cache"
tmp="$(mktemp -d "$root/.cache/poo-contract.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT

generate_parity() {
  (cd "$parity" && GOWORK=off go run -mod=readonly . "$1") >"$tmp/intent-parity.json"
}

if [[ $# == 1 && $1 == --check ]]; then
  (cd "$contract" && sed -n '/^```text$/,/^```$/{ /^```/d; p; }' SOURCE.md | shasum -a 256 -c)
  generate_parity "$contract"
  diff -u "$contract/intent-parity.json" "$tmp/intent-parity.json"
  exit
fi
if [[ $# != 2 ]]; then
  echo "usage: $0 <poo-dir> <rev> | --check" >&2
  exit 2
fi
poo_dir="$1"
rev="$(git -C "$poo_dir" rev-parse --verify --end-of-options "$2^{commit}")"
version="$(awk '$1 == "require" && $2 == "github.com/sdougbrown/poo" { print $3 }' "$parity/go.mod")"
if [[ -z "$version" || "$(git -C "$poo_dir" rev-parse --verify "refs/tags/$version^{commit}")" != "$rev" ]]; then
  echo "refresh must use the poo release pinned in scripts/gen-intent-parity/go.mod" >&2
  exit 1
fi

files=(poo-protocol-v1.schema.json conformance.ndjson intents.umpire.json)
git -C "$poo_dir" show "$rev:docs/public/schema/poo-protocol-v1.schema.json" >"$tmp/${files[0]}"
git -C "$poo_dir" show "$rev:docs/public/schema/fixtures/conformance.ndjson" >"$tmp/${files[1]}"
git -C "$poo_dir" show "$rev:client/base/intents.umpire.json" >"$tmp/${files[2]}"
mkdir -p "$tmp/state"
while IFS= read -r path; do
  file="state/${path##*/}"
  git -C "$poo_dir" show "$rev:$path" >"$tmp/$file"
  files+=("$file")
done < <(git -C "$poo_dir" ls-tree -r --name-only "$rev" -- client/testdata/state | grep -E '^client/testdata/state/[^/]+\.json$')
generate_parity "$tmp"
go_version="$(git -C "$poo_dir" show "$rev:go.mod" | awk '$1 == "go" { print $2 }')"
[[ -n "$go_version" ]]

{
  printf '# Poo contract source\n\n'
  printf -- '- Repo: https://github.com/sdougbrown/poo\n'
  printf -- '- Commit: `%s`\n' "$rev"
  printf -- '- Tag: `%s`\n' "$version"
  printf -- '- Go version (from `go.mod`): `%s`\n' "$go_version"
  printf '\nSHA-256:\n\n```text\n'
  (cd "$tmp" && shasum -a 256 "${files[@]}")
  printf '```\n\nRefresh from the Derby root:\n\n```sh\n'
  printf 'scripts/refresh-poo-contract.sh <poo-dir> %s\n' "$rev"
  printf 'scripts/regen-derby-wire.sh\n```\n\n'
  printf 'Verify the pinned inputs and Go-derived intent parity with `scripts/refresh-poo-contract.sh --check`.\n'
} >"$tmp/SOURCE.md"

mkdir -p "$contract/state"
for old in "$contract/state/"*.json; do
  if [[ -f "$old" && ! -f "$tmp/state/${old##*/}" ]]; then
    rm -- "$old"
  fi
done
for file in "${files[@]}" intent-parity.json SOURCE.md; do
  mv "$tmp/$file" "$contract/$file"
done
