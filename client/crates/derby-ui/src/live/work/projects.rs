use super::*;
use crate::work::{Activity, Automation, Detail, LedgerEntry, LedgerEntryRef, Task, TaskState};

pub(super) fn start(
    host: &LiveHost,
    project_id: String,
    work: &mut Work,
    view: &View,
    page_token: Option<wire::PageToken>,
) -> Pending {
    match view {
        View::Source(route) => source::start(host, project_id, &mut work.source, route, page_token),
        View::Git(route) => git::start(host, project_id, route, page_token),
        View::Overview => {
            work.activity = Some(Activity::default());
            host.request(Method::ProjectsGet, wire::ProjectsGetParams { project_id })
        }
        View::Ledger(Some(date)) if page_token.is_none() => host.request(
            Method::ProjectsGetLedger,
            wire::ProjectsGetLedgerParams {
                project_id,
                date: date.to_string(),
            },
        ),
        View::Ledger(_) => host.request(
            Method::ProjectsListLedger,
            wire::ProjectsListLedgerParams {
                project_id,
                page_token,
                page_size: None,
            },
        ),
        View::Tasks => host.request(
            Method::ProjectsListTasks,
            wire::ProjectsListTasksParams {
                project_id,
                page_token,
                page_size: None,
            },
        ),
        View::Automations => host.request(
            Method::ProjectsListAutomations,
            wire::ProjectsListAutomationsParams {
                project_id,
                page_token,
                page_size: None,
            },
        ),
    }
}

fn state(state: wire::TaskState) -> TaskState {
    match state {
        wire::TaskState::Open => TaskState::Open,
        wire::TaskState::Blocked => TaskState::Blocked,
        wire::TaskState::InProgress => TaskState::InProgress,
        wire::TaskState::Done => TaskState::Done,
    }
}

// The contract has no totals. Fold pages without retaining their rows or moving the reader's cursor.
fn count(
    host: &LiveHost,
    project_id: String,
    work: &mut Work,
    r: CallResult,
) -> Result<Option<Pending>, Failure> {
    let activity = work.activity.as_mut().unwrap();
    let (current, next, token) = match r {
        CallResult::ProjectsListLedger(p) => {
            activity.ledger += p.items.len();
            (
                View::Ledger(None),
                Some(View::Tasks),
                p.page.next_page_token,
            )
        }
        CallResult::ProjectsListTasks(p) => {
            for t in p.items {
                activity.tasks[state(t.state) as usize] += 1;
            }
            (View::Tasks, Some(View::Automations), p.page.next_page_token)
        }
        CallResult::ProjectsListAutomations(p) => {
            activity.automations += p.items.len();
            (View::Automations, None, p.page.next_page_token)
        }
        _ => return Err(Failure::Unconfirmed),
    };
    let view = if token.is_some() { Some(current) } else { next };
    Ok(view.map(|v| {
        start(
            host,
            project_id,
            work,
            &v,
            token.map(|v| wire::PageToken(v.to_string())),
        )
    }))
}

pub(super) fn apply(
    host: &LiveHost,
    project: &mut Project,
    r: CallResult,
    append: bool,
) -> Result<Option<Pending>, Failure> {
    let work = &mut project.work;
    let project_id = project.id.clone();
    match r {
        CallResult::ProjectsGet(p) if *p.id == project_id => {
            project.name = p.name.to_string();
            project.path = p.source_path_display.to_string();
            work.detail = Some(Detail {
                created_at: p.created_at.0,
                updated_at: p.updated_at.0,
                status_summary: p.status_summary.map(|s| s.to_string()),
                git_head_sha: p.git_head_sha.map(|s| s.to_string()),
            });
            return Ok(Some(host.request(
                Method::ProjectsStatus,
                wire::ProjectsStatusParams { project_id },
            )));
        }
        CallResult::ProjectsStatus(p) if *p.project_id == project_id => {
            let detail = work.detail.as_mut().unwrap();
            let mut summary = format!("{} · {} priority", p.state, p.priority);
            if let Some(focus) = p
                .focus
                .map(|s| s.to_string())
                .or_else(|| detail.status_summary.take())
            {
                summary.push_str(&format!("\n{focus}"));
            }
            for action in p.next_actions {
                summary.push_str(&format!("\nNext: {action}"));
            }
            detail.status_summary = Some(summary);
            return Ok(Some(start(
                host,
                project_id,
                work,
                &View::Ledger(None),
                None,
            )));
        }
        r if work.tab == Tab::Overview => return count(host, project_id, work, r),
        CallResult::ProjectsListLedger(p) => {
            let index = work.ledger.items.len();
            page(
                &mut work.ledger,
                append,
                p.page,
                p.items.into_iter().map(|entry| LedgerEntryRef {
                    date: entry.date,
                    objective: entry.objective.map(|s| s.to_string()),
                    updated_at: entry.updated_at.0,
                }),
            );
            if work.date.is_some() {
                work.date = work.ledger.items.get(index).map(|entry| entry.date);
            }
        }
        CallResult::ProjectsGetLedger(p)
            if *p.project_id == project_id && work.date == Some(p.date) =>
        {
            work.entries.clear();
            work.entries.insert(
                p.date,
                LedgerEntry {
                    markdown: p.markdown,
                    updated_at: p.updated_at.0,
                },
            );
        }
        CallResult::ProjectsListTasks(p) => page(
            &mut work.tasks,
            append,
            p.page,
            p.items.into_iter().map(|t| Task {
                id: t.id.to_string(),
                title: t.title.to_string(),
                state: state(t.state),
                priority: t.priority.map(|v| v.to_string()),
                created_at: t.created_at.0,
                updated_at: t.updated_at.0,
            }),
        ),
        CallResult::ProjectsListAutomations(p) => page(
            &mut work.automations,
            append,
            p.page,
            p.items.into_iter().map(|a| Automation {
                id: a.id.to_string(),
                name: a.name.to_string(),
                mode: a.mode.to_string(),
                status: a.status.map(|v| v.to_string()),
            }),
        ),
        _ => return Err(Failure::Unconfirmed),
    }
    Ok(None)
}
