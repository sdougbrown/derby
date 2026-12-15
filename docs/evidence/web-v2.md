# Derby v2 browser acceptance — grace, 2026-12-15

Linux, Derby base `a67eca2`, poo v0.28.0, Rune `e1d68b5`. These tests use a scripted chat endpoint, a temporary poo store and disposable Derby state. No real model or Avenor session is involved.

## Reproduce

From the worktree root with the wasm target installed, Node 24.21.0, `playwright-core` 1.65.2 and its cached Chromium 1255:

```sh
export GOTOOLCHAIN=auto
cargo install --root "$PWD/.cache" wasm-bindgen-cli --version 0.2.130 --locked --offline
export PATH="$PWD/.cache/bin:$PATH"
scripts/build-derbyd.sh .cache/derbyd
export NODE_PATH=/tmp/bunx-1000-playwright@latest/node_modules
DERBY_BROWSER=1 go test -count=1 -v -tags derby_web,ts_omit_peerapiserver ./bridge/cmd/derbyd -run '^TestWebBrowser$'
DERBY_LIVE_TAILNET_WEB=1 go test -count=1 -v -timeout 10m -tags derby_web,ts_omit_peerapiserver ./bridge/cmd/derbyd -run '^TestLiveTailnetWeb$'
```

The `NODE_PATH` above was already present on grace; see [README](../../README.md#use-derby-in-a-browser) for installation. Playwright uses headless `channel: 'chromium'`, `isMobile`, `hasTouch`, 390×844, `--use-gl=angle --use-angle=swiftshader --enable-unsafe-swiftshader` and `/?renderer=webgl`. This explicitly tests WebGL2, not hardware WebGPU. The packaged WebGPU and WebGL wasm sizes were 23,704,460 and 25,870,528 bytes. Only the throwaway test-TLS listener uses `ignoreHTTPSErrors`.

## Browser checks

- **Render and accessibility:** `TestWebBrowser` uses the real `serveHTTP` mux, test-only TLS and simulated `WhoIs`. Every packaged file matches the build output. Chromium loads the WebGL module with `application/wasm`, title `Derby`, a nonblank canvas and no normal-path console errors. Rune exposes a click-through accessibility mirror: Open sessions, Appearance and New session in the drawer, session list items, Transcript region, Composer group, Message textbox, Add attachment, Send, attachment group, Ready status and Remove button. Touch targets come from those roles, not hardcoded coordinates. The seeded history shows one You label, the question and the answer. This checks semantics, not spoken output.
- **Reconnect:** two independent browser contexts share a newly created session. Close the primary socket while a write ask blocks the run. Verify Reconnecting → Connected, a new initialize, cursor-based attach and one open socket. Send the preserved draft explicitly, hide inbound frames including the acknowledgement, wait for the other client to observe the new ask, then disconnect again. The new connection recovers the missed ask; each scripted reply appears once, only one prompt carries the draft and the next session can send. No fabricated server frames or production controls.
- **Permission retirement:** the second browser denies the first `permission/ask`; the first allows the next. The ask IDs match across clients. Both views replace the controls with a single inert record and the wire shows just one answer per client. See attribution limitation below.
- **One upload per gesture:** one reservation and PUT for a picker choice; cancellation and invalid batches preserve the draft. Verify reference-only submission, retained receipt, original media bytes, retry of a lost reservation, status reconciliation instead of blind PUT retry, and one upload each for synthetic paste/drop carrying duplicate file representations. Deliberate network failures are isolated from the normal-path console check. Rune can read image bytes for a clipboard preview (32 MiB Rune limit, independent of Derby's 5 MiB message cap); this is local work, not a second upload.
- **Refusals:** test-TLS peer change before upgrade gives one attempted socket, no initialization and `Refused · Cannot verify WebSocket upgrade…` because the browser hides the status. Separate HTTP probes include a cookie, foreign HTTPS or null Origin, and a full upgrade offer. Check HTTP 403 with no CORS grant for `/`, wasm, `/health`, `/ws`, upload POST/PUT and media GET.

## Results and cleanup

`TestWebBrowser` passed in 27.82 s. `TestLiveTailnetWeb` passed in 92.20 s on grace. It built `go build -tags ts_omit_peerapiserver,derby_web,derby_e2e -o <temp>/derbyd .` from `bridge/cmd/derbyd`, then ran one node at a time with `--e2e-live-tailnet --e2e-logout-on-close`, a fresh home, temporary settings and state, and the test key **path** passed only to derbyd.

- `derby-test-nydgxgqbxn.example.ts.net` (`owner@example.invalid`): trusted HTTPS, same-origin WSS, render/accessibility, list/create/prompt, two reconnects, both permission decisions and picker → Ready → sent → retained → byte-for-byte media all passed. Foreign and null Origin offers returned 403 with `wrong_origin`. Synthetic gestures, deliberate transfer faults and seeded history were tested on fixture TLS only.
- `derby-test-j6xz2jxrh6.example.ts.net` (`other-owner@example.invalid`): grace's identity received 403 on all probes including upgrade, logged `wrong_login`. Chromium loaded only the refusal page, with no app canvas or socket.
- SIGTERM and logout succeeded on both nodes. The status API and a separate `tailscale status --json` check found neither name. Captures: `.cache/derby-web-{fixture,refused,live,forbidden}.png`. Logs: `.cache/browser.log`, `.cache/live.log`.

All serial Linux gates exited 0: fmt, Clippy, all-target and wasm checks, workspace tests including pinned SwiftShader goldens, gofmt/vet/test/race, regeneration and drift checks, matrix, intent refresh, schema validation and ten full `poo_ws` runs (last five with eight CPU load processes). Both browser tests explicitly skipped without opt-ins.

## Known gaps and owner checks

1. **Permission attribution.** `client/crates/derby-ui/src/live/transcript.rs:148,194–196,221–227` projects even local answers as “on another client”. poo's `safety/perm/chain.go:190,207` records the asker, not a unique winning client. Its `wire/ask.go:150–157` describes the losing connections' `permission/resolved` notification. `client/crates/derby-state/src/lib.rs:944–950,974–976` removes the ask on local response, without retaining winner provenance. Do not infer a winner from a click: use neutral Allowed/Denied or retain authoritative resolution through races.
2. **Live user text.** The live projection (`client/crates/derby-ui/src/live/transcript.rs:128,154–159`) lacks the prompt text shown from durable history. This affects the transcript itself, not just Rune's mirror. `RunStarted` has a hash, not text; `InputDelivered` also lacks text (`client/crates/derby-wire/src/generated/poo.rs:5701,1998–2016`). Reconcile authoritative history for all clients rather than echoing an optimistic local send.
3. **Not run here:** physical owner phone, screen reader navigation and focus, soft keyboard, native picker/camera and clipboard memory behavior, real WebGPU and automatic renderer selection, Wi-Fi/cellular handoff, background/resume and extended soak. Check actual owner devices and the second login under deployed tailnet ACLs. No macOS runner, installed-service change, data migration or cutover. Owner sign-off is still required.
