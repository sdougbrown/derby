# Derby

Derby is a private AI engineering system with a Go bridge, frozen wire contracts, and a native SwiftUI client. The repository implements the Stage 2 bridge foundation, Stage 3 durable Avenor runtime, Stage 4 reconnectable event transport, the implementable Stage 5 content boundary, Stage 6 project memory, Stage 7 confined source inspection plus sanitized read-only Git, and Stage 8 optimistic source edits and approval-gated Git mutations. Installed Avenor attachment/artifact relay remains explicitly blocked pending a versioned upstream contract. The native Stage 11 client now adds attachment staging/uploads plus authenticated media and artifact retrieval on top of the Stage 10 conversation UI, while Stage 12 implements native iOS Work, approval review, and inert generated UI. For the current service, see [Install the v2 user service](#install-the-v2-user-service). Stage 14 adds bounded quiesced snapshots, verified atomic restore activation, epoch fencing, approval/process-ownership invalidation, and failure-injection coverage.

## Repository layout

- `bridge/`: the `derbyd` service and host-neutral Go implementation.
- `contracts/`: frozen OpenAPI, JSON Schemas, and shared Go/Swift fixtures.
- `ios/`: checked-in native Xcode app, core, and test targets.
- `docs/decisions/`: deployment and Avenor runtime boundaries.
- `docs/operations/`: operator guidance — [Stage 4 SSE transport](docs/operations/stage4-sse.md), [Stage 5 uploads/artifacts/attachments](docs/operations/stage5-content.md), [Stage 6 projects and ledger](docs/operations/stage6-projects.md), [Stage 7 source and Git reads](docs/operations/stage7-source-git.md), [Stage 8 mutations and approvals](docs/operations/stage8-mutations-approvals.md), [Stage 9 iOS transport](docs/operations/stage9-ios-transport.md), [Stage 10 conversation state and Chat UI](docs/operations/stage10-ios-conversation-chat.md), [Stage 11 iOS attachments and media](docs/operations/stage11-ios-attachments-media.md), [Stage 12 iOS Work, approval review, and generated UI](docs/operations/stage12-ios-work.md), [Stage 13 packaging and private-network operations](docs/operations/stage13-packaging-network.md), [Stage 14 backup and restore](docs/operations/stage14-backup-restore.md).
- `docs/test-matrix.md`: generated contract and implementation traceability.

## Bridge commands

All global flags precede the command. `--config` accepts a strict JSON config matching `contracts/config.schema.json`; `DERBY_*` values can override its root, limit, pagination, and validation settings (network settings are for legacy commands and loopback tests).

### Install the v2 user service

Run one Derby instance per user with a new private state root. Choose [local mode](#run-derby-on-this-computer-local-mode) or a remote tailnet node. Both use the same user service, so uninstall with the original config before switching modes.

From the repository root, build a release and start with the complete config template. Use a fresh directory. The release script builds the browser app before embedding it in `derbyd`. It also removes the extra PeerAPI listener. Install and update probe the staged binary and refuse it unless `has_peer_api_server` is false.

Use stable Rust, Python 3.11+ and the wasm-bindgen CLI matching `client/Cargo.lock`. The script uses Cargo's pinned Rune checkout. For a native-only installation without wasm tools, substitute `go build -tags ts_omit_peerapiserver -o "$base/derbyd" ./bridge/cmd/derbyd`. Plain Go builds and tests need no generated files. Without the bundle the HTTPS root returns `503 web_not_packaged`; `/health`, `/ws` and transfers still work.

```sh
umask 077
base="$HOME/.derby-v2"
mkdir -m 700 "$base"
cfg="$base/derby.json"
cp contracts/fixtures/config/valid/defaults.json "$cfg"
export GOTOOLCHAIN=auto
rustup target add wasm32-unknown-unknown
cargo install wasm-bindgen-cli --version '=0.2.130' --locked
scripts/build-derbyd.sh "$base/derbyd"
"$base/derbyd" version
```

#### Run Derby on this computer (local mode)

No tailnet account, auth key or node is needed. The service listens only on a Unix socket (`0600`), never TCP. It checks the kernel peer UID on every request, requires `Host: localhost` and refuses `Origin`. Closing the app leaves the service running. Linux starts it with the user manager at login; macOS uses the GUI login session.

Add these top-level fields to the complete template above. Replace the example paths with absolute paths; Derby does not expand variables. Omit `poo_settings` to use normal poo settings discovery, or set it to your existing absolute settings path. Keep the same session directory as the poo CLI to share sessions.

```json
{
  "roots": {
    "config_root": "/home/alex/.derby-v2/config",
    "state_root": "/home/alex/.derby-v2/state",
    "backup_root": "/home/alex/.derby-v2/backups",
    "log_root": "/home/alex/.derby-v2/log"
  },
  "service": {"local_socket": "/run/user/1000/derby/derbyd.sock"}
}
```

Use `$XDG_RUNTIME_DIR/derby/derbyd.sock` on Linux. If unset, first create `$HOME/.run` with mode `0700` and use `$HOME/.run/derby/derbyd.sock`. On macOS use the canonical path `$(cd "$TMPDIR" && pwd -P)/derby-$(id -u)/derbyd.sock`. The limit is 107 bytes on Linux and 103 on macOS. Use a dedicated, user-owned `0700` socket directory with no symlinks. Derby can recreate **only this last directory** after reboot if its parent is also private (`0700`) and yours. Ancestors must be owned by you or root and not writable by others, except root-owned sticky directories such as `/tmp`.

```sh
derby() { "$base/derbyd" --config "$cfg" service "$@"; }
derby install --binary "$base/derbyd"
derby check
derby logs --lines 100
derby restart
go build -tags ts_omit_peerapiserver -o "$base/candidate" ./bridge/cmd/derbyd
derby update --binary "$base/candidate"
derby check
```

Check for `checks.endpoint` equal to `unix:<absolute path>`, matching definition, healthy manager and HTTP `204` from `GET /health`. A failed update restores and checks the previous bundle; failed recovery leaves the service stopped. `derby uninstall` stops the service and removes the unit, managed bundle, socket, discovery file and empty socket directory. It retains your config, state and sessions.

Before listening, `derbyd` atomically publishes `local.json` (`0600`) beside the socket. It contains only `version` (1), `pid` (integer), `socket` (absolute path without `unix:`), `state_root` (absolute path), `started_at` (RFC3339 UTC) and `build_version` (string). Clean shutdown removes its own record. After a crash, Derby probes before removing a stale owned socket and replaces a private v1 record for that socket. An unsafe, malformed or unrelated file or a write failure stops startup with `local_discovery_failed`; inspect the directory before retrying. A record alone does not prove readiness: check ownership, the live PID and socket health. The desktop chooser (L3) and support for multiple hosts (L4) are separate work.

#### Run Derby on a remote tailnet node

Enable MagicDNS and HTTPS certificates, and restrict node access to the owner in your tailnet policy. Run the commands from a host signed in to Tailscale as that owner, not a tagged machine. `derbyd serve` checks the actual peer login on every request, including `/ws` and `GET /health`. It opens no loopback, LAN or host-IP app listener. No token or forwarding header can bypass the owner check.

Provision the Tailscale auth key in a private regular file (`0600`). Never put the key in the config, shell command or service definition. Add the following top-level fields to the template, keeping its schema version, limits, pagination and validation. Replace the example paths with absolute paths, choose a single lowercase DNS label, and use the exact owner login. Set `poo_settings` to your existing poo settings file, or omit it for normal settings discovery in the service environment.

```json
{
  "roots": {
    "config_root": "/home/alex/.derby-v2/config",
    "state_root": "/home/alex/.derby-v2/state",
    "backup_root": "/home/alex/.derby-v2/backups",
    "log_root": "/home/alex/.derby-v2/log"
  },
  "service": {
    "tailnet_hostname": "derby-alex",
    "owner_login": "alex@example.com",
    "auth_key_file": "/home/alex/private/derby-auth-key",
    "tsnet_state_dir": "/home/alex/.derby-v2/node",
    "poo_settings": "/home/alex/.config/poo/settings.json"
  },
  "sessions": {"profile": "interactive"}
}
```

On Linux, Derby requires lingering so the user service starts at boot and survives logout. Check with `loginctl show-user "$USER" -p Linger`. If it says `no` and you want this behavior, run `loginctl enable-linger "$USER"` before installing. Derby prints the command but never enables it. On macOS, install from your GUI login session.

```sh
derby() { "$base/derbyd" --config "$cfg" service "$@"; }
derby install --binary "$base/derbyd"
derby check
derby logs --lines 100
derby restart
```

Use the HTTPS URL in `checks.endpoint`, not a URL guessed from the requested label. The first certificate can take several minutes. A healthy check verifies the definition, manager and owner-only HTTPS response (`204`). The service manager restarts Derby on failure.

Build a candidate separately so you can still use the known-good CLI:

```sh
scripts/build-derbyd.sh "$base/candidate"
derby update --binary "$base/candidate"
derby check
```

Update preserves the previous binary and config as `derbyd.rollback` and `config.json.rollback`. If the candidate fails to start or pass health within eight minutes, Derby restores the previous bundle, restarts it and checks health again. Update exits nonzero even after a successful rollback. If rollback fails, Derby stops the service. Inspect `derby logs` and correct the problem before restarting. Keep the original service settings for every command: Derby refuses definition drift, unsafe modes and symlinks. To change the node flags, uninstall with the original config first.

Run `derby uninstall` to remove the definition and managed bundle. It keeps your data, original config, key and private node identity. Keep the node directory (`0700`) outside the state and backup roots and out of portable backups. Back up the state root and poo session directory separately. Do not use v1 backup or restore on v2 data.

This CLI manages only `derby-v2.service` on Linux or `com.sdougbrown.derby.v2` on macOS and the `service-v2/` bundle under the config root. Use the v1 binary for an existing v1 installation. V2 neither migrates v1 data nor changes Tailscale Serve.

#### Use Derby in a browser

Open the exact HTTPS URL in `checks.endpoint` on an owner device. The browser connects to `/ws` on that origin; there is no host chooser, token or separate file server. Local Unix mode does not serve a page. Drafts, submission records and appearance are in memory for this tab only. Reloading loses them. Check the transcript before resending after a reload.

Tap **Attach** to choose images, drop them on the composer or paste into the Message field. Use PNG, JPEG, WebP or GIF. The browser composer accepts up to 10 images and 5 MiB **total** per message (the model input limit is lower than the 25 MiB blob limit). If any file fails these checks, none from that gesture are added. Cancelling keeps the draft. Pasting an image and its file representation together adds it once; selecting it again deliberately adds another copy.

On paste, Rune can also read image bytes for a clipboard preview before Derby applies its size limits. That local read is not a second upload. On a memory-constrained phone, use the picker instead.

Wait for **Ready**, then send a prompt or a mid-run message. The browser uploads the file directly to the same HTTPS origin and sends only a blob reference over `/ws`. Accepted uploads are retained; unused uploads expire. **Retry** checks an interrupted transfer; **Re-upload** starts a fresh upload when needed. Neither sends the message. If the model refuses images, remove them or switch models. File handles stay in this tab only.

`scripts/build-derby-web.sh` builds just the assets in `client/target/derby-web`. Rune's loader chooses WebGPU or WebGL2 before downloading the app. `scripts/build-derbyd.sh OUTPUT` stages the full tree and a SHA-256 manifest in the ignored `bridge/cmd/derbyd/web/` directory, then builds with `derby_web,ts_omit_peerapiserver`. The server verifies the embedded files as a unit, never reads a web root from disk, and revalidates cached assets through the owner gate.

To serve the packaged app, follow [the tailnet setup](#run-derby-on-a-remote-tailnet-node) or run the binary in the foreground with that instance stopped. Use the same private paths and owner login:

```sh
export GOTOOLCHAIN=auto
scripts/build-derbyd.sh "$base/derbyd"
"$base/derbyd" --config "$cfg" serve --tailnet-hostname "$node" --owner-login "$login" \
  --tsnet-state-dir "$node_dir" --auth-key-file "$key_file" --poo-settings "$settings"
```

For browser acceptance, build the package first. Use Node 24 and Playwright Chromium (build 1255). The command below installs only the Playwright library; if Chromium isn't cached, explicitly install it with `.cache/browser/node_modules/.bin/playwright-core install chromium`. Without `DERBY_BROWSER=1` the tagged test reports `SKIP` under `-v`.

```sh
npm install --prefix .cache/browser playwright-core@1.65.2
GOTOOLCHAIN=auto NODE_PATH="$PWD/.cache/browser/node_modules" DERBY_BROWSER=1 \
  go test -count=1 -v -tags derby_web,ts_omit_peerapiserver ./bridge/cmd/derbyd -run '^TestWebBrowser$'
```

The test uses a test-only loopback TLS listener, a fixture owner lookup and a scripted poo session. Chromium runs headless with `--use-gl=angle --use-angle=swiftshader --enable-unsafe-swiftshader` and `?renderer=webgl` to exercise the fallback. Two touch contexts check the accessible controls, active-run reconnect, permission retirement and lost acknowledgements. The test also covers picker cancellation, paste, drop, interrupted transfers, retention, media bytes and owner/origin refusals. Captures are in `.cache/derby-web-*.png`.

On `grace` only, the separate live smoke requires the owner’s Tailscale login, MagicDNS, HTTPS and a reusable private Tailscale auth-key file named by `DERBY_LIVE_AUTHKEY_FILE`, with the owner login in `DERBY_LIVE_TAILNET_OWNER`. It enrolls disposable nodes, requests real certificates, starts a test-only build with isolated settings and checks logout. Never deploy the `derby_e2e` build. This test skips in CI and without explicit opt-in.

```sh
GOTOOLCHAIN=auto NODE_PATH="$PWD/.cache/browser/node_modules" DERBY_LIVE_TAILNET_WEB=1 \
  DERBY_LIVE_TAILNET_OWNER=owner@example.invalid DERBY_LIVE_AUTHKEY_FILE=/secure/path/tailnet-authkey \
  go test -count=1 -v -timeout 10m -tags derby_web,ts_omit_peerapiserver ./bridge/cmd/derbyd -run '^TestLiveTailnetWeb$'
```

See [web acceptance evidence](docs/evidence/web-v2.md) for results, limitations and physical-device checks.

### Sessions and development

Derby uses poo's settings discovery (`POO_SETTINGS`, project `.poo`, then the user config) and the store those settings select. Use `--poo-settings` with foreground `derbyd serve` to override discovery. The supported shared store is poo's JSONL file store. A CLI session appears in Derby without a project binding. Use native `session/load` to open it; `session/attach` joins a session already open in this server. For logged sessions another process that holds the session causes `session_locked` rather than a second writer.

An explicit client `profile` wins. If `sessions.profile` is omitted or empty, Derby uses poo serve's default, not poo's `repl_profile` or `tui_profile`. Forks inherit the source session's profile; loads use the stored profile. Derby refuses to start if the configured name is neither in the loaded poo settings nor a built-in profile available to Derby. It checks the name at startup, but does not try to build that profile until a session uses it.

Related mutable catalogs and their idempotency record are committed through a private write-ahead log. After an interruption, Derby rolls a complete pending transaction forward under the exclusive state-root lock before validating catalogs or serving requests.

```sh
DERBY_STATE_ROOT=/absolute/path/to/new-v2-state \
  go run -tags=derby_e2e ./bridge/cmd/derbyd serve \
  --poo-settings /absolute/path/to/poo.json --loopback-test-owner fixture
```

Run the loopback WebSocket integration from `client/` with `DERBY_REQUIRE_GO=1 cargo test --locked -p derby-link --test poo_ws -- --nocapture`. The `derby_e2e` tag enables the loopback test owner check, fake model, and socket controls; never deploy that build. The live tailnet test skips outside the `DERBY_LIVE_TAILNET=1` opt-in and never runs in CI. On `grace`, run `DERBY_LIVE_TAILNET=1 DERBY_LIVE_AUTHKEY_FILE=/secure/path/tailnet-authkey cargo test --locked -p derby-link --test poo_ws derbyd_live_tailnet_owner_and_browser_origin -- --nocapture`.

From the repository root on `grace`, run `DERBY_LIVE_SERVICE=1 go test ./bridge/cmd/derbyd -run '^TestLiveService$' -count=1 -timeout 30m -v` to test a temporary systemd unit and ephemeral node outside CI. It reads the auth-key path from `DERBY_LIVE_AUTHKEY_FILE` and the owner login from `DERBY_LIVE_TAILNET_OWNER`. Never deploy a `derby_live_service` build.

Run presets are legacy v1 local-owner configuration. Print the versioned input template before creating a preset file, then manage presets under the same exclusive state-root lock used by the server:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets add --template
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets add --file /absolute/path/to/preset.json
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets list
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets show preset_aaaaaaaaaaaaaaaa
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json presets remove preset_aaaaaaaaaaaaaaaa
```

Projects are registered only through the local CLI while the service is stopped. Ledger and task mutations also use versioned local JSON inputs; the mobile API remains read-only for these resources:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json projects add --name 'Demo App' demo-app /absolute/path/to/project
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json projects list
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json ledger status --template
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json ledger status --file /absolute/path/to/status.json demo-app
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json ledger append --template
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json ledger append --file /absolute/path/to/entry.json demo-app
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json tasks put --template
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json tasks put --file /absolute/path/to/task.json
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json projects remove demo-app
```

See `docs/operations/stage6-projects.md` for complete syntax, storage, recovery, and authoritative job-context behavior.

Permission repair is deliberately two-step. Dry-run does not mutate state and exits nonzero when it finds changes. Apply first creates and verifies a quiesced snapshot, then repairs managed directories to `0700` and files to `0600`.

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json repair-permissions --dry-run
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json repair-permissions --apply
```

Legacy v1 backup and restore are explicit dry-run/apply operations. Do not use them on a v2 root. Stop the source service before backup. Restore accepts only an absent target and requires the old deployment's HTTPS `/health` endpoint on the default port (`443`, explicit or implicit) to be unavailable before it atomically activates an epoch-fenced root. Only the exact bounded `502 Bad Gateway` shape emitted by Tailscale Serve for an unavailable backend is accepted; alternate ports, generic `502`/`504` responses, redirects, timeouts, TLS failures, non-`.ts.net` origins, and other responses fail closed:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json backup \
  --dry-run --source-root /absolute/path/to/state --backup-root /absolute/path/to/backups
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json backup \
  --apply --source-root /absolute/path/to/state --backup-root /absolute/path/to/backups

go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json restore \
  --dry-run --snapshot-root /absolute/path/to/snapshot --target-root /absolute/path/to/fresh-state \
  --source-endpoint https://old-host.example.ts.net
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json restore \
  --apply --snapshot-root /absolute/path/to/snapshot --target-root /absolute/path/to/fresh-state \
  --source-endpoint https://old-host.example.ts.net
```

Restore verifies modes, schemas, complete NDJSON, bounded hashes, and the absence of a pending catalog transaction before target mutation. Activation increments `activation_epoch`, invalidates unconsumed approvals, removes source process-ownership records, and atomically renames a verified locked sibling root into place. See `docs/operations/stage14-backup-restore.md` for limits, report fields, rollback behavior, and evidence boundaries.


Token rotation and rollback manage the durable owner-credential digest. `token rotate` generates a fresh token from the OS CSPRNG, prints it once to the terminal, increments the credential generation, invalidates all pending approvals, stops a running service, persists the new digest, and restarts the service — auto-rolling back the digest if restart fails. `token rollback` swaps the current digest to the immediately previous one. `token rotate` refuses to print its plaintext token to non-terminal stdout; both commands require clean state-root permissions:

```sh
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json token rotate
go run ./bridge/cmd/derbyd --config /absolute/path/to/config.json token rollback
```

The [Stage 13 operations guide](docs/operations/stage13-packaging-network.md) describes v1 only. V2 tokens are for local maintenance, not network access.

## Durable runtime (Stage 3)

Derby manages a live Avenor parent process and its backend child runtimes through a structured adapter layer. Derby talks only to Avenor's --on-event NDJSON event streams and its control-socket JSON-RPC 2.0 interface. No terminal scraping, no parsing of human-oriented CLI text.

### Persist-before-launch durable jobs

Jobs are persisted to the work catalog before they enter the scheduler. `StartRuntime` loads the persisted snapshot, reconciles `working`, `cancelling`, and `queued-with-ownership` jobs to `recovered`, then re-queues remaining `queued` jobs. The scheduler's FIFO lanes survive server restarts because the catalog is the single source of truth.

### FIFO/global scheduler

The scheduler maintains one FIFO lane per conversation and dispatches across lanes using fair round-robin under a global concurrency limit (`MaxConcurrentJobs`). Exactly one job from a conversation may be active at a time. The scheduler supports `Cancel` (queued removal or active context cancellation), `Stop` (refuse new work, discard queue, cancel active handlers), and `WaitIdle`.

### Direct tool-less chat backend

The `direct` backend kind answers chat and explore turns with a single in-process model call — no Avenor supervisor, no backend child, no process ownership. Interrupted `working` direct turns require explicit retry; only queued turns auto-resubmit on restart. Direct declares the capability floor (`session_resume=false`, `attachments=false`, `supports_agent_profiles=false`, `permission_relay=false`, chat/explore only), so the capability-driven client hides everything the backend cannot do, including reasoning-level selection. Provider credentials never touch config files or command lines: `derbyd` reads `DERBY_DIRECT_BASE_URL`, `DERBY_DIRECT_API_KEY`, and optional `DERBY_DIRECT_MODEL` (the answer model for `runtime-default` selections) from its environment, and the OpenAI-compatible client (`/chat/completions`) owns authentication. When the direct environment is absent, the backend is registered but every direct turn fails closed with `backend_unavailable`.

### Warm session reuse

After a successful turn, the adapter retains the live Avenor supervisor and its parked runtime for the conversation instead of tearing it down. The next job in the same conversation continues the backend session with a control-socket `prompt` on the parked runtime — no new supervisor process, no new backend child, no context rebuild. Follow-up turns enforce the resolved timeout Derby-side and are journaled like any other job; they never persist process ownership, because the resident supervisor's ownership record from its spawn turn stays authoritative until the session ends. Warm sessions are torn down on turn failure or cancellation, on the adapter idle TTL (default 10 minutes, always under Avenor's own 30-minute parked-runtime reap), on process exit, and on shutdown. If a prompt fails because the parked runtime was already reaped, the adapter falls back to a cold spawn resumed on the same backend session.

### Structured Avenor interface

Derby consumes two Avenor surfaces:

- **NDJSON event streams** via `--on-event` — the adapter tails a private FIFO pipe and translates structured events (`session.start`, `agent.status`, `agent.message_chunk`, `avenor.message.update`, `session.end`, `avenor.extension.error`) into Derby's internal event channel.
- **Control-socket JSON-RPC 2.0** — Derby connects a JSON-RPC client to Derby-owned UNIX sockets for `status`, `spawn`, `cancel`, `list`, and `shutdown`. Control socket roots fall back to a state-root hash when needed, and nonce-bound filenames keep paths under the 100-byte portable UNIX socket limit.

When Avenor supplies canonical `runtime_id`, `seq`, and `ts` fields, the adapter verifies the runtime identity, enforces monotonic runtime-local ordering, drops replayed sequence numbers, and ignores compatibility aliases in favor of canonical events. Streams without canonical metadata retain the verified v0.19 compatibility behavior. This is event-shape compatibility, not protocol feature negotiation; Derby still requires live evidence before enabling newer control methods such as replay subscriptions or history.

### Private FIFO raw-event boundary and sanitized Derby journals

Each launch creates a private `mkfifo` event pipe at `<cache-root>/events/<job-id>.avenor.pipe`. Avenor writes NDJSON to this pipe; Derby tails it in a bounded drain (default 20 MB limit). The raw pipe is removed on run completion. Derby append-fsyncs its own sanitized NDJSON journal at `<state-root>/events/<job-id>.ndjson`. Journals reserve terminal capacity and contain only frozen, validated projections — never raw Avenor payloads or hidden reasoning fields. Stage 4 compaction may atomically replace retained history with a new-stream authoritative snapshot and the newest complete tail.

### Process ownership

Every Avenor launch persists a `ProcessOwnership` record to `<state-root>/events/<job-id>.ownership.json` before spawning the backend and before the authoritative job advances from `queued` to `working`. The record includes schema version, job ID, conversation ID, backend kind, run nonce, PID/PGID, executable path, executable SHA-256, command SHA-256, start time, control socket path, supervisor run ID, and handshake timestamp. Ownership is removed only after process-exit evidence; otherwise it is retained for recovery. On restart, `Reconcile` verifies executable identity and supervisor run ID against a live control-socket connection. If evidence is missing or mismatched, Derby marks the job `recovered` and requires an explicit retry/fork.

### Cancellation and reconciliation

The scheduler propagates a cancellation request through three levels: it transitions the job to `cancelling`, sends a context cancellation to the handler goroutine, and emits a JSON-RPC `cancel` call to the Avenor control socket. On restart, `StartRuntime` calls `Reconcile` for any job that was `working`, `cancelling`, or `queued` with ownership evidence. Reconcile checks executable identity, process liveness, live executable verification, and supervisor run ID match. If reconciliation fails, the job is marked `recovered`.

### Runtime session resume

The `SegmentStore` tracks runtime-issued backend sessions per conversation, backend kind, backend instance, and managed-server generation. On launch, the job supervisor checks for a matching active segment and sends the `session_id` in Avenor's structured spawn request. A restarted OpenCode server never inherits an unverified session segment. Segments are persisted atomically and survive bridge restarts.

### Managed project-bound OpenCode servers

For `opencode-http` backends, Derby manages `opencode serve --pure` instances through `InstanceManager`. Each instance is bound to a project (project ID, root path, and root SHA-256 hash). The manager verifies the project root is not a symlink, rechecks its filesystem identity before reuse, allocates a loopback port, starts the server, and waits for health (`/global/health`) before admitting the instance. Idle instances (no leases and past `IdleTimeout`, default 30 minutes) are pruned periodically. Records found after a bridge restart are marked `recovered`; a still-live unverified process blocks a duplicate launch, while a gone process permits a newly launched, project-bound instance.

### Fork and promotion context

Fork creation recomputes selected or trailing context from authoritative messages and rejects a client hash or count that does not match. Promotion preview returns the exact bounded transcript/project package and hash; promotion creation recomputes that package and refuses stale hashes. Linked child conversations persist only the reviewed context and objective, which are included in the first runtime prompt. Server-authored summaries and selected-message promotions remain unavailable rather than transferring unreproducible context.

### Required executables and overrides

Launching requires both `avenor` and `opencode` executables on the system. Their SHA-256 digests are verified at adapter and instance manager construction time. The `DERBY_AVENOR_BINARY` and `DERBY_OPENCODE_BINARY` environment variables override the default executable lookups.

### Fail-closed adapter constraints

The adapter rejects the following configurations until they are verified against the installed Avenor binary:

- **`approval_required` permission mode** — permission relay through `answer-permission` has not been proven on any host.
- **Explicit reasoning levels** — the installed Avenor does not expose a verified reasoning-level control.
- **Agent profiles** — Avenor agent-profile mapping is unavailable.
- **Non-default model overrides** — model overrides on the installed Avenor are not verified.
- **Runtime attachments** — Derby uploads and artifact store are operational, but the installed Avenor binary does not expose an attachment or artifact parameter in its spawn protocol. The adapter rejects any launch with attachment paths. See `docs/evidence/avenor/2026-07-12-stage5-attachment-boundary.txt`.

These rejections use typed `LaunchError` codes such as `backend_unavailable`, `capability_stale`, `profile_unavailable`, and `model_unsupported`, so callers can distinguish verification gaps from other failures. Derby performs this check before accepting a runtime-enabled job and never silently substitutes another backend or setting.

A macOS opt-in smoke now verifies Derby's managed OpenCode health check, Avenor stable spawn over JSON-RPC, FIFO event translation, expected answer, `end_turn`, and clean shutdown; see `docs/evidence/avenor/2026-07-12-derby-stage3-runtime-smoke.txt`. Deterministic adapter tests also prove terminate/grace/kill/reap against a process that ignores `SIGTERM`; this does not replace the preserved real-runtime cancellation blocker below.

### Preserved blockers

The following items remain unverified and block full runtime acceptance:

- **Real cancellation** — control-socket `cancel` and owner gating exist, but a complete cancel-of-running-runtime trace was not captured on any host.
- **Service-manager restart** — Derby uses process groups for child termination, but `launchd`/systemd install, reboot, and restart lifecycle smokes are unverified.
- **Permission relay** — no safe `permission.request` → `answer-permission` round trip was captured.
- **Pi lifecycle** — Pi produces an answer and `avenor.agent_settled`, then times out or exits 1; model and profile overrides are failing or ambiguous.
- **Linux service lifecycle** — Bitey proves backend launch/resume for `opencode-http`, but crash/restart reconciliation and process-group cancellation remain unverified.
- **iOS evidence** — physical-device launch and iOS runtime integration are not claimed by the Stage 3 implementation.

## Reconnectable event transport (Stage 4)

`GET /api/v1/jobs/{jobId}/events` is an authenticated SSE endpoint. A new connection receives an authoritative `job.snapshot`; a client may send the last `stream_id:event_id` in `Last-Event-ID` to replay retained events. Malformed, stale, foreign, future, pre-snapshot, or rotated-stream cursors receive a reset snapshot instead. Keepalives preserve idle connections, terminal snapshots close streams, and each write has a refreshed deadline.

Subscribers and per-subscriber queues are bounded. Publication never waits for a client: queue overflow disconnects that subscriber, which must reconnect or poll `GET /api/v1/jobs/{jobId}`. Growing answer projections are checkpointed at most four times per second and flushed at terminal boundaries. Journal compaction rotates the stream ID so an obsolete cursor cannot collide with the new generation.

The reference transport oracle intentionally drops its first stream, reconnects with `Last-Event-ID`, and uses authoritative polling between attempts. The legacy SSE oracle reads the bearer credential only from `DERBY_OWNER_TOKEN`:

```sh
export DERBY_OWNER_TOKEN='<private owner token>'
go run ./bridge/cmd/derby-oracle \
  --base-url http://127.0.0.1:47821 \
  --job-id job_aaaaaaaaaaaaaaaa \
  --drop-after 1
```

`limits.events.max_journal_bytes` accepts 5 MiB through 256 MiB and defaults to 20 MiB. Authoritative snapshot payloads are capped at 4 MiB, so the 5 MiB journal floor leaves room for one complete envelope when compaction cannot retain a tail. See `docs/operations/stage4-sse.md` for cursor, backpressure, compaction, and recovery guidance.

## Confined source and read-only Git (Stage 7)

Authenticated project routes can list allowed source directories, read bounded UTF-8 text previews, perform bounded literal or RE2 searches, and inspect Git status, working/staged diffs, local branches, and local history. Source paths are opened through a descriptor-rooted `os.Root`; traversal, symlinks, special files, `.git`, credential files, and dependency/build directories are hidden or refused. Git uses only the fixed `/usr/bin/git` executable with argument arrays, bounded output/time, a per-project lock, and disabled pagers, hooks, fsmonitor, textconv, external diff, prompts, optional locks, and submodule recursion.

These inspection APIs remain read-only. See `docs/operations/stage7-source-git.md` for exact routes, limits, and failure behavior.

## Optimistic mutations and approvals (Stage 8)

Owner-direct `PATCH .../source/file` uses an original SHA-256, descriptor identity checks, mode-preserving atomic replacement, idempotency, and a Derby ledger audit. Sensitive source or Git requests use immutable approval records: request, approve or reject, then a separate nonce-gated execute call. Approve alone never mutates state. Expiry, owner-credential generation, activation epoch, HEAD, index, and content snapshots are revalidated before execution.

Git stage and unstage build a temporary index with filters and helpers disabled, verify the original index again, and atomically publish it. Local commits are hook-free and unsigned with a bounded stored UTF-8 message. Remote operations, branch mutation, merge, rebase, and arbitrary Git flags remain unavailable. See `docs/operations/stage8-mutations-approvals.md`.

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

The Xcode build defaults to an unsigned generic iOS device build. iOS tests require an installed compatible simulator runtime; the default destination is iOS 18.5 (Xcode 16.4) and remains unavailable on this development host. Physical-device launch, Linux service-manager lifecycle, Tailscale reachability, live cross-host restore drills, and the unresolved Pi lifecycle behavior are not claimed by the current implementation.
