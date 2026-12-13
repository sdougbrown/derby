# Derbyd Stage 0: local socket spike

**Local steps 1–4 passed.** A durable session and its active run survived the loss of every wire connection. A new client reattached to the same opening, replayed missed events, and saw the run settle normally. The spike code stays on the unmerged [`spike/derbyd-stage0`](https://github.com/sdougbrown/derby/tree/spike/derbyd-stage0) branch; the commands and paths below refer to that branch.

**Step 5 (network): not run: blocked on poo #594.** This run does not establish a network or authentication contract.

## Inputs

- Derby base `1285aed`; host/regression `a98ab76`; Rust driver/harness `2b8ccc7`.
- poo `v0.26.1` (`ea920f7462c7c24a557794f81613ca4e1f629c3c`), required by the standalone Go module. The three `git show v0.26.1:<path> | sha256sum` results match the v0.26.0 handoff.
- Linux amd64; `go version go1.26.8-X:nodwarf5 linux/amd64`; `rustc 1.99.0 (b940084d7 2026-09-28)`; `cargo 1.99.0 (5f94df478 2026-08-27)`.

| poo path | SHA-256 |
| --- | --- |
| `docs/public/schema/poo-protocol-v1.schema.json` | `470f241785a6461d51c4fe510910cbf94394238dfb9b03a1dddc8ba2698daf55` |
| `docs/public/schema/fixtures/conformance.ndjson` | `0520cd2cb47c3a11e90817361c61514741a3037eaa40d784a49a37d09a352c15` |
| `client/base/intents.umpire.json` | `6b3562aed8f75f09e9f9f0f2388a6794007ce0bb0ef5b322b899ec1b820a21c0` |

## Commands and artifacts

From the worktree, using the prepopulated dependency caches:

```sh
mkdir -p .cache/stage0/tmp
export GOPROXY=off GOSUMDB=off GOWORK=off CARGO_NET_OFFLINE=true TMPDIR="$PWD/.cache/stage0/tmp"
(cd spike/derbyd-spike && go vet ./... && go test -race ./...)
(cd spike/derby-spike-cli && cargo build --locked && cargo clippy --locked -- -D warnings)
spike/run.sh > .cache/stage0/run.log 2>&1
```

All three gates exited `0`. `go test -race -count=20 ./...` in the host module also exited `0`. `TestReconnectWhileNoWireClientsRemain` uses a temporary Unix socket and the same factory and wire handler as the host.

The harness builds with these commands (`repo` is the absolute worktree path):

```sh
cache="$repo/.cache/stage0"
host="$cache/derbyd-spike"
cli="$repo/spike/derby-spike-cli/target/debug/derby-spike-cli"
(cd "$repo/spike/derbyd-spike" && go build -o "$host" .)
(cd "$repo/spike/derby-spike-cli" && cargo build --locked)
hub_root=$(mktemp -d "$repo/.cache/s0.XXXXXX")
run_phase hub "$hub_root"
run_phase restart "$hub_root"
run_phase no-hub "$(mktemp -d "$repo/.cache/s0.XXXXXX")" --no-hub
run_phase expired "$(mktemp -d "$repo/.cache/s0.XXXXXX")" --replay-messages 2
run_phase overflow "$(mktemp -d "$repo/.cache/s0.XXXXXX")" --replay-messages 128 --queue-messages 16
```

Each phase runs the following host and client commands. The host signals readiness through a named pipe. The harness records `$!` in `$cache/$phase.pid`, sends `kill -TERM "$pid"` to that child, then runs `wait "$pid"`.

```sh
HOME="$root" XDG_DATA_HOME="$root" XDG_CONFIG_HOME="$root" XDG_CACHE_HOME="$root" \
    "$host" --root "$root" --lifetime 60s "$@" >"$fifo" 2>"$cache/$phase.host.log" &
timeout 50s "$cli" "$root" "$phase" "$cache/$phase.wire.ndjson"
```

Artifacts in `.cache/stage0/`: `run.log`, `{hub,restart,no-hub,expired,overflow}.wire.ndjson`, plus host logs and process ID (PID) files for each phase. The evidence run reaped PIDs `845680`, `847697`, `848086`, `850185`, and `851010`; each exited `0`.

SQLite, fixture, model controls, and settings were confined to fresh `.cache/s0.*` roots. The restart reused only the hub phase's root. No installed Derby service or state was used.

## Results

The event count includes every received `event` notification, including copies read by different clients. The trace count includes all JSON-RPC frames in both directions. The evidence run recorded 114 event frames out of 302 trace frames.

| Check | Result | Events / trace frames | Observation |
| --- | --- | ---: | --- |
| S1 basic | Pass | 20 / 45 | Created a durable SQLite session in the fixture. Queued and delivered `steer` under the same input ID. Allowed `permission/ask` by request ID; the tool ran once. Normal settlement at seq 16, later cancel at seq 20. |
| S2 reconnect | Pass | 13 / 32 | Opening 2 and applied cursor 1. After the writer sent end of file (EOF) and drained the old stream, the released read tool completed with no wire client. Reattach buffered 6 events before the reply; live state still named the same run. After final release, seq 2–12 arrived in order exactly once on the reattached stream and matched `run/inspect`. Reason `end_turn`. |
| S3 two clients | Pass | 28 / 59 | B attached during A's pending ask and received it. A allowed it. B received `permission/resolved` with the same `session_id` and `ask_id`, decision `allow`, and `answered_by: "wire"`. B's late deny got no response and did not change the outcome: one applied decision, one tool result per client, and one appended marker total. |
| S4a close vs drop | Pass | 14 / 43 | Stream drop kept opening 4 attachable. Explicit close made attach return `-32000` / `session_not_found`; immediate `session/load` reopened the SQLite session as opening 5 without waiting for lease expiry. |
| S4b restart | Pass | 0 / 19 | After a graceful host restart, attach returned `session_not_found` before load. Load recovered the same ID with `history_before_seq: 14`. Five pages returned nine records below it, including both prompt/reply pairs. Live state reported opening 1, rev 1, with no active run. Openings are local to a process. |
| S5 private EOF | Pass | 4 / 18 | With the nil hub, EOF drained `run.settled` (`cancelled`, source `cancel:close`). Attach was not advertised and the method returned `-32601` / `method_not_found`. The next connection loaded the same durable session without a pending run. |
| Reset: expired cursor | Refusal reproduced; structured recovery **failed** | 7 / 25 | Two events retained. `after_seq: 0` was older than the retained window. |
| Reset: replay overflow | Refusal reproduced; structured recovery **failed** | 28 / 61 | The host retained all 28 events (limit: 128). The batch exceeded the receiver's 16-message queue. |

## Reset boundary

Both probes returned a JSON-RPC error reply, not a reset event. Neither sent any replay or attached the receiving connection: `session/detach` returned `not_attached`. `session/live_state` still worked by hub session ID on the unattached connection. Attachment is a subscription, not authorization.

In both replies `id` was `2`, `jsonrpc` was `"2.0"`, `error.code` was `-32000`, and `error.data` contained only `code: "attach_reset"` and `detail`. `error.message` and `error.data.detail` held the same string:

```text
the session "01M9PWFDWEV6VVF8DB0WHQXQTM" holds events from sequence 6 up; the events below them are no longer retained — page session/history for the records and pull session/live_state for the present
the replay through sequence 28 does not fit; page session/history and pull session/live_state
```

The refusal category is machine-readable. The retained floor, replay tail, and choice of recovery boundary are not. The harness passed its detection checks but did not parse these strings or attempt recovery. Stage 1 needs a structured cursor contract before claiming reset recovery.

## Related upstream issues and gaps

- **poo #627 (ask IDs shared across sessions):** not reproduced or ruled out. S3 covered one ask on one session shared by two clients; no client received concurrent asks for different sessions.
- **poo #629 (lost replies after large metadata events):** no lost replies in the tested flows. Large metadata events were not generated; a replay batch overflowing a queue is a different path.
- **poo #631 (extension sequence overflow):** not tested; the host linked no extension.
- Restart was graceful with a settled durable session, not crash recovery or an interrupted-run resume. There was no external contender for a lease; the close check used immediate load of a new opening. The Unix socket proves local lifecycle and wire behavior, not secure WebSockets (WSS), auth, or latency. The release fixture was hash-checked, not replayed as a decoder conformance gate.

## Deviations

No settled design change. `FakeEndpoint` has delays but no gate the client can release. A loopback handler gates two scripted responses on private Unix sockets. The client sends all wire requests through `<root>/spike.sock`.

The first release generates events with no wire client attached. The second gate holds the same run open until after reattachment. The `.gitignore` under `spike/` cannot cover `.cache/` at the worktree root; that directory remains untracked.
