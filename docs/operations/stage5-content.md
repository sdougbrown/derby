# Stage 5 — Uploads, Attachments, and Artifacts

Derby provides a durable upload pipeline and a bounded artifact store. Uploads are authenticated, single-shot, and persisted with private filesystem semantics; artifacts are Derby-owned, per-job, and published through a structured event boundary.

## Authenticated reserve / PUT / status protocol

All three operations require the owner `Bearer` token provided to the service through `DERBY_OWNER_TOKEN`. The token is never accepted as a CLI flag.

### Reserve a slot

```
POST /api/v1/uploads
Idempotency-Key: <key>
Content-Type: application/json
```

Body:

```json
{
  "filename": "document.png",
  "media_type": "image/png",
  "size_bytes": 24576
}
```

Returns `201 Created` with an upload record. The `Idempotency-Key` is canonical-hashed against the request body; a replay with a conflicting body is rejected as an idempotency conflict. The response includes `state: "reserved"`, an `expires_at` timestamp, and the generated `id` (prefixed `upl_`).

Required fields: `filename` (≤ 255 bytes, non-empty), `media_type` (non-empty), `size_bytes` (positive, ≤ 25 MiB on the frozen API). The filename is normalized to an ASCII basename before use — the original client value is never used as a filesystem path.

If the reservation already exists with the same canonical hash, Derby returns the cached response and sets `Idempotency-Replayed: true`.

### Stream content into the reservation

```
PUT /api/v1/uploads/{uploadId}
Content-Type: application/octet-stream
Content-Length: <exact byte count>
```

The server accepts exactly `size_bytes` from the request body. `Content-Length`, when present, must match; chunked transfer is accepted only when the streamed count is exact. `Content-Type` must be `application/octet-stream` with no parameters. The stream is piped through a SHA-256 digest and a 512-byte sniff buffer; the declared `media_type` is cross-checked against the detected type. After the stream completes, Derby syncs the file, publishes it with a no-replace hard link, removes the temporary name, syncs the directory, and transitions the record to `claimable`.

If the body length does not match `size_bytes`, Derby returns `422 Unprocessable Entity` with code `upload_length_mismatch`. If the transfer is interrupted, Derby records `write_failed` and reconciles the gap at restart.

The entire upload is streamed — Derby never buffers the full content in memory. The `Content-Length` header is validated against the configured maximum upload size before streaming begins.

### Check status

```
GET /api/v1/uploads/{uploadId}
```

Returns the current upload record. If the upload is `expired` or `swept` the server returns `410 Gone`. A `claimable` upload shows its SHA-256 digest and a `media_id` derived deterministically from the upload ID (`med_` + the suffix after `upl_`).

## Private fsync / atomic publish

Upload content lives in `<state-root>/uploads/`. Derby enforces strict ownership and permission checks:

- The uploads directory is `0700`, owned by the current user, and must not be a symlink.
- Each content file is `0600`, regular, non-symlink, and owned by the current user.
- Derby uses `os.Link` to atomically add the final content name without replacement, then removes the temporary name. No `os.Rename` replacement is used, so there is no risk of clobbering a concurrent write.
- After publish, Derby calls `platform.SyncDir` on the uploads directory to flush directory metadata to disk.
- Content files are opened with `syscall.O_NOFOLLOW` to prevent symlink substitution at read time.

A crash before publication leaves only a private temporary file. A crash after content publication but before the catalog transition can leave a complete content file with a durable `writing` record; startup reconciliation verifies that state before making it claimable. Half-written temporary content is never served.

## Expiry, sweeper, and restart behavior

Each upload record carries an `expires_at` timestamp derived from the configured `limits.uploads.unclaimed_retention_seconds` (default 24 hours). Derby enforces expiry in three places:

1. **On PUT access** — if a `reserved` upload is expired, Derby transitions it to `expired` and returns `410 Gone`.
2. **On status GET** — expired `reserved` or `claimable` uploads are marked `expired` before the response is returned.
3. **Periodic sweeper** — Derby starts a background goroutine that runs `SweepExpiredUploads` every 60 seconds. The sweeper iterates all uploads, marks expired ones, deletes their content files, and transitions them to `swept`.

On restart, Derby calls `ReconcileInterruptedUploads` before serving any requests. This function scans the uploads directory and the work catalog in lockstep:

- `writing` state + no content file → `write_failed`
- `writing` state + content file + length mismatch → content removed, `write_failed`
- `writing` state + complete exact-length content → SHA-256 computed and state changed to `claimable`
- `claimable`/`claimed`/`consumed` state + no content → fatal error (refused)
- `expired` state + content → content removed
- `swept` state + content → fatal error (refused)
- Unknown `.bin` files with no catalog record → fatal error

After reconciliation, Derby calls `SweepExpiredUploads` to clean up any uploads that expired during the shutdown window.

## Authenticated media and artifact reads

### Media (uploads)

```
GET /api/v1/media/{mediaId}
```

`mediaId` is mapped back to the upload ID (`upl_` + media ID suffix). The endpoint serves content from the uploads directory with the following headers:

```
Accept-Ranges: bytes
ETag: "<sha256_digest>"
Content-Type: <declared media_type>
Content-Disposition: inline; filename="<normalized_name>"
X-Content-Type-Options: nosniff
```

The full file is streamed when no `Range` header is present. Derby supports single byte ranges via the `Range` header (e.g., `bytes=0-1023` or suffix ranges like `bytes=-512`). Only one range is supported — comma-separated ranges are rejected with `416 Range Not Satisfiable`.

Before streaming, Derby opens the content file, verifies its identity (regular file, `0600`, correct owner, correct size), recomputes the SHA-256 digest, and confirms it matches the catalog record. If any check fails, the file is closed and a `404 Not Found` is returned. The file handle is positioned at byte zero before streaming begins.

### Artifacts

```
GET /api/v1/artifacts/{artifactId}
```

Artifacts use the same read pattern as media: authenticated, full-range or single-range, with ETag set to `"<sha256>"`, `Accept-Ranges: bytes`, and `inline` disposition. The artifact store validates content identity (hash, size, permissions, ownership) before serving.

## Attachment atomic claim, retry, and consume semantics

Attachments are uploaded content that a job intends to pass to the runtime. The claim lifecycle is:

### Claim (on job creation)

When a job is created with attachments, Derby atomically transitions each referenced upload from `claimable` to `claimed`, recording the `claimed_job_id` and `claimed_at` timestamp. If any attachment is missing, expired, non-claimable, or already claimed by another job, **all claims are rolled back** — no upload is left in a partially claimed state.

The `prepareAttachmentPaths` function validates each attachment: the upload exists, is in `claimed` state, is claimed by the requesting job, and metadata (filename, media type, byte length) has not changed since submission. It then opens and re-verifies the content file (permissions, ownership, size, SHA-256) before returning the content path.

### Retry transfers the claim

When a failed, cancelled, or recovered job is explicitly retried, Derby atomically releases the old upload claim and attaches it to the new job. The retry endpoint reads the source job's prompt message, finds its attachments, and for each one transitions the upload from `claimed` → `claimable` → `claimed` for the new job ID. With runtime execution enabled, Derby currently rejects attachment submission before creating the job or claim because the installed runtime relay is unavailable; it never queues a job while silently dropping requested attachments.

### Consume (on successful completion)

When a job completes successfully, Derby transitions each claimed upload from `claimed` to `consumed`, recording the `consumed_at` timestamp in the same work-catalog transaction as completion. Failed, cancelled, and recovered jobs retain their claims so an explicit retry can transfer them. A consumed upload is immutable and cannot be released or re-claimed.

### Runtime boundary

Derby has an internal `LaunchRequest.AttachmentPaths` boundary and prepares verified paths for already-persisted attachment jobs. However, the installed Avenor binary (v0.19.4) has no versioned attachment or artifact parameter in its `SpawnParams` struct. Normal runtime-enabled submission therefore fails with `capability_unavailable` before a job or claim is created; the adapter also rejects any non-empty internal path list with `backend_unavailable` before ownership persistence or process start. This means:

- Derby **can** claim uploads, verify content, and prepare paths.
- Derby **cannot** relay those paths to Pi or OpenCode.
- Real attachment delivery and runtime-produced artifact evidence remain blocked pending a versioned Avenor/provider contract.

See `docs/evidence/avenor/2026-07-12-stage5-attachment-boundary.txt` for the installed binary probe.

## Derby-owned artifact store

Artifacts are stored in `<state-root>/artifacts/<job-id>/` as pairs of metadata (`<artifact-id>.json`) and content (`<artifact-id>.bin`). The store is bounded per job by `limits.artifacts.max_total_bytes_per_job` (default 50 MiB).

### Publish

```go
publishArtifact(jobID, name, mediaType string, reader io.Reader)
```

The caller supplies content explicitly while the job is `working` or `cancelling`. Derby streams the content through a SHA-256 digest, writes it to a temporary file, syncs, and publishes with a no-replace hard link. The metadata record is written via `store.WriteJSONAtomic`. If the same artifact (same job, name, and hash) already exists, Derby returns it idempotently.

After durably publishing content and metadata, Derby appends an `artifact.created` event to the job's journal and publishes it to live subscribers. If the journal is full, Derby compacts and retries. Artifact storage is authoritative even if event notification reports an error; retrying the same structured publication is content-idempotent and avoids duplicating a retained event.

### List and read

```
GET /api/v1/jobs/{jobId}/artifacts?page_size=50&page_token=...
GET /api/v1/artifacts/{artifactId}
```

Listing returns paginated artifact records sorted by creation time. Reading an artifact opens the content file, verifies identity, and streams it (full or ranged) with the same headers as media reads.

### Recovery

On startup, `artifacts.NewStore.Recover()` scans each job directory. It only removes private temporary files (`.tmp-*`) and content files that have no metadata (the publish-before-metadata crash window). Every other unknown, unsafe, corrupt, or incomplete state is refused. Bridge startup additionally verifies that every artifact references an existing job in the work catalog.

## Limits

| Config key | Default | Range | Environment override |
|---|---|---|---|
| `limits.uploads.max_single_upload_bytes` | 26,214,400 (25 MiB) | 1,024 – 1,073,741,824 | `DERBY_LIMIT_SINGLE_UPLOAD_BYTES` |
| `limits.uploads.unclaimed_retention_seconds` | 86,400 (24h) | 60 – 604,800 | `DERBY_LIMIT_UNCLAIMED_UPLOAD_RETENTION_SECONDS` |
| `limits.artifacts.max_total_bytes_per_job` | 52,428,800 (50 MiB) | 1,024 – 1,073,741,824 | `DERBY_LIMIT_ARTIFACT_BYTES_PER_JOB` |
| `limits.jobs.max_attachments_per_job` | 10 | 0 – 100 | `DERBY_LIMIT_ATTACHMENTS_PER_JOB` |
| `limits.jobs.max_concurrent_jobs` | 2 | 1 – 64 | `DERBY_LIMIT_CONCURRENT_JOBS` |

The frozen API caps each upload at 25 MiB and each job request at 10 attachments even when a local configuration permits a larger value; configuration can lower those limits. Individual artifacts are capped at 50 MiB, independent of a higher configured per-job total.

## State paths

| Path pattern | Purpose |
|---|---|
| `<state-root>/work.json` | Upload reservations/claims and job records |
| `<state-root>/messages.json` | Prompt messages with attachment references |
| `<state-root>/uploads/` | Upload content files (`upl_<id>.bin`) and temp files (`.upload-<id>-*`) |
| `<state-root>/artifacts/<job-id>/<artifact-id>.json` | Artifact metadata |
| `<state-root>/artifacts/<job-id>/<artifact-id>.bin` | Artifact content |
| `<state-root>/events/<job-id>.ndjson` | Job journal (including `artifact.created` events) |

## Startup fail-closed checks

Before serving requests, Derby performs these Stage 5-specific fail-closed checks:

1. **Upload reconciliation** — `ReconcileInterruptedUploads()` scans the uploads directory against the work catalog. Any mismatch (orphan content, missing content, unsafe files) causes startup to fail.
2. **Upload sweep** — `SweepExpiredUploads()` marks and cleans up expired uploads. If this fails, Derby does not start.
3. **Artifact store recovery** — `initializeArtifactStore()` recovers the artifact store and verifies all artifact references. If recovery fails or an artifact references a missing job, Derby refuses to start.

These checks ensure Derby never begins serving with inconsistent upload or artifact state.

## Security properties

- **No full buffering** — upload content is streamed through `io.LimitReader` and a multi-writer (temp file + SHA-256). The server never allocates a buffer for the full upload in memory.
- **Private filesystem** — all upload and artifact content files are `0600`, owned by the current user, and opened with `O_NOFOLLOW`. Directories are `0700` and symlink-checked.
- **Atomic publish** — content is written to a temp file, synced, then published via hard link. The catalog record is updated only after the content file is visible.
- **Content identity verification** — every read (media, artifact, attachment path preparation) re-verifies the file's SHA-256 digest, size, permissions, ownership, and file type. A tampered file is silently rejected with `404`.
- **Normalized filenames** — client-supplied filenames are reduced to ASCII basenames with characters `a-zA-Z0-9._-`. All other characters are replaced with `_`. The original value is never used as a path.
- **MIME sniffing** — the first 512 bytes of upload content are sniffed and compared against the declared `media_type`. Mismatches are rejected for audio, video, image, and PDF types.
- **No provider passthrough** — Derby does not invent parameters for Avenor's spawn API, does not scrape terminal output for artifacts, and does not relay attachment paths to Pi or OpenCode.

## Avenor attachment boundary

The installed Avenor binary at `v0.19.4` defines `SpawnParams` with no `attachment`, `media`, or `artifact` parameter. Its `docs/control-protocol.md` likewise exposes no attachment or artifact field. The Derby adapter explicitly rejects any launch with non-empty `AttachmentPaths`:

```go
if len(request.AttachmentPaths) != 0 {
    return nil, LaunchError{Code: LaunchCodeBackendUnavailable, Message: "runtime attachment relay is not enabled"}
}
```

This means:

- Derby's upload claim pipeline, private content paths, and authenticated media reads are fully functional.
- The `attachment_paths` field in `LaunchRequest` exists and is validated, but normal runtime-enabled submission is rejected before claim; any persisted path-bearing request that reaches the v0.19.4 adapter is rejected before process start.
- Real Pi/OpenCode attachment delivery and runtime-produced artifact relay are blocked pending a versioned Avenor/provider contract.
- Prompt text or terminal scraping is not an acceptable fallback.

Evidence collected locally on 2026-07-12 is preserved at `docs/evidence/avenor/2026-07-12-stage5-attachment-boundary.txt`.

## Related

- [Stage 4 SSE operations](./stage4-sse.md) — reconnectable event transport that carries `artifact.created` events.
- [Deployment baseline](../decisions/0001-deployment-baseline.md) — host and service lifecycle.
- [Avenor runtime boundary](../decisions/0002-avenor-runtime-boundary.md) — Derby's contract with the Avenor adapter.