//! A receiver is a request generation. Leaving a view drops its receiver;
//! no completion can be picked up by the next visit, even to the same path.
use super::{Core, Input, LiveHost, mpsc};
mod git;
mod projects;
mod source;
use crate::{
    model::Project,
    work::{Fetch, Pages, ReadError, Tab, Work},
};
use derby_link::{CallError, Link, SubmitError, Ticket};
use derby_wire::derby as wire;
use derby_wire::{CallResult, Method};
use mpsc::TryRecvError;

pub(super) struct Request {
    method: Method,
    params: Box<dyn FnOnce() -> serde_json::Value + Send>,
    reply: mpsc::Sender<Result<Ticket, SubmitError>>,
}

impl Request {
    pub(super) fn submit<L: Link>(self, driver: &mut Core<L>) {
        let _ = self
            .reply
            .send(driver.request(self.method, (self.params)()));
    }
}

pub(super) enum Pending {
    Submitted(mpsc::Receiver<Result<Ticket, SubmitError>>),
    Sent(Ticket),
}

impl LiveHost {
    pub(super) fn request(
        &self,
        method: Method,
        params: impl serde::Serialize + Send + 'static,
    ) -> Pending {
        let (reply, rx) = mpsc::channel();
        self.send(Input::Request(Request {
            method,
            params: Box::new(move || serde_json::to_value(params).expect("wire params")),
            reply,
        }));
        Pending::Submitted(rx)
    }
}

pub(super) enum Failure {
    Server {
        code: String,
        detail: String,
        /// The error's `data.detail`, where a refusal carries its extra JSON.
        payload: Option<String>,
    },
    Unavailable,
    Unconfirmed,
}

impl Failure {
    /// The refusal's allowlisted error code, when the host sent one.
    pub(super) fn code(&self) -> Option<&str> {
        match self {
            Self::Server { code, .. } => Some(code),
            _ => None,
        }
    }

    /// The refusal's `data.detail`, where a version conflict carries the
    /// current summary and version as compact JSON.
    pub(super) fn payload(&self) -> Option<&str> {
        match self {
            Self::Server { payload, .. } => payload.as_deref(),
            _ => None,
        }
    }
}

impl Pending {
    pub(super) fn poll(&mut self) -> Option<Result<CallResult, Failure>> {
        if let Self::Submitted(rx) = self {
            match rx.try_recv() {
                Ok(Ok(ticket)) => *self = Self::Sent(ticket),
                Err(TryRecvError::Empty) => return None,
                Ok(Err(SubmitError::FrameTooLarge)) => {
                    return Some(Err(Failure::Server {
                        code: "request_too_large".into(),
                        detail: String::new(),
                        payload: None,
                    }));
                }
                _ => return Some(Err(Failure::Unavailable)),
            }
        }
        let Self::Sent(ticket) = self else {
            unreachable!()
        };
        Some(match ticket.result.try_recv() {
            Err(TryRecvError::Empty) => return None,
            Ok(Ok(result)) => Ok(result),
            Ok(Err(CallError::Server(error))) => {
                let (code, payload) = match error.data {
                    Some(data) => (data.code.to_string(), data.detail),
                    None => (String::new(), None),
                };
                Err(Failure::Server {
                    code,
                    detail: error.message,
                    payload,
                })
            }
            _ => Err(Failure::Unconfirmed),
        })
    }
}

#[derive(PartialEq)]
enum View {
    Overview,
    Ledger(Option<chrono::NaiveDate>),
    Tasks,
    Automations,
    Source(source::View),
    Git(git::View),
    Worktrees,
}

impl View {
    fn current(work: &Work) -> Option<Self> {
        Some(match work.tab {
            Tab::Overview => Self::Overview,
            Tab::Ledger => Self::Ledger(work.date),
            Tab::Tasks => Self::Tasks,
            Tab::Automations => Self::Automations,
            Tab::Source => Self::Source(source::View::current(&work.source)?),
            Tab::Git => match git::View::current(&work.git) {
                Some(view) => Self::Git(view),
                None => Self::Worktrees,
            },
        })
    }
}

fn start(
    host: &LiveHost,
    project_id: String,
    worktree_id: Option<String>,
    work: &mut Work,
    view: &View,
    page_token: Option<wire::PageToken>,
) -> Pending {
    match view {
        View::Source(route) => source::start(
            host,
            project_id,
            worktree_id,
            &mut work.source,
            route,
            page_token,
        ),
        View::Git(route) => git::start(host, project_id, worktree_id, route, page_token),
        View::Overview => {
            work.activity = Some(crate::work::Activity::default());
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
        View::Worktrees => unreachable!("worktrees uses Controller::worktrees_pending"),
    }
}

pub(super) fn wire_worktree_id<T: TryFrom<String>>(value: Option<String>) -> Option<T> {
    value.and_then(|value| T::try_from(value).ok())
}

#[derive(Default)]
pub(crate) struct Controller {
    current: Option<(String, Option<String>, View)>,
    pending: Option<Pending>,
    worktrees_pending: Option<Pending>,
    worktrees_project: Option<String>,
    worktrees_failed: bool,
    token: Option<String>,
}

impl Controller {
    pub fn poll(&mut self, host: &LiveHost, project: Option<&mut Project>) -> bool {
        let Some((project, view)) = project.and_then(|p| View::current(&p.work).map(|v| (p, v)))
        else {
            *self = Self::default();
            return false;
        };
        let worktree_id = project.work.worktree_id.clone();
        let changed = self.current.as_ref().is_none_or(|(id, worktree, last)| {
            id != &project.id || worktree != &worktree_id || last != &view
        });
        let mut updated = false;
        if changed || matches!(project.work.fetch, Fetch::Refresh | Fetch::More(_)) {
            let previous = self
                .current
                .as_ref()
                .filter(|(id, _, _)| id == &project.id)
                .map(|(_, _, v)| v);
            // Only a Save press in this file may submit. A displaced ticket has an unknown outcome.
            if let View::Source(source::View::Save(path)) = &view
                && !matches!(previous, Some(View::Source(source::View::File(last))) if last==path)
            {
                let editor = project.work.source.editor.as_mut().unwrap();
                editor.saving = false;
                editor.error = Some(crate::work::source::PatchError::ExecutionUncertain);
                self.pending = None;
                self.current = View::current(&project.work)
                    .map(|v| (project.id.clone(), worktree_id.clone(), v));
                project.work.fetch = Fetch::Ready;
                return true;
            }
            if view == View::Ledger(None) && matches!(previous, Some(View::Ledger(Some(_)))) {
                self.current = Some((project.id.clone(), worktree_id.clone(), view));
                self.pending = None;
                project.work.fetch = Fetch::Ready;
                return true;
            }
            let entering_project = self.worktrees_project.as_deref() != Some(project.id.as_str());
            let retrying_worktrees = view == View::Worktrees
                && (matches!(project.work.fetch, Fetch::Refresh)
                    || (self.worktrees_failed && self.worktrees_pending.is_none()));
            if entering_project || retrying_worktrees {
                self.worktrees_pending = Some(host.request(
                    Method::GitWorktrees,
                    wire::GitWorktreesParams {
                        project_id: project.id.clone(),
                    },
                ));
                self.worktrees_project = Some(project.id.clone());
                self.worktrees_failed = false;
            }
            if view == View::Worktrees {
                self.pending = None;
                self.token = None;
                self.current = Some((project.id.clone(), worktree_id, view));
                project.work.fetch = if self.worktrees_pending.is_some() {
                    Fetch::Loading
                } else {
                    Fetch::Ready
                };
                return true;
            }
            self.token = match &project.work.fetch {
                Fetch::More(token) if !changed => Some(token.clone()),
                _ => None,
            };
            self.pending = Some(start(
                host,
                project.id.clone(),
                worktree_id.clone(),
                &mut project.work,
                &view,
                self.token.clone().map(wire::PageToken),
            ));
            self.current = Some((project.id.clone(), worktree_id, view));
            project.work.fetch = Fetch::Loading;
            return true;
        }
        if let Some(reply) = self.worktrees_pending.as_mut().and_then(Pending::poll) {
            self.worktrees_pending = None;
            match reply {
                Ok(CallResult::GitWorktrees(p)) => {
                    self.worktrees_failed = false;
                    project.work.worktrees = git::worktree_models(p.items);
                    if view == View::Worktrees {
                        project.work.fetch = Fetch::Ready;
                    }
                }
                Err(error) => {
                    self.worktrees_failed = true;
                    if view == View::Worktrees {
                        project.work.fetch = Fetch::Failed(error.read(), None);
                    }
                }
                _ => {
                    self.worktrees_failed = true;
                }
            }
            updated = true;
        }
        let Some(reply) = self.pending.as_mut().and_then(Pending::poll) else {
            return updated;
        };
        self.pending = None;
        let result = match &view {
            View::Git(route) => {
                reply.and_then(|r| git::apply(&mut project.work, route, r, self.token.is_some()))
            }
            View::Source(route) => {
                source::apply(&mut project.work.source, route, reply, self.token.is_some())
            }
            _ => reply.and_then(|r| projects::apply(host, project, r, self.token.is_some())),
        };
        let work = &mut project.work;
        match result {
            Ok(Some(next)) => self.pending = Some(next),
            Ok(None)
                if work.tab == Tab::Source
                    && work.source.editor.as_ref().is_some_and(|e| !e.refreshing) =>
            {
                self.current =
                    View::current(work).map(|v| (project.id.clone(), work.worktree_id.clone(), v));
                work.fetch = Fetch::Ready;
            }
            Ok(None) if View::current(work).as_ref() != Some(&view) => {
                return self.poll(host, Some(project));
            }
            Ok(None) => work.fetch = Fetch::Ready,
            Err(error) => {
                let error = error.read();
                if matches!(error, ReadError::InvalidPagination(_)) {
                    self.token = None;
                }
                work.fetch = Fetch::Failed(error, self.token.clone());
            }
        }
        true
    }
}

fn page<T>(pages: &mut Pages<T>, append: bool, data: wire::Page, items: impl Iterator<Item = T>) {
    if !append {
        pages.items.clear();
    }
    pages.items.extend(items);
    pages.next_page_token = data.next_page_token.map(|v| v.to_string());
}

impl Failure {
    pub(super) fn read(self) -> ReadError {
        use ReadError::*;
        let Self::Server { code, detail, .. } = self else {
            return ServiceUnavailable("Check the connection and try again.".into());
        };
        let detail = detail.trim().to_string();
        let message = |fallback: &str| {
            if detail.is_empty()
                || detail == fallback
                || matches!(
                    detail.as_str(),
                    "Service unavailable" | "Capability unavailable"
                )
            {
                fallback.to_string()
            } else {
                detail.clone()
            }
        };
        match code.as_str() {
            "not_found" => NotFound("Check the project or path.".into()),
            "invalid_pagination" => InvalidPagination("Reload from the first page.".into()),
            "path_not_allowed" => PathNotAllowed("Choose another path.".into()),
            "capability_unavailable" => {
                CapabilityUnavailable(message("Check the host configuration."))
            }
            "invalid_search_pattern" => {
                InvalidSearchPattern("Check the query and file glob.".into())
            }
            "invalid_request" => InvalidRequest("Check the request and try again.".into()),
            "request_too_large" => RequestTooLarge("Shorten the request.".into()),
            "content_too_large" => ContentTooLarge("Choose a smaller file.".into()),
            _ => ServiceUnavailable(message("Try again in a moment.")),
        }
    }
}
