# Stage 14 backup and restore

Derby snapshots managed state only while its state-root lock is available, verifies every manifest hash and bounded catalog/journal input, and restores into a fresh inactive root. Do not copy a live state directory with general filesystem tools.

## Safety model

- Stop the source service before backup. A running Derby process holds `.derby.lock`, so `backup --apply` and `--dry-run` refuse the active root.
- `--dry-run` reads, hashes, and validates state but does not call the flush hook or create user backup, snapshot, target, or lock paths.
- Backup apply takes the state-root lock. The store primitive also closes admission, drains tracked activity, flushes, and takes locks in `admission → jobs/uploads → catalogs → journals/artifacts` order when it is invoked with an in-process coordinator. The standalone CLI normally runs after the service is stopped and therefore has no live coordinator.
- Managed roots and entries must use `0700` directories and `0600` files. Root symlinks and every symlink or special file inside managed state are refused. Lexical platform aliases in parent paths, including macOS `/var`, remain valid; Derby does not treat an ordinary platform alias as a managed-root symlink.
- Snapshot verification is bounded and checks private modes, sorted manifest paths, SHA-256 hashes, catalog identities, complete NDJSON, file counts/sizes, and the absence of `catalog-transaction.json`.
- Restore requires an absent target path. Existing targets are refused even when empty, avoiding any cross-process gap from unlinking an in-root lock before whole-directory publication. Active source-snapshot or target locks are also refused.
- Every restore command requires `--source-endpoint`. Derby performs a bounded unauthenticated `GET /health` against that Tailscale `.ts.net` HTTPS origin on the default port (`443`, explicit or implicit) immediately before activation. Alternate ports are refused because their failure says nothing about the Serve origin. Only the exact `502 Bad Gateway` body and safety-header shape emitted by Tailscale Serve's Go reverse proxy proves its stopped backend is unavailable; generic `502`/`504` responses, redirects, timeouts, TLS failures, and every other HTTP response fail closed. This check does not stop the old host: stop and disable the source service first.
- Restore increments `activation_epoch`, retains the deployment ID, updates catalog and owner-credential identities, invalidates requested/approved approvals with `activation_epoch_mismatch`, and removes restored `events/*.ownership.json` records so target startup cannot reconcile source-host processes.
- A verified sibling staging directory is atomically renamed into the absent target name while Derby holds the staged root's lock. In-process failures roll back paths created by the operation. Cleanup failures include `ErrRestoreRollback`.

## Backup

Exactly one mode is required.

```sh
# Plan only; no user state is created or changed.
derbyd --config /absolute/path/to/config.json backup \
  --dry-run \
  --source-root /absolute/path/to/state \
  --backup-root /absolute/path/to/backups

# Create, fsync, and verify a private snapshot.
derbyd --config /absolute/path/to/config.json backup \
  --apply \
  --source-root /absolute/path/to/state \
  --backup-root /absolute/path/to/backups
```

Use `--snapshot-root /absolute/empty/directory` to select one explicit output directory. Otherwise Derby creates `snapshot-*` below `--backup-root`. `--source` and `--snapshot` are aliases for `--source-root` and `--snapshot-root`.

Backup output uses `derby.backup-report.v1` and includes:

- `state_root`, `backup_root`, and the created `snapshot_root` on apply;
- `deployment_id` and `activation_epoch`;
- `directory_count`, `file_count`, and `total_bytes`;
- `dry_run`, `applied`, `verified`, and `rolled_back`.

A failed apply removes the snapshot root created by that operation. If an explicit empty snapshot directory already existed, Derby preserves the directory and removes only top-level paths it prepared.

## Restore

The source endpoint must identify the old deployment's Tailscale HTTPS origin, not the new host.

```sh
# Verify the complete plan and prove the old Derby backend is unavailable.
derbyd --config /absolute/path/to/config.json restore \
  --dry-run \
  --snapshot-root /absolute/path/to/backups/snapshot-123 \
  --target-root /absolute/path/to/fresh-state \
  --source-endpoint https://old-host.example.ts.net

# Stage, verify, epoch-fence, and atomically activate the fresh root.
derbyd --config /absolute/path/to/config.json restore \
  --apply \
  --snapshot-root /absolute/path/to/backups/snapshot-123 \
  --target-root /absolute/path/to/fresh-state \
  --source-endpoint https://old-host.example.ts.net
```

`--snapshot` and `--target` are aliases. `--source-check-timeout` defaults to `5s`. The endpoint must be an HTTPS `.ts.net` origin without credentials, query, fragment, or a non-default port; an omitted port or explicit `:443` is accepted. Derby sends no bearer credential during the `/health` check, refuses redirects, and reads at most 16 KiB of response data.

Restore output uses `derby.restore-report.v1` and includes:

- `snapshot_root`, `target_root`, and source/target epochs;
- projected target counts and verified source snapshot bytes (`total_bytes` is identical for dry-run and apply even when activation removes ownership records or rewrites catalogs);
- `invalidated_approvals` and `invalidated_process_ownerships`;
- `source_endpoint_checked`, `dry_run`, `applied`, `verified`, `staged`, `activated`, and `rolled_back`;
- `created_paths` after successful apply. The private staging path is omitted after completion.

Dry-run predicts the target epoch but does not invalidate records or create the target. Both dry-run and apply refuse an already existing target path.

## Bounds

Defaults are 8,192 files/directories, 512 MiB total data, 64 MiB per file, 64 MiB per JSON file, and 4 MiB for `manifest.json`. Lower limits can be supplied to either command:

```text
--max-files N
--max-bytes N
--max-file-bytes N
--max-json-bytes N
--max-manifest-bytes N
```

Zero selects the default. Negative limits are rejected.

## Failure and recovery

- Hash, schema, identity, mode, symlink, pending-WAL, partial-NDJSON, overflow, or bound failures stop before target mutation.
- The copy phase compares staged bytes with the original manifest again, so a snapshot changed after preflight is refused.
- A hard process or host loss before the atomic directory rename leaves the target absent and may leave a private `.derby-restore-*` sibling. A loss after rename leaves a complete locked target. Before quarantining a stale sibling, verify no restore process owns it and rerun dry-run against the original snapshot and a fresh target.
- Never start the service from a target that an apply command reported as failed. If the error includes `restore rollback failed`, preserve the target and sibling paths for inspection rather than guessing which files are authoritative.
- After successful apply, point the target host's Derby config at the restored root, run the normal permission/service checks from [Stage 13](stage13-packaging-network.md), then start it. Do not re-enable the source deployment.

## Evidence boundary

Deterministic Go tests cover dry-run non-mutation, active locks, private modes and symlinks, bounded reads, hash/catalog/NDJSON corruption, pending transactions, source-copy races, approval and process-ownership invalidation, epoch overflow, clock rollback, concurrent activation, atomic target publication, and injected rollback failures. The generated [test matrix](../test-matrix.md) links the broader job/upload/store/compaction, disk-error, network, Avenor-crash, clock, and resource-pressure suites.

This repository does **not** claim a live macOS-to-Linux or Linux-to-macOS transfer drill, launchd/systemd logout/reboot recovery, Tailscale reachability drill, simulator run, or physical-device end-to-end evidence for Stage 14. Snapshot paths and metadata use platform-neutral encoding, but registered projects still persist canonical absolute source paths and Derby has no cross-host root-remapping command. A target host must provide the same canonical project paths or leave project-backed features unavailable. Cross-host restore remains an acceptance and architecture blocker until root remapping is designed and the drill is exercised on both live host types.

Approval semantics are described in [Stage 8](stage8-mutations-approvals.md). Installation, service checks, and private-network operations are described in [Stage 13](stage13-packaging-network.md).
