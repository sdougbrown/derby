# Stage 13 packaging and private-network operations

> **Legacy v1 only.** Use the v1 binary with these instructions. For v2, [install the user service](../../README.md#install-the-v2-user-service) on its own tsnet node. Do not configure Tailscale Serve for v2.

Stage 13 adds Derby-owned packaging files, per-user service definitions, safe loopback and Tailscale Serve inspection, owner-token rotation, and operator checks for macOS and Linux. It does **not** claim a complete live service lifecycle proof on either host type.

## Frozen service shape

- **macOS:** per-user `LaunchAgent` in `gui/$UID` at `~/Library/LaunchAgents/com.sdougbrown.derby.bridge.plist`
- **Linux:** per-user `systemd --user` unit at `$XDG_CONFIG_HOME/systemd/user/derby.service`, falling back to `~/.config/systemd/user/derby.service`
- **Bind address:** `127.0.0.1:47821` only (frozen in config validation; rejected at startup if drift is detected)
- **Linux stop policy:** `KillMode=mixed`, `TimeoutStopSec=20s`
- **Service ownership:** the service manager owns Derby only; Derby still owns the Avenor parent and managed OpenCode siblings
- **Tailscale:** Derby expects a Tailscale Serve HTTPS proxy (`TCP/443` → `http://127.0.0.1:47821` or the newer `Web`/`HTTPS`/`Handlers` shape). No forwarding-header identity is trusted or required; bearer auth remains mandatory.

The managed Derby bundle is written under the Derby config root at `<config-root>/service/`:

- `derbyd` — the active managed binary
- `derbyd.rollback` — the previous working binary (preserved across upgrades)
- `config.json` — the active managed config
- `config.json.rollback` — the previous working config

On macOS, `derby.stdout.log` and `derby.stderr.log` live under the configured log root, not the service bundle. Linux logs are read from the user journal. Log reads are bounded to 256 KiB.

Install and update use unique owner-only staging files under `/tmp`, verify them, then atomically publish managed files via rename. The implementation refuses service-definition drift, symlinks, unsafe ownership, unsafe modes, non-absolute paths, non-loopback bind settings, and unexpected manager state. Durable publication and removal sync the containing directory after the filesystem mutation.

## Owner-token credential architecture

Derby now persists only current and immediately-previous SHA-256 digests in the durable `owner-credential.json` file under the state root. The record schema is `derby.owner-credential.v1` and carries `schema_version`, `deployment_id`, `activation_epoch`, `generation`, `token_sha256`, and an optional `previous_token_sha256`.

When `serve` starts with `DERBY_OWNER_TOKEN` set, it reconciles the plaintext token against the persisted digest, updating `generation` when the token changes and preserving the previous digest. When `DERBY_OWNER_TOKEN` is absent, the production `serve` command loads the current digest from disk and constructs the bearer verifier directly — enabling service-manager restarts without a plaintext token on disk.

`token rotate` writes a fresh canonical base64url token generated from the OS CSPRNG (`crypto/rand`), computes its SHA-256, persists the digest alongside the previous digest, increments `generation` (which invalidates all pending `requested` and `approved` approvals), and prints the plaintext token once to the terminal. The command refuses to print a plaintext owner token to non-terminal stdout (pipes, file redirects), returns an error instead. It stops any installed service before writing the credential, then restarts it; if the restart fails, Derby auto-rolls back the credential change and attempts to restore the previous state.

`token rollback` swaps the current digest with the immediately previous digest stored in the credential record. The old plaintext is intentionally not recoverable — rollback only restores the previous digest so the bridge can re-verify bearer tokens that were issued before the rotation.

If a restart fails after a credential change, Derby attempts to roll back the digest change and restore the previous service state, printing a combined error that includes both the restart failure and the rollback result. If the local terminal disconnects after a successful rotation but before the operator records the displayed token, run `token rollback` to restore the immediately previous credential; Derby never stores a recoverable copy of the new plaintext.

## Commands

Build a Derby binary first, then point the service command at that exact file.

```sh
go build -tags ts_omit_peerapiserver -o /absolute/path/to/derbyd ./bridge/cmd/derbyd
```

`DERBY_AVENOR_BINARY` and `DERBY_OPENCODE_BINARY` must resolve to absolute, executable, non-symlink regular files owned by the current user or root and not writable by group/other; every path component must also pass Derby's ownership and mode checks. If a package manager prefix is group-writable or exposes a symlink, copy the verified executables into an owner-only directory and configure those copies. Keep the OpenCode copy named `opencode`: Derby constructs a minimal service `PATH` from the verified OpenCode and Avenor directories plus `/usr/bin:/bin`, because Avenor's ACP backend resolves the `opencode` command by name. Pi remains subject to the separately documented runtime-lifecycle blocker and is not made available by an arbitrary inherited shell `PATH`.

Set the verified paths before **every** install, update, check, restart, uninstall, or installed-service token operation; Derby re-renders and compares the definition on each operation rather than trusting paths recovered from an installed file:

```sh
export DERBY_AVENOR_BINARY="$HOME/.local/libexec/derby/avenor"
export DERBY_OPENCODE_BINARY="$HOME/.local/libexec/derby/opencode"
```

### Initial enrollment order

The first-time setup must follow this sequence because `serve` requires valid version, backend, and run-preset catalogs before it will start, and the service definition references the managed config file:

1. **Satisfy the platform service-manager prerequisite.** On macOS, run from a logged-in `gui/$UID` session. On Linux, enable user lingering first.
2. **Seed valid catalogs.** Create the config and state roots, then populate the required version, backend, and run-preset catalogs so the server can validate startup. Add project state through the existing local-owner commands as needed.
3. **Run `token rotate`.** This writes the first credential digest, prints the initial token, and creates the `owner-credential.json` record.
4. **Run `service install --binary`.** This writes the managed binary, config, and service definition, then boots the service.

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json token rotate
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json service install --binary /absolute/path/to/derbyd
```

### Service lifecycle

Install or update the managed Derby bundle and service definition:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json service install --binary /absolute/path/to/derbyd
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json service update --binary /absolute/path/to/derbyd
```

Restart an installed service in place:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json service restart
```

Inspect the installed definition, loopback listener, and Tailscale Serve target:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json service check
```

Read service logs (bounded to 256 KiB, default 100 trailing lines):

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json service logs --lines 200
```

Remove the managed Derby bundle and service definition. Uninstall first verifies the exact Derby Serve mapping, disables the managed service, and only then clears that mapping; if clearing fails, Derby attempts to reactivate the still-installed service. Unexpected Serve drift is refused instead of being overwritten:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json service uninstall
```

### Token management

Rotate to a fresh token (prints once to the terminal, then never again):

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json token rotate
```

Rollback to the immediately previous digest:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json token rollback
```

Both commands stop an installed service before mutating the credential, restart it afterward, and auto-rollback the digest if the restart fails. `token rotate` refuses to output plaintext unless stdout passes an operating-system terminal check; pipes, regular files, and non-terminal character devices such as `/dev/null` are rejected before mutation.

## macOS: launchd

The macOS service installs as a per-user `LaunchAgent` under `gui/$UID`. Derby validates the `gui/$UID` domain is a login GUI domain before bootstrapping. Installation uses `launchctl bootstrap`, `launchctl enable`, and `launchctl kickstart -k` to activate the agent. Update stops the previous version via `bootout`, replaces files, then bootstraps it again. Uninstall calls `bootout`.

```sh
# Verify the launchd domain for this user exists and is a GUI domain
launchctl print gui/$(id -u)
```

## Linux: systemd

Linux packaging requires user lingering to be enabled before Derby will accept the `systemd --user` install shape.

```sh
loginctl show-user "$USER" --property=Linger --value
```

If this prints `no`, enable lingering with an administrator account before running Derby token or service tooling. The service definition honors the effective `XDG_CONFIG_HOME`. Derby invokes `systemctl --user daemon-reload`, `systemctl --user enable --now`, `systemctl --user stop`, and `systemctl --user restart`.

## Tailscale Serve expectations

Install and update accept only an empty Serve state or the exact Derby loopback target. The packaging command snapshots the prior Serve state in memory, configures the fixed loopback target only from empty state, re-checks the exact mapping immediately, and resets back to verified empty state if any later install/update step fails. If the current node already has some other Serve mapping, Derby refuses to overwrite it silently.

Acceptable Serve shapes are the legacy `TCP/443` → `Target: http://127.0.0.1:47821` form or the newer `TCP/443` with `HTTPS: true` plus one `Web` host mapping that proxies `/` to the same loopback address and does not enable Funnel. Derby rejects identity-forwarding, proxy-protocol, and accept-app-caps keys.

`service check` verifies:

- the managed service definition still matches the rendered Derby expectation
- exactly one Derby listener is present on the expected loopback socket (verified via `lsof` on macOS or `ss` on Linux)
- Tailscale Serve points at `127.0.0.1:47821`
- Derby-owned uninstall clears only that exact mapping and verifies empty state afterward
- suspicious Serve capability or identity-forwarding keys are absent

`service check` does **not** claim negative LAN reachability or unauthenticated tailnet probe evidence. Capture those probes separately on disposable hosts.

## Fail-closed security

Derby enforces fail-closed behavior across several surfaces:

- **Symlinks.** Any symlink at a managed file or configured executable is refused (`O_NOFOLLOW` on open, explicit `Lstat` checks, error on `ELOOP`). Only root-owned parent-directory symlinks whose resolved directory has trusted root/current-user ownership are traversed.
- **Mode checks.** Managed files must have exactly `0600` (config, definition) or `0700` (binary). The listener check verifies the Derby process owns the socket and matches the expected loopback address. Unsafe modes are rejected at every write and read boundary.
- **Drift detection.** Existing service-definition drift blocks install, update, restart, token mutation, and uninstall. Tailscale Serve drift blocks service mutation; install/update failures restore captured managed files and reset a Serve mapping that Derby created from empty state.
- **Child-process environment.** Derby removes `DERBY_OWNER_TOKEN` from the environment of service-manager, Tailscale, Avenor, and managed OpenCode child processes; the bridge-only bearer secret is never delegated to them. Service definitions use a minimal managed `PATH` rooted in the verified OpenCode/Avenor executable directories and `/usr/bin:/bin`, rather than persisting the install shell's arbitrary `PATH`.
- **Permission gating.** `repair-permissions --dry-run` reports changes without mutating state; `--apply` creates a verified snapshot first, then repairs directories to `0700` and files to `0600`. The state root must pass permission inspection before any token rotation or serve startup is allowed.

## Owner credential rollback files

The `derbyd.rollback` and `config.json.rollback` files are preserved under the service install root whenever a new binary or config is published. They contain the previous working versions, enabling a fallback if a new build fails to start. The rollback files are cleaned up only during `service uninstall`, alongside the active files.

## iOS enrollment

Use the iOS app's existing Stage 9 enrollment screen with the final HTTPS Tailscale hostname and the current owner token. The endpoint is visible configuration; the token is written only to the device Keychain after the health check.

Enrollment is manual: the operator reads the token from the terminal output of `token rotate` and enters it on the iOS device. Derby does **not** claim a QR code scanner flow, does not write QR payloads to disk, and does not store tokens in UserDefaults.

## Unverified evidence retained as blockers

The following ADR evidence gaps remain explicit blockers and are not claimed by this document; Stage 13 packaging does not clear them:

- real launchd install/login/logout/reboot/update/stop proof on macOS
- real `systemd --user` install/logout/reboot/stop proof on Linux with lingering enabled
- negative LAN denial capture
- unauthenticated tailnet denial capture
- physical-device connection evidence against both host types
- Tailscale Serve reachability from a tailnet peer
