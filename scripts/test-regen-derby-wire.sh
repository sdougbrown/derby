#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."
mkdir -p .cache
tmp="$(mktemp -d "$PWD/.cache/test-regen-derby-wire.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp"/{scripts,client/.tools/bin,contracts/poo,contracts/derby}
cp scripts/regen-derby-wire.sh scripts/shared-cache-env.sh "$tmp/scripts/"
cp contracts/poo/poo-protocol-v1.schema.json "$tmp/contracts/poo/"
cp contracts/derby/derby-addendum-v1.schema.json "$tmp/contracts/derby/"
cat >"$tmp/client/.tools/bin/cargo-typify" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ $2 == --version ]]; then
  echo 'cargo-typify 0.11.0'
elif [[ $5 == */derby-typify.json ]]; then
  cp "$TYPIFY_DERBY_FIXTURE" "$4"
else
  cp "$TYPIFY_FIXTURE" "$4"
fi
EOF
chmod +x "$tmp/client/.tools/bin/cargo-typify"
export DERBY_CACHE_ROOT="$tmp"
export DERBY_TOOLS_DIR="$tmp/client/.tools"
export TYPIFY_FIXTURE="$tmp/raw.rs"
export TYPIFY_DERBY_FIXTURE="$tmp/derby-raw.rs"
output="$tmp/client/crates/derby-wire/src/generated/poo.rs"
derby_output="${output%/*}/derby.rs"
python3 - "$tmp/contracts/derby/derby-addendum-v1.schema.json" >"$TYPIFY_DERBY_FIXTURE" <<'PY'
import json
import sys

for name, shape in json.load(open(sys.argv[1]))["$defs"].items():
    if shape.get("additionalProperties") is False:
        print(f"#[serde(deny_unknown_fields)]\npub struct {name} {{\n    pub value: u32,\n}}")
PY

accepts_reordered_serde_attributes_and_boxes_only_named_payloads() {
  cat >"$TYPIFY_FIXTURE" <<'EOF'
#[serde(deny_unknown_fields, tag = "kind")]
pub enum Other {
    Full(LiveStateFull),
}
#[serde(untagged, deny_unknown_fields)]
pub enum LiveState {
    Full(LiveStateFull),
    Summary(LiveStateSummary),
}
impl ::std::convert::From<LiveStateFull> for LiveState {
    fn from(value: LiveStateFull) -> Self {
        Self::Full(value)
    }
}
impl ::std::convert::From<LiveStateSummary> for LiveState {
    fn from(value: LiveStateSummary) -> Self {
        Self::Summary(value)
    }
}
pub struct OtherSettledEvent {
    pub detail: SettleDetail,
}
pub struct RunSettledEvent {
    pub detail: SettleDetail,
}
pub struct ErrorData {
    pub recovery: ::std::option::Option<AttachRecovery>,
}
EOF
  "$tmp/scripts/regen-derby-wire.sh"
  if grep -n 'deny_unknown_fields' "$output" "$derby_output"; then
    echo 'unexpected deny_unknown_fields in generated output' >&2
    return 1
  fi
  grep -Fx '#[serde(tag = "kind")]' "$output"
  grep -A 1 -Fx 'pub enum Other {' "$output" | grep -Fx '    Full(LiveStateFull),'
  grep -A 2 -Fx 'pub enum LiveState {' "$output" | grep -Fx '    Full(Box<LiveStateFull>),'
  grep -A 2 -Fx 'pub enum LiveState {' "$output" | grep -Fx '    Summary(Box<LiveStateSummary>),'
  grep -A 1 -Fx 'pub struct OtherSettledEvent {' "$output" | grep -Fx '    pub detail: SettleDetail,'
  grep -A 1 -Fx 'pub struct RunSettledEvent {' "$output" | grep -Fx '    pub detail: Box<SettleDetail>,'
  grep -A 1 -Fx 'pub struct ErrorData {' "$output" | grep -Fx '    pub recovery: ::std::option::Option<Box<AttachRecovery>>,'
}

rejects_missing_live_state_variant() {
  sed '/^pub enum LiveState {$/,/^}$/ { /^    Full(LiveStateFull),$/d; }' "$TYPIFY_FIXTURE" >"$tmp/bad.rs"
  if TYPIFY_FIXTURE="$tmp/bad.rs" "$tmp/scripts/regen-derby-wire.sh" >"$tmp/failure" 2>&1; then
    echo 'regeneration accepted an unexpected LiveState shape' >&2
    return 1
  fi
  grep -F 'expected exactly one LiveState::Full variant' "$tmp/failure"
}

rejects_unhandled_deny_unknown_fields_layout() {
  {
    printf '#[serde(\n    deny_unknown_fields,\n    tag = "future"\n)]\npub enum Future {}\n'
    cat "$TYPIFY_FIXTURE"
  } >"$tmp/multiline.rs"
  if TYPIFY_FIXTURE="$tmp/multiline.rs" "$tmp/scripts/regen-derby-wire.sh" >"$tmp/failure" 2>&1; then
    echo 'regeneration accepted an unsupported attribute layout' >&2
    return 1
  fi
  grep -F 'unhandled deny_unknown_fields' "$tmp/failure"
}

rejects_permissive_derby_source_entry() {
  sed '/^#\[serde(deny_unknown_fields)\]$/{N;/pub struct SourceEntry {/s/^[^\n]*\n//;}' "$TYPIFY_DERBY_FIXTURE" >"$tmp/derby-bad.rs"
  if TYPIFY_DERBY_FIXTURE="$tmp/derby-bad.rs" "$tmp/scripts/regen-derby-wire.sh" >"$tmp/failure" 2>&1; then
    echo 'regeneration accepted a permissive generated SourceEntry' >&2
    return 1
  fi
  grep -F 'expected exactly one strict SourceEntry' "$tmp/failure"
}

check_detects_derby_only_drift() {
  "$tmp/scripts/regen-derby-wire.sh" --check
  printf '\n// stale Derby output\n' >>"$derby_output"
  if "$tmp/scripts/regen-derby-wire.sh" --check >"$tmp/failure" 2>&1; then
    echo 'drift check ignored a change isolated to derby.rs' >&2
    return 1
  fi
  grep -F '// stale Derby output' "$tmp/failure"
}

accepts_reordered_serde_attributes_and_boxes_only_named_payloads
rejects_missing_live_state_variant
rejects_unhandled_deny_unknown_fields_layout
rejects_permissive_derby_source_entry
check_detects_derby_only_drift
