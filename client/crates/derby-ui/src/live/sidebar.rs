use super::*;
use crate::model::{Action, Session};
use derby_link::{CallError, SubmitError, Ticket};
use derby_wire::{CallResult, Method, poo};
use serde_json::{Value, json};

#[derive(Default, Clone)]
pub(crate) struct Catalog {
    pub unread: BTreeMap<String, String>,
    pub sessions: BTreeMap<String, Session>,
    pub projects: BTreeMap<String, (String, String)>,
}
fn trim_path(path: &str) -> &str {
    let trimmed = path.trim_end_matches('/');
    if trimmed.is_empty() && path.starts_with('/') {
        "/"
    } else {
        trimmed
    }
}

fn matching_project(
    projects: &BTreeMap<String, (String, String)>,
    working_dir: &str,
) -> Option<String> {
    let working_dir = trim_path(working_dir);
    projects.iter().find_map(|(id, (_, path))| {
        (!working_dir.is_empty() && trim_path(path) == working_dir).then(|| id.clone())
    })
}

const CREATE_TIMEOUT: Duration = Duration::from_secs(15);
const CREATE_TIMEOUT_MESSAGE: &str =
    "Session was created, but did not become ready in time. Check the session list.";

struct PendingPrompt {
    session_id: Option<String>,
    prompt: String,
    reasoning: String,
    configured: bool,
    deadline: Option<Instant>,
}

fn create_request(
    working_dir: String,
    harness: String,
    model: String,
    reasoning: &str,
    placement: String,
) -> (Method, Value) {
    if harness == "poo" {
        let mut params = json!({"working_dir": working_dir});
        if !model.is_empty() {
            params["models"] = json!({"chat": model});
        }
        (Method::SessionCreate, params)
    } else {
        let mut params = json!({"harness": harness, "working_dir": working_dir});
        if !model.is_empty() {
            params["model"] = json!(model);
        }
        if !reasoning.is_empty() {
            params["thinking"] = json!(reasoning);
        }
        if !placement.is_empty() {
            params["placement"] = json!(placement);
        }
        (Method::HarnessCreate, params)
    }
}

#[derive(Default)]
pub(super) struct Sidebar {
    pub catalog: Arc<Catalog>,
    pub notice: Option<String>,
    pub creating: bool,
    pub create_error: Option<String>,
    pending_prompt: Option<PendingPrompt>,
    configure: Option<Ticket>,
    deferred_create: Option<(Method, Value)>,
    building: Catalog,
    page: Vec<poo::SessionRow>,
    next: Option<String>,
    pending: Option<(Method, Value)>,
    ticket: Option<(Ticket, Method, Value)>,
    select: Option<(String, bool)>,
    created: Option<String>,
    auto_title: Option<(String, String)>,
    refresh_again: bool,
    revision: Option<u64>,
    receipts: BTreeMap<String, String>,
    receipt: Option<Ticket>,
}
impl Sidebar {
    pub(super) fn refresh(&mut self) {
        if self.pending.is_some() || self.ticket.is_some() {
            self.refresh_again = true;
            return;
        }
        self.refresh_again = false;
        self.building = Catalog::default();
        self.pending = Some((Method::ProjectsList, json!({})));
    }
    pub fn connect(&mut self) {
        self.ticket = None;
        self.pending = None;
        self.refresh_again = false;
        self.revision = None;
        self.receipts.clear();
        self.receipt = None;
        self.pending_prompt = None;
        self.configure = None;
        self.deferred_create = None;
        self.creating = false;
        self.create_error = None;
        self.refresh();
    }
    pub(super) fn fail_create(&mut self, message: String) {
        self.pending_prompt = None;
        self.configure = None;
        self.deferred_create = None;
        self.creating = false;
        self.create_error = Some(message);
    }
    pub fn auto_title(&mut self, id: String, title: String) {
        if self.auto_title.is_none() {
            self.auto_title = Some((id, title));
        }
    }
    pub fn action(&mut self, a: Action, j: &mut Journal) {
        use Action::*;
        self.notice = None;
        if let Select(id) = a {
            if let Some(completion) = self.catalog.unread.get(&id) {
                self.receipts.insert(id.clone(), completion.clone());
            }
            self.created = None;
            self.select = Some((id.clone(), true));
            j.edit().selected = Some(id);
            return;
        }
        if let SetNewProject(project) = a {
            j.edit().new_project = project;
            j.edit().new_location_chosen = true;
            return;
        }
        if let CreateAndSend {
            working_dir,
            harness,
            model,
            reasoning,
            placement,
            prompt,
        } = a
        {
            if self.pending_prompt.is_some() || prompt.trim().is_empty() {
                return;
            }
            let configure_reasoning = harness == "poo";
            let request = create_request(working_dir, harness, model, &reasoning, placement);
            self.pending_prompt = Some(PendingPrompt {
                session_id: None,
                prompt,
                reasoning: if configure_reasoning {
                    reasoning
                } else {
                    String::new()
                },
                configured: false,
                deadline: None,
            });
            self.creating = true;
            self.create_error = None;
            if self.pending.is_some() || self.ticket.is_some() {
                self.deferred_create = Some(request);
            } else {
                self.pending = Some(request);
            }
            return;
        }
        if self.pending.is_some() || self.ticket.is_some() {
            self.notice = Some("Still updating sessions. Try again.".into());
            return;
        }
        self.pending = Some(match a {
            RegisterProject {
                project_id,
                root_path,
                name,
            } => (
                Method::ProjectsRegister,
                json!({"project_id": project_id, "root_path": root_path, "name": name}),
            ),
            Fork(id) if self.catalog.sessions.get(&id).is_some_and(|s| s.can_fork) => {
                (Method::SessionFork, json!({"session_id":id}))
            }
            Kill(id) if self.catalog.sessions.contains_key(&id) => {
                (Method::SessionClose, json!({"session_id":id}))
            }
            ConfirmDelete(id) => (Method::ConversationsDelete, json!({"session_id":id})),
            Rename(id, name) => (
                Method::SessionRename,
                json!({"session_id":id,"name":name.trim()}),
            ),
            _ => return,
        });
    }
    pub(super) fn deadline(&self) -> Option<Instant> {
        self.pending_prompt
            .as_ref()
            .and_then(|prompt| prompt.deadline)
    }

    fn expire_pending_prompt(&mut self, now: Instant) {
        if self
            .pending_prompt
            .as_ref()
            .and_then(|prompt| prompt.deadline)
            .is_some_and(|deadline| now >= deadline)
        {
            self.fail_create(CREATE_TIMEOUT_MESSAGE.into());
        }
    }

    fn sync_reads<L: Link>(&mut self, d: &mut Core<L>) {
        let Some(revision) = d.store().read_revision() else {
            return;
        };
        if self
            .revision
            .replace(revision)
            .is_some_and(|old| old != revision)
        {
            self.refresh();
        }
        if let Some(ticket) = self.receipt.take() {
            match ticket.result.try_recv() {
                Err(mpsc::TryRecvError::Empty) => {
                    self.receipt = Some(ticket);
                    return;
                }
                Ok(Ok(CallResult::SessionMarkRead(_))) => self.refresh(),
                _ => self.notice = Some("Could not mark the session as read.".into()),
            }
        }
        if let Some((id, completion)) = self.receipts.pop_first() {
            match d.request(
                Method::SessionMarkRead,
                json!({"session_id":id,"completion_id":completion}),
            ) {
                Ok(ticket) => self.receipt = Some(ticket),
                Err(SubmitError::Busy) => {
                    self.receipts.insert(id, completion);
                }
                Err(_) => self.notice = Some("Could not mark the session as read.".into()),
            }
        }
    }
    pub fn drive<L: Link>(
        &mut self,
        d: &mut Core<L>,
        j: &mut Journal,
        composer: &mut super::composer::Composer,
    ) {
        self.sync_reads(d);
        self.expire_pending_prompt(Instant::now());
        if let Some(ticket) = self.configure.take() {
            match ticket.result.try_recv() {
                Ok(Ok(_)) => {
                    if let Some(prompt) = &mut self.pending_prompt {
                        prompt.configured = true;
                    }
                }
                Ok(Err(CallError::Server(error))) => {
                    if let Some(prompt) = &mut self.pending_prompt {
                        prompt.configured = true;
                    }
                    self.notice = Some(format!("Could not set reasoning: {}", error.message));
                }
                Ok(Err(_)) | Err(mpsc::TryRecvError::Disconnected) => {
                    if let Some(prompt) = &mut self.pending_prompt {
                        prompt.configured = true;
                    }
                    self.notice = Some("Could not set reasoning.".into());
                }
                Err(mpsc::TryRecvError::Empty) => self.configure = Some(ticket),
            }
        }
        if let Some((ticket, method, params)) = self.ticket.take() {
            let creating_method = matches!(method, Method::SessionCreate | Method::HarnessCreate)
                && self.pending_prompt.is_some();
            match ticket.result.try_recv() {
                Ok(Ok(reply)) => self.receive(reply, params, j, d.store()),
                Err(mpsc::TryRecvError::Empty) => self.ticket = Some((ticket, method, params)),
                Ok(Err(CallError::Server(error))) if method == Method::ProjectsRegister => {
                    self.notice = Some(format!("Could not add folder: {}", error.message));
                    self.refresh()
                }
                Ok(Err(CallError::Server(error))) if creating_method => {
                    self.fail_create(format!("Could not create session: {}", error.message));
                }
                Ok(Err(_)) | Err(mpsc::TryRecvError::Disconnected) if creating_method => {
                    self.fail_create("Could not create session.".into());
                }
                _ => {
                    self.notice = Some(
                        match method {
                            Method::SessionCreate | Method::HarnessCreate => {
                                "Could not confirm creation. Check the session list."
                            }
                            Method::SessionFork => {
                                "Could not confirm the fork. Check the session list."
                            }
                            Method::SessionRename => "Could not confirm the new name.",
                            Method::SessionClose => "Could not stop the session.",
                            Method::ProjectsRegister => "Could not add folder.",
                            Method::ConversationsDelete => "Could not confirm deletion.",
                            _ => "Could not update sessions.",
                        }
                        .into(),
                    );
                    if matches!(
                        method,
                        Method::SessionCreate
                            | Method::HarnessCreate
                            | Method::SessionFork
                            | Method::SessionRename
                            | Method::SessionClose
                            | Method::ProjectsRegister
                            | Method::ConversationsDelete
                    ) {
                        self.refresh()
                    }
                }
            }
        }
        if self.auto_title.is_some() && self.pending.is_none() && self.ticket.is_none() {
            let (id, title) = self.auto_title.take().unwrap();
            self.pending = Some((
                Method::SessionRename,
                json!({"session_id": id, "name": title.trim()}),
            ));
        }
        if self.pending.is_none()
            && self.ticket.is_none()
            && let Some(request) = self.deferred_create.take()
        {
            self.pending = Some(request);
        }
        if let Some((method, params)) = self.pending.take() {
            match d.request(method, params.clone()) {
                Ok(ticket) => self.ticket = Some((ticket, method, params)),
                Err(SubmitError::Busy) => self.pending = Some((method, params)),
                Err(_) => self.notice = Some("Cannot update sessions".into()),
            }
        }
        if j.saved().selected.is_none() && d.store().selected_session().is_some() {
            let _ = d.dispatch(|s, _| ((), s.select_session(None)));
        }
        if let Some((id, explicit)) = self.select.take() {
            let result = d.dispatch(|s, _| {
                let mut cmds = s.select_session(Some(&id));
                if !s
                    .session(&id)
                    .is_some_and(|s| s.subscribed() || (!explicit && s.locked()))
                {
                    cmds.extend(if explicit {
                        s.load(&id).or_else(|| s.attach(&id))
                    } else {
                        None
                    });
                }
                ((), cmds)
            });
            if result.is_err() {
                self.select = Some((id, explicit))
            }
        }
        self.send_pending_prompt(d, j, composer);
    }
    fn send_pending_prompt<L: Link>(
        &mut self,
        d: &mut Core<L>,
        j: &mut Journal,
        composer: &mut super::composer::Composer,
    ) {
        let Some(prompt) = self.pending_prompt.take() else {
            return;
        };
        let Some(id) = prompt.session_id.clone() else {
            self.pending_prompt = Some(prompt);
            return;
        };
        let Some(session) = d.store().session(&id) else {
            self.pending_prompt = Some(prompt);
            return;
        };
        if session.closed() || session.locked() {
            self.fail_create("Could not open the new session.".into());
            return;
        }
        if !session.subscribed() || j.saved().selected.as_deref() != Some(id.as_str()) {
            self.pending_prompt = Some(prompt);
            return;
        }
        let mut prompt = prompt;
        if !prompt.reasoning.is_empty() && !prompt.configured {
            if self.configure.is_some() {
                self.pending_prompt = Some(prompt);
                return;
            }
            match d.request(
                Method::SessionConfigure,
                json!({"session_id": id, "reasoning": prompt.reasoning}),
            ) {
                Ok(ticket) => {
                    self.configure = Some(ticket);
                    self.pending_prompt = Some(prompt);
                    return;
                }
                Err(_) => {
                    prompt.configured = true;
                    self.notice = Some("Could not set reasoning.".into());
                }
            }
        }
        let ready = composer
            .actions
            .availability(d.store(), &id, None)
            .is_ok_and(|actions| {
                actions
                    .iter()
                    .any(|action| action.intent == "prompt.submit" && action.enabled)
            });
        if !ready {
            self.pending_prompt = Some(prompt);
            return;
        }
        j.edit().drafts.insert(id.clone(), prompt.prompt.clone());
        j.edit().draft_pills.remove(&id);
        let result = composer.submit(
            d,
            j,
            &id,
            crate::draft::Request::Send {
                mode: None,
                text: prompt.prompt.clone(),
                blob_ids: vec![],
            },
            vec![],
        );
        match result {
            Ok(()) => {
                self.creating = false;
                self.create_error = None;
            }
            Err(reason) => {
                j.edit().drafts.remove(&id);
                j.edit().draft_pills.remove(&id);
                self.fail_create(reason.to_owned());
            }
        }
    }
    fn receive(&mut self, r: CallResult, params: Value, j: &mut Journal, store: &Store) {
        use Method::*;
        self.pending = match r {
            CallResult::ProjectsList(result) => {
                for p in result.items {
                    let id = p.id.to_string();
                    self.building.projects.insert(
                        id.clone(),
                        (p.name.to_string(), p.source_path_display.to_string()),
                    );
                }
                Some(match result.page.next_page_token {
                    Some(t) => (ProjectsList, json!({"page_token":t})),
                    None => (SessionList, json!({"limit":500})),
                })
            }
            CallResult::SessionList(list) => {
                self.page = list.sessions.unwrap_or_default();
                self.next = list
                    .has_more
                    .then(|| self.page.last().map(|r| r.session_id.clone()))
                    .flatten();
                if self.page.is_empty() {
                    return self.finish(j);
                }
                let mut params = json!({"session_ids":self.page.iter().map(|r|&r.session_id).collect::<Vec<_>>()});
                if store.read_revision().is_some() {
                    params["include_read_state"] = json!(true);
                }
                Some((ConversationsBindings, params))
            }
            CallResult::ConversationsBindings(b) => {
                for binding in &b.bindings {
                    if binding.unread == Some(true)
                        && let Some(id) = &binding.completion_id
                    {
                        self.building
                            .unread
                            .insert(binding.session_id.to_string(), id.to_string());
                    }
                }
                let visible: BTreeMap<_, _> = b
                    .bindings
                    .into_iter()
                    .map(|b| {
                        (
                            b.session_id.to_string(),
                            (
                                b.project_id.map(|p| p.to_string()),
                                b.harness,
                                b.placement.map(|p| p.to_string()),
                                b.room_id.map(|r| r.to_string()),
                                b.worktree_id.map(|w| w.to_string()),
                                b.worktree_name.map(|w| w.to_string()),
                                b.worktree_gone.unwrap_or(false),
                            ),
                        )
                    })
                    .collect();
                for row in self.page.drain(..) {
                    let id = row.session_id;
                    if j.saved().hidden.contains(&id) {
                        continue;
                    }
                    let (
                        project_id,
                        harness,
                        placement,
                        room_id,
                        worktree_id,
                        worktree_name,
                        worktree_gone,
                        terminal,
                    ) = match visible.get(&id) {
                        Some((
                            project_id,
                            harness,
                            placement,
                            room_id,
                            worktree_id,
                            worktree_name,
                            worktree_gone,
                        )) => (
                            project_id.clone(),
                            *harness,
                            placement.clone(),
                            room_id.clone(),
                            worktree_id.clone(),
                            worktree_name.clone(),
                            *worktree_gone,
                            false,
                        ),
                        None => match matching_project(&self.building.projects, &row.working_dir) {
                            Some(project_id) => {
                                (Some(project_id), None, None, None, None, None, false, false)
                            }
                            None => (None, None, None, None, None, None, false, true),
                        },
                    };
                    let can_fork = row.mode == "logged"
                        && store.capabilities().is_some_and(|c| c.fork == Some(true));
                    let name = row.name.filter(|s| !s.is_empty());
                    let created_at = chrono::DateTime::parse_from_rfc3339(&row.created_at)
                        .ok()
                        .map(|dt| dt.timestamp());
                    let last_activity = row
                        .last_activity
                        .as_deref()
                        .and_then(|value| chrono::DateTime::parse_from_rfc3339(value).ok())
                        .map(|dt| dt.timestamp());
                    self.building.sessions.insert(
                        id.clone(),
                        Session {
                            title: name.clone().unwrap_or_else(|| "Untitled".into()),
                            id,
                            project_id,
                            harness,
                            placement,
                            room_id,
                            can_fork,
                            working_dir: row.working_dir,
                            untitled: name.is_none(),
                            live: row.live.unwrap_or(false),
                            running: row.running.unwrap_or(false),
                            active_jobs: row.active_jobs.unwrap_or(0),
                            active_feeds: row.active_feeds.unwrap_or(0),
                            terminal,
                            created_at,
                            last_activity,
                            worktree_id,
                            worktree_name,
                            worktree_gone,
                        },
                    );
                }
                let Some(before) = self.next.take() else {
                    return self.finish(j);
                };
                Some((SessionList, json!({"before":before,"limit":500})))
            }
            CallResult::SessionCreate(info) => {
                if let Some(prompt) = &mut self.pending_prompt {
                    prompt.session_id = Some(info.session_id.clone());
                    prompt.deadline = Some(Instant::now() + CREATE_TIMEOUT);
                }
                self.created = Some(info.session_id);
                return self.refresh();
            }
            CallResult::SessionFork(info) => {
                self.created = Some(info.session_id);
                return self.refresh();
            }
            CallResult::HarnessCreate(info) => {
                let id = info.session_id.to_string();
                if let Some(prompt) = &mut self.pending_prompt {
                    prompt.session_id = Some(id.clone());
                    prompt.deadline = Some(Instant::now() + CREATE_TIMEOUT);
                }
                self.created = Some(id);
                return self.refresh();
            }
            CallResult::ConversationsDelete(_) => {
                if let Some(id) = params["session_id"].as_str() {
                    j.edit().hidden.insert(id.into());
                    Arc::make_mut(&mut self.catalog).sessions.remove(id);
                    if j.saved().selected.as_deref() == Some(id) {
                        j.edit().selected = None;
                    }
                }
                return self.refresh();
            }
            CallResult::SessionRename(_) => return self.refresh(),
            CallResult::SessionClose(_) => return self.refresh(),
            CallResult::ProjectsRegister(info) => {
                j.edit().new_project = Some(info.id.to_string());
                j.edit().new_location_chosen = true;
                return self.refresh();
            }
            _ => None,
        };
    }
    fn finish(&mut self, j: &mut Journal) {
        self.catalog = Arc::new(std::mem::take(&mut self.building));
        if !j.saved().new_location_chosen {
            let next = self.catalog.projects.keys().next().cloned();
            if j.saved().new_project != next {
                j.edit().new_project = next;
            }
        } else if j
            .saved()
            .new_project
            .as_ref()
            .is_some_and(|id| !self.catalog.projects.contains_key(id))
        {
            j.edit().new_project = None;
        }
        let created = self.created.take();
        let selected = created
            .clone()
            .or_else(|| j.saved().selected.clone())
            .filter(|id| self.catalog.sessions.contains_key(id));
        self.select = selected.clone().map(|id| (id, created.is_some()));
        j.edit().selected = selected;
        if std::mem::take(&mut self.refresh_again) {
            self.refresh();
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_pending_create_that_never_opens_times_out_and_keeps_the_session() {
        let mut sidebar = Sidebar::default();
        let deadline = Instant::now() + CREATE_TIMEOUT;
        sidebar.pending_prompt = Some(PendingPrompt {
            session_id: Some("s".into()),
            prompt: "Keep this prompt".into(),
            reasoning: "high".into(),
            configured: false,
            deadline: Some(deadline),
        });
        sidebar.creating = true;
        sidebar.created = Some("s".into());
        sidebar.expire_pending_prompt(deadline);
        assert!(!sidebar.creating);
        assert!(sidebar.pending_prompt.is_none());
        assert_eq!(
            sidebar.create_error.as_deref(),
            Some(CREATE_TIMEOUT_MESSAGE)
        );
        assert_eq!(sidebar.created.as_deref(), Some("s"));
    }
}
