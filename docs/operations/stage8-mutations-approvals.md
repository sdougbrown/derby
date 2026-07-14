# Stage 8 optimistic source edits and approval-gated Git mutations

Stage 8 adds write operations to the read-only Stage 7 source and Git APIs. It introduces two subsystems: an optimistic, owner-direct file edit path (`PATCH .../source/file`) and an approval-gated workflow for Git mutations (stage, unstage, commit). Approval execution is the only path for Git mutations; the owner-direct edit path has no approval gate.

## Routes

All routes require the owner bearer credential and return frozen v1 envelopes:

```text
PATCH /api/v1/projects/{projectId}/source/file
GET  /api/v1/approvals
POST /api/v1/approvals/requests
GET  /api/v1/approvals/{approvalId}
POST /api/v1/approvals/{approvalId}/approve
POST /api/v1/approvals/{approvalId}/reject
POST /api/v1/approvals/{approvalId}/execute
```

The source search, Git status, Git diff, branches, and log routes remain read-only and are documented in [Stage 7](stage7-source-git.md).

## Optimistic source edit — `PATCH /api/v1/projects/{projectId}/source/file`

This is the only write route that does not go through the approval workflow. It accepts an owner-direct UTF-8 text edit on a project file.

### Request

```json
{
  "path": "src/main.go",
  "original_sha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
  "new_text": "package main\n"
}
```

| Field | Required | Constraint |
|-------|----------|------------|
| `path` | Yes | Normalized project-relative UTF-8; no absolute prefix, backslash, empty component, `.` or `..`; forbidden segments and credential prefixes enforced |
| `original_sha256` | Yes | Lowercase hex SHA-256 of the file as it exists at request time |
| `new_text` | Yes | UTF-8 text without NUL bytes; length capped at the lower of `limits.source.max_text_file_bytes` and the frozen 1 MiB wire limit |

The `Idempotency-Key` header is supported. Duplicate keys with the same canonical request hash return the previously stored response; conflicting hashes return `409 idempotency_key_conflict`.

### Concurrency model

Derby reads the target file, verifies its SHA-256 matches `original_sha256`, writes the new content to a temporary file named `.derby-edit-{basename}-{random-nonce}` in the same parent directory, re-validates that the original file has not changed (identity + SHA-256 double-check), then atomically renames the temp file to the target path. The original file's permission mode is preserved.

If the file's SHA-256 does not match at read time, or changes between the read and the descriptor-identity double-check, the request returns `409 stale_content`.

### Response

```json
{
  "data": {
    "path": "src/main.go",
    "sha256": "5e884891daef8...",
    "size_bytes": 12,
    "updated_at": "2026-07-14T10:30:00Z",
    "audit_record_id": "audit_20260714aa01bb01"
  }
}
```

### Audit trail

Every successful source edit appends an immutable record to the project ledger:

```json
{
  "project_id": "demo-app",
  "occurred_at": "2026-07-14T10:30:00Z",
  "objective": "Owner source edit: src/main.go",
  "changes": ["e3b0c44298fc... -> 5e884891daef..."],
  "artifacts": ["audit_20260714aa01bb01"]
}
```

The audit record ID is deterministically derived from the idempotency key, so replaying the same request produces the same artifact reference.

## Approval lifecycle

Git mutations (stage, unstage, commit) and source edits that require governance flow through an immutable approval record. The workflow has three distinct steps — request, approve-or-reject, execute — and approve alone never performs any mutation.

### State machine

```
requested → approved → executed (terminal)
requested → rejected (terminal)
requested → expired (terminal)
approved → expired (terminal)
requested → invalidated (terminal)
approved → invalidated (terminal)
```

Terminal states (`rejected`, `executed`, `expired`, `invalidated`) are immutable. A replay with the same idempotency key returns its stored response; a new execute request for an already executed approval returns `422 approval_consumed`. Approve-after-approved and reject-after-rejected retain the state-machine’s idempotent behavior.

### Request — `POST /api/v1/approvals/requests`

Creates an immutable approval record and a separate payload record carrying the operation-specific details. Both are written atomically through the catalog transaction mechanism.

#### Source edit request

```json
{
  "operation_kind": "source_edit",
  "project_id": "demo-app",
  "path": "src/main.go",
  "original_sha256": "e3b0c44298fc...",
  "new_text": "package main\n",
  "context": { "request_source": "owner" }
}
```

The server opens a descriptor-rooted browser, reads the file, verifies its SHA-256 matches `original_sha256`, and stores the payload. If the file has changed since the client computed the hash, the request returns `409 stale_content`.

#### Git stage/unstage request

```json
{
  "operation_kind": "git_stage",
  "project_id": "demo-app",
  "paths": ["src/main.go", "src/util.go"],
  "expected_head_sha": "a1b2c3d4e5...",
  "context": { "request_source": "job", "job_id": "job_abc123" }
}
```

The server verifies HEAD matches `expected_head_sha`, snapshots each path (content SHA-256, Git blob SHA, mode), captures the index hash, and stores all of it. Paths are validated: 1–100 unique allowed paths, no duplicates, no forbidden segments.

#### Git commit request

```json
{
  "operation_kind": "git_commit",
  "project_id": "demo-app",
  "expected_head_sha": "a1b2c3d4e5...",
  "message": "feat: add new feature",
  "context": { "request_source": "job", "job_id": "job_abc123" }
}
```

The server verifies HEAD matches `expected_head_sha`, captures the index hash, and stores the message (UTF-8, no NUL, 1–4096 bytes).

#### Context validation

| `request_source` | Required fields |
|------------------|-----------------|
| `owner` | None (job_id and message_id are forbidden) |
| `job` | `job_id` (must reference an existing job bound to the project) |
| `generated_ui` | `job_id` and `message_id` (message must belong to the job) |

#### Response

Returns the approval record with:

- `id` — prefixed ID (`apr_...`)
- `state` — `requested`
- `execute_nonce` — a 54-character cryptographically random value (`nonce_` plus 24 bytes encoded as hex)
- `expires_at` — 15 minutes after creation
- `activation_epoch` — the current activation epoch from the version catalog
- `owner_credential_generation` — the current credential generation counter from the approval catalog
- `expected_head_sha` and `expected_content_sha256` — for Git and source edit operations respectively

All three writes (approvals catalog, approval-payloads catalog, idempotency catalog) happen in a single atomic catalog transaction. The private payload catalog has a 16 MiB fail-closed ceiling and reserves 1 MiB for execution results; once the creation reserve is exhausted, new requests return `422 content_too_large` rather than allowing unbounded state growth.

### Approve / Reject — `POST /api/v1/approvals/{approvalId}/approve` or `/reject`

These routes transition the approval state without executing any mutation.

**Approve** transitions `requested` → `approved`. Re-approving an already-approved approval is idempotent. **Reject** transitions `requested` → `rejected`. Rejecting an already-rejected approval is idempotent.

Before transitioning, the server calls `refreshApproval` to check three freshness conditions:

1. **Activation epoch** — if `record.activation_epoch != snapshot.activation_epoch`, the approval is invalidated with reason `activation_epoch_mismatch`.
2. **Credential generation** — if `record.owner_credential_generation != snapshot.approvals.owner_credential_generation`, the approval is invalidated with reason `credential_generation_mismatch`.
3. **Expiry** — if the current time is past `expires_at` and the state is `requested` or `approved`, the approval is marked `expired`.

For approve, an additional freshness check runs: the source content (for `source_edit`) or HEAD/index/path snapshots (for Git operations) must still match the stored payload. If they have changed, the approval is auto-rejected with `approval_stale`.

### Execute — `POST /api/v1/approvals/{approvalId}/execute`

This is the only route that performs a mutation. It requires the approval to be in `approved` state and the request body to contain a matching `execute_nonce`:

```json
{
  "execute_nonce": "nonce_abc123..."
}
```

The nonce is compared using `crypto/subtle.ConstantTimeCompare` to prevent timing attacks. A mismatched nonce returns `409 state_conflict`.

Before executing, the server re-validates all preconditions:

1. **Nonce** — constant-time comparison against the stored nonce.
2. **State** — must be `approved`; already-executed approvals return `422 approval_consumed`.
3. **Freshness** — `refreshApproval` checks epoch, credential generation, and expiry.
4. **Payload** — the stored payload must still exist.
5. **Content** — source content SHA-256 must match (for source edit); HEAD must match (for Git); index must match (for Git).

If any freshness check fails during execution, the approval is auto-rejected and the error is returned to the client.

### Source edit execution

When `operation_kind` is `source_edit`, the server runs the same `ReplaceText` flow as the owner-direct PATCH route: read, validate SHA-256, write temp file with random nonce, double-check, atomic rename. The result is returned as `source_edit_result` in the execution view.

### Git stage execution

The server validates HEAD, verifies the index hasn't changed, then uses safe atomic index mutations (see below). If the index is already in the expected state (paths already staged with matching content), the operation is a no-op that returns success with the staged paths. Otherwise, it constructs a temporary Git index, writes the staged entries, validates HEAD hasn't moved, and atomically publishes the new index.

### Git unstage execution

Similar to stage, but the operation removes paths from the index. The server verifies HEAD, checks the current index hash, then uses a temporary index to remove the specified paths. If the index is already in the expected state, it's a no-op.

### Git commit execution

The server creates an unsigned local commit with the stored message. It disables GPG signing (`commit.gpgSign=false`), disables hooks (`--no-verify`), and uses `commit.cleanup=verbatim`. Command-line overrides and `--no-gpg-sign` take precedence over repository configuration, so the commit remains unsigned. After the commit, the server verifies that HEAD has advanced (the new SHA differs from `expected_head_sha`).

If HEAD has already advanced past `expected_head_sha`, the server checks whether a commit with the expected parent, tree, and message already exists. If it does, the existing commit SHA is returned idempotently.

### Ledger outcomes

Every successful approval execution appends an immutable record to the project ledger:

```json
{
  "project_id": "demo-app",
  "occurred_at": "2026-07-14T10:30:00Z",
  "objective": "Executed approval: source_edit",
  "changes": ["src/main.go -> 5e884891daef..."],
  "commits": ["d1e2f3a4b5..."],
  "artifacts": ["audit_approval_apr123"]
}
```

Source edits record the path and the old → new SHA. Git commits record the new commit SHA. The ledger deduplicates by artifact ID, so replays of the same execution are no-ops.

## Safe index mutations — temporary index

Git stage, unstage, and commit operations use a temporary-index mechanism to prevent concurrent index corruption. The implementation lives in `bridge/internal/git/mutations.go`.

### How it works

1. **Prepare** — A random 12-byte nonce creates a temporary index path: `<gitdir>/.derby-index-{hex(nonce)}`. The current index file is read, its SHA-256 is computed, and the content is copied to the temporary file. If no index exists, `git read-tree HEAD` initializes one. The temporary file inherits the original index's mode bits.

2. **Mutate** — Git index operations (`update-index --add`, `update-index --force-remove`) run against the temporary index via `GIT_INDEX_FILE=<temporary>`. All operations are serialized per project root through the `projectlock` mutex.

3. **Publish** — Before replacing the real index, the server re-validates that the original index has not changed: same file identity, size under `maxIndexBytes` (64 MiB), SHA-256 matches the pre-mutation hash, and no `.lock` file exists. If validation passes, the temporary file is `fsync`-ed and atomically renamed to the real index path. The containing directory is synced.

If any step fails, the temporary file and its lock file are cleaned up, and the original index is untouched.

### What is not done

- No clean/smudge filters. No textconv or external diff. No index version negotiation. The raw index bytes are read and compared directly.
- No partial publish. The index is either fully replaced or not at all.
- No symlink or special-file index acceptance. The original index must be a regular file owned by the current user.

## Unsigned local commits

Git commit operations create local commits without signing. The runner invokes:

```
git -c commit.gpgSign=false -c commit.cleanup=verbatim -c i18n.commitEncoding=UTF-8 commit --no-verify --no-gpg-sign -F -
```

This disables GPG signing, preserves the message verbatim, enforces UTF-8 encoding, skips all hooks (`--no-verify`), and reads the message from stdin. The commit author and email come from the repository's local configuration.

## Project locking

All mutations — source edits and Git operations — are serialized per project root using the `projectlock` package (`bridge/internal/projectlock/lock.go`). It maintains a `sync.Map` of canonical root paths to `sync.Mutex` values. The lock wraps the entire mutation operation: file read, write, and publish for source edits; index prepare, mutate, and publish for Git operations.

The `withProject` wrapper in `bridge/internal/git/runner.go` re-validates the project root and `.git` directory identities before and after each mutation, returning `ErrRepositoryUnavailable` if either has been replaced (e.g., by a mount swap or directory rename).

## Nonce, expiry, credential, and epoch

### Execute nonce

A 24-byte cryptographically random value (from `crypto/rand`) encoded as hex with a `nonce_` prefix. Format: `^nonce_[A-Za-z0-9._:-]{16,128}$`. Used as a one-time gate for the execute route. The same nonce is returned in every approval view so the client can include it in the execute request.

### Expiry

Approvals expire 15 minutes after creation. The `expires_at` timestamp is computed at request time. Expired approvals transition to `expired` state and reject all subsequent actions with `410 approval_expired`.

### Activation epoch

Each bridge instance tracks an `activation_epoch` in the version catalog. When the version catalog's `activation_epoch` changes, all pending and approved approvals are invalidated with reason `activation_epoch_mismatch`. This prevents stale approvals from executing under a different configuration.

### Credential generation

Derby stores only a SHA-256 fingerprint of the validated high-entropy owner token in private state. On startup, a changed fingerprint atomically increments `owner_credential_generation`; pending and approved approvals from the prior generation are then invalidated with reason `credential_generation_mismatch`.

### Stale content and HEAD checks

Every approval operation validates that the underlying state has not changed since the request was created:

| Operation kind | What is checked |
|----------------|-----------------|
| `source_edit` | File content SHA-256 matches `original_sha256` |
| `git_stage` | HEAD matches `expected_head_sha`; index matches `expected_index_sha256`; each path's content SHA-256, blob SHA, and mode match snapshots |
| `git_unstage` | HEAD matches `expected_head_sha`; index matches `expected_index_sha256` |
| `git_commit` | HEAD matches `expected_head_sha`; index matches `expected_index_sha256` |

A mismatch returns `409 stale_head` (for HEAD changes) or `409 stale_content` (for index or content changes). Approval-time mismatches return `422 approval_stale`; execute-time HEAD/content/index mismatches return the frozen `409 stale_head` or `409 stale_content` errors.

## Project removal guard

Project removal (`projects remove`) checks for active approvals before proceeding. A project with any approval in `requested` or `approved` state is refused removal with the message `project has active approval {approvalId}`. This prevents orphaned approvals that reference a project no longer in the catalog.

## Remaining limitations

The following constraints apply to the current Stage 8 implementation:

1. **Owner-direct edit has no approval gate.** The `PATCH .../source/file` route writes directly; source edits may also use the generic approval workflow, while every Git mutation requires it.
2. **No remote operations.** Stage 8 does not implement push, pull, fetch, or clone. All Git mutations are local.
3. **No branch creation or deletion.** The mutation surface is limited to stage, unstage, and commit on the current branch.
4. **No merge or rebase.** These operations are outside the current mutation surface.
5. **No staged file content validation beyond SHA-256.** The server verifies content hashes and Git blob SHAs but does not recompute diffs or check hunks.
6. **No partial staging.** The `git add` path is replaced by explicit path lists (1–100 paths). There is no glob or pattern-based staging.
7. **No configurable commit message templates.** The message is provided verbatim in the approval request and stored as-is.
8. **No commit author override.** The commit uses the repository's local `user.name` and `user.email` configuration.
9. **No repository hook execution.** Mutations use Derby's controlled empty hooks directory; commit also passes `--no-verify`.
10. **No index version awareness.** The implementation reads raw index bytes and does not negotiate index format versions.
11. **No concurrent mutation support.** All mutations are serialized per project root. Concurrent requests to the same project are queued.
12. **No approval batching.** Each mutation requires a separate approval request. There is no bulk approval endpoint.
13. **No approval delegation.** Only the owner can approve or reject; there is no role-based approval chain.
14. **No approval timeout configuration.** The 15-minute expiry is hardcoded.
15. **No approval priority or queue.** Approvals are processed in creation order.
16. **No rollback or undo.** Executed approvals are terminal; there is no revert mechanism.
17. **No signed commits.** All commits are unsigned; GPG signing is explicitly disabled.
18. **No worktree support.** Operations target the primary working tree only.
19. **No sparse index or partial clone support.** The full index is always read and validated.
20. **No Git LFS or pointer file handling.** LFS-managed files are treated as regular blobs.

## See also

- [Stage 7 source and Git reads](stage7-source-git.md) — read-only source inspection and Git inspection
- [Stage 6 projects and ledger](stage6-projects.md) — project memory and ledger audit trail
- [OpenAPI spec](../../contracts/openapi.yaml) — frozen wire contract with all Stage 8 schemas