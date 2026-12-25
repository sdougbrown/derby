//! Worktree lifecycle requests (list, create, remove):
//! one controller owns the in-flight request so stale tickets cannot leak
//! into a later action.
use super::LiveHost;
use super::work::{Failure, Pending};
use crate::model::{Action, NewSessionDraft, Project, with_working_dir};
use derby_wire::derby as wire;
use derby_wire::{CallResult, Method};
use std::collections::{BTreeMap, VecDeque};

pub(crate) enum Origin {
    Work,
    NewSession(Action),
}

struct CreatePending {
    project_id: String,
    origin: Origin,
    pending: Pending,
}

struct RemovePending {
    project_id: String,
    worktree_id: String,
    pending: Pending,
}

#[derive(Default)]
pub(crate) struct Controller {
    list_loaded: Option<String>,
    list_pending: Option<(String, Pending)>,
    refresh_list: bool,
    create: Option<CreatePending>,
    remove: Option<RemovePending>,
    prune: VecDeque<String>,
    prune_project: Option<String>,
}

impl Controller {
    fn request_list(&mut self, host: &LiveHost, project_id: &str) {
        self.list_pending = Some((
            project_id.to_string(),
            host.request(
                Method::GitWorktrees,
                wire::GitWorktreesParams {
                    project_id: project_id.to_string(),
                },
            ),
        ));
    }

    pub(crate) fn start_create(
        &mut self,
        host: &LiveHost,
        project_id: &str,
        name: wire::GitCreateWorktreeParamsName,
        branch: Option<wire::GitCreateWorktreeParamsBranch>,
        origin: Origin,
    ) -> Result<(), &'static str> {
        if self.create.is_some() {
            return Err("A worktree change is already in progress.");
        }
        let Ok(project_id_value) = wire::GitCreateWorktreeParamsProjectId::try_from(project_id)
        else {
            return Err("Invalid project ID.");
        };
        let pending = host.request(
            Method::GitCreateWorktree,
            wire::GitCreateWorktreeParams {
                project_id: project_id_value,
                name,
                branch,
                base_ref: None,
                run_hook: true,
            },
        );
        self.create = Some(CreatePending {
            project_id: project_id.to_string(),
            origin,
            pending,
        });
        Ok(())
    }

    pub(crate) fn start_remove(
        &mut self,
        host: &LiveHost,
        project_id: &str,
        worktree_id: &str,
        force: bool,
        delete_branch: bool,
    ) -> bool {
        if self.remove.is_some() {
            return false;
        }
        let Ok(project_value) = wire::GitRemoveWorktreeParamsProjectId::try_from(project_id) else {
            return false;
        };
        let Ok(worktree_value) = wire::GitRemoveWorktreeParamsWorktreeId::try_from(worktree_id)
        else {
            return false;
        };
        let pending = host.request(
            Method::GitRemoveWorktree,
            wire::GitRemoveWorktreeParams {
                project_id: project_value,
                worktree_id: worktree_value,
                force,
                delete_branch,
            },
        );
        self.remove = Some(RemovePending {
            project_id: project_id.to_string(),
            worktree_id: worktree_id.to_string(),
            pending,
        });
        true
    }

    pub(crate) fn request_refresh(&mut self) {
        self.refresh_list = true;
    }

    pub(crate) fn start_prune(&mut self, host: &LiveHost, project_id: &str, ids: Vec<String>) {
        if self.remove.is_some() || !self.prune.is_empty() {
            return;
        }
        self.prune_project = Some(project_id.to_string());
        self.prune.extend(ids);
        self.continue_prune(host, project_id);
    }

    fn continue_prune(&mut self, host: &LiveHost, project_id: &str) {
        if self.remove.is_some() || self.prune_project.as_deref() != Some(project_id) {
            return;
        }
        while let Some(id) = self.prune.pop_front() {
            if self.start_remove(host, project_id, &id, false, true) {
                return;
            }
        }
        self.prune_project = None;
    }

    pub(crate) fn poll(
        &mut self,
        host: &LiveHost,
        target: Option<&str>,
        projects: &mut BTreeMap<String, Project>,
        new_draft: &mut NewSessionDraft,
    ) -> Option<Action> {
        if let Some(project_id) = target {
            if self.list_pending.is_none()
                && (self.list_loaded.as_deref() != Some(project_id) || self.refresh_list)
            {
                self.request_list(host, project_id);
            }
        }
        if let Some((project_id, pending)) = self.list_pending.as_mut() {
            if let Some(outcome) = pending.poll() {
                let project_id = project_id.clone();
                self.list_pending = None;
                self.list_loaded = Some(project_id.clone());
                self.refresh_list = false;
                match outcome {
                    Ok(CallResult::GitWorktrees(result)) => {
                        if let Some(project) = projects.get_mut(&project_id) {
                            project.work.worktrees = super::work::worktree_models(result.items);
                            project.work.git.worktrees_error = None;
                        }
                    }
                    Err(error) => {
                        if let Some(project) = projects.get_mut(&project_id) {
                            project.work.git.worktrees_error = Some(error.read());
                        }
                    }
                    Ok(_) => {
                        if let Some(project) = projects.get_mut(&project_id) {
                            project.work.git.worktrees_error =
                                Some(crate::work::ReadError::ServiceUnavailable(
                                    "Could not load worktrees.".into(),
                                ));
                        }
                    }
                }
            }
        }

        if self.create.is_some() {
            let outcome = self
                .create
                .as_mut()
                .and_then(|create| create.pending.poll());
            if let Some(outcome) = outcome {
                let CreatePending {
                    project_id, origin, ..
                } = self.create.take().expect("checked create");
                match outcome {
                    Ok(CallResult::GitCreateWorktree(result)) => {
                        let worktree = super::work::worktree_models(vec![result.worktree])
                            .into_iter()
                            .next()
                            .expect("one worktree");
                        if let Some(project) = projects.get_mut(&project_id) {
                            if let Some(existing) = project
                                .work
                                .worktrees
                                .iter_mut()
                                .find(|item| item.id == worktree.id)
                            {
                                *existing = worktree.clone();
                            } else {
                                project.work.worktrees.push(worktree.clone());
                            }
                            project.work.git.new_worktree =
                                crate::work::git::NewWorktreeForm::default();
                        }
                        self.refresh_list = true;
                        if let Origin::NewSession(send) = origin {
                            new_draft.creating = false;
                            new_draft.worktree_creating = false;
                            new_draft.worktree_error = None;
                            let working_dir = format!("{project_id}:{}", worktree.id);
                            return Some(with_working_dir(send, working_dir));
                        }
                    }
                    other => {
                        let failure = other.err();
                        let message = failure_message(failure.as_ref());
                        match origin {
                            Origin::Work => {
                                if let Some(project) = projects.get_mut(&project_id) {
                                    project.work.git.new_worktree.creating = false;
                                    project.work.git.new_worktree.error = Some(message);
                                }
                            }
                            Origin::NewSession(_) => {
                                new_draft.creating = false;
                                new_draft.worktree_creating = false;
                                new_draft.error = Some(message.clone());
                                new_draft.worktree_error = Some(message);
                            }
                        }
                    }
                }
            }
        }

        if self.remove.is_some() {
            let outcome = self
                .remove
                .as_mut()
                .and_then(|remove| remove.pending.poll());
            if let Some(outcome) = outcome {
                let RemovePending {
                    project_id,
                    worktree_id,
                    ..
                } = self.remove.take().expect("checked remove");
                match outcome {
                    Ok(CallResult::GitRemoveWorktree(_)) => {
                        if let Some(project) = projects.get_mut(&project_id) {
                            project.work.worktrees.retain(|item| item.id != worktree_id);
                            if project.work.worktree_id.as_deref() == Some(worktree_id.as_str()) {
                                project.work.select_worktree(None);
                            }
                            project.work.git.remove_worktree = None;
                            project.work.git.worktree_notice = None;
                        }
                        self.refresh_list = true;
                        self.continue_prune(host, &project_id);
                    }
                    other => {
                        let failure = other.err();
                        let code = failure
                            .as_ref()
                            .and_then(Failure::code)
                            .unwrap_or_default()
                            .to_string();
                        let detail = failure
                            .as_ref()
                            .map(Failure::detail)
                            .unwrap_or_default()
                            .trim()
                            .to_string();
                        let message = failure_message(failure.as_ref());
                        self.prune.clear();
                        self.prune_project = None;
                        if let Some(project) = projects.get_mut(&project_id) {
                            let git = &mut project.work.git;
                            if let Some(removal) = git.remove_worktree.as_mut() {
                                if removal.worktree_id == worktree_id {
                                    removal.pending = false;
                                    match code.as_str() {
                                        "worktree_dirty" => {
                                            removal.force_offer = true;
                                            removal.busy = false;
                                            removal.error = Some(message);
                                        }
                                        "worktree_busy" => {
                                            removal.force_offer = false;
                                            removal.busy = true;
                                            removal.error = Some(if detail.is_empty() {
                                                "Stop live session(s) in this worktree first."
                                                    .into()
                                            } else {
                                                format!(
                                                    "Stop live session(s) in this worktree first. {detail}"
                                                )
                                            });
                                        }
                                        _ => {
                                            removal.busy = false;
                                            removal.error = Some(message);
                                        }
                                    }
                                }
                            } else {
                                git.worktree_notice = Some(message);
                            }
                        }
                    }
                }
            }
        }
        None
    }
}

fn failure_message(failure: Option<&Failure>) -> String {
    match failure {
        Some(Failure::Server { detail, .. }) => {
            let detail = detail.trim();
            if detail.is_empty() {
                "The request could not be completed.".into()
            } else {
                detail.to_string()
            }
        }
        Some(Failure::Unavailable) => "Could not reach the host. Try again.".into(),
        Some(Failure::Unconfirmed) => {
            "The outcome was not confirmed. Refresh and try again.".into()
        }
        None => "Unexpected worktree response.".into(),
    }
}
