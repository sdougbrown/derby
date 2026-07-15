# Stage 10 iOS conversation state and Chat UI

Stage 10 adds the native conversation store and SwiftUI Chat surface on top of the Stage 9 transport. It does not change the Derby v1 wire contracts.

## State and transport boundary

- The app starts with a visible bridge enrollment screen when no valid endpoint and Keychain token are present. Endpoint text is stored as non-secret user configuration; the bearer token is held only during enrollment and written to Keychain by `DerbyTokenEnrollment`.

- `DerbyChatStore` is a `@MainActor` observable cache. Conversations retain authoritative history, jobs, transcript items, active-job state, unread counts, and notification de-duplication per conversation.
- New conversations use a local provisional row. The row is replaced only after the idempotent create response; failures remove it and restore the prior selection.
- Reloads, selected conversations, and per-conversation history requests carry generation tokens. Superseded responses cannot overwrite newer authoritative state or the currently selected transcript.
- Active jobs use `DerbyJobReconciler`, which performs snapshot-first SSE reconciliation, reconnects through Stage 9 backoff, and converges to the authoritative job snapshot. The store forwards `NWPathMonitor` transitions and foreground returns to every active reconciler; iOS suspension is not treated as a timely wakeup guarantee.

The store accepts a `DerbyEndpoint` and Keychain token store for production wiring. The parameterless initializer is an unavailable-transport shell for previews and unconfigured launches; an app integration should construct the endpoint-backed initializer after enrollment.

## Chat behavior

- Preset, backend, profile, model, and reasoning controls are capability-driven. Incompatible options are disabled rather than silently substituted.
- Locked backend, profile, preset, and project settings are presented as immutable. Model and reasoning changes remain draft-only when the bridge says a live switch is unsafe; send is blocked until the user forks with settings.
- Fork requests use authoritative message IDs and a locally recomputed bounded context hash. Pi chat/explore conversations expose preview and confirmation for promotion to an execute preset.
- Answer and reasoning-summary deltas update one transcript item in place. Tool start/update/end events render bounded summaries; empty answer starts do not create visible assistant bubbles. Hidden or raw reasoning fields remain rejected.
- Typed API calls require valid idempotency keys where the frozen contract requires them, enforce exact success statuses, stream responses into bounded buffers, retain strict known-field semantics, and ignore safe additive response fields. History pagination is bounded to ten 100-item pages per reload.
- Home/Chat badges, deep links, loading/error/empty states, VoiceOver labels, Dynamic Type-compatible layouts, and best-effort foreground completion notification delivery are included. Notification text is generic and only an observed active-to-terminal transition queues a notification; historical terminal jobs do not.
- Stage 11 adds attachment selection, upload, and authenticated media/artifact retrieval on top of this store. Work, approvals, and generated UI remain later stages.

## Verification

The fixture suite in `ios/DerbyCoreTests/ConversationStateTests.swift` covers provisional success/rollback, capability selectors, locked-setting fork requirements, Go-compatible fork hashing, promotion context, stale and overlapping selection guards, linked-conversation de-duplication, stream-to-poll convergence, foreground notification deferral, historical-notification suppression, long messages, empty assistant placeholders, additive response compatibility, strict enums, exact POST statuses, bounded POST responses, and literal-loopback request bodies and headers.

Use `scripts/xcode-build.sh` and `scripts/xcode-test.sh` when the configured iOS 18.2 platform and simulator are installed. On this host, warning-clean SDK typechecking and an untracked temporary macOS Swift package exercised the source and fixture tests, including a Thread Sanitizer run. That fallback is not simulator, VoiceOver, notification-timeliness, background-execution, performance, or physical-device evidence. No such completion claim is made.
