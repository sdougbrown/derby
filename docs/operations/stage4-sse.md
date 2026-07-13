# Stage 4 SSE operations

Derby exposes a reconnectable, owner-authenticated event stream at:

```text
GET /api/v1/jobs/{jobId}/events
```

Send the same canonical bearer token used by the other `/api/v1` endpoints:

```text
Authorization: Bearer <DERBY_OWNER_TOKEN>
Accept: text/event-stream
```

The token is never accepted as a command-line flag. `derbyd serve` and the reference oracle read it from `DERBY_OWNER_TOKEN` so it does not appear in process listings.

## Connection and resume behavior

Every SSE record has an ID in `stream_id:event_id` form and a data field containing one frozen Derby event envelope. Without a usable cursor, Derby starts from the newest retained authoritative `job.snapshot` and sends its retained tail. To resume, copy the last fully processed SSE ID into the next request:

```text
Last-Event-ID: <stream_id>:<event_id>
```

A cursor is resumable only when that exact event remains in the current journal stream and has a retained snapshot at or before it. Derby sends an authoritative reset sequence instead of trusting a malformed, foreign, stale, future, pre-snapshot, or old-generation cursor. Clients should therefore treat snapshots as replacement state and subsequent events as projections, not assume that event numbers remain continuous across connections.

Derby emits comment keepalives on idle streams. The interval defaults to 15 seconds and is configured by `limits.http.sse_keepalive_seconds` or `DERBY_SSE_KEEPALIVE_SECONDS`. SSE does not use a total response deadline, but every header, event, and keepalive write refreshes a finite deadline equal to the larger of the configured HTTP write timeout and twice the keepalive interval.

A terminal `job.snapshot` (`completed`, `failed`, `cancelled`, or `recovered`) is the final event and closes the stream. Clients should still use `GET /api/v1/jobs/{jobId}` as the authoritative polling surface after interruption, suspension, or ambiguous disconnect.

## Backpressure and shutdown

Event publication never blocks job execution. Each subscriber has a bounded queue; a full queue is closed rather than allowed to grow. The bridge also limits total SSE subscribers. By default it allows half of `limits.http.max_concurrent_requests`, capped at eight, and reserves at least one request slot for polling when the HTTP limit is greater than one. A client that exceeds the subscriber cap receives `503 service_unavailable`.

A disconnected or slow client must reconnect with its last fully processed event ID. If replay is no longer retained, the reset snapshot converges it to authoritative state. During graceful bridge shutdown, Derby closes the event hub before draining HTTP so stream handlers release promptly and new subscriptions fail closed.

## Sanitized projections

The journal contains only schema-versioned Derby envelopes for the frozen answer, runtime-supplied reasoning-summary, tool, approval, artifact, inert UI, job-state, and job-snapshot payloads. Payload validation rejects unknown fields, raw provider passthrough, hidden reasoning fields, executable UI content, invalid UTF-8, and configured size/depth/node violations. A serialized `job.snapshot` payload is capped at 4 MiB in addition to its per-field bounds.

Growing answer state is checkpointed no more than once every 250 milliseconds. Terminal transitions force a final authoritative snapshot before subscribers close. Authoritative polling and snapshots remain the recovery mechanism; event deltas are not a second source of truth.

## Journal compaction and recovery

Each job journal lives at `<state-root>/events/<job-id>.ndjson`. Appends are validated, append-fsynced, sequence-checked, and serialized across journal instances. Derby refuses symlinks, non-regular files, files not owned by the current user, unsafe permissions, invalid mid-file records, and inconsistent event sequences. An incomplete trailing write is recoverable without accepting corruption in retained records.

`limits.events.max_journal_bytes` accepts 5 MiB through 256 MiB and defaults to 20 MiB. `DERBY_LIMIT_EVENT_JOURNAL_BYTES` is the environment override. Because a serialized authoritative snapshot payload is capped at 4 MiB, the 5 MiB floor leaves room for its complete event envelope if no retained snapshot-and-tail fits the compaction target.

When an append reaches the configured limit, Derby compacts under the journal lock. It atomically writes the newest complete snapshot-and-tail that fits the target, or a newly supplied authoritative snapshot alone. Compaction generates a new random stream ID and restarts event numbering at one. Existing subscribers are disconnected, and cursors from the previous generation reset on reconnect. A failed validation or atomic rewrite is returned as an error rather than silently discarding journal guarantees.

## Transport oracle

`derby-oracle` deliberately disconnects after a selected number of events, polls the authoritative job endpoint, reconnects with `Last-Event-ID`, and prints the terminal job response. Run it against an already submitted job:

```sh
export DERBY_OWNER_TOKEN='<private owner token>'
go run ./bridge/cmd/derby-oracle \
  --base-url http://127.0.0.1:47821 \
  --job-id job_aaaaaaaaaaaaaaaa \
  --drop-after 1 \
  --poll-interval 250ms
```

`--drop-after` defaults to `1`; `--poll-interval` defaults to `250ms`. A zero `--drop-after` disables the intentional first disconnect. Exit status `0` means the oracle reached a terminal authoritative response. Authentication errors, unavailable endpoints, malformed responses, cancellation of the oracle process, and output failures return nonzero.

The oracle verifies Derby's transport behavior only. It does not establish iOS background execution, Tailscale reachability, Linux service-manager lifecycle, physical-device operation, or real-runtime cancellation evidence.
