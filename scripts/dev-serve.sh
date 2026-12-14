#!/usr/bin/env bash
# Isolated local Derby deployment for testing the direct chat backend with the
# iOS simulator. The simulator shares this Mac's loopback, so the app's default
# endpoint (http://127.0.0.1:47821) reaches this instance directly. Nothing
# here touches the real deployment roots under ~/Library.
#
# Usage:
#   DERBY_DIRECT_BASE_URL=https://api.openai.com/v1 \
#   DERBY_DIRECT_API_KEY=sk-... \
#   DERBY_DIRECT_MODEL=gpt-4o-mini \
#   scripts/dev-serve.sh [--fresh]
#
# DERBY_DIRECT_* is optional: without it the direct backend is registered but
# every direct turn fails closed with backend_unavailable/model_error.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

DEV_ROOT="${DERBY_DEV_ROOT:-/tmp/derby-dev}"
if [[ "${1:-}" == "--fresh" ]]; then
  # Keep the persisted owner token so the app's enrollment survives a reseed.
  mkdir -p /tmp/derby-dev-token-keep && rm -f /tmp/derby-dev-token-keep/owner-token
  [[ -f "$DEV_ROOT/owner-token" ]] && cp "$DEV_ROOT/owner-token" /tmp/derby-dev-token-keep/
  rm -rf "$DEV_ROOT"
  mkdir -p "$DEV_ROOT"
  [[ -f /tmp/derby-dev-token-keep/owner-token ]] && cp /tmp/derby-dev-token-keep/owner-token "$DEV_ROOT/" && rm -rf /tmp/derby-dev-token-keep
  echo "==> wiped $DEV_ROOT (owner token preserved)"
fi
mkdir -p "$DEV_ROOT"

echo "==> building derbyd"
go build -tags ts_omit_peerapiserver -o "$DEV_ROOT/derbyd" ./bridge/cmd/derbyd

CONFIG_ROOT="$DEV_ROOT/config"
STATE_ROOT="$DEV_ROOT/state"
CACHE_ROOT="$DEV_ROOT/cache"
LOG_ROOT="$DEV_ROOT/logs"
mkdir -p "$CONFIG_ROOT" "$STATE_ROOT" "$CACHE_ROOT" "$LOG_ROOT"
chmod 0700 "$DEV_ROOT" "$CONFIG_ROOT" "$STATE_ROOT" "$CACHE_ROOT" "$LOG_ROOT"

if [[ ! -f "$STATE_ROOT/version.json" ]]; then
  echo "==> seeding isolated catalogs in $STATE_ROOT"
  STATE_ROOT="$STATE_ROOT" DEPLOYMENT_ID="dep_$(date +%Y%m%d)aa01bbcc" NOW="$(date -u +%Y-%m-%dT%H:%M:%SZ)" python3 - <<'PY'
import json, os, pathlib
state = pathlib.Path(os.environ["STATE_ROOT"])
dep, now = os.environ["DEPLOYMENT_ID"], os.environ["NOW"]
header = {"deployment_id": dep, "activation_epoch": 1, "updated_at": now}

def capabilities(model_choices):
    return {
        "session_resume": False,
        "attachments": True,
        "supports_agent_profiles": False,
        "safe_in_session_model_switch": False,
        "safe_in_session_reasoning_switch": False,
        "permission_relay": False,
        "supported_workflows": ["chat", "explore"],
        "available_agent_profiles": [],
        "model_choices": model_choices,
    }

version = {
    "schema_version": "derby.version.v1",
    "deployment_id": dep,
    "activation_epoch": 1,
    "activated_at": now,
    "owner_credential_generation": 1,
}
backends = {
    "schema_version": "derby.backends.v1",
    **header,
    "capability_revision": 1,
    "backends": [
        {
            "backend_kind": "direct",
            "availability": "available",
            "refresh_state": "fresh",
            "checked_at": now,
            "capabilities": capabilities([
                {"model_id": "runtime-default", "label": "Runtime default", "validation_state": "implicit-default"},
                {"model_id": "openai/gpt-5.4-mini", "label": "GPT 5.4 mini", "validation_state": "validated"},
            ]),
        },
        {
            "backend_kind": "pi",
            "availability": "unavailable",
            "refresh_state": "fresh",
            "checked_at": now,
            "capabilities": capabilities([
                {"model_id": "runtime-default", "label": "Runtime default", "validation_state": "implicit-default"},
            ]),
        },
    ],
    "instances": [],
}
presets = {
    "schema_version": "derby.run-presets.v1",
    **header,
    "presets": [
        {
            "preset_id": "preset_devdirectchat0001",
            "name": "Direct Chat",
            "config_revision": 1,
            "workflow_kind": "chat",
            "backend_kind": "direct",
            "agent_profile": None,
            "model": "runtime-default",
            "reasoning_level": None,
            "timeout_seconds": 300,
            "permission_mode": "read_only",
            "project_required": False,
            "fallback_policy": "forbidden",
        },
    ],
}
(state / "version.json").write_text(json.dumps(version, indent=2) + "\n")
(state / "backends.json").write_text(json.dumps(backends, indent=2) + "\n")
(state / "run-presets.json").write_text(json.dumps(presets, indent=2) + "\n")
for path in ("version.json", "backends.json", "run-presets.json"):
    os.chmod(state / path, 0o600)
PY
fi

TOKEN_FILE="$DEV_ROOT/owner-token"
TOKEN="${DERBY_OWNER_TOKEN:-}"
if [[ -z "$TOKEN" ]]; then
  # A stable token across restarts keeps the app's enrollment valid; a fresh
  # random token on every run would invalidate the keychain entry each time.
  if [[ -s "$TOKEN_FILE" ]]; then
    TOKEN="$(cat "$TOKEN_FILE")"
  else
    TOKEN="$(openssl rand 32 | base64 | tr '+/' '-_' | tr -d '="\n')"
    umask 077; printf '%s\n' "$TOKEN" > "$TOKEN_FILE"; umask 022
  fi
fi

if ! command -v avenor >/dev/null 2>&1 && [[ -z "${DERBY_AVENOR_BINARY:-}" ]]; then
  export DERBY_AVENOR_BINARY="$HOME/Code/avenor/avenor"
fi
if ! command -v opencode >/dev/null 2>&1 && [[ -z "${DERBY_OPENCODE_BINARY:-}" ]]; then
  export DERBY_OPENCODE_BINARY="/usr/bin/true"
fi

echo "==> owner token (paste into the app's connect sheet):"
echo "    $TOKEN"
if [[ -z "${DERBY_DIRECT_BASE_URL:-}" ]]; then
  echo "==> DERBY_DIRECT_BASE_URL not set; direct turns will fail closed"
else
  echo "==> direct provider: ${DERBY_DIRECT_BASE_URL} (model: ${DERBY_DIRECT_MODEL:-<unset>})"
fi

exec env \
  DERBY_BIND_ADDR=127.0.0.1:47821 \
  DERBY_OWNER_TOKEN="$TOKEN" \
  DERBY_STATE_ROOT="$STATE_ROOT" \
  DERBY_BACKUP_ROOT="$DEV_ROOT/backups" \
  DERBY_CONFIG_ROOT="$CONFIG_ROOT" \
  DERBY_CACHE_ROOT="$CACHE_ROOT" \
  DERBY_LOG_ROOT="$LOG_ROOT" \
  DERBY_WORKSPACE_ROOT="${DERBY_WORKSPACE_ROOT:-$HOME/Code}" \
  DERBY_DIRECT_BASE_URL="${DERBY_DIRECT_BASE_URL:-}" \
  DERBY_DIRECT_API_KEY="${DERBY_DIRECT_API_KEY:-}" \
  DERBY_DIRECT_MODEL="${DERBY_DIRECT_MODEL:-}" \
  "$DEV_ROOT/derbyd" --version dev serve
