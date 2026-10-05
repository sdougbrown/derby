# ADR 0003: Direct tool-less chat backend

- Status: Accepted
- Date: 2026-07-13

## Context

Every Derby conversation turn — including chat-only turns in a chat or explore preset — is a persisted job dispatched to a full Avenor runtime: fresh supervisor process, backend child, session establishment, and teardown per turn. Chat and explore presets differ from execute only in capabilities (no tools, no approvals); the per-turn machinery cost is identical. Quick conversational exchanges pay the full runtime spawn tax, and the "Pi chat" tier had no lighter transport underneath it.

Avenor's control surface is the only verified model-access path in Derby; no bridge-owned provider credential surface exists.

## Decision

Derby gains a third backend kind, `direct`:

1. **No process.** A `direct` turn is answered by a single model call made in-process by the bridge. No Avenor supervisor, no backend child, no process group, no control socket. The `AgentRuntime` implementation is `bridge/internal/runtime/direct.go`; `RoutedRuntime` selects per request by the already-resolved backend kind, so one deployment mixes Avenor and direct backends.
2. **No process ownership.** Direct turns never persist `ProcessOwnership`. An interrupted `working` direct turn requires explicit retry, exactly like an Avenor turn; only still-`queued` turns are resubmitted by restart recovery. Warm-session retention does not apply — direct turns are stateless single calls.
3. **Capability floor.** `direct` declares `session_resume=false`, `supports_agent_profiles=false`, `safe_in_session_model_switch=false`, `safe_in_session_reasoning_switch=false`, `permission_relay=false`, and supports only the `chat` and `explore` workflows — never `execute`. Attachment staging uses Derby's frozen upload pipeline (slots, exact-length uploads, claimability); the bridge inlines staged image attachments as data URLs at the bridge-provider boundary, so no relay contract is required. The capability-driven client UI disables everything the backend cannot do; no preset, approval, or attachment relay flow can reach a direct backend in an unsupported way. Reasoning-level selection is refused at runtime validation and not advertised by capability or preset views.
4. **Credential boundary.** Model access crosses a `ChatClient` interface owned by the bridge runtime. Implementations — never the runtime — hold provider authentication. Provider credentials come from the `derbyd` process environment (the `DERBY_OWNER_TOKEN` precedent: environment, never config files, never command-line arguments) and are read only by the `ChatClient` implementation. The shipped implementation is `OpenAIChatClient`, an OpenAI-compatible chat-completions client configured from `DERBY_DIRECT_BASE_URL`, `DERBY_DIRECT_API_KEY`, and optional `DERBY_DIRECT_MODEL` (the answer model for `runtime-default` selections). When the direct environment is absent, the backend is registered but every direct turn fails closed with `backend_unavailable`.
5. **Same wire shape.** Direct turns produce the same frozen journal and SSE event projections as Avenor turns (`session.start`, answer deltas, terminal state). Clients observe no protocol difference, only latency.

### Contract changes

- `BackendKind` enum in the frozen OpenAPI contract grows to `[pi, opencode-http, direct]`.
- The canonical `backends.valid.json` fixture gains a `direct` backend entry; `capability_revision` bumps 12 → 13 with the dependent compatibility fixtures updated (`stale_capabilities_are_rejected` remains the single intentional revision-mismatch case).
- iOS `DerbyCore` accepts the new kind in its strict backend enum and wire-validation set; all other behavior remains capability-driven data.

## Amendment (2026-10-05): attachments enabled for direct

The original decision declared `attachments=false` for direct because the Avenor attachment relay is blocked pending a versioned upstream contract. That concern does not apply to direct: the bridge makes the model call in-process, so staged attachments never cross a runtime boundary. Direct now accepts image attachments — the existing upload pipeline provides size limits and claimability, `DirectRuntime` reads the staged files, sniffs the image type (JPEG/PNG/GIF/WebP), and inlines them as data URLs in the chat-completion request. Non-image attachments fail the launch with a typed error rather than being silently dropped. `capability_revision` bumps with the change (13 → 14).

## Alternatives considered

- **Warm-session reuse only.** Retained Avenor sessions remove most of the per-turn cost but still pay process supervision, and every turn remains a governed runtime with tool capability. Direct is the cheaper floor for tool-less chat; both compose.
- **pi-durable sidecar (TypeScript) as the chat tier.** Deferred: it brings durable multi-turn context and compaction, but also a second runtime and a new trust surface. Revisit if warm cross-turn memory inside the bridge becomes a requirement.

## Consequences

- A direct conversation has no memory between turns beyond what Derby journals and includes in the next prompt; context accumulation across direct turns is explicit future work.
- Model quality and availability now depend on the bridge's own provider path, not the installed Avenor configuration; backend capability refresh semantics must treat `direct` availability independently of the Avenor binary identity.
- Retry, cancellation, and recovery semantics for direct jobs are scheduler-level (no process evidence), which must be preserved in any future job-executor refactor.
