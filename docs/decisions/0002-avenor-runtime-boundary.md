# ADR 0002: Derby Avenor runtime boundary

- Status: Accepted for the Stage 0 macOS/Linux runtime boundary and data-ownership defaults below; full Stage 0 acceptance remains blocked by the explicit unverified and failing items below.
- Date: 2026-07-12
- Historical source context: the upstream Stage 0 plan used alternate terminology. This ADR applies Derby/derby names only.

## Context

Derby is a control-plane client of the installed Avenor runtime. Stage 0 required a live inventory of the installed CLI, the control-socket protocol, and the smallest safe real macOS smokes possible using structured NDJSON and control surfaces. Terminal scraping was forbidden.

This chunk collected live evidence from the installed macOS host and from the real Linux arm64 host Bitey over Tailscale SSH. Nothing in this ADR infers unprobed behavior from draft Mustang documents or from local source branches that do not match the installed binary revision.

Evidence files:

- [E1](../evidence/avenor/2026-07-12-cli-and-build.txt)
- [E2](../evidence/avenor/2026-07-12-control-and-backend-probes.txt)
- [E3](../evidence/avenor/2026-07-12-opencode-acp-initial.ndjson)
- [E4](../evidence/avenor/2026-07-12-opencode-acp-resume.ndjson)
- [E5](../evidence/avenor/2026-07-12-pi-default.ndjson)
- [E6](../evidence/avenor/2026-07-12-pi-resume.ndjson)
- [E7](../evidence/avenor/2026-07-12-opencode-http-smokes.txt)
- [E8](../evidence/avenor/2026-07-12-linux-runtime-smokes.txt)
- [E9](../evidence/baseline/2026-07-12-linux-host-b.txt)

## Verified installed Avenor facts collected on 2026-07-12

| Area | Verified fact | Evidence |
|---|---|---|
| Binary identity | Installed binary is `avenor v0.19.4`, built from `github.com/sdougbrown/avenor v0.19.4`. | E1 |
| Build revision | Installed binary build info reports `vcs.revision=1779c6a53d886aad4278b1637da48610edf0afad`, `vcs.time=2026-07-02T21:15:44Z`, `vcs.modified=false`. | E1 |
| Host build target | Installed binary build info reports `GOOS=darwin`, `GOARCH=arm64`. | E1 |
| Top-level CLI surface | Installed CLI exposes `--backend`, `--control-socket`, `--dir`, `--label`, `--model`, `--on-event`, `--resume`, `--run-id`, `--server-url`, `--timeout`, and related flags. | E1 |
| Stable supervisor surface | Installed `avenor stable` exposes `--control-socket`, `--http-debug`, `--idle-timeout`, `--max-runtimes`, `--permission-claim-timeout`, and `--shutdown-timeout`. | E1 |
| Control surface verbs | Installed `avenor control` requires one of `status`, `list`, `tail`, `spawn`, `cancel`, `prompt`, `interrupt-and-prompt`, `answer-permission`, or `shutdown`. | E1 |
| Control protocol framing | Live control-socket requests and responses are JSON-RPC 2.0 objects over a UNIX socket. | E2 |
| Stable run identity | Avenor emits a per-run `run_id`; resuming an `opencode-acp` session reused the same `session_id` but emitted a different `run_id`. | E3, E4 |
| Stable shutdown artifact | A graceful `shutdown` wrote a `.dead` tombstone containing `STOPPED reason=shutdown pid=... at=...`. | E2 |
| Owner gating | While one mutating control client stayed connected, a second client received `rpc error [-32010]: permission_denied` on `cancel`. | E2 |
| `opencode-acp` launch | A live `opencode-acp` run emitted structured NDJSON and completed with `stop_reason="end_turn"`. | E3 |
| `opencode-acp` resume | A live `opencode-acp` `--resume <session-id>` run reused the same `session_id` and completed with `stop_reason="end_turn"`. | E4 |
| Pi launch | A live Pi-backed run emitted structured NDJSON and produced an answer. | E5 |
| Pi resume | A live Pi-backed `--resume <session-id>` run reused the same `session_id` and produced another answer. | E6 |
| Pi post-answer failure mode | Both live Pi runs emitted `avenor.agent_settled` and then a second terminal `session.end` with `stop_reason="timeout"` under the configured timeout. | E2, E5, E6 |
| Pi model discovery | `PI_OFFLINE=1 pi --list-models` returned a non-empty model table. | E1 |
| Pi package presence | `PI_OFFLINE=1 pi list` showed `@dougbots/pi-agents` installed. | E1 |
| OpenCode model discovery | `opencode models` returned a non-empty model list. | E1 |
| `opencode-http` backend recognition | `avenor --backend opencode-http` is recognized by the installed binary and requires `--server-url`. | E2 |
| OpenCode project-directory rule | The installed `opencode-http` path rejects session-level `--dir` and instructs the caller to start `opencode serve` in the target directory instead. | E2 |
| `opencode-http` macOS lifecycle | A loopback-only project-bound OpenCode server passed health, initial run, structured completion, resume with the same session ID, termination, reap, and cleanup. | E7 |
| Linux runtime host | Bitey is Ubuntu 24.04.4 arm64 with Avenor 0.19.4, Pi 0.80.2, and OpenCode 1.17.15. | E9 |
| Linux `opencode-acp` lifecycle | A live run emitted structured events and completed with `end_turn`. | E8 |
| Linux `opencode-http` lifecycle | A project-bound loopback server passed health, initial run, structured completion, resume with the same session ID, termination, reap, and cleanup. | E7 |
| Linux Pi failure mode | Pi produced a structured answer and `agent.status phase=done`, but Avenor exited 1 with `STOP_REASON=exit_1`; a second diagnostic run reproduced it without a structured extension error. | E8 |

## Decision

### 1. Derby talks only to Avenor structured/control surfaces

Derby will consume only:

- Avenor `--on-event` NDJSON event streams; and/or
- Avenor control-socket JSON-RPC 2.0 over a Derby-owned UNIX socket path.

Derby will not parse terminal transcripts, pseudo-terminal screens, ANSI output, or human-oriented CLI text to infer runtime state. Human-oriented CLI output may be used only for installation/help inventory, not for live job state.

### 2. Data ownership boundary

If Avenor owns a capability, Derby stores only its projection.

**Avenor owns:**

- backend-native session identifiers;
- backend child runtime lifecycle below the Avenor parent process;
- backend-native streaming payload shapes and hidden/internal reasoning fields;
- backend-native permission request semantics once relayed into Avenor;
- provider/model-specific result metadata.

**Derby owns:**

- conversations, jobs, immutable resolved run configuration, approvals, and ledger records;
- Derby event journals and bounded projections derived from Avenor events;
- process-ownership records for Derby-launched Avenor parents (run nonce, PID/PGID, executable identity, socket path, handshake evidence);
- Derby-managed `opencode serve --pure` instance catalog, project-root binding, port allocation, health checks, and restart policy.

### 3. Child ownership is frozen at the adapter boundary

- Derby owns the top-level Avenor parent process it launches.
- Avenor stable owns the backend child runtimes that it spawns and supervises.
- Derby, not Avenor, owns bridge-managed `opencode serve --pure` instances.
- Derby must never signal or attach to backend children by PID alone; it must act through verified Avenor control-socket ownership or mark the Derby job recovered/interrupted.

### 4. Derby stores no hidden reasoning

The live Pi smokes exposed provider-internal reasoning payloads, including encrypted reasoning metadata, on the Avenor event stream. Derby must not persist those fields. Derby may store only bounded projections explicitly allowed by the plan: answer text, tool lifecycle, typed approvals, artifacts, and runtime-supplied non-hidden summaries when present.

## macOS and Linux compatibility matrix

`Verified` means live-probed on the named host in this chunk. `Unverified` means not live-probed and therefore still blocks Stage 0 acceptance where noted.

| Surface | macOS live result | Linux result |
|---|---|---|
| Structured NDJSON events | `opencode-acp`: **Verified** fresh/resume. Pi: **Verified with failure** — fresh/resume answered, then timed out after settle. `opencode-http`: **Verified** fresh/resume against a project-bound loopback server. | `opencode-acp`: **Verified**. `opencode-http`: **Verified** fresh/resume. Pi: **Verified with failure** — answered, then Avenor exited 1. |
| Stable run identity | `opencode-acp`, Pi, and `opencode-http` resume reused `session_id`; new Avenor runs used distinct `run_id`s. Pi terminal failure remained. | `opencode-http` resume reused the same session ID with distinct runs. `opencode-acp` resume and Pi resume remain unprobed on Linux. |
| Launch | All three backends launched. Pi has a terminal timeout failure; the other two completed successfully. | All three backends launched. Pi has a terminal exit failure; the other two completed successfully. |
| Attach / replay / resume | One-shot `--resume` is verified for all three backends. Control-socket attach/replay semantics beyond `status/list/tail` remain unproved. | `opencode-http --resume` is verified. `opencode-acp` and Pi resume plus control-socket attach/replay remain unproved. |
| Cancellation | Control-socket `cancel` verb and owner gating are **Verified**. Successful live cancellation of an active backend runtime was **not** captured in this chunk. | **Unverified — blocks Stage 0 acceptance.** |
| Permission request / response | Control verb `answer-permission` is exposed, but no live `permission.request` → `answer-permission` round trip was captured. **Unverified — blocks Stage 0 acceptance.** | **Unverified — blocks Stage 0 acceptance.** |
| Process ownership | First mutating control connection became the effective owner and a second client got `permission_denied`; Derby can rely on control-socket ownership, not PID-only heuristics. Backend child ownership below the Avenor parent is frozen by decision, but crash/restart reconciliation is still **Unverified**. | **Unverified — blocks Stage 0 acceptance.** |
| Concurrency | Stable advertises `--max-runtimes`; a live over-limit multi-runtime smoke was not completed. **Unverified — blocks Stage 0 acceptance.** | **Unverified — blocks Stage 0 acceptance.** |
| Restart behavior | Graceful shutdown tombstone is **Verified**. Crash recovery, service-manager restart, and post-restart runtime reconciliation are **Unverified — blocks Stage 0 acceptance.** | **Unverified — blocks Stage 0 acceptance.** |
| Pi model discovery and override | Discovery: **Verified** via `PI_OFFLINE=1 pi --list-models`. Runtime override: **Failed/ambiguous** — requested `openai-codex/gpt-5.4-mini`, emitted result metadata still reported `gpt-5.4`. **Blocks Stage 0 acceptance.** | **Unverified — blocks Stage 0 acceptance.** |
| Pi agent profile discovery and override | Package presence is **Verified** (`@dougbots/pi-agents` installed). Runtime agent override is **failing** — `--agent reviewer` emitted an extension error for a missing prompt file under a non-canonical home path. Usable Pi profile discovery/override remains **Unverified — blocks Stage 0 acceptance.** | **Unverified — blocks Stage 0 acceptance.** |
| OpenCode project-directory binding | **Verified**: session-level `--dir` is rejected; initial/resumed jobs succeeded only through a server started in the temporary project root. | **Verified** with the same server-working-directory model on Bitey. |

## Recovery behavior

### macOS policy frozen for Derby

For Derby-owned Avenor parent processes on macOS:

1. Derby may reconnect only when persisted ownership evidence matches a live Avenor control surface: executable identity, run nonce, control-socket path, and handshake-compatible runtime/session identity.
2. If that evidence is missing or mismatched, Derby must mark the Derby job `recovered` with a stable interruption reason and require an explicit retry/fork. Derby must never silently replay prompts.
3. For Pi and `opencode-acp`, if the Avenor parent is gone, Derby treats the backend process tree as lost even if a stale PID still exists.
4. For `opencode-http`, Derby may restart or reuse its own managed OpenCode server instance only after re-verifying health and the expected project-root binding; the Avenor session itself is still Avenor-owned.

### Linux policy

Derby uses the same ownership-first recovery rule on Linux. Bitey proves backend launch/resume for `opencode-http`, but crash/restart reconciliation and process-group cancellation remain unverified; Linux service release stays blocked on those lifecycle smokes.

## Service semantics

### Verified host facts

- The first Derby host is macOS with `launchd` as the service manager.
- A graceful Avenor stable shutdown wrote a tombstone file with `reason=shutdown`.
- No Derby launchd plist or Linux systemd unit was installed or exercised in this chunk.

### Frozen service defaults

These choices are frozen for implementation. Live install/reboot/restart acceptance remains separate evidence and may block release without reopening the architecture.

| Area | Frozen default | Evidence status |
|---|---|---|
| macOS domain/type | Per-user `LaunchAgent` in `gui/$UID`, not a `LaunchDaemon`. | Unit rendering fixture exists; real install/login/reboot smoke remains unverified. |
| macOS login/reboot behavior | Derby starts after user login and remains unavailable after reboot until that login occurs. | Accepted single-owner behavior; real reboot smoke remains unverified. |
| Linux unit kind | `systemd --user` unit, not a system unit. | systemd 255 verified on Bitey; real Derby unit install remains unverified. |
| Linux lingering | Require lingering so the user unit survives logout and starts without interactive login. | Bitey reports `Linger=no`; enabling and exercising it remains blocked and this probe did not alter the host. |
| Linux `KillMode` | `KillMode=mixed`. | Rendering fixture exists; live stop/escalation smoke remains unverified. |
| Linux stop timeout | `TimeoutStopSec=20s`. | Rendering fixture exists; live timeout/escalation smoke remains unverified. |
| Update/restart sequence | Stop Derby cleanly; wait for child drain or timeout; replace binary/config; `daemon-reload`/bootstrap as needed; start Derby; re-verify loopback bind, control socket, and managed OpenCode instances before admitting work. | Frozen; live update/restart smoke remains unverified. |
| Child ownership across service managers | Service manager owns Derby only; Derby owns Avenor parent plus managed `opencode serve` siblings; Avenor stable owns backend children. | Frozen adapter default. |

## Explicit blockers

The following items still block full Stage 0 acceptance.

1. **Pi terminal lifecycle**: macOS fresh/resumed runs answer and then time out after `avenor.agent_settled`; Linux runs answer and then exit 1 without a structured terminal reason.
2. **Pi model override ambiguity/failure**: a requested `openai-codex/gpt-5.4-mini` override did not appear in macOS emitted result metadata.
3. **Pi agent profile override failure**: `--agent reviewer` emitted an extension error for a missing prompt file; usable Pi profile override is not proven.
4. **Live permission relay**: no safe `permission.request`/`answer-permission` round trip was captured on either host.
5. **Active-runtime cancellation proof**: control-socket `cancel` exists and owner gating is proven, but a complete cancel-of-running-runtime trace was not captured on either host.
6. **Concurrency and restart proof**: `--max-runtimes` and shutdown tombstones are proven, but over-limit concurrency and crash/restart reconciliation smokes remain incomplete.
7. **Linux resume breadth**: `opencode-http` resume is verified, while Linux `opencode-acp` and Pi resume remain unprobed.
8. **Service-manager lifecycle**: service choices are frozen and rendering fixtures pass, but real launchd/systemd install/login/logout/reboot/update/stop smokes remain unverified; Bitey currently has lingering disabled.

## Consequences

- Stage 1 and later Derby code must treat Avenor NDJSON and control-socket JSON-RPC as the only supported runtime interfaces.
- Derby must store projections, not hidden reasoning or backend-private transcript internals.
- Derby-owned process recovery must rely on verified control-socket ownership evidence, never PID-only attachment.
- `opencode-http` is directory-bound to the OpenCode server instance, not to per-session `--dir` flags.
- Linux release remains blocked on the explicit lifecycle rows, not on basic host, filesystem, or `opencode-http` evidence.
- Pi integration is not Stage 0-acceptable yet without addressing the timeout-after-settle failure and clarifying model/profile override behavior.
