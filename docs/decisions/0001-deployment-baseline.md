# ADR 0001: Derby deployment baseline

- Status: Accepted for Stage 0 literal defaults; Stage 0 acceptance remains blocked by the explicit unverified items below.
- Date: 2026-07-12
- Historical source context: the upstream Stage 0 plan used alternate terminology. This ADR applies Derby/derby names only.

## Context

This ADR freezes the concrete deployment baseline required before Stage 1 implementation. It records what was verified live on 2026-07-12, what is frozen as a Derby default, and what is still unverified and therefore blocks Stage 0 acceptance. Linux evidence was collected from the real Bitey host over Tailscale SSH; it was not simulated from macOS.

Evidence files:

- [E1](../evidence/baseline/2026-07-12-repo.txt)
- [E2](../evidence/baseline/2026-07-12-host.txt)
- [E3](../evidence/baseline/2026-07-12-ios.txt)
- [E4](../evidence/baseline/2026-07-12-network.txt)
- [E5](../evidence/baseline/2026-07-12-linux-host-b.txt)
- [E6](../evidence/avenor/2026-07-12-opencode-http-smokes.txt)

## Verified facts collected on 2026-07-12

| Area | Verified fact | Evidence |
|---|---|---|
| Repository | Working repo path is `/Users/alex/Code/derby`. | E1 |
| Repository | Remote is intentionally `git@github.com:sdougbrown/derby.git` for fetch and push. | E1 |
| Repository | History already exists and must be preserved: `main` points at `9f52ccee5ce35f9235931675c8364ef7ca594f84` (`🐴 initial commit`, 2026-07-12T17:31:50-04:00). | E1 |
| Host | First observed host is `Spacy`, running macOS 14.6.1 (23G93) on `arm64`; Darwin kernel `23.6.0`. | E2 |
| Toolchain | Go is `go1.26.3 darwin/arm64`. | E2 |
| Toolchain | Xcode is `16.2` (`16C5032a`). | E2 |
| Toolchain | Installed Apple SDKs include `iphoneos18.2` and `iphonesimulator18.2`. | E3 |
| Runtime | Avenor CLI is `v0.19.4`. | E2 |
| Network | Tailscale is `1.98.8`; self MagicDNS name is `laptop.example.ts.net.` and `tailscale serve status` currently reports `No serve config`. | E2, E4 |
| Service manager | PID 1 is `/sbin/launchd`; `launchctl managername` returned `Background` from this shell. | E2 |
| Filesystem | Repo, `~/Code`, and `~/Library/*` parents are on `/System/Volumes/Data`, reported as local APFS (`apfs`, journaled). | E2 |
| Capacity | The selected APFS data volume reported `1.1Ti` free at collection time. | E2 |
| Ownership and permissions | `~/Code` is `alex:staff` `drwxr-xr-x`; `~/Library`, `~/Library/Application Support`, `~/Library/Caches`, and `~/Library/Logs` are `alex:staff` `drwx------`. | E2 |
| Port probe | TCP port `47821` was not listening at collection time. | E2 |
| Simulator inventory | Xcode exposed the iOS 18.2 simulator SDK, but no installed simulator runtime/device was available. | E3 |
| macOS durability | Local APFS accepted the required same-directory write, flush, file `fsync`, atomic replace, directory `fsync`, mode verification, and cleanup sequence. | E2 |
| Linux host | Bitey is Ubuntu 24.04.4 LTS on `aarch64`, kernel `6.17.0-1021-nvidia`, with systemd 255. | E5 |
| Linux filesystem | Bitey's Derby roots resolve under `/home/alex` on local ext4 with 341G free; ownership and permission evidence was collected for home, Code, config, state, and cache roots. | E5 |
| Linux durability | Bitey's local ext4 accepted the required atomic replacement and fsync sequence under `~/.local/state`. | E5 |
| Linux runtime | Avenor 0.19.4, Pi 0.80.2, and OpenCode 1.17.15 are installed; structured Avenor smokes were captured separately. | E5, E6 |

## Frozen Derby defaults

These values are fixed for Stage 1 unless a later checkpoint explicitly changes architecture or scope.

| Decision | Status | Frozen value | Basis |
|---|---|---|---|
| Repository path/name | Frozen | `/Users/alex/Code/derby` | Verified repo checkout and naming decision. |
| Git policy | Frozen | Preserve existing Git history and `origin`; do not re-initialize, overwrite, or replace the remote. | Verified existing history/remote; user instruction forbids overwrite. |
| Go module path | Frozen | `github.com/sdougbrown/derby` | Inferred from the verified GitHub origin; no contrary `go.mod` exists yet. |
| First deployment host | Frozen | The current macOS host `Spacy` is the first Derby deployment host. | Matches the plan default and verified host facts. |
| Bridge bind address | Frozen | `127.0.0.1:47821` | Stable high unprivileged port, unbound at collection time, compatible with Tailscale Serve to loopback. |
| Tailnet hostname for first host | Frozen | `laptop.example.ts.net` | Verified self MagicDNS name; trailing dot omitted in application-facing docs. |
| CI provider | Frozen | GitHub Actions | Remote already lives on GitHub and the plan requires macOS and Linux bridge CI. |
| Bridge CI host matrix | Frozen | macOS hosted, Linux amd64, and Linux arm64 jobs are required in CI; the first macOS host additionally supplies live arm64 evidence. | Covers both supported operating systems and both observed deployment architectures without narrowing packaging to one CPU family. |
| Xcode project-generation method | Frozen | Check in a native Xcode project at `ios/Derby.xcodeproj` with native `DerbyApp`, `DerbyCore`, and `DerbyCoreTests` targets; do not add XcodeGen, Tuist, Swift package indirection, or third-party dependencies for the initial targets. | A native framework target keeps Stage 0 independently buildable with the smallest dependency surface. A later package split may be additive but is not required for wire compatibility. |
| iOS bundle ID | Frozen | `com.sdougbrown.derby` | Derived from the verified GitHub owner namespace and settled product name. |
| iOS deployment target | Frozen | `18.0` | The plan requires iOS 18+; `18.0` is the narrowest literal minimum compatible with that requirement. |
| iOS targets | Frozen | `DerbyApp`, `DerbyCore`, `DerbyCoreTests` | Direct Derby rename of the plan’s app/core/test target shape. |
| Xcode schemes | Frozen | Shared schemes `DerbyApp` and `DerbyCore` | Enough to build/test the app and shared code without extra scheme sprawl. |
| Default simulator destination | Proposed default; blocked | `platform=iOS Simulator,name=iPhone 16 Pro,OS=18.2` | Matches installed Xcode 16.2 simulator SDK, but this exact simulator device was not verified on this host. |
| macOS workspace root | Frozen | `/Users/alex/Code` | Verified existing projects root. |
| macOS config root | Frozen | `/Users/alex/Library/Application Support/Derby/config` | Keeps Derby-owned config in App Support under a Derby-specific root. |
| macOS state root | Frozen | `/Users/alex/Library/Application Support/Derby/state` | Keeps durable state in App Support under a Derby-specific root. |
| macOS backup root | Frozen | `/Users/alex/Library/Application Support/Derby/backups` | Co-locates durable backups with Derby state. |
| macOS cache root | Frozen | `/Users/alex/Library/Caches/Derby` | Follows macOS cache convention. |
| macOS log root | Frozen | `/Users/alex/Library/Logs/Derby` | Follows macOS log convention. |
| Linux workspace root | Frozen default; blocked pending live Linux proof | `~/Code` | Matches the plan default, but no Linux host evidence was collected. |
| Linux config root | Frozen default; blocked pending live Linux proof | `$XDG_CONFIG_HOME/derby` or `~/.config/derby` | Follows the plan’s XDG-style requirement, but no Linux host evidence was collected. |
| Linux state root | Frozen default; blocked pending live Linux proof | `$XDG_STATE_HOME/derby` or `~/.local/state/derby` | Derby rename of the plan default, but no Linux host evidence was collected. |
| Linux backup root | Frozen default; blocked pending live Linux proof | `$XDG_STATE_HOME/derby/backups` or `~/.local/state/derby/backups` | Keeps backups under durable state; no Linux host evidence was collected. |
| Linux cache root | Frozen default; blocked pending live Linux proof | `$XDG_CACHE_HOME/derby` or `~/.cache/derby` | Standard XDG cache location; no Linux host evidence was collected. |
| Linux log root | Frozen default; blocked pending live Linux proof | `$XDG_STATE_HOME/derby/log` or `~/.local/state/derby/log` | Standard Derby-local log location; no Linux host evidence was collected. |
| Local signing-team handling | Frozen | Track no team IDs, provisioning identifiers, or credentials. Local device signing must be supplied through an untracked `ios/Config/LocalSigning.xcconfig`; CI and simulator builds must use `CODE_SIGNING_ALLOWED=NO`. | Satisfies the plan’s signing constraint while keeping personal signing data out of the repo. |

## Exact local and CI commands

All commands are run from `/Users/alex/Code/derby`.

### Bridge commands

These are the frozen local and CI commands for the Go bridge created in Stage 0:

```sh
cd /Users/alex/Code/derby && test -z "$(find bridge -name '*.go' -type f -exec gofmt -l {} +)"
cd /Users/alex/Code/derby && GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache go vet ./...
cd /Users/alex/Code/derby && GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache go test ./...
cd /Users/alex/Code/derby && GOCACHE=$PWD/.gocache GOMODCACHE=$PWD/.gomodcache go test -race ./...
```

### iOS build and simulator-test commands

```sh
cd /Users/alex/Code/derby && xcodebuild build -project ios/Derby.xcodeproj -scheme DerbyApp -destination 'generic/platform=iOS' CODE_SIGNING_ALLOWED=NO
cd /Users/alex/Code/derby && xcodebuild test -project ios/Derby.xcodeproj -scheme DerbyApp -destination 'platform=iOS Simulator,name=iPhone 16 Pro,OS=18.2' CODE_SIGNING_ALLOWED=NO
```

The unsigned generic-device build is verified on Spacy. The simulator test remains blocked until an iOS 18.2 simulator runtime is installed.

### Local device signing smoke command

This is the frozen local mechanism for a real-device build without tracking a team ID or device identifier:

```sh
cd /Users/alex/Code/derby && xcodebuild build -project ios/Derby.xcodeproj -scheme DerbyApp -destination "id=$DERBY_IOS_DEVICE_ID" -xcconfig ios/Config/LocalSigning.xcconfig
```

`DERBY_IOS_DEVICE_ID` is intentionally supplied only at invocation time. `ios/Config/LocalSigning.xcconfig` is intentionally untracked and must contain the local owner’s signing-team settings.

## Support matrix

The support matrix is intentionally broader than the first deployment host.

| Surface | macOS first host | Linux peer support |
|---|---|---|
| Deployment role | First live Derby deployment host is macOS 14.6.1 arm64 on `Spacy`. | Linux remains a supported Derby bridge target and must stay covered by bridge CI and packaging. |
| CI expectation | GitHub Actions macOS job required. | GitHub Actions Linux amd64 and arm64 jobs required. |
| Evidence status | OS/toolchain/filesystem/service-manager/durability facts and unsigned iOS build evidence were collected. | Bitey supplied live Linux arm64 OS/systemd/filesystem/disk/path/durability evidence. CI supplies Linux amd64 and arm64 build/test coverage. |

## Linux service-manager evidence still uncollected

Bitey verified systemd 255 and the selected user paths, but `loginctl` reported `Linger=no`. Derby did not alter that machine. A real install/start/logout/reboot/stop smoke with a `systemd --user` unit and lingering enabled remains required before Linux service acceptance.

## Explicit blockers

The following items are not hidden; each blocks full Stage 0 acceptance.

1. **iPhone physical-device signing and launch**: Xcode 16.2 and the iOS 18.2 SDK are present, but no signed Derby app has been installed and launched on a physical iPhone.
2. **Local signing-team evidence**: An untracked `ios/Config/LocalSigning.xcconfig` must be exercised in a real device build. Team IDs and provisioning identifiers remain intentionally absent from tracked files.
3. **Simulator test**: The unsigned generic iOS device build succeeds, but this host has no installed iOS simulator runtime/device, so `xcodebuild test` cannot run locally yet.
4. **Tailscale Serve and iPhone reachability**: The tailnet identity is verified, but Derby has no serving bridge endpoint yet; no Serve mapping or authenticated phone-to-host request can be proven in Stage 0 scaffold state.
5. **Linux service lifecycle**: Bitey verifies Linux/systemd/path/filesystem/durability facts, but lingering is disabled and no real user-unit install/logout/reboot/stop smoke has run.
6. **Runtime lifecycle failures**: ADR 0002 records unresolved Pi, permission, cancellation, concurrency, and crash/restart evidence gaps that must be resolved before the corresponding Stage 3 implementation is accepted.

## Consequences

- Stage 1 can use the frozen Derby literals here without renaming churn: repo path/name, remote policy, module path, host, port, bundle ID, target names, schemes, CI provider, and Derby root paths are fixed.
- Bridge CI covers macOS plus Linux amd64 and arm64; live host evidence covers macOS arm64 and Linux arm64.
- No signing identifier, provisioning identifier, token, or credential is permitted in tracked Derby files; local signing remains an untracked xcconfig concern.
- Any later change to these literals that alters architecture, dependencies, or caller behavior requires a checkpoint before Stage 1 proceeds.
