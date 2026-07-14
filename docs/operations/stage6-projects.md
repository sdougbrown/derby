# Stage 6 projects, ledger, tasks, and job context

Stage 6 makes Derby state—not a source repository—the authority for registered projects, project status, daily memory, tasks, and display-only automation records. Project, ledger, and task mutations are local-owner CLI operations. The authenticated v1 API is read-only for these resources.

## State layout

For project ID `demo-app`, Derby owns:

```text
<state-root>/projects.json
<state-root>/tasks.json
<state-root>/automations.json
<state-root>/ledger/project-audit.ndjson
<state-root>/ledger/projects/demo-app/
  STATUS.md
  metadata.json
  YYYY-MM-DD.md
<state-root>/ledger/removed/
  demo-app-<timestamp>/
```

Managed directories must be owner-only `0700`; managed files must be owner-only `0600`. Derby refuses symlinks, unsafe ownership or modes, unknown active-ledger entries, malformed status/day records, metadata hash mismatches, duplicate project IDs or canonical roots, and dangling task or automation project references.

`STATUS.md` and daily files are deterministic Markdown containing strict Derby-owned JSON records. Daily writes append one complete record, fsync the file, and fsync the directory. `metadata.json` is generated from authoritative status/day files and cannot be supplied by a client. `ledger reindex` is the explicit recovery operation when a complete authoritative write survived but metadata publication did not.

`project-audit.ndjson` records add, remove, status, append, and reindex operations. Under the exclusive state-root lock, startup may truncate only a partial final NDJSON record; a complete malformed record or any earlier corruption fails closed.

## Exclusive local-owner commands

All global flags precede the command. Commands acquire the same exclusive state-root lock as `derbyd serve`; stop the service before running them. No bearer credential is accepted on these commands.

### Register and inspect projects

The path must resolve to an existing directory inside the configured workspace root. Derby resolves symlinks, stores the canonical path, rejects duplicate canonical roots and invalid/case-normalized slug collisions, and derives a stable root hash.

```sh
derbyd --config /absolute/config.json projects add --name 'Demo App' demo-app /absolute/workspace/demo-app
derbyd --config /absolute/config.json projects list
derbyd --config /absolute/config.json projects remove demo-app
```

Removal refuses a project with a nonterminal job. It removes project-bound task, automation, and backend-instance associations through Derby's catalog write-ahead log, then archives the Derby-owned ledger under `ledger/removed`. It never removes or modifies the registered source directory.

### Update project status

Print a versioned input template without initializing state:

```sh
derbyd --config /absolute/config.json ledger status --template > status.json
```

Edit the file, retaining `schema_version: derby.project-status-input.v1`, then apply it:

```sh
derbyd --config /absolute/config.json ledger status --file /absolute/status.json demo-app
```

The input contains `state`, `priority`, optional `focus`, `next_actions`, `risks`, `blockers`, and `updated_at`. Derby supplies the authoritative project ID and canonical source path.

### Append and reindex daily memory

```sh
derbyd --config /absolute/config.json ledger append --template > entry.json
derbyd --config /absolute/config.json ledger append --file /absolute/entry.json demo-app
derbyd --config /absolute/config.json ledger reindex demo-app
```

The append input schema is `derby.ledger-append-input.v1`. Each record contains an RFC 3339 timestamp, objective, and optional changes, decisions, verification, commits, artifacts, blockers, and next action. Multiple entries on one date append to the same bounded 1 MiB daily Markdown file without rewriting retained bytes.

Reindex scans only `STATUS.md`, `metadata.json`, and valid `YYYY-MM-DD.md` files under the selected project. It validates every daily record and atomically replaces generated metadata. It does not repair corrupt authoritative files.

### Manage tasks

```sh
derbyd --config /absolute/config.json tasks put --template > task.json
derbyd --config /absolute/config.json tasks put --file /absolute/task.json
derbyd --config /absolute/config.json tasks list
derbyd --config /absolute/config.json tasks remove task_20260712aa01bb01
```

Task input uses `derby.task-input.v1` and the frozen task ID, project ID, title, state, priority, and timestamp fields. `put` creates or updates a task while preserving its original `created_at` and project association.

Automations remain display-only in v1. Stage 6 reads validated records from `automations.json`; it does not schedule or execute them.

## Authenticated read API

All routes require the owner bearer credential and return frozen success/error envelopes:

```text
GET /api/v1/projects
GET /api/v1/projects/{projectId}
GET /api/v1/projects/{projectId}/status
GET /api/v1/projects/{projectId}/ledger
GET /api/v1/projects/{projectId}/ledger/{entryDate}
GET /api/v1/projects/{projectId}/tasks
GET /api/v1/projects/{projectId}/automations
```

Collection routes use normal Derby `page_size` and opaque `page_token` pagination. The ledger-entry response returns the exact authenticated daily Markdown bytes. Automation API records always use `mode: display_only`; their optional `status` reflects the stored enabled, disabled, or paused display state.

## Authoritative project context

Every newly submitted project job, including an explicit retry, snapshots:

- the exact persisted project record;
- parsed authoritative `STATUS.md` state;
- all non-done tasks, sorted by task ID;
- the verified canonical source root;
- a bounded read-only Git status projection: repository presence, branch, HEAD SHA, and dirty state.

Derby serializes this package as canonical JSON, computes SHA-256 over those exact bytes, and persists the hash plus JSON in a job-linked `project_context` status message in the same catalog transaction as the job and prompt. The runtime prompt receives that exact stored message. Session resumes receive the fresh job context and current request without replaying hidden or terminal text. A retry takes a new snapshot rather than silently reusing stale project state.

The internal Git probe has a five-second timeout and bounded stdout/stderr. It runs an approved absolute Git executable with argument arrays, no shell, no optional locks, prompts, askpass, pager, global/system config, hooks, fsmonitor, external diff, or submodule recursion. This is only the minimal Git state required for Stage 6 context. Confined source browsing and the public status/diff/branch/log API remain Stage 7 work.

## Startup and runtime failure behavior

Before serving, Derby validates normal catalogs, then verifies every registered canonical root and root hash, every active ledger and generated metadata hash, the audit stream, and all task/automation references. Corruption prevents `/api` from serving. Health also rechecks project state and reports degraded without exposing sensitive paths.

A complete day/status append with stale metadata remains fail-closed until explicit local `ledger reindex`. Mid-record, malformed, unsafe, or hash-contradictory content is never repaired automatically.

If power loss leaves a valid initialized ledger before its project catalog commit, rerun the exact `projects add` command: Derby verifies the orphan ledger's project ID, canonical source root, and root hash before rolling the catalog forward. If the multi-catalog removal committed before ledger archival, rerun `projects remove <slug>` to validate and archive that orphan. These two explicit recovery paths bypass only the cross-ledger startup check; normal catalog, permission, and state-root validation still applies.
