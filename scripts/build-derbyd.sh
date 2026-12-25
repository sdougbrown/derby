#!/usr/bin/env bash
set -euo pipefail
export GOTOOLCHAIN=auto
cd "$(dirname "$0")/.."
source scripts/shared-cache-env.sh
output=${1:?usage: scripts/build-derbyd.sh OUTPUT}
scripts/build-derby-web.sh
web=bridge/cmd/derbyd/web
rm -rf "$web"
cp -R "$CARGO_TARGET_DIR/derby-web" "$web"
python3 - "$web" <<'PY'
from hashlib import sha256
from pathlib import Path
import json, sys

root = Path(sys.argv[1])
hashes = {str(p.relative_to(root)): sha256(p.read_bytes()).hexdigest()
          for p in root.rglob('*') if p.is_file()}
if not any(name.startswith('snippets/') for name in hashes):
    sys.exit('Missing wasm-bindgen snippets')
(root / 'manifest.json').write_text(json.dumps(hashes, sort_keys=True))
PY
go build -tags ts_omit_peerapiserver,derby_web -o "$output" ./bridge/cmd/derbyd
