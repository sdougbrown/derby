# Derby v2 iOS shakedown — 2026-12-16

MacBook (Spacy, Apple Silicon), Xcode 16.2, iOS 18.3 simulator, Derby `main` base `2031168` plus the iOS Stage 6 changes, poo v0.30.1, Rune `e1d68b5`. The Rust targets `aarch64-apple-ios` and `aarch64-apple-ios-sim`, and `wasm32-unknown-unknown`, were installed with rustup.

## What is in the app

- `client/crates/derby-ios` is a `staticlib` exporting `derby_create_view`, which builds Derby's Rune app and returns `rune::ios::view_app`. `scripts/build-ios-xcframework.sh` produces device and Apple Silicon simulator slices in `ios/RuneView/RuneView.xcframework`, with `RuneView.h` and `DerbyView.h` in the binary module map.
- `ios/DerbyRune` is the new SwiftUI app target. It uses `RuneHostView` and `RuneViewHandle` for pause/resume/wake, safe area and keyboard handling, with no bearer enrollment. On iOS the Rust client starts on the server chooser and keeps saved remote places; the local-service actions are hidden.
- `AttachmentCapture.swift` bridges the system camera (`UIImagePickerController`) and document scanner (`VNDocumentCameraViewController`) to Rune's attachment dialog through two request-ID callbacks (`derby_ios_attachment_source_available` / `derby_ios_present_attachment_source` from Rust to Swift, and `derby_ios_attachment_source_finish` from Swift to Rust). Swift writes one app-owned JPEG (0600, private directory, 25 MiB cap), passes only the request ID, path, filename, MIME type and byte count, and Rust stages it off the UI thread and releases the source file. Rune's own `PHPickerViewController` and `UIDocumentPickerViewController` pickers are offered alongside, and the session menu on iOS has **Share transcript** using `UIActivityViewController`.
- `BackgroundUploads.swift` hosts a background `URLSession` for `PUT /api/v1/uploads/<id>` over `wss`/tailnet HTTPS, deduplicates an upload ID while in flight, forwards one bounded JSON response (64 KiB) to the Rust transfer worker, and releases the OS background-session completion handler after the delegate queue drains. Unix and test-loopback endpoints keep the foreground path. The Rust client still reconciles status before retrying a PUT and keeps its staged file/draft journal.

## Verification run

```sh
scripts/build-ios-xcframework.sh
scripts/xcode-build.sh
scripts/xcode-test.sh
(cd client && cargo fmt --all -- --check &&
  cargo clippy --workspace --all-targets --locked -- -D warnings &&
  cargo clippy --locked -p derby-link -p derby-ui -p derby-ios --target aarch64-apple-ios-sim -- -D warnings &&
  cargo check --workspace --target wasm32-unknown-unknown --locked &&
  cargo test --workspace --locked --lib --tests --exclude derby-hosts)
```

- `scripts/build-ios-xcframework.sh`: built the device and simulator XCFrameworks. `scripts/xcode-build.sh` built `DerbyRune` for `generic/platform=iOS` unsigned. Build settings link only the active architecture, so simulator builds use the Apple Silicon slice (an Intel simulator host needs an x86_64 slice).
- `scripts/xcode-test.sh`: unit `DerbyRuneTests` and three `DerbyRuneUITests` passed in one run. Simulator environment had `DERBY_ENDPOINT=unix:<local derbyd socket>` and `DERBY_HOST_ID=local-dev` set through `xcrun simctl spawn booted launchctl setenv`.

## Simulator evidence

- **Launch and live connection:** clean install showed the server chooser ("Derby", "Add a server") with safe-area padding and no local-computer action. With the local Unix endpoint it showed the sessions UI, **Connected**, and the session composer.
- **Attachment dialog:** the **Add attachment** action opened the iOS dialog with **Photo library**, **Files**, **Camera** and **Scan document**. Camera and scanner are present but have no hardware on the simulator.
- **File picker and cancel:** tapping **Files** presented `UIDocumentPickerViewController` (`Recents`, `Cancel`, `Search`); cancelling returned to the same session and kept the composer.
- **Photo picker and upload:** after adding a test image to the simulator Photos library, tapping **Photo library** presented `PHPickerViewController`; selecting the first photo and tapping **Add** returned to the composer, showed the attachment chip, and reached **Ready** (reserve + PUT + status against the local `derbyd`; the picked file went through `FileHandle` staging and the journal).
- **Share sheet:** **Session actions → Share transcript** presented the system share sheet (AirDrop/Copy activity list) in the embedded Rune view.

## Not verified / blocked

1. **No signed physical device is attached** (`xcrun devicectl list devices`: none). Device build is unsigned only; signing, install, launch on hardware, VoiceOver, soft keyboard, camera capture, scanner, share targets, and real device screen checks are not run.
2. **Background upload/relaunch:** the background `URLSession` code and completion-handler path compile and link, but no live tailnet HTTPS background transfer, app suspension/kill, relaunch completion, or status-before-retry after relaunch was exercised here. The local test path used the Unix foreground upload.
3. **Camera and scanner:** the Swift capture/scanner delegates and the ABI are built, but the simulator has no camera or scanner and no hardware run succeeded them.
4. **Local service note:** the owner's installed local `derbyd` is older than current `main`; its log showed old poo settings errors (`unknown field "command"`). The simulator connected to its local socket and created sessions/uploads with the current test fixture, but no service update was performed on the owner's installation.
5. **Host Rust checks:** `cargo test` in `derby-hosts` still has a pre-existing macOS test expectation for `/tmp` versus canonical `/private/tmp`; doctests also fail with the Homebrew `rustdoc`/rustup toolchain mismatch on this machine. The affected workspace crates' lib/integration tests (including goldens) passed with `--exclude derby-hosts --lib --tests`.

No cutover or hardware evidence claim follows from this note.
