# Derby

Derby v2 lets you start a [poo](https://github.com/sdougbrown/poo) agent session on your computer and continue it from a phone. The Go daemon, `derbyd`, runs sessions for one owner. The Rune client connects from a [native desktop app](#desktop-quick-start) or a [browser on your tailnet](#web-quick-start-on-linux).

**Status: experimental.** The macOS local service is implemented but still needs live verification. [Browser tests](docs/evidence/web-v2.md) cover touch emulation in Chromium, not a physical phone.

## Desktop quick start

On macOS or Linux, install Git, stable Rust with Cargo, Go with automatic toolchain selection ([go.mod](go.mod) specifies Go 1.27.4), and [poo](https://github.com/sdougbrown/poo). On macOS, install the Xcode Command Line Tools with `xcode-select --install`. Cargo fetches [Rune at the pinned revision](client/Cargo.toml) (`e1d68b5`).

Install poo with `brew install sdougbrown/tap/poo` or `mise use -g github:sdougbrown/poo`. Derby talks to a separately installed `poo server` and shares its provider settings and session store. `poo repl --attach` and `poo tui --attach` (or clients using `POO_SERVER` or `server.auto_attach`) attach to that same server and share live sessions with Derby. A plain `poo repl` starts a private server and only sees persisted sessions; opening the same session concurrently can still produce `session_locked`. `derbyd` connects to `service.poo_socket` when set. Otherwise it uses `$POO_SERVER`, then `$XDG_RUNTIME_DIR/poo/server.sock` on Linux, else `$HOME/.local/state/poo/server.sock`. In local desktop mode, if no server answers, `derbyd` auto-spawns `poo server --listen <socket>` with `service.poo_binary` when set, else `poo` on `PATH`. The spawned server keeps running if `derbyd` stops, and `derbyd` never stops a server started separately.

```sh
git clone git@github.com:sdougbrown/derby.git
cd derby
scripts/run-desktop.sh
```

`run-desktop.sh` builds the native `derbyd` into `~/.derby-v2/derbyd` and launches the desktop app with it. If you prefer to run the steps yourself:

```sh
export GOTOOLCHAIN=auto
mkdir -p -m 700 "$HOME/.derby-v2"
go build -tags ts_omit_peerapiserver -o "$HOME/.derby-v2/derbyd" ./bridge/cmd/derbyd
(cd client && DERBY_DERBYD="$HOME/.derby-v2/derbyd" cargo run --release --locked -p derby-ui --bin derby)
```

On macOS you can instead build a self-contained app bundle:

```sh
scripts/build-macos-app.sh
open dist/Derby.app
```

The bundle contains `derbyd` beside the client, so you can move `dist/Derby.app` to Applications and the app will start it automatically without setting up `derbyd` separately or keeping `DERBY_DERBYD` in your environment. `scripts/run-desktop.sh` remains the development launcher.

Choose where to run your sessions:

- **This computer** — The app starts a local `derbyd` for your account automatically and connects straight to your sessions. No Tailscale account is needed. The app looks for `derbyd` in `DERBY_DERBYD` (or legacy `DERBY_DERYBD`), beside the app binary, then on `PATH`. It discovers the running daemon through `local.json` beside the Unix socket. Closing the app leaves the daemon running. Local sessions and settings live under `~/.derby-v2`. Edit `$XDG_CONFIG_HOME/derby/config.json` (else `~/.config/derby/config.json`) to configure the daemon; an existing `local-service.json` in the same directory still works when `config.json` is absent. A minimal file such as `{"schema_version": "derby.config.v1", "avenor": {"supervisor_env": {"SSH_CONNECTION": "derby 0 derby 0"}}}` merges over the defaults. When the app includes a newer `derbyd`, it still connects; use **Switch host → Restart to update** or **Manage places → Restart to update** to pick it up.
- **Connect to a server** — Enter the Derby node’s hostname or a full address such as `wss://derby.example.ts.net/ws`. You only need the client on this computer.
- **Saved places** — Reopen a host or use **Switch host** and **Manage places** in the app. The unified sidebar shows sessions from multiple hosts. Choose the host for a new session. **Switch host → Open Derby config…** opens `$XDG_CONFIG_HOME/derby/config.json` (else `~/.config/derby/config.json`), or `local-service.json` there when only that file exists.

Use the location control under **New session** to start in a registered project, an isolated workspace, or a folder you pick (Derby registers it as a project). Select a session in the sidebar or choose **New session** to send your first prompt.

## Web quick start on Linux

Use this setup to reach a Linux host from a phone or another computer. The native build above omits the web app. Local and tailnet modes share one user service: uninstall the existing service with its original config before switching modes.

1. Sign in to Tailscale as the owner on the server and client devices. Use untagged devices. Enable MagicDNS and HTTPS certificates, and restrict access to the Derby node to that owner in your tailnet policy.
2. Store the Tailscale auth key in a private regular file (mode `0600`). Put only the **path** in the config. Keep the node identity directory (`0700`) separate from state and backups.
3. Check `loginctl show-user "$USER" -p Linger`. If it reports `Linger=no`, run `loginctl enable-linger "$USER"`. The tailnet service requires lingering to start at boot and survive logout.

From a fresh checkout on the server, use the desktop build prerequisites plus rustup and Python 3.11+. Run these commands from the repository root with a new private directory:

```sh
export GOTOOLCHAIN=auto
umask 077
base="$HOME/.derby-v2"
mkdir -m 700 "$base"
rustup target add wasm32-unknown-unknown
cargo install wasm-bindgen-cli --version '=0.2.130' --locked
scripts/build-derbyd.sh "$HOME/.derby-v2/derbyd"
cfg="$base/derby.json"
cp contracts/fixtures/config/valid/defaults.json "$cfg"
```

Edit `$cfg`. Merge these top-level fields into the [defaults](contracts/fixtures/config/valid/defaults.json), keeping the existing fields. Replace the example values with absolute paths, a single lowercase DNS label and your exact Tailscale login.

```json
{
  "roots": {
    "config_root": "/home/alex/.derby-v2/config",
    "state_root": "/home/alex/.derby-v2/state",
    "backup_root": "/home/alex/.derby-v2/backups",
    "log_root": "/home/alex/.derby-v2/log"
  },
  "service": {
    "tailnet_hostname": "derby",
    "owner_login": "owner@example.com",
    "auth_key_file": "/secure/path/tailnet-authkey",
    "tsnet_state_dir": "/home/alex/.derby-v2/node"
  }
}
```

Tailnet mode never auto-spawns poo. Run `poo server --listen <socket>` as its own user service and point `service.poo_socket` at that socket, or rely on `$POO_SERVER` and the default socket. `service.poo_binary` applies only to local desktop auto-spawn. Provider settings live on `poo server` itself, in its own settings file or environment; `service.poo_settings` applies only when `derbyd` auto-spawns `poo server` in local desktop mode. New sessions use the default profile from `poo server` unless you override it. For example, if `interactive` is available, add `"sessions": {"profile": "interactive"}` to the top level of the [Derby config](contracts/config.schema.json), not poo’s `settings.yaml`.

Install and check the service in the same shell:

```sh
service_cmd() { "$base/derbyd" --config "$cfg" service "$@"; }
service_cmd install --binary "$base/derbyd"
service_cmd check
```

The first certificate can take several minutes. Look for a healthy check and open the exact HTTPS URL in `checks.endpoint` on your phone. For example, use `https://derby.example.ts.net` only if that’s the assigned URL. The browser connects to `/ws` on that same host without a host chooser.

Pick files with **Attach**, drop them on the composer or paste into **Message**. On phones that support Web Share Target, install Derby from the browser, share files to Derby, open a session and tap **Attach shared files**.

PNG, JPEG, WebP and GIF go to the model as images (**10 images and 5 MiB total per message**). Wait for **Ready** before sending. Other files upload immediately to `attachments/` in the session directory (**up to 25 MiB each**, subject to the host limit). The composer inserts a file pill and sends its relative path. Removing a pill leaves the file on the host. Web drafts live only in memory. Reloading clears them, so check the transcript before resending.

For logs or a restart, run `service_cmd logs --lines 100` or `service_cmd restart`. To update, build separately with `scripts/build-derbyd.sh "$base/candidate"`, then run `service_cmd update --binary "$base/candidate"`. A failed health check triggers rollback. `service_cmd uninstall` removes the service but keeps your original config, data, sessions and node identity.

## Security

Run one instance per Linux user. Each instance has one owner and one transport. Multi-host access connects to separate instances; it does not share a daemon between users.

- **Tailnet:** `derbyd` runs its own tsnet node for HTTPS and WSS. It checks the peer’s Tailscale login, `Host` and any `Origin` on requests, including web assets, uploads, health checks and WebSocket upgrades. It opens no application listener on the host’s LAN or loopback interfaces. The build tag `ts_omit_peerapiserver` removes the extra PeerAPI listener.
- **Local:** The service listens only on a `0600` Unix socket. It checks the kernel peer UID, requires `Host: localhost` and rejects requests with an `Origin`. It serves no browser app.

Derby uses no bearer tokens. Passkeys are not enabled. Agent tools follow poo’s native permissions. When poo asks for permission, answer in the transcript; Derby adds no separate approval layer.

## Working in Derby

- **Sessions:** Read streaming Markdown with separate, lighter reasoning blocks, and review tool, permission and child session cards in the transcript. Expand a tool call to see its decoded arguments, with syntax highlighting for shell commands (including embedded Python) and codemode scripts. Collapse a reasoning block in place, or hide reasoning from the session menu. Use **Stop** (or **Escape** in the composer) to cancel the active run, and **Kill** in session actions to stop the run and disconnect its feeds and jobs without deleting the session. Send prompts and attachments from the composer. Multiline pastes become atomic `[Pasted N lines]` chips that expand on send; type `/` at the start of a draft or `/` followed by two letters to complete a session skill. Enter sends, Shift+Enter or Ctrl+J adds a line, and mentioned skills are underlined. On a local host, paste an absolute file path or `file://` URI to attach it: files outside the session directory are copied into `attachments/` with a `.gitignore`.
- **Models and appearance:** Use fuzzy search in the model picker. Press **Shift+Tab** while idle to cycle reasoning levels. Open **Silks** to change the appearance.
- **Work:** Check a project’s overview, ledger, tasks and automations. Browse or search source and inspect Git status, diffs, branches and history. The editor checks the original content hash on save. If the file changed, you can review the latest text without losing your draft or choose **Reload latest** to discard it.

### Avenor and agy

Derby starts its Avenor supervisor with a minimal environment. Set `avenor.supervisor_env` in the Derby config to add variables to it. agy picks its credential store from its environment. On a headless Linux host or in a user service where the login keyring is locked, set `"avenor": {"supervisor_env": {"SSH_CONNECTION": "derby 0 derby 0"}}`. This makes agy use its saved token file. It mirrors what an SSH login provides. Derby keeps `PATH`, `HOME`, `XDG_RUNTIME_DIR` and `AVENOR_*` for itself. Renaming an agy session is not available in v1: Derby hides **Rename** and skips automatic titles for agy sessions, and `session/rename` answers unsupported for them.

## Source layout

- [`bridge/cmd/derbyd`](bridge/cmd/derbyd/) proxies a poo v0.34 server and serves Derby project methods, upload routes and attachment resolution. It also manages user services.
- [`client/crates`](client/crates/) contains `derby-wire` (protocol), `derby-state` (session state), `derby-link` (connections), `derby-hosts` (saved places and discovery), `derby-theme` and `derby-ui` (desktop `derby` binary and web app), plus `derby-ios` (the iOS static library).
- [`ios/DerbyRune`](ios/DerbyRune/) is the SwiftUI shell embedding the Rune view, capture/scanner pickers, share sheet and background upload session. `ios/RuneView` is the pinned Rune Swift package; old v1 `DerbyApp`/`DerbyCore` targets remain until cleanup.
- [Derby contracts](contracts/derby/) extend the [pinned poo protocol](contracts/poo/SOURCE.md). [Config fixtures](contracts/fixtures/config/) provide valid and invalid examples.
- [`build-derby-web.sh`](scripts/build-derby-web.sh) builds the WebGPU and WebGL2 assets. [`build-derbyd.sh`](scripts/build-derbyd.sh) embeds them and a SHA-256 manifest in the daemon.

### iOS (simulator and device)

On an Apple Silicon Mac with Xcode and the Rust iOS targets (`rustup target add aarch64-apple-ios aarch64-apple-ios-sim`):

```sh
scripts/build-ios-xcframework.sh
scripts/xcode-build.sh          # device build, unsigned
scripts/xcode-test.sh           # simulator unit and UI tests
```

`build-ios-xcframework.sh` compiles `derby-ios` for device and simulator into `ios/RuneView/RuneView.xcframework`; the `DerbyRune` Xcode target links the vendored `RuneView` Swift package and adds the `DerbyRune`/`DerbyRuneUITests` targets. The app starts on the server chooser with no local-service entry on iOS. For a live simulator check against a local `derbyd` Unix socket, set `DERBY_ENDPOINT=unix:/path/to/derbyd.sock` and `DERBY_HOST_ID` in the booted simulator (`xcrun simctl spawn booted launchctl setenv ...`) before running `scripts/xcode-test.sh`; the attachment and share UI tests run only when that endpoint is present. A signed physical device, camera/scanner hardware, VoiceOver and background relaunch still need owner verification.

## Development and verification

[CI](.github/workflows/ci.yml) runs Linux jobs on pushes to `main`. Manual runs also test Go on Linux arm64. There are no macOS runners.

From the repository root on Linux x86-64, use a Python virtual environment for the validator dependencies. The SwiftShader helper downloads and verifies the pinned renderer for headless UI golden tests. Those tests skip locally without it.

```sh
export GOTOOLCHAIN=auto
python3 -m pip install 'jsonschema>=4.23,<5' 'openapi-spec-validator>=0.7,<0.8' 'PyYAML>=6,<7' 'referencing>=0.35,<1'
python3 scripts/derby-swiftshader.py
(cd client && cargo test --locked --workspace)
scripts/gofmt-check.sh
scripts/go-vet.sh
scripts/go-test.sh
scripts/go-test-race.sh
scripts/regen-derby-wire.sh --check
scripts/test-regen-derby-wire.sh
scripts/test-matrix-check.sh
scripts/refresh-poo-contract.sh --check
python3 scripts/validate_contract_schemas.py
```

To run only the headless goldens: `(cd client && cargo test --locked -p derby-ui --test goldens)`. Set `DERBY_REQUIRE_GO=1` as in CI to require Go for the Rust integration tests.

### Browser test

Build the web package as in the [Linux quick start](#web-quick-start-on-linux) first. No service install or tailnet is needed. With Node 24 and npm, install Playwright and Chromium, then opt in to the scripted browser test:

```sh
export GOTOOLCHAIN=auto
npm install --prefix .cache/browser playwright-core@1.65.2
.cache/browser/node_modules/.bin/playwright-core install chromium
export NODE_PATH="$PWD/.cache/browser/node_modules"
DERBY_BROWSER=1 go test -count=1 -v -tags derby_web,ts_omit_peerapiserver ./bridge/cmd/derbyd -run '^TestWebBrowser$'
```

### Live tests

Run only outside CI. The tailnet tests check for a designated test host and enroll disposable nodes with real certificates. The web test also needs the browser setup above. Use a private, reusable test key file. Never deploy builds with `derby_e2e` or `derby_live_service`.

```sh
export GOTOOLCHAIN=auto
export DERBY_LIVE_TAILNET_OWNER=owner@example.com
export DERBY_LIVE_AUTHKEY_FILE=/secure/path/tailnet-authkey
DERBY_LIVE_TAILNET_WEB=1 go test -count=1 -v -timeout 10m -tags derby_web,ts_omit_peerapiserver ./bridge/cmd/derbyd -run '^TestLiveTailnetWeb$'
DERBY_LIVE_SERVICE=1 go test -count=1 -v -timeout 30m ./bridge/cmd/derbyd -run '^TestLiveService$'
(cd client && DERBY_LIVE_TAILNET=1 cargo test --locked -p derby-link --test poo_ws derbyd_live_tailnet_owner_and_browser_origin -- --nocapture)
```

The two Go tests above read both exported `DERBY_LIVE_*` variables. The Rust test reads the key path and gets the owner from Tailscale. To test a temporary local systemd user service without a tailnet, run `DERBY_LIVE_LOCAL_SERVICE=1 go test -count=1 -v ./bridge/cmd/derbyd -run '^TestLiveLocalService$'`.
