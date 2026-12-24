use super::{CallResult, Failure, LiveHost, Method, Pending, page, wire};
use crate::work::{Work, Worktree, git::*};

#[derive(PartialEq)]
pub(super) enum View {
    Status,
    Diff(DiffRequest),
    Branches,
    Log,
    Worktrees,
}

impl View {
    pub(super) fn current(git: &Git) -> Self {
        match git.section {
            Section::Status => git.selected.clone().map_or(Self::Status, Self::Diff),
            Section::Branches => Self::Branches,
            Section::Log => Self::Log,
            Section::Worktrees => Self::Worktrees,
        }
    }
}

fn scope(s: Scope) -> wire::DiffScope {
    match s {
        Scope::Working => wire::DiffScope::Working,
        Scope::Staged => wire::DiffScope::Staged,
    }
}

pub(super) fn start(
    host: &LiveHost,
    project_id: String,
    worktree: Option<String>,
    view: &View,
    page_token: Option<wire::PageToken>,
) -> Pending {
    match view {
        View::Status => host.request(
            Method::GitStatus,
            wire::GitStatusParams {
                project_id,
                worktree_id: super::wire_worktree_id(worktree),
            },
        ),
        View::Diff(request) => host.request(
            Method::GitDiff,
            wire::GitDiffParams {
                project_id,
                path: request.path.clone(),
                scope: scope(request.scope).to_string(),
                worktree_id: super::wire_worktree_id(worktree),
            },
        ),
        View::Branches => host.request(
            Method::GitBranches,
            wire::GitBranchesParams {
                project_id,
                worktree_id: super::wire_worktree_id(worktree),
            },
        ),
        View::Log => host.request(
            Method::GitLog,
            wire::GitLogParams {
                project_id,
                page_token,
                page_size: None,
                worktree_id: super::wire_worktree_id(worktree),
            },
        ),
        View::Worktrees => host.request(
            Method::GitWorktrees,
            wire::GitWorktreesParams { project_id },
        ),
    }
}

pub(super) fn worktree_models(items: Vec<wire::GitWorktree>) -> Vec<Worktree> {
    items
        .into_iter()
        .map(|item| Worktree {
            id: item.id.to_string(),
            name: item.name.to_string(),
            path_display: item.path_display.to_string(),
            branch: item.branch.map(|branch| branch.to_string()),
            head_sha: item.head_sha.to_string(),
            is_main: item.is_main,
            dirty: item.dirty,
            modified_count: item.modified_count,
            untracked_count: item.untracked_count,
            merged: item.merged,
            prunable: item.prunable,
        })
        .collect()
}

fn path(p: wire::GitPathStatus) -> PathStatus {
    PathStatus {
        path: p.path.to_string(),
        status: p.status.to_string(),
    }
}

pub(super) fn apply(
    work: &mut Work,
    view: &View,
    r: CallResult,
    append: bool,
) -> Result<Option<Pending>, Failure> {
    match (view, r) {
        (View::Status, CallResult::GitStatus(p)) => {
            work.git.status = Some(Status {
                head: Head {
                    branch: p.head.branch.to_string(),
                    commit_sha: p.head.commit_sha.to_string(),
                    dirty: p.head.dirty,
                },
                staged: p.staged.into_iter().map(path).collect(),
                unstaged: p.unstaged.into_iter().map(path).collect(),
                untracked: p.untracked.into_iter().map(|p| p.to_string()).collect(),
            });
        }
        (View::Diff(request), CallResult::GitDiff(p))
            if p.scope == scope(request.scope)
                && p.path.as_ref().map(|v| v.to_string()) == request.path =>
        {
            work.git.diffs.clear();
            work.git.diffs.insert(
                request.clone(),
                Diff::new(p.head_sha.to_string(), p.text.to_string(), p.truncated).into(),
            );
        }
        (View::Branches, CallResult::GitBranches(p)) => {
            work.git.branches = Branches {
                current: p.current.to_string(),
                items: p
                    .items
                    .into_iter()
                    .map(|b| Branch {
                        name: b.name.to_string(),
                        is_head: b.is_head,
                        last_commit_sha: b.last_commit_sha.to_string(),
                    })
                    .collect(),
            };
        }
        (View::Log, CallResult::GitLog(p)) => page(
            &mut work.git.log,
            append,
            p.page,
            p.items.into_iter().map(|e| LogEntry {
                commit_sha: e.commit_sha.to_string(),
                subject: e.subject.to_string(),
                author_name: e.author_name.map(|n| n.to_string()),
                committed_at: e.committed_at.0,
            }),
        ),
        (View::Worktrees, CallResult::GitWorktrees(p)) => {
            work.worktrees = worktree_models(p.items);
        }
        _ => return Err(Failure::Unconfirmed),
    }
    Ok(None)
}
