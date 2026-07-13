# Derby

Derby is a private AI engineering system with a Go bridge, frozen wire contracts, and a native SwiftUI client. The repository currently implements the Stage 2 bridge foundation: authenticated catalog APIs, strict configuration, atomic file stores with a roll-forward catalog WAL, permission repair, and verified quiesced snapshots. Agent launch, durable runtime jobs, SSE, uploads, project/Git operations, and the product iOS UI belong to later stages.

## Repository layout

- `bridge/`: the `derbyd` service and host-neutral Go implementation.
- `contracts/`: frozen OpenAPI, JSON Schemas, and shared Go/Swift fixtures.
- `ios/`: checked-in native Xcode app, core, and test targets.
- `docs/decisions/`: deployment and Avenor runtime boundaries.
- `docs/test-matrix.md`: generated contract and implementation traceability.

## Bridge commands

All global flags precede the command. `--config` accepts a strict JSON config matching `contracts/config.schema.json`; `DERBY_*` values can override its network, root, limit, pagination, and validation settings. The bridge binds only to `127.0.0.1`.

Serving requires `DERBY_OWNER_TOKEN` encoded as canonical unpadded base64url and decoding to at least the configured 256-bit minimum. Derby does not accept the token as a command-line argument, which keeps it out of process listings. Required version, backend, and run-preset catalogs must already exist and validate before the server will start. Configured state, backup, snapshot, and restore roots are refused when the root itself is a symlink.

Related mutable catalogs and their idempotency record are committed through a private write-ahead log. After an interruption, Derby rolls a complete pending transaction forward under the exclusive state-root lock before validating catalogs or serving requests.

```sh
export DERBY_OWNER_TOKEN='<private owner token>'
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json serve
```

Run presets are local-owner configuration. Print the versioned input template before creating a preset file, then manage presets under the same exclusive state-root lock used by the server:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets add --template
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets add --file /absolute/path/to/preset.json
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets list
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets show preset_aaaaaaaaaaaaaaaa
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets remove preset_aaaaaaaaaaaaaaaa
```

Permission repair is deliberately two-step. Dry-run does not mutate state and exits nonzero when it finds changes. Apply first creates and verifies a quiesced snapshot, then repairs managed directories to `0700` and files to `0600`.

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json repair-permissions --dry-run
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json repair-permissions --apply
```

## Verification

```sh
./scripts/gofmt-check.sh
./scripts/go-vet.sh
./scripts/go-test.sh
./scripts/go-test-race.sh
python3 scripts/validate_contract_schemas.py
./scripts/test-matrix-check.sh
./scripts/xcode-build.sh
./scripts/xcode-test.sh
./scripts/durability-smoke.py .
```

The Xcode build defaults to an unsigned generic iOS device build. iOS tests require an installed compatible simulator runtime; the currently frozen destination is iOS 18.2 and remains unavailable on this development host. Physical-device launch, Linux service-manager lifecycle, Tailscale reachability, and the unresolved Pi lifecycle behavior are not claimed by the Stage 2 implementation.
