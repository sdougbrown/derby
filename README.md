# Derby

Derby is the Stage 0 scaffold for a private AI engineering cockpit split into:

- `bridge/`: an empty Go bridge service plus platform/runtime scaffolding.
- `ios/`: a checked-in native Xcode project with minimal SwiftUI app/core/test targets.
- `contracts/fixtures/`: Stage 0 smoke fixtures only.

Current scope is intentionally limited to repository structure, host-neutral platform defaults, fake fixtures, service-unit rendering, and CI/test wiring. Stage 1 API contracts, handlers, persistence, and product behavior are not implemented yet.

Stage 0 decisions and sanitized probe evidence live under `docs/decisions/` and `docs/evidence/`. The iOS app and core use native Xcode targets with no third-party dependencies.

## Verification

```sh
./scripts/gofmt-check.sh
./scripts/go-vet.sh
./scripts/go-test.sh
./scripts/go-test-race.sh
./scripts/xcode-build.sh
./scripts/xcode-test.sh
./scripts/durability-smoke.py .
```

The build script defaults to an unsigned generic iOS device build. Tests require an installed iOS 18.2 simulator runtime and can be pointed at another compatible destination with `DERBY_XCODE_DESTINATION`.
