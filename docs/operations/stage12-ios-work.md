# Stage 12 iOS Work, approvals, and generated UI

Stage 12 adds the native Work surface on top of the frozen Stage 6–8 project, source/Git, and approval APIs. It does not add mutation endpoints or change the OpenAPI and UI-block contracts.

## Work surface

- `WorkView` provides project selection plus project status, ledger entries, tasks, bounded source browsing/search, and Git status/diff/branches/log views.
- Each request uses only a validated project ID and project-relative source path. The status response may contain the registered absolute source path, but the client neither renders that value nor uses it to construct a source request.
- Source files are read as bounded UTF-8 previews with SHA-256 identity. Truncated previews are read-only. The editor enforces the 1 MiB text limit, rejects NUL text, and sends the original SHA-256 for optimistic conflict protection.
- A stale-content response leaves the editor active, dirty, and unchanged. A successful edit publishes the returned path/SHA/size identity without a racy follow-up read, then refreshes or clears the Git projection so stale status is never presented as current.

The source editor uses the owner-direct `PATCH /api/v1/projects/{projectId}/source/file` route. It does not create an approval request; Git mutations remain approval-gated.

## Approval flow

Approval records are listed with operation, project, state, timestamps, expected hashes, and a review summary. The controls are deliberately separate:

1. Review shows the exact locally retained request when the request was created in this client; approve, reject, and execute stay disabled until that exact review is expanded. Approvals without locally retained exact details remain non-actionable.
2. Approve or reject changes only the approval state.
3. Execute first refreshes the authoritative approval and sends its current execute nonce only when the state is approved.

Approval mutations are serialized, operation-specific execution results are checked before projection, and failures attempt an authoritative refresh while preserving the original typed error. Active generated requests are deduplicated, retained exact reviews are bounded, no mutation is retried by creating a new request implicitly, and approve never executes.

## Generated UI

Assistant `ui_block.created` payloads are parsed into a typed, bounded tree before rendering. The client enforces the frozen schema version, exact node keys, depth 8, 100 nodes, 8 KiB text-bearing fields, and 64 KiB serialized JSON limits. Media nodes are projected through the existing authenticated bounded media path; arbitrary URLs, executable fields, credentials, and hidden reasoning are not accepted.

Action nodes are inert previews. Their job/message context must bind to the enclosing event or authoritative message. A newly observed action node can create a typed `DerbyApprovalRequestInput` only after the owner presses its request button. Authoritative historical items stay read-only even when the same SSE event is replayed and never expose that gesture.

## Verification status

Checked-in Swift tests cover frozen Stage 12 response decoding; exact Work routes, methods, bodies, statuses, and token rotation; source browse/search and edit identities; truncated/stale edit safety; approval/execute separation and refresh failures; generated-UI schema limits and context binding; active-request deduplication; and historical SSE replay inertness.

The following local evidence was collected on this host:

- macOS Swift package tests: 88 tests passed, including the Stage 12 tests, using an untracked temporary package and copied frozen fixtures.
- Xcode target builds: the macOS `DerbyCore` target and iPhoneOS `DerbyApp` target (including its `DerbyCore` dependency) passed with code signing disabled and without compiler warnings.
- macOS source/fixture compilation is also covered by the temporary package build and tests. No simulator or physical-device evidence is claimed: this host exposes the iOS 18.2 SDK but no eligible simulator destination/runtime.

Local derived products are kept under `/tmp`; generated `ios/build` output is not tracked.
