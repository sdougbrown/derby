# Stage 9 iOS transport, enrollment, and reconciliation

Stage 9 keeps the native client aligned with the frozen Derby v1 OpenAPI and event contracts. It adds no enrollment route and does not change bridge wire behavior.

## Endpoint and token boundary

- `DerbyEndpoint` accepts HTTPS production endpoints only. HTTP is accepted only for literal `127.0.0.1` or `::1` fixture endpoints when a test explicitly enables it; redirects are never followed.
- `KeychainDerbyTokenStore` stores the owner bearer token as a device-only Keychain generic-password item. The in-memory implementation is internal test support only.
- `DerbyTokenEnrollment` validates the endpoint and token, performs the unauthenticated `/health` check, and only then writes the token to Keychain.
- Every `/api/v1` and SSE request reads the current token and sends `Authorization: Bearer ...`; `/health` remains unauthenticated. Short, malformed, missing, or rotated tokens fail before transmission or are picked up on the next request.
- Production requests use an ephemeral, no-cache `URLSession` by default. API responses must remain on the original URL, carry the expected content type and a bounded printable `X-Request-ID`, and match the frozen envelope.
- `DerbyTransportError` exposes typed status/code/request-ID data with generic descriptions. Server detail values are recursively redacted before they enter an error.

## Transport and SSE

`DerbyAPIClient` uses bounded `URLSession` byte reads. `SSEParser` handles comments, CRLF, `id: stream_id:event_id`, multiline `data:` fields, blank-line and EOF dispatch, malformed cursors, bounded lines, and events up to the frozen 4 MiB snapshot limit. It retains only the current line and event, so a long-lived stream does not accumulate its prior bytes.

Event envelopes and per-type payloads are checked against the frozen identifiers, enums, field sets, limits, and private-reasoning prohibition. Invalid fixtures, oversized frames, wrong content types, mismatched request IDs, redirects, and non-snapshot stream resets fail closed.

## Reconciliation

`DerbyJobReconciler` obtains an authoritative job snapshot before every SSE connection. Duplicate cursors are ignored. A stream-ID change is accepted only through an authoritative snapshot; a non-snapshot change clears the cursor and returns to snapshot polling. Stream loss uses bounded exponential backoff, and a successful non-snapshot event resets the failure sequence.

Reachability loss cancels active work. Reachability recovery and foreground return start a fresh snapshot-then-SSE cycle; foreground also clears the old cursor. Terminal snapshots stop further polling and reconnects.

## Fixture verification

`TransportFixtureTests.swift` runs a literal-loopback `Network.framework` HTTP fixture server and internal test token stores. It covers endpoint confinement, redirect refusal, Keychain enrollment and update, unauthenticated health, authenticated API/SSE requests, token rotation, typed and redacted errors, frozen valid/invalid event fixtures, content-type and size failures, long-stream bounded state, comments/multiline/EOF parsing, duplicate suppression, stale-stream polling fallback, bounded backoff, reachability, foreground reset, terminal convergence, and cancellation.

The configured iOS 18.2 runtime is unavailable on this host, so simulator lifecycle, physical-device, Tailscale, background execution, and Instruments evidence are not claimed. The transport source and fixture suite can still be compiled and exercised against a temporary macOS Swift package without changing the checked-in native Xcode project; the native project itself parses successfully. `scripts/xcode-build.sh` and `scripts/xcode-test.sh` remain blocked until the iOS 18.2 platform and requested simulator are installed.
