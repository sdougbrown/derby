# Derby v2 browser acceptance — 2026-12-15

Linux, Derby base `a67eca2`, poo v0.28.0, Rune `e1d68b5`. These tests use a scripted chat endpoint, a temporary poo store and disposable Derby state. The tests do not call a real model.

## Reproduce

Follow the [browser test instructions](../../README.md#browser-test) for `TestWebBrowser`. Only the designated test host can run [the live tailnet test](../../README.md#live-tests) (`TestLiveTailnetWeb`). This run used Node 24.21.0, `playwright-core` 1.65.2 and Chromium 1255.

Playwright uses headless `channel: 'chromium'`, `isMobile`, `hasTouch`, 390×844, `--use-gl=angle --use-angle=swiftshader --enable-unsafe-swiftshader` and `/?renderer=webgl`. This explicitly tests WebGL2, not hardware WebGPU. The packaged WebGPU and WebGL wasm sizes were 23,704,460 and 25,870,528 bytes. Only the throwaway test-TLS listener uses `ignoreHTTPSErrors`.

## Browser checks

- **Render and accessibility:** `TestWebBrowser` uses the real `serveHTTP` mux, test-only TLS and simulated `WhoIs`. Every packaged file matches the build output. Chromium loads the WebGL module with `application/wasm`, title `Derby`, a nonblank canvas and no normal-path console errors. Rune’s accessibility mirror exposes the drawer controls (Open sessions, Appearance and New session), session list items, Transcript region and Composer group. It also exposes the Message textbox, Add attachment, Send, attachment group, Ready status and Remove button. Touch targets come from those roles, not hardcoded coordinates. The seeded history shows one You label, the question and the answer. This checks semantics, not spoken output.
- **Reconnect:** two independent browser contexts share a newly created session. Close the primary socket while a write ask blocks the run. Verify Reconnecting → Connected, a new initialize, cursor-based attach and one open socket. Send the preserved draft explicitly, hide inbound frames including the acknowledgement, wait for the other client to observe the new ask, then disconnect again. The new connection recovers the missed ask; each scripted reply appears once, only one prompt carries the draft and the next session can send. No fabricated server frames or production controls.
- **Permission retirement:** the second browser denies the first `permission/ask`; the first allows the next. The ask IDs match across clients. Both views replace the controls with a single inert record and the wire shows just one answer per client. See attribution limitation below.
- **One upload per gesture:** one reservation and PUT for a picker choice; cancellation and invalid batches preserve the draft. Verify reference-only submission, retained receipt, original media bytes and retry of a lost reservation. Check status before retrying a PUT. Synthetic paste and drop each produce one upload even with duplicate file representations. Deliberate network failures are isolated from the normal-path console check. Rune can read up to 32 MiB locally for a clipboard preview. This does not trigger a second upload or change Derby’s 5 MiB message cap.
- **Refusals:** test-TLS peer change before upgrade gives one attempted socket, no initialization and `Refused · Cannot verify WebSocket upgrade…` because the browser hides the status. Separate HTTP probes include a cookie, foreign HTTPS or null Origin, and a full upgrade offer. Check HTTP 403 with no CORS grant for `/`, wasm, `/health`, `/ws`, upload POST/PUT and media GET.

## Results and cleanup

`TestWebBrowser` passed in 27.82 s. `TestLiveTailnetWeb` passed in 92.20 s. The live test built `derbyd` from `bridge/cmd/derbyd` with `ts_omit_peerapiserver,derby_web,derby_e2e`. It ran one node at a time with `--e2e-live-tailnet --e2e-logout-on-close`, a fresh home, temporary settings and state. Only `derbyd` received the test key **path**.

- **Owner login:** trusted HTTPS, same-origin WSS, render/accessibility, list/create/prompt, two reconnects, both permission decisions and picker → Ready → sent → retained → byte-for-byte media all passed. Foreign and null Origin offers returned 403 with `wrong_origin`. Synthetic gestures, deliberate transfer faults and seeded history were tested on fixture TLS only.
- **Different login:** The node returned 403 on every probe, including the WebSocket upgrade, and logged `wrong_login`. Chromium loaded only the refusal page, with no app canvas or socket.
- SIGTERM and logout succeeded on both nodes. The status API and a separate `tailscale status --json` check found neither name. Captures: `.cache/derby-web-{fixture,refused,live,forbidden}.png`. Logs: `.cache/browser.log`, `.cache/live.log`.

All serial Linux checks passed: fmt, Clippy, all-target and wasm checks, workspace tests including pinned SwiftShader goldens, and gofmt/vet/test/race. Regeneration, drift, matrix, intent refresh and schema checks passed too. Ten full `poo_ws` runs passed, the last five with eight CPU load processes. Both browser tests explicitly skipped without opt-ins.

## Known gaps and owner checks

1. **Permission attribution — addressed.** Retired cards now say “Allowed”, “Denied” or “Expired” on both clients. A click can lose the race, and poo records the asker rather than the winning connection. The browser smoke checks exact labels and removal of the controls.
2. **Live user text — addressed.** Each client reads the selected session’s history after prompt acceptance, run start or input delivery. Rune renders the recorded user text in the transcript and accessibility mirror, including after reattachment. The smoke checks both clients during a live permission wait. There is no local echo: text waits for history. The client tries six times and reads up to four pages of 64 records each. If the record is still missing, live answers remain visible and the next input or reattachment retries. Loading history still uses the full opening boundary.
3. **Not run here:** physical phone, screen reader navigation and focus, soft keyboard, native picker/camera and clipboard memory checks. Hardware WebGPU, automatic renderer selection, Wi-Fi/cellular handoff, background/resume and extended soak also remain untested. Check actual owner devices and the second login under deployed tailnet ACLs. No macOS runner, installed-service change, data migration or cutover. Owner sign-off is still required.
