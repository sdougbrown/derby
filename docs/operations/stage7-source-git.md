# Stage 7 confined source and read-only Git

Stage 7 exposes authenticated, read-only inspection for registered project roots. It does not add source edits, staging, commits, remote access, or approval execution; those remain Stage 8 boundaries.

## Routes

All routes require the owner bearer credential and frozen v1 envelopes:

```text
GET  /api/v1/projects/{projectId}/source/entries?path=&page_size=&page_token=
GET  /api/v1/projects/{projectId}/source/file?path=<relative-file>
POST /api/v1/projects/{projectId}/source/search
GET  /api/v1/projects/{projectId}/git/status
GET  /api/v1/projects/{projectId}/git/diff?scope=working|staged&path=<optional-relative-path>
GET  /api/v1/projects/{projectId}/git/branches
GET  /api/v1/projects/{projectId}/git/log?page_size=&page_token=
```

The source search body is strict JSON:

```json
{
  "mode": "literal",
  "query": "needle",
  "path": "optional/subtree",
  "file_glob": "*.go"
}
```

`mode` is `literal` or Go RE2 `regex`; shell regular expressions and subprocess search tools are not used.

## Source confinement

Derby revalidates the registered canonical root and its path hash before each source operation. The browser opens that root with Go's descriptor-rooted `os.Root`, checks every relative component with `Lstat`, rejects symbolic links, and verifies the opened descriptor against the final path identity. `os.Root` also prevents a component-swap race from resolving outside the opened root. Only regular files and directories are exposed; sockets, devices, and FIFOs are omitted and refused without opening them.

Paths must be normalized project-relative UTF-8 with no absolute prefix, backslash, empty component, control character, `.` or `..`. The frozen forbidden segments and credential prefixes are enforced at every depth:

```text
.git  node_modules  dist  build  vendor  Pods  DerivedData
.build  .gradle  .ssh  .aws  .env  .npmrc  .pypirc  .netrc
.env.*
```

Directory listings omit forbidden, symlink, and special entries. A direct request for one returns `422 path_not_allowed`; a missing allowed path returns `404 not_found`.

## Text and search bounds

Source file previews accept only regular UTF-8 text without NUL bytes. The effective file limit is the lower of `limits.source.max_text_file_bytes` and the frozen 1 MiB response limit. Larger files return `422 content_too_large`; binary/non-UTF-8 content returns `422 path_not_allowed`. Derby hashes and reads the opened descriptor, then rejects a size, modification-time, or identity change instead of returning mixed bytes.

Search:

- runs in-process with a two-second request deadline;
- examines at most 10,000 allowed entries and 64 directory levels;
- reads one bounded file at a time;
- skips oversized, binary, raced, and forbidden files;
- returns at most the lower of `limits.source.max_search_matches` and the frozen 200-match wire limit;
- caps each returned line at 8,192 Unicode characters;
- reports `timed_out` and `limit_hit` rather than returning unbounded partial state.

An invalid regex or glob returns `422 invalid_search_pattern`.

## Sanitized Git runner

Git reads are serialized by canonical project root and run only through the regular, non-symlink `/usr/bin/git`. Derby verifies the project and `.git` filesystem identities before and after each operation. A normal `.git` directory and a bounded owner-controlled worktree pointer file are accepted; `.git` symlinks and special files are refused.

The command environment is replaced rather than inherited. Commands use argument arrays—never a shell—and enforce operation-specific five- or ten-second timeouts, bounded stdout/stderr, and fixed configuration overrides. The runner disables or neutralizes:

- system/global configuration and interactive credential prompts;
- askpass, pagers, color, and optional locks;
- hooks and fsmonitor;
- external diff, interactive diff filters, and textconv;
- untracked cache and submodule recursion.

Git status uses NUL-delimited porcelain v2 so whitespace and option-like names cannot alter parsing. Paths are passed only after `--` and through the same sensitive-path policy. Unsafe/control-character names and credential paths are omitted, while the aggregate `dirty` bit still reflects hidden changes. Diff text is UTF-8 sanitized and capped at 1 MiB with `truncated: true`. Log authors and subjects are UTF-8/control sanitized and bounded to their frozen schema maxima. No stderr or local configuration content is returned to clients.

A missing/unusable repository maps to `422 capability_unavailable` on status/diff and `404 not_found` on branches/log, matching the frozen operation matrices. Invalid diff scope is `400 invalid_request`; a forbidden diff path is `422 path_not_allowed`.

## Remaining mutation boundary

Stage 7 never writes a source file, index, ref, commit, or repository configuration. `PATCH .../source/file`, approval records/execution, stage/unstage, and unsigned local commits remain unimplemented until Stage 8 can enforce optimistic hashes, immutable approval context, stale-state checks, audit records, and separate approve/execute actions.
