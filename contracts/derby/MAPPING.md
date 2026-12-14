# Derby v1 → v2 mapping

Baseline: `contracts/openapi.yaml` at Derby `7b584c2`; native surface: poo v0.27.3. The v1 contracts remain build and rollback inputs through Stage 6. No v1 REST/SSE adapter is mounted on v2.

50 operations: 10 native poo, 22 Derby RPC mappings (approve and reject share `decide`), five HTTPS blob transfers, 13 retired. The addendum itself has 22 methods: batched `bindings` is new. The test identifiers below name carryover acceptance scenarios, not tests already running against a v2 server. For retirements, the named test must confirm the old operation is absent. Retained **P** rows also carry the filter, offset and page-limit checks; **I** rows carry the stored-success, conflict and no-repeat-effect checks. `V` means `contracts/openapi.yaml`; `api/`, `source/`, `git/` and `ledger/` are under `bridge/internal/`. Plan citations refer to the Derby rebuild plan.

| v1 `operationId` | v1 method/path | v2 owner | Carryover test and acceptance |
|---|---|---|---|
| `getHealth` | `GET /health` | retired as a v1 API operation | `TailnetReadinessOnly` — Retire the public v1 envelope, not readiness. Keep a minimal tailnet-only `/health`; verify unhealthy/draining cannot report ready. `V:33–60`; `api/server.go:149–154,311–332`; `api/catalog.go:478–491`; plan line 222. |
| `getSystem` | `GET /api/v1/system` | retired | `NoSystemAdapter` — `poo/initialize` advertises protocol/build; no v1 version, SSE interval or config/capability revisions. Deployment/epoch remain recovery controls, not a second discovery API. `V:62–97`; `api/catalog.go:508–522`. |
| `listRuntimeCapabilities` | `GET /api/v1/runtime-capabilities` | `poo/initialize` (models from `models/list`) | `EffectiveProfilesAndModels` — Handshake exposes actual usable persistence/profiles; picker reflects effective model availability. Retire backend matrix, job concurrency counters and its unavailable response shape. `V:99–141`; `api/catalog.go:525–535,1653–1690`; poo wire docs 30–52,162. |
| `listBackendInstances` | `GET /api/v1/backend-instances` | retired | `NoBackendInstanceList` — No Derby-supervised instance catalog or its filter/page contract. `V:143–180`; `api/catalog.go:538–555`. |
| `getBackendInstance` | `GET /api/v1/backend-instances/{backendInstanceId}` | retired | `NoBackendInstanceLookup` — No Derby instance IDs, detail lookup or session-reuse flags. `V:182–218`; `api/catalog.go:557–574`. |
| `listRunPresets` | `GET /api/v1/run-presets` | retired | `NoPresetList` — Preset catalog, filter and pages replaced by poo profiles and settings, not a preset adapter. `V:220–257`; `api/catalog.go:576–598`. |
| `getRunPreset` | `GET /api/v1/run-presets/{presetId}` | retired | `NoPresetLookup` — No preset-ID lookup; effective settings use the session form. `V:259–295`; `api/catalog.go:600–622`. |
| `listConversations` | `GET /api/v1/conversations` | `session/list` | `FilterTombstonesBeforeListLimit` — Tombstones filtered **before** limits; one binding batch per visible page. Retire offset tokens and v1 max 100 on this route; native `before` is last ID, default 50, cap 500. `V:297–334`; `api/catalog.go:624–646,1618–1650`; poo docs 72. |
| `createConversation` | `POST /api/v1/conversations` | `session/create` | `CreatePersistsBindingBeforeVisibility` — Create in isolated workspace or registered project, persist binding before visibility; reject bad selector, raw roots or unavailable profile. Retire the v1 nonblank ≤256-rune optional title and preset/model/reasoning validation. Use native name/profile/mode and settings. No native **I**; retire create-key replay, no automatic retry. `V:337–403`; `api/catalog.go:720–806,1923–1951`; poo docs 67,73; plan line 123. |
| `renameConversation` | `PATCH /api/v1/conversations/{conversationId}` | `session/rename` | `RenameOrClearPropagates` — Name/clear persists and updates other attached clients; missing session refused. Retire trimmed nonempty 1–256-byte title rule; native max 120 characters, no controls, empty clears. `V:405–454`; `api/catalog.go:649–682`; poo docs 73. |
| `deleteConversation` | `DELETE /api/v1/conversations/{conversationId}` | `derby/conversations.delete` | `DeleteHidesFromDerbyViews` — Delete hides the session from Derby's views only. It persists a tombstone so `session/list` pages and the binding batch omit the session, and it survives restart. The poo session record stays; derbyd neither closes it nor refuses native calls that name its ID. A repeat succeeds with no repeated effect. Explicitly replace v1 active-job `state_conflict` and already-deleted `not_found` (never-known still refused). `V:458–493`; `api/catalog.go:685–717`; plan line 136. |
| `getConversation` | `GET /api/v1/conversations/{conversationId}` | `session/get` | `GetAuthoritativeSession` — After attach/load, get authoritative name and state; missing session refused. Retire v1 selection/lock/unread/latest-job DTO and cold lookup by `conv_*`; binding is separate. `V:497–530`; `api/catalog.go:808–825,1747–1787`; poo docs 68,71,81. |
| `listConversationMessages` | `GET /api/v1/conversations/{conversationId}/messages` | `session/history` | `HistoryUsesOpeningBoundary` — Page history backward at the opening boundary, in-page oldest first, metadata only for attachments. Retire v1 message DTO/offsets and cap 100; native cap 500 and `before_seq`. `V:532–577`; `api/catalog.go:827–850`; poo docs 76; poo `wire/protocol/dto.go:662–680`. |
| `listConversationJobs` | `GET /api/v1/conversations/{conversationId}/jobs` | retired | `NoConversationJobList` — No paged Derby job rows per session. Render current run and durable transcript natively. `V:579–624`; `api/catalog.go:852–874`. |
| `createConversationJob` | `POST /api/v1/conversations/{conversationId}/jobs` | `run/prompt` (`run/message` for active input) | `PromptAdmitsWholeInput` — Admit or refuse whole input; no parallel start while busy, incompatible selections do not mutate, unavailable image models refuse. Replace **I** and job claims with native `submission_id` and poo's acceptance notification (#648, v0.27.3). Reconcile a lost reply through replay and then `session/submission`, never automatically resend. The live window retains 256 outcomes per opening; an explicit resend with the same input and ID deduplicates only while the outcome is retained. Retire the queued job, per-job overrides/locks, and prompt-or-upload DTO. Native input bounds (§4) replace the 1,048,576-rune/job JSON limits and ≤10 unique upload rule. `V:627–706`; `api/catalog.go:877–1000,1954–1990,2188–2207`; poo docs 156–188. |
| `createConversationFork` | `POST /api/v1/conversations/{conversationId}/forks` | `session/fork` (SQLite gated) | `ForkInheritsBindingWithoutBlindRetry` — Refuse mid-run cuts/pending asks, persist lineage and inherited binding, no source change on refusal. Retire selected/last ≤100-message excerpt, ≤64 KiB render/hash checks, preset overrides and **I** replay; no silent store switch or retry. `V:710–776`; `api/linked_conversations.go:67–160,340–418`; poo docs 69; plan lines 73,108,123. |
| `previewConversationPromotion` | `POST /api/v1/conversations/{conversationId}/promotions/preview` | retired | `NoPromotionPreview` — No promotion between workflows; retire objective (1–8192 runes), settled job checks and computed context/project snapshot preview. `V:778–844`; `api/linked_conversations.go:162–194,289–337,423–427`. |
| `createConversationPromotion` | `POST /api/v1/conversations/{conversationId}/promotions` | retired | `NoPromotionWrite` — Retire promotion creation, preview digest match and **I**; create or fork using native semantics, not a hidden promotion. `V:846–912`; `api/linked_conversations.go:196–287`. |
| `listJobs` | `GET /api/v1/jobs` | retired | `NoGlobalJobList` — No global Derby job catalog/state paging. Work views use session state and bound feed totals, not a parallel runtime. `V:914–955`; `api/catalog.go:1070–1096`. |
| `getJob` | `GET /api/v1/jobs/{jobId}` | retired | `NoJobDetailAdapter` — No durable job detail/resolved-run-config lookup by ID. Live inspection is native `run/inspect`; recorded outcomes belong to session history. `V:957–993`; `api/catalog.go:1099–1115,1789–1846`; poo docs 156–159. |
| `streamJobEvents` | `GET /api/v1/jobs/{jobId}/events` | `session/attach` (native `event`) | `ReattachRecoversWithoutRestart` — Reconnect mid-run without restarting it; dedupe replay, rebuild on reset, handle slow reader, preserve terminal outcome on history/live-state pull. Retire SSE `Last-Event-ID`, job journal/snapshot/keepalive and close-on-terminal semantics; use opening/`after_seq`, WS ping/pong and bounded hub event replay. `V:995–1042`; `api/job_events.go:17–138`; poo docs 81,84–150,269–301. |
| `cancelJob` | `POST /api/v1/jobs/{jobId}/cancel` | `run/cancel` | `CancelSettlesOnce` — Cancellation settles once; repeat on settled run harmless, unknown run `run_not_found`. Retire v1 **I** (handler also validates it), queued-job cancellation and REST 202 body. `V:1044–1106`; `api/catalog.go:1118–1237`; poo docs 159. |
| `retryJob` | `POST /api/v1/jobs/{jobId}/retry` | retired | `NoJobRetryAdapter` — No retry-of job, terminal-state check, re-claim or **I** replay; `session/resume_run` resumes a pending run only. A deliberate new prompt is not recovery of a lost acknowledgment. `V:1108–1161`; `api/catalog.go:1239–1415,2209–2235`; poo docs 70,156. |
| `listJobArtifacts` | `GET /api/v1/jobs/{jobId}/artifacts` | retired | `NoJobArtifactCatalog` — No job-ID catalog/page; retain authorized artifact bytes. Confirm producer and discovery before enabling artifact publication; test discovered IDs are scoped and still readable after restart (see decisions below). `V:1163–1208`; `api/artifacts.go:67–101,165–245`. |
| `reserveUpload` | `POST /api/v1/uploads` | HTTPS: same HTTP route | `ReserveReplaysOnce` — **I**; sanitize filename, validate size/MIME, reserve once with expiry; status, not replay body, is current. `V:1210–1275`; `api/uploads.go:98–240,659–675`. |
| `getUpload` | `GET /api/v1/uploads/{uploadId}` | HTTPS: same HTTP route | `UploadStatusExpiresBeforeSweep` — See durable status before retry, expire unswept reservations and preserve authoritative submission outcome. `V:1277–1318`; `api/uploads.go:332–369`. |
| `putUploadContent` | `PUT /api/v1/uploads/{uploadId}` | HTTPS: same HTTP route | `PutPublishesExactLengthOnce` — Exact-length streaming with/without length header, reject duplicate/wrong MIME/oversize, recover a dropped PUT or treat it as failed without serving partial bytes. `V:1320–1398`; `api/uploads.go:243–329,426–503,794–910`. |
| `getMedia` | `GET /api/v1/media/{mediaId}` | HTTPS: same HTTP route | `MediaRangesAndIntegrity` — Full/range/refusal, ETag and safe headers; bad state, expiry or tampering never serves bytes. `V:1400–1464`; `api/uploads.go:371–420,529–625`. |
| `getArtifact` | `GET /api/v1/artifacts/{artifactId}` | HTTPS: same HTTP route | `ArtifactReadsRequireVerifiedScope` — Same range and integrity tests, plus orphan/foreign owner and restart checks once the v2 scope is settled. `V:1466–1530`; `api/artifacts.go:104–162`; `bridge/internal/artifacts/store.go:352–370,522–555`. |
| `listProjects` | `GET /api/v1/projects` | `derby/projects.list` | `ListRegisteredProjects` — **P** over registered projects only; invalid catalog fails closed. `V:1532–1569`; `api/projects.go:65–82,282–284`; `bridge/internal/projects/types.go:61–87`. |
| `getProject` | `GET /api/v1/projects/{projectId}` | `derby/projects.get` | `VerifiedProjectDetail` — Authoritative detail, ledger focus and Git HEAD; missing/bad ID refused, corrupt state fails closed. `V:1571–1607`; `api/projects.go:84–115,270–284`. |
| `getProjectStatus` | `GET /api/v1/projects/{projectId}/status` | `derby/projects.status` | `VerifiedLedgerStatus` — Return the ledger status, not its summary; unsafe ledger refused. `V:1609–1645`; `api/projects.go:118–139,285–286`; `ledger/ledger.go:321–349`. |
| `listProjectLedgerEntries` | `GET /api/v1/projects/{projectId}/ledger` | `derby/projects.list_ledger` | `LedgerOrderAndBounds` — **P** over verified day refs, retain ledger ordering and bounds. `V:1647–1692`; `api/projects.go:142–173`; `ledger/ledger.go:479–489`. |
| `getProjectLedgerEntry` | `GET /api/v1/projects/{projectId}/ledger/{entryDate}` | `derby/projects.get_ledger` | `VerifiedLedgerDay` — Bad/missing calendar date returns `not_found`; return verified bounded day markdown and final update. `V:1694–1731`; `api/projects.go:176–205,288`; `ledger/ledger.go:26–32,458–476`. |
| `listProjectTasks` | `GET /api/v1/projects/{projectId}/tasks` | `derby/projects.list_tasks` | `FilterTasksBeforePage` — **P** after project filter, task ID order; preserve state/priority validation, no client writes. `V:1733–1778`; `api/projects.go:208–236`; `bridge/internal/projects/types.go:9–42,89–119`. |
| `listProjectAutomations` | `GET /api/v1/projects/{projectId}/automations` | `derby/projects.list_automations` | `DisplayOnlyAutomations` — **P** after project filter, automation ID order; `display_only` never starts work. `V:1780–1825`; `api/projects.go:239–267`; `bridge/internal/projects/types.go:44–59,121–148`. |
| `listProjectSourceEntries` | `GET /api/v1/projects/{projectId}/source/entries` | `derby/source.list` | `ListConfinedSource` — **P** over path-sorted safe files/directories; root default, traversal/credential path refused, symlinks omitted. `V:1827–1880`; `api/source_git.go:94–126,386–427`; `source/browser.go:109–187`. |
| `getProjectSourceFile` | `GET /api/v1/projects/{projectId}/source/file` | `derby/source.read` | `ReadBoundedTextWithDigest` — Read bounded UTF-8 with SHA; blank, binary, symlink, forbidden and oversized paths cannot leak content; no truncated success. `V:1882–1933`; `api/source_git.go:129–154,386–427`; `source/browser.go:199–244`. |
| `patchProjectSourceFile` | `PATCH /api/v1/projects/{projectId}/source/file` | `derby/source.patch` | `PatchChecksShaAndReconciles` — **I**; NUL in `new_text` returns `invalid_request` without a mutation (`api/stage8.go:136–137`); original SHA mismatch or raced replacement leaves file/draft unchanged; one write, one audit for matching replay. Inject failure after write/before ledger/outcome. `V:1936–2009`; `api/stage8.go:41–174`; `source/browser.go:247–332`. |
| `searchProjectSource` | `POST /api/v1/projects/{projectId}/source/search` | `derby/source.search` | `SearchBoundsAndRefusals` — Same literal/regex/glob semantics, capped matches/walk and timeout; invalid patterns typed; forbidden content never searched. `V:2011–2067`; `api/source_git.go:157–268,416–426`; `source/browser.go:345–420`. |
| `getProjectGitStatus` | `GET /api/v1/projects/{projectId}/git/status` | `derby/git.status` | `GitStatusSeparatesPaths` — Staged/unstaged/untracked remain distinct; Git failure not a clean status, hidden paths excluded. `V:2069–2112`; `api/source_git.go:271–295,401–435`; `git/runner.go:86–103,279–364`. |
| `getProjectGitDiff` | `GET /api/v1/projects/{projectId}/git/diff` | `derby/git.diff` | `GitDiffRefusesUnsafePath` — Scope required, optional allowed relative path, stable HEAD, bounded sanitized diff and truncation flag; no external diff/textconv. `V:2114–2174`; `api/source_git.go:298–327`; `git/runner.go:122–158`. |
| `listProjectGitBranches` | `GET /api/v1/projects/{projectId}/git/branches` | `derby/git.branches` | `BranchesWorkDetached` — Bounded local refs and detached `HEAD`; no page or remote fetch. `V:2176–2212`; `api/source_git.go:330–350,428–435`; `git/runner.go:161–186`. |
| `listProjectGitLog` | `GET /api/v1/projects/{projectId}/git/log` | `derby/git.log` | `GitLogPagesWithLookahead` — **P**; page+1 determines next token; sanitize subject and author, no unbounded log. `V:2214–2259`; `api/source_git.go:353–383`; `git/runner.go:189–208,387–407`. |
| `listApprovals` | `GET /api/v1/approvals` | `derby/approvals.list` | `ApprovalListOmitsAuthority` — **P** newest requested first, valid optional state filter applied first; list not authority to act. `V:2261–2302`; `api/stage8.go:228–255`. |
| `createApprovalRequest` | `POST /api/v1/approvals/requests` | `derby/approvals.request` | `ApprovalRequestPinsPayload` — **I**; variant, path, content and HEAD validation, immutable checked payload/expiry; request does not write. Retire client-provided job/generated-UI context; linked tool binds source server-side. `V:2304–2369,3985–4052`; `api/stage8.go:271–431,844–872`. |
| `getApproval` | `GET /api/v1/approvals/{approvalId}` | `derby/approvals.get` | `ApprovalGetChecksLiveTuple` — Return exact prepared review/outcome; a live ask lookup must match its source tuple, and a summary cannot authorize a governed write. `V:2371–2407`; `api/stage8.go:257–268,881–902`; plan line 144. |
| `approveApproval` | `POST /api/v1/approvals/{approvalId}/approve` | `derby/approvals.decide` (`approve`) | `ApproveWithoutExecution` — **I**; accept only the explicit owner decision with the exact review digest, for an owner-created or linked request; verify freshness, approve does not execute; second client retires its decision UI. `V:2409–2469`; `api/stage8.go:434–515,754–842,904–917`. |
| `rejectApproval` | `POST /api/v1/approvals/{approvalId}/reject` | `derby/approvals.decide` (`reject`) | `RejectWithoutExecution` — **I**; require the exact review digest; rejection never writes, cannot reverse a prior decision; stale and expired fail closed. `V:2471–2531`; `api/stage8.go:437–515,798–842,904–917`; `bridge/internal/approvals/types.go:63–104`. |
| `executeApproval` | `POST /api/v1/approvals/{approvalId}/execute` | `derby/approvals.execute` | `ExecuteOnceAndRecoverOutcome` — **I**; bad nonce, non-approved, stale and consumed never write. Inject lost reply/crash and ledger failure; read authoritative result by approval ID, never repeat an uncertain mutation. `V:2533–2607`; `api/stage8.go:517–751,798–842,982–1013`; plan lines 145–146. |

## UI-block fixtures

All paths below are relative to `contracts/fixtures/ui-blocks/`. There is no generated-UI action transport or v1 import. Any archived display is inert: no control, callback, approval or media fetch instruction. Rune uses native views and the negotiated poo session form.

| Fixture | v2 owner or retirement and carryover test |
|---|---|
| `valid/complete-tree.json` | `ArchivedActionsStayInert` — Retire block contract. Rune can show ordinary read-only history; old `action_request` never enables a control. Only a fresh authoritative owner request or linked live ask can open the exact review. Fixture lines 3–59; `contracts/ui-blocks.schema.json:380–404`. |
| `invalid/credential-path-action-request.json` | `HistoricalAndExplicitCredentialPathsRefused` — Retire generated action shape; retain forbidden path refusal in source/approval validation. No request from a historical block, and no mutation if the same forbidden path is submitted through the explicit owner workflow. Fixture lines 37–53; `source/browser.go:109–130`; `api/stage8.go:350–402`. |
| `invalid/depth-nine.json` | `NoGeneratedTreeOnWire` — Retire generated recursive tree and its depth/node/text/JSON budgets (8/100/8192 bytes/65536 bytes). No deep tree reaches a v2 renderer via Derby wire. Fixture lines 2–42; `contracts/ui-blocks.schema.json:5–18`. |
| `invalid/oversized-action-request.json` | `OversizedApprovalCannotExecute` — Retire block request. Carry the separate commit-message/body bounds to `derby/approvals.request`; neither historical oversized input nor a crafted over-limit request may execute. Fixture lines 37–51; `api/stage8.go:403–409`; `V:4040–4052`. |
| `invalid/url-media.json` | `HistoricalMediaUrlNeverFetched` — Retire generated media block; retain opaque ID and authenticated media read. Never use a history-provided URL as a media fetch instruction. Fixture lines 2–8; `contracts/ui-blocks.schema.json:406–459`; `api/uploads.go:371–403`. |

## Decisions from the contract draft

| Draft question | Frozen decision and reason |
|---|---|
| §1, §6 Q4: request budget and patch oversize | Apply the configured reserve JSON body budget (1 MiB default) to `source.search`, `source.patch`, `approvals.request` and `approvals.execute`. Measure the compact UTF-8 business params object, excluding the JSON-RPC frame and the ASCII-bounded trimmed `idempotency_key`. This is a runtime byte limit, not a JSON Schema character limit. Use `request_too_large` on all four for budget overflow; use `invalid_request` for other semantic validation and `content_too_large` for over-limit source/review content. Do not inherit v1 patch's overflow-to-400 conflation. |
| §2, §6 Q2: native create/fork replay and SQLite | No REST key on native create/fork. After an ambiguous result refresh `session/list`; never retry blindly or infer uniqueness from that refresh. Inherit bindings on fork, and keep SQLite fork disabled until native conformance verifies it. Do not switch stores to offer fork silently. |
| §3, §6 Q3: selector, admission and `bind_project` | Use the registered slug unchanged in `working_dir`, or the reserved `-` for an isolated workspace. Poo v0.27.2 rejects empty `working_dir` before factory dispatch; `-` cannot collide with a slug. Reject raw directories and `session_dir` overrides. Native admission alone writes bindings; no public `bind_project`. The host factory/lister owns admission and visibility for create/list. |
| Native focus and deleted sessions | `session/focus` is plain native poo. Focus is display-only (it moves neither the working directory nor the permission boundary), and every admitted client is the single owner, so derbyd adds no confinement. Deleting a session only hides it from Derby's views (see `deleteConversation`). derbyd adds no native admission hook, and a caller that names a deleted session's ID still reaches it. |
| §3: binding batch | At most 500 IDs, the native list maximum. Permit an empty batch, refuse empty IDs, omit unknown/invisible IDs and omit `project_id` on a visible unbound row. Batch one page at a time; never disclose roots or a second title. |
| §3: uncertain owner patch | Return `execution_uncertain` when source content may already have changed, not `service_unavailable` as if it were a pure read failure. V1 can write before auditing; reconcile by key and audit evidence, not by retrying the write. |
| §3: approval list, nonce and `tool` context | List/write results expose neither nonce nor review. Only detail for a still-executable approved record includes `execute_nonce`, and only with exact review. Context, when present, is `owner` or server-bound `tool`; the latter requires `session_id`, `run_id`, `ask_id`. Public request cannot supply context. For any governed operation, derbyd must resolve the native ask tuple to its exact prepared review before honoring an answer. Native `allow` only lets the linked tool record the request. It never approves or executes. Native `deny` rejects the request. There is no fallback allow. |
| §3: decide after execution | A new decision after consumption returns `approval_consumed`, not v1's incidental `state_conflict`; matching-key replay remains stored success. Contradictory decisions and wrong well-formed nonces remain `state_conflict`. |
| §3, §6 Q4: exact review, `diff`, `expected_index_sha256`, `review_digest` | `get` takes exactly one selector (ID or complete live tuple); a missing, mismatched or no-longer-live ask returns `not_found`. Pull the immutable arguments plus exact `diff`, captured `expected_index_sha256` for Git when present and lowercase SHA-256 `review_digest` of the stored prepared operation (which binds project/target, snapshots and review). The server computes the digest once at preparation and stores it on the immutable record. Both explicit approve and reject MUST echo the server-issued digest from `get`; derbyd compares against the stored value and never accepts a client-computed digest. Absent is `invalid_params`, mismatched or stale is `approval_stale`, and neither records a decision or grants authority. Bind the digest into the idempotent payload. Use the configured JSON budget for the compact UTF-8 `review` object. Refuse `content_too_large` if it cannot fit; never truncate, recompute or allow writes on a summary. |
| §3, §6 Q4: `execution`, `execution_state`, `error_code`, `execution_uncertain` | Absent before execution; `pending` covers persisted intent; `uncertain` fences additional writes; `succeeded` requires matching durable `execution` and audit; `failed` requires a recorded typed definitive refusal (`error_code`). Get by ID after loss; never replay to repair an unknown effect. The audit/ledger and policy hooks still need fault-injected proof before enabling writes. |
| §3, §6 Q4: all `changed` fanout questions | `derby/approvals.changed` carries only `approval_id`. Fan out after a durable creation, decision, execution/outcome change, expiry, invalidation or reconciliation to admitted initialized clients; none on no-op/replay. Pull after hints/loss/reconnect. Poo's dispatch `Notifier` is per connection; Stage 2 composition must supply host fanout and prove two-client, first-answer, lost-hint, persistence, expiry and restore behavior. |
| §4, §6 Q1: identity and asset paths | Use released poo `wire/websocket.Options.RequestAuthenticator` with the real request/peer, no bearer or in-band fallback. `WhoIs`, exact host and browser Origin rules apply at the shared private tsnet ingress. Assets are gated at that ingress but the Stage 5 layout remains outside this contract (serve WASM as `application/wasm`). |
| §4, §6 Q5: `/api/v1` paths, artifact producer/scope/discovery | Keep exactly the five transfer URLs. Retire `listJobArtifacts` and the `artifact_created` job event; hold publication and discovery until an authoritative session/run-scoped producer, owner, restorable reference and aggregate scope exist. The artifact route cannot serve bytes without verified ownership/reference, and never discovers from paths or terminal output. Keep the 50 MiB per-artifact bound. |
| §4, §6 Q5: range and browser disposition | A zero suffix is `416` with `Content-Range: bytes */<size>`, not an inverted empty `206`. Inline only safe raster images and plain text; download other media (including active documents), always with `nosniff`. Verify this policy in a browser before serving active types. |
| §2/§4, §6 Q2: upload claims and submission outcomes | Stage 2.6 binds a claim batch to `(session_id, submission_id)` and the complete native input before resolution. Consume on authoritative admission (`OnSubmissionAccepted`, or matching accepted replay/`session/submission` when reconciling); retain the original `run_id` for a prompt or `input_id` for a message. Release on definitive refusal; if the upload itself has expired, expire rather than make it claimable again. Keep a claim on `unknown` until later replay/lookup resolves it or the claim expires; do not retry automatically. Apply a late receipt by compare-and-swap against the original claim generation and `(session_id, submission_id)`: if expiry or re-claim has replaced that claim, the receipt must not consume or release the newer one. Refusing different content under a retained ID does not release the original submission's claim. A PUT, resolver success, JSON-RPC ID or transient response is not a receipt. `claimed_by_job_id` is retired with jobs. |

**`NativeAllowRecordsWithoutApproving`:** A client answers native `permission/ask` with `allow` without fetching the exact review. Poo’s `AskResult` has no digest field. The linked tool records a request in `requested` state, with no nonce and no execution. The owner pulls the review by approval ID and submits `derby/approvals.decide` with `approve` and the server-issued `review_digest`. Only then is the operation approved; approval alone still does not write. To write, the owner must obtain the nonce from approved detail and separately call `derby/approvals.execute`. A native `deny` rejects the request instead.

Classify requests in order: **decode → structural checks → typed domain checks**. Decode JSON and the RPC envelope first. Structural checks reject missing required fields, wrong types, explicit nulls, unknown fields and absolute wire bounds (for example the 500-ID batch ceiling). They do not reject semantic inputs v1 answers with typed errors. Domain checks preserve, for example, `not_found` for an impossible ledger date, `invalid_request` for a page size outside 1–100 or NUL in `source.patch` `new_text`, `invalid_pagination` for a bad offset, `invalid_idempotency_key` for a bad key and `path_not_allowed` for forbidden paths. Declared output constraints, including page size 1–100 and permissible paths, still apply.

The addendum uses poo's numeric envelopes: `-32000` for Derby domain refusals; `-32602` for `invalid_params`/`unknown_field`, `-32601` for `method_not_found`, `-32603` for `internal_error` and `-32002` for `not_initialized`. Authentication refuses before dispatch. Keep native attachment admission and replay under poo; do not synthesize a Derby attachment endpoint. Contract fixtures demonstrate shapes, not that a v2 service already implements these state transitions. In the valid corpus a typed error is a conforming response; some request fixtures omit the server state or configuration that causes the refusal. The negative corpus pairs a single malformed request with its valid typed refusal, or a valid request with one malformed reply. Exchange IDs name the expected refusal or `invalid_reply`. The malformed notification has no reply. The invalid replies are decoder tests, not expected server behavior.

## 2.4a corrections

- Source and Git confinement are lexical and race-tolerant: Derby serves one owner per instance, and the owner's agents already run as that owner.
- `git.status` succeeds with an unused local filter, as in v1 (`git/runner.go:86–101` at `697f5ef`); the published `path_not_allowed` reply remains decoder-only for compatibility.
- The `request_too_large` requests exceed the minimum test budget of 1,024 compact business-param bytes. The four fixtures exercise the budget before semantic validation, with the replay key excluded where applicable (`config/config.go:363`; v1 HTTP reads `api/source_git.go:164`, `api/stage8.go:48,278,524`).
- `source.read` hashes the exact UTF-8 bytes of `Original`, not a placeholder digest (`source/browser.go:199–244`). The `source.search` oversized-file refusal names the file explicitly; a directory walk skips oversized files. Its path refusal now names a forbidden path (`source/browser.go:345–420`).
- `projects.get_ledger` returns verified stored Markdown, including the canonical ledger fence and timestamp (`ledger/ledger.go:458–476,1047–1078`). The staged `git.diff` result includes Git's unified diff headers and end-of-line marker (`git/runner.go:122–158`).
- Removed the synthetic `protocol/internal_error` exchange from the server corpus: a failed project catalog read returns `service_unavailable` (`api/projects.go:65–82`, `api/catalog.go:1420–1427,2631–2633` at the cited baseline). The generic JSON-RPC error remains in the schema. `invalid_reply` exchanges remain decoder-only; the server runner skips them.
- Keep the published 100-item cap and 512-character token bound (`V:1532–1569`, shared pagination parameters). The v1 config's optional ceiling of 500 (`config/config.go:379`) is deliberately retired on Derby RPC only. The v1 search HTTP overflow code remains `invalid_request`; RPC uses `request_too_large` as frozen above.

## 2.5a corrections

- `source.patch` fixture bytes and audit ID follow the optimistic replacement and deterministic key-derived audit ID (`V:1936–2009`; `api/stage8.go:41–174` at `6f72824`). Both transports persist intent before replacement and distinguish a post-replacement audit failure (`execution_uncertain`) from a pre-effect storage outage. Matching-key recovery checks the result and repairs audit evidence without replacing the file again.

## Naming pass: one word per concept

| Concept | Word in the contract |
|---|---|
| Extension and capability key | `derby` |
| Derby's binding/tombstone area (not a second session catalog) | `conversations` |
| Native conversation identity | `session` |
| Registered checkout identity and catalog area | `project` (`projects` for area) |
| Session-to-project link | `binding` |
| Terminal removal of visibility | `delete` |
| Enumeration of a collection | `list` |
| Lookup of a single record | `get` |
| Operational projection or current transfer condition | `status` |
| Project work record and history | `ledger` |
| One ledger day | `entry` |
| Ledger day selector | `date` |
| Project work item | `task` |
| Display-only configured item | `automation` |
| Confined registered files | `source` |
| Text preview operation | `read` |
| Owner-direct optimistic change | `patch` |
| Prepared edit or edit effect | `edit` |
| Text matching operation | `search` |
| Search hit | `match` |
| Repository operations | `git` |
| Exact textual change representation | `diff` |
| Local ref view | `branch` |
| Commit history view | `log` |
| Git checked revision | `head` |
| Git prepared index | `index` |
| Governed write record | `approval` |
| Prepare a governed write | `request` |
| Select approval or rejection | `decide` |
| Recorded choice | `decision` |
| Perform the prepared write | `execute` |
| One-use execution proof | `nonce` |
| Live native permission prompt | `ask` |
| Native active operation identity | `run` |
| Origin of an approval | `source` (in `request_source`) |
| Linked source kind | `tool` |
| Exact immutable operator view | `review` |
| Checked mutation arguments and snapshots | `payload` |
| Durable write effect | `execution` |
| Lifecycle discriminator (approval, execution, upload) | `state` |
| In-flight execution intent | `pending` |
| Unproved execution effect | `uncertain` |
| Durable successful execution | `succeeded` |
| Definitively refused execution | `failed` |
| Small post-durability invalidation | `changed` |
| Bounded collection slice | `page` |
| Offset continuation | `token` |
| Durable retry identity | `idempotency` |
| Stored success without another effect | `replayed` |
| Content digest | `sha256` |
| Approval's prepared review identifier | `digest` (in `review_digest`) |
| Display-only registered root in every project view | `source_path_display` |
| Machine-readable refusal identifier | `code` |
| Generic subsystem failure | `service_unavailable` |
| Uncertain mutation refusal | `execution_uncertain` |
| Request body budget refusal | `request_too_large` |
| Content or review size refusal | `content_too_large` |
| Opaque identifier suffix | `id` |
| Negotiated addendum revision | `version` |
| Reserved or published inbound bytes | `upload` |
| Readable uploaded bytes | `media` |
| Trusted producer output | `artifact` |
| Future native input acceptance identity (not frozen) | `submission` |
| Future native input acceptance outcome (not frozen) | `outcome` |

`status` reads a view; `state` is a lifecycle value in one. `read` is used for file bytes/text, not catalog `get`. `patch` never means governed `execute`. `request_source` qualifies the existing role name; it is not a filesystem source. Retained nested fields, states and error codes use v1 spellings except the unified display path and the review digest; native session/run/ask identifiers use poo's. `execution_uncertain` is the only new Derby data code. There is no second word for a nonce, binding, tombstone operation or replay key.

## Principle checks

- **One word per concept / whole shape:** reused v1 and native names; kept explicit output ownership and one flat JSON-RPC result.
- **Compose what exists / subtract before you add / one path per concern:** extend poo's capability and dispatch; no binding writer RPC, blob bearer fallback or REST/SSE adapter.
- **Data lives with its readers / one owner per piece of state / granularity matches use:** native owns sessions; admission owns bindings; review/outcome go in detail, with one hint and a page-sized batch.
- **Boundaries hold / consistent error boundaries:** the host owns ingress and effect reconciliation; typed RPC refusals and HTTP transfer errors stay in their respective envelopes.
- **Test behavior, not implementation:** negative shapes, pairing, replay and page boundaries are wire evidence; v2 acceptance scenarios additionally require injected failure and observable effects.
