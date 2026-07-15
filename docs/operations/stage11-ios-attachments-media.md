# Stage 11 iOS attachments and media

When a message needs more than text, Derby prepares the selected content as an app-owned file, uploads it through the frozen Stage 5 API, and keeps the draft linked to that upload across ordinary foreground/background transitions. Stage 11 adds that native client path to the Stage 10 Chat UI; it does not change the Derby v1 wire contracts or bypass the bridge’s runtime capability checks.

## Attachment sources and limits

Chat accepts four native source kinds:

- documents through `fileImporter`;
- photos and videos through `PhotosPicker`;
- camera capture through `UIImagePickerController`;
- scanned documents through `VNDocumentCameraViewController`.

Document and photo imports are copied in bounded chunks. Camera images are encoded directly to a file, and scanner pages are written directly to PDF rather than assembled as one encoded `Data` value. Prepared files and directories use `0600` and `0700` modes. Derby rejects empty files, non-regular files, symlinks, size changes, unsafe ownership or modes, and content larger than the frozen 25 MiB upload limit.

A draft may contain at most ten active attachments. The same limit is enforced by both `DerbyChatStore` and `DerbyBackgroundUploadCoordinator`; configuration may lower wire limits but cannot raise them. Removing an attachment cancels its local background task and deletes the staged copy. Derby v1 has no upload-delete operation, so an already reserved bridge upload remains subject to the Stage 5 expiry and sweep policy.

## Durable upload state

`DerbyBackgroundUploadCoordinator` copies each prepared source into its private `staged/` directory and persists transfer state in `derby-attachment-transfers.json`. Draft associations are part of that record, so changing conversations does not move an attachment to a different message. A provisional `local_` association is normalized back to the new-chat draft after process relaunch because provisional conversations are not durable bridge objects.

The client surfaces these states without treating them as interchangeable:

- `staged`, `reserving`, `reserved`, and `uploading` while work advances;
- `retry_waiting` with a bounded retry attempt;
- `claimable` when the bridge can accept the upload ID in a job request;
- `expired`, `failed`, or `capability_unavailable` when user action is required.

Reserve uses `POST /api/v1/uploads` and requires `201`; status uses `GET /api/v1/uploads/{uploadId}` and requires `200`; content uses `PUT /api/v1/uploads/{uploadId}` and requires `201`. JSON responses are read through bounded streams. Before repeating a PUT after interruption, Derby reads authoritative upload status. A response that is already `claimable`, `claimed`, `consumed`, `expired`, or `swept` is not uploaded again. A replayed reservation that is already `writing` waits for status rather than starting a second PUT; restored duplicate tasks are canceled, and stale task-completion identifiers are ignored.

Transient failures, including an authoritative `write_failed` state, use the bounded 1, 2, 4, 8, and 16 second sequence and stop after five failed attempts. The coordinator schedules retries while the process can run, and Chat refreshes transfer projections while foregrounded. Persisted state is reconciled again on launch and foreground entry; this is not a promise that iOS will run retry code on schedule while the app is suspended.

### Background-session relaunch boundary

The PUT uses a background `URLSession`. Persisted `uploading` records are matched to restored URLSession tasks by upload ID. If no active task can be restored, Derby checks bridge status before deciding whether another PUT is safe. `DerbyAppDelegate` also holds and releases the iOS background-session completion handler when URLSession reports that restored events are drained.

Every newly constructed reserve, status, or upload request rereads the owner token from Keychain, and redirects are refused. An upload request that is already running carries the credential captured when that request was created; re-associating the task after relaunch does not rewrite its headers. Physical-device suspension and relaunch behavior is still unverified.

## Chat submission and the Avenor boundary

Only `claimable` upload IDs are placed in the existing `createConversationJob` `attachments` field. Derby removes the corresponding local records and staged files as one persisted batch only after job creation returns the exact frozen `202` response. A failed job request leaves the attachments claimable for correction or retry. Authoritative message history renders attachment filename/size chips.

The installed Avenor v0.19.4 build has no versioned attachment-relay field. The bridge therefore rejects attachment-bearing runtime jobs with `capability_unavailable` before launch. The UI derives its relay notice from the selected backend capability rather than hard-coding a runtime version, and it does not claim that a physical device delivered content to Pi or OpenCode. See [Stage 5 content handling](stage5-content.md) and the [recorded Avenor boundary](../evidence/avenor/2026-07-12-stage5-attachment-boundary.txt).

## Authenticated media and artifacts

`DerbyAPIClient` streams `/api/v1/media/{mediaId}` and `/api/v1/artifacts/{artifactId}` into private cache files through same-directory temporary files. Reads are capped at 50 MiB and publish the destination atomically only after a complete response. The client validates:

- the frozen `med_` or `art_` identifier;
- the current Keychain token on each request;
- redirect refusal and an exact `200` or `206` success;
- one syntactically valid `Range` request and a matching `Content-Range` response;
- `Content-Length` when present, `Accept-Ranges: bytes`, and a quoted SHA-256 `ETag`;
- any supplied `Content-Disposition` is inline, plus a syntactically valid MIME type; generic artifact downloads may use the frozen `application/octet-stream` representation.

Chat only admits downloaded content with an image, audio, video, PDF, or plain-text MIME type into its presentation cache; the current frozen UI reference nodes render image, audio, and video content. Its private cache is pruned to at most 20 files and 500 MiB, including cleanup of interrupted temporary downloads. It renders authenticated references from a depth-, node-, and reference-bounded Derby UI projection. Images are downsampled for display; audio and video play from the downloaded private file. This exercises bounded full and single-range reads, but it is not physical-device range-playback evidence.

## Verification status

The checked-in Swift tests cover private bounded staging, short/empty/oversized/damaged/symlink cases, duplicate upload refusal, ten-attachment drafts, expiry, bounded offline retry state, token rotation and failure, restored-task association, duplicate/stale restored-task handling, status-before-PUT duplicate prevention, `writing`/`write_failed` reconciliation, atomic submitted cleanup, exact upload statuses, redirect refusal, media bounds, atomic failed-download preservation, and matching range responses. Conversation tests cover attachment-only submission, `202`-only cleanup, `capability_unavailable`, transcript chips, and media-reference projection.

Warning-clean macOS and iPhoneOS typechecking plus temporary macOS Swift tests are useful compile/unit evidence only. Native Xcode build/test remains blocked because the configured iOS 18.2 platform and simulator are unavailable. Camera, scanner, VoiceOver, background suspension/relaunch, authenticated media playback, and all physical-device flows remain unverified. Real runtime attachment relay remains blocked by the installed Avenor contract.
