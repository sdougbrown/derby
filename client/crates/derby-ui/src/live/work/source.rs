use super::{CallResult, Failure, LiveHost, Method, Pending, page, wire};
use crate::work::source::*;

#[derive(PartialEq)]
pub(super) enum View {
    Directory(String),
    Search {
        directory: String,
        query: String,
        regex: bool,
        glob: String,
    },
    File(String),
    Save(String),
    Latest(String),
}
impl View {
    pub(super) fn current(source: &Source) -> Option<Self> {
        if let Some(path) = &source.selected {
            return Some(match &source.editor {
                Some(e) if e.saving => Self::Save(path.clone()),
                Some(e) if e.refreshing => Self::Latest(path.clone()),
                _ => Self::File(path.clone()),
            });
        }
        if source.due.is_some() {
            return None;
        }
        let directory = source.directory.clone();
        Some(if source.query.text.is_empty() {
            Self::Directory(directory)
        } else {
            Self::Search {
                directory,
                query: source.query.text.clone(),
                regex: source.regex,
                glob: source.glob.text.clone(),
            }
        })
    }
}

pub(super) fn start(
    host: &LiveHost,
    project_id: String,
    worktree: Option<String>,
    source: &mut Source,
    view: &View,
    page_token: Option<wire::PageToken>,
) -> Pending {
    source.live = true;
    match view {
        View::Directory(path) => {
            if page_token.is_none() {
                source.directories.clear();
            }
            host.request(
                Method::SourceList,
                wire::SourceListParams {
                    project_id,
                    path: Some(path.clone()),
                    page_token,
                    page_size: None,
                    worktree_id: super::wire_worktree_id(worktree),
                },
            )
        }
        View::File(path) | View::Latest(path) => {
            if matches!(view, View::File(_)) && !source.editor.as_ref().is_some_and(Editor::dirty) {
                source.editor = None;
            }
            host.request(
                Method::SourceRead,
                wire::SourceReadParams {
                    project_id,
                    path: path.clone(),
                    worktree_id: super::wire_worktree_id(worktree),
                },
            )
        }
        View::Search {
            directory,
            query,
            regex,
            glob,
        } => host.request(
            Method::SourceSearch,
            wire::SourceSearchParams {
                project_id,
                path: (!directory.is_empty()).then(|| directory.clone()),
                query: query.clone(),
                mode: if *regex { "regex" } else { "literal" }.into(),
                file_glob: (!glob.is_empty()).then(|| glob.clone()),
                worktree_id: super::wire_worktree_id(worktree),
            },
        ),
        View::Save(_) => {
            let patch = source.editor.as_ref().unwrap().attempt.as_ref().unwrap();
            host.request(
                Method::SourcePatch,
                wire::SourcePatchParams {
                    project_id,
                    path: patch.path.clone(),
                    original_sha256: patch.original_sha256.clone(),
                    new_text: patch.new_text.clone(),
                    idempotency_key: wire::IdempotencyKey(patch.idempotency_key.clone()),
                    worktree_id: super::wire_worktree_id(worktree),
                },
            )
        }
    }
}

fn refusal(error: Failure) -> PatchError {
    use PatchError::*;
    let code = match error {
        Failure::Server { code, .. } => code,
        Failure::Unconfirmed => return ExecutionUncertain,
        Failure::Unavailable => return ServiceUnavailable,
    };
    match code.as_str() {
        "stale_content" => StaleContent,
        "invalid_request" => InvalidRequest,
        "invalid_idempotency_key" => InvalidIdempotencyKey,
        "idempotency_key_conflict" => IdempotencyKeyConflict,
        "not_found" => NotFound,
        "request_too_large" => RequestTooLarge,
        "content_too_large" => ContentTooLarge,
        "path_not_allowed" => PathNotAllowed,
        "execution_uncertain" => ExecutionUncertain,
        _ => ServiceUnavailable,
    }
}

pub(super) fn apply(
    source: &mut Source,
    view: &View,
    reply: Result<CallResult, Failure>,
    append: bool,
) -> Result<Option<Pending>, Failure> {
    match view {
        View::Directory(path) => {
            let CallResult::SourceList(p) = reply? else {
                return Err(Failure::Unconfirmed);
            };
            page(
                source.directories.entry(path.clone()).or_default(),
                append,
                p.page,
                p.items.into_iter().map(|e| SourceEntry {
                    path: e.path.to_string(),
                    name: e.name.to_string(),
                    directory: e.kind == wire::SourceEntryKind::Directory,
                    size_bytes: e.size_bytes,
                    modified_at: e.modified_at.map(|t| t.0),
                }),
            );
        }
        View::Search { .. } => {
            let CallResult::SourceSearch(p) = reply? else {
                return Err(Failure::Unconfirmed);
            };
            source.results = Some(Ok(SearchResult {
                timed_out: p.timed_out,
                limit_hit: p.limit_hit,
                matches: p
                    .matches
                    .into_iter()
                    .map(|m| SearchMatch {
                        path: m.path.to_string(),
                        line: m.line.get() as usize,
                        column: m.column.get() as usize,
                        text: m.text.to_string(),
                    })
                    .collect(),
            }));
        }
        View::File(path) | View::Latest(path) => {
            let file = reply.and_then(|r| match r {
                CallResult::SourceRead(p) if *p.path == *path => Ok(SourceRead {
                    path: path.clone(),
                    preview_text: p.preview_text.to_string(),
                    sha256: p.sha256.to_string(),
                    size_bytes: p.size_bytes as u64,
                    line_count: p.line_count.map(|n| n as u64),
                    media_type: p.media_type.to_string(),
                    truncated: p.truncated,
                    updated_at: None,
                }),
                _ => Err(Failure::Unconfirmed),
            });
            if let Some(editor) = &mut source.editor {
                editor.latest = Some(file.map_err(Failure::read));
                editor.expanded = true;
                editor.refreshing = false;
            } else {
                source.editor = Some(Editor::new(file?, source.line));
            }
        }
        View::Save(path) => {
            let patch = source.editor.as_ref().unwrap().attempt.clone().unwrap();
            let result = match reply {
                Ok(CallResult::SourcePatch(p)) if *p.path == *path => Ok(PatchResult {
                    path: path.clone(),
                    sha256: p.sha256.to_string(),
                    size_bytes: p.size_bytes as u64,
                    updated_at: p.updated_at.0,
                    idempotency_replayed: p.idempotency_replayed,
                    audit_record_id: p.audit_record_id.map(|v| v.to_string()),
                }),
                Ok(_) => Err(PatchError::ExecutionUncertain),
                Err(error) => Err(refusal(error)),
            };
            source.complete(patch, result);
        }
    }
    Ok(None)
}
