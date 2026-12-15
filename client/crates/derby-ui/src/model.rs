//! Session list projection. The fixture reducer stands in for the service; the
//! view sends stable session/project IDs, never virtual row positions.
use crate::{
    draft::{AttachmentAction, Draft, Recovery, Request},
    settings::Settings,
    transcript::{Answer, Transcript},
};
use std::collections::{BTreeMap, BTreeSet};

#[derive(Clone, Debug)]
pub struct Project {
    pub id: String,
    pub name: String,
    pub path: String,
    pub work: crate::work::Work,
}

#[derive(Clone, Debug)]
pub struct Session {
    pub id: String,
    pub title: String,
    pub project_id: Option<String>,
    pub can_fork: bool,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Mode {
    Browse,
    Rename,
    Bind,
    Delete,
}

#[derive(Clone, Debug)]
pub enum Action {
    OpenWork(String),
    BackToSessions,
    NewIn(String),
    Select(String),
    Begin(String, Mode),
    Cancel,
    Rename(String, String),
    Bind(String, String),
    ConfirmDelete(String),
    Fork(String),
    New,
    Toggle(Option<String>),
    Filter(String),
    Answer(Answer),
    Send(String),
    Attachment(String, AttachmentAction),
    Recover(String, String, Recovery),
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Primary {
    New,
    Allow,
    Send,
}

pub(crate) enum Row {
    Heading {
        project_id: Option<String>,
        count: usize,
    },
    Session(String),
}

impl Row {
    pub fn key(&self) -> String {
        match self {
            Self::Heading {
                project_id: Some(id),
                ..
            } => format!("group-{id}"),
            Self::Heading {
                project_id: None, ..
            } => "unbound".into(),
            Self::Session(id) => format!("session-{id}"),
        }
    }
}

pub struct Model {
    live: Option<Live>,
    pub(crate) status: Option<String>,
    pub(crate) notice: Option<String>,
    pub(crate) blocked: Option<&'static str>,
    projects: BTreeMap<String, Project>,
    sessions: BTreeMap<String, Session>,
    transcripts: BTreeMap<String, Transcript>,
    drafts: BTreeMap<String, Draft>,
    settings: BTreeMap<String, Settings>,
    pub requests: Vec<(String, Request)>,
    hidden: BTreeSet<String>,
    collapsed: BTreeSet<Option<String>>,
    filter: String,
    selected: Option<String>,
    work_id: Option<String>,
    mode: Mode,
    pub(crate) rows: Vec<Row>,
}

struct Live {
    work: crate::live::work::Controller,
    manager: crate::live::HostManager,
    id: crate::live::HostId,
    current: crate::live::Snapshot,
}
impl Live {
    fn host(&self) -> &crate::live::LiveHost {
        self.manager.host(&self.id).unwrap()
    }
}

impl Model {
    pub fn live(manager: crate::live::HostManager, id: crate::live::HostId) -> Self {
        assert!(manager.host(&id).is_some());
        let mut model = Self::load(vec![], vec![], BTreeSet::new());
        model.live = Some(Live {
            work: Default::default(),
            manager,
            id,
            current: Default::default(),
        });
        model.status = Some("Connecting".into());
        model
    }
    pub(crate) fn poll(&mut self, #[cfg(target_arch = "wasm32")] tx: &mut rune::Tx) -> bool {
        #[cfg(target_arch = "wasm32")]
        let changed = self.poll_host(tx);
        #[cfg(not(target_arch = "wasm32"))]
        let changed = self.poll_host();
        let Some(live) = &mut self.live else {
            return false;
        };
        let project = self
            .work_id
            .as_ref()
            .and_then(|id| self.projects.get_mut(id));
        live.work
            .poll(live.manager.host(&live.id).unwrap(), project)
            || changed
    }
    fn poll_host(&mut self, #[cfg(target_arch = "wasm32")] tx: &mut rune::Tx) -> bool {
        let Some(live) = &mut self.live else {
            return false;
        };
        #[cfg(target_arch = "wasm32")]
        let snapshot = live.manager.host_mut(&live.id).poll(tx);
        #[cfg(not(target_arch = "wasm32"))]
        let snapshot = live.host().take();
        let Some(mut next) = snapshot else {
            return false;
        };
        self.status = Some(next.status.label());
        self.notice = next.notice.clone();
        #[cfg(target_arch = "wasm32")]
        if matches!(
            next.status,
            crate::live::Status::Refused(_) | crate::live::Status::Offline(_)
        ) {
            self.notice = self.status.clone();
        }
        self.blocked = next.blocked;
        let changed = !std::sync::Arc::ptr_eq(&live.current.catalog, &next.catalog);
        let selection_changed = live.current.selected != next.selected;
        if changed {
            self.sessions = next.catalog.sessions.clone();
            self.projects.retain(|id, project| {
                next.catalog.projects.contains_key(id)
                    || project
                        .work
                        .source
                        .editor
                        .as_ref()
                        .is_some_and(|e| e.dirty())
            });
            if self
                .work_id
                .as_ref()
                .is_some_and(|id| !self.projects.contains_key(id))
            {
                self.work_id = None;
            }
            for (id, (name, path)) in &next.catalog.projects {
                let project = self.projects.entry(id.clone()).or_insert_with(|| Project {
                    id: id.clone(),
                    name: String::new(),
                    path: String::new(),
                    work: Default::default(),
                });
                project.name.clone_from(name);
                project.path.clone_from(path);
            }
        }
        let selected = next.selected.clone();
        if let Some(id) = &selected {
            self.settings
                .entry(id.clone())
                .or_insert_with(|| Settings::new(vec![], Default::default()))
                .observe(std::mem::take(&mut next.form));
            let draft = self.drafts.entry(id.clone()).or_default();
            if (selection_changed || !draft.editable()) && draft.edit.text != next.editor.text {
                draft.edit = rune::TextEdit::new(&next.editor.text);
            }
            draft.disabled = next.editor.disabled.take();
            draft.attachments = std::mem::take(&mut next.editor.items);
            if !matches!((draft.status(),&next.editor.status),(crate::draft::Status::Uncertain{submission_id:a,..},crate::draft::Status::Uncertain{submission_id:b,..}) if a==b && draft.confirming)
            {
                draft.update(std::mem::take(&mut next.editor.status))
            }
            next.transcript
                .apply(self.transcripts.entry(id.clone()).or_default())
        }
        live.current = next;
        if (selection_changed || changed) && self.selected != selected {
            self.selected = None;
            self.mode = Mode::Browse;
            if let Some(id) = selected
                && let Some(row) = self.sessions.get(&id)
            {
                self.collapsed.remove(&row.project_id);
                self.select(id);
            }
        }
        if changed {
            self.group()
        }
        true
    }
    /// Restore the tombstones before accepting any page, including the first.
    pub fn load(projects: Vec<Project>, sessions: Vec<Session>, hidden: BTreeSet<String>) -> Self {
        let mut model = Self {
            live: None,
            status: None,
            notice: None,
            blocked: None,
            projects: projects.into_iter().map(|p| (p.id.clone(), p)).collect(),
            sessions: BTreeMap::new(),
            transcripts: BTreeMap::new(),
            drafts: BTreeMap::new(),
            settings: BTreeMap::new(),
            requests: vec![],
            hidden,
            collapsed: BTreeSet::new(),
            filter: String::new(),
            selected: None,
            work_id: None,
            mode: Mode::Browse,
            rows: vec![],
        };
        model.page(sessions);
        model
    }

    pub fn page(&mut self, sessions: Vec<Session>) {
        for s in sessions {
            if !self.hidden.contains(&s.id) {
                self.sessions.insert(s.id.clone(), s);
            }
        }
        self.group();
    }

    pub fn hidden(&self) -> &BTreeSet<String> {
        &self.hidden
    }
    pub fn projects(&self) -> impl Iterator<Item = &Project> {
        self.projects.values()
    }
    pub fn project(&self, id: Option<&str>) -> Option<&Project> {
        self.projects.get(id?)
    }
    pub fn work_project(&self) -> Option<&Project> {
        self.project(self.work_id.as_deref())
    }
    pub fn work_mut(&mut self) -> Option<&mut crate::work::Work> {
        Some(&mut self.projects.get_mut(self.work_id.as_ref()?)?.work)
    }
    pub fn selected(&self) -> Option<&Session> {
        if self.work_id.is_some() {
            return None;
        }
        self.session(self.selected.as_deref()?)
    }
    pub fn transcript(&self, id: &str) -> Option<&Transcript> {
        self.transcripts.get(id)
    }
    pub fn transcript_mut(&mut self, id: &str) -> Option<&mut Transcript> {
        self.session(id)?;
        Some(self.transcripts.entry(id.into()).or_default())
    }
    pub fn draft(&self) -> Option<&Draft> {
        self.drafts.get(&self.selected()?.id)
    }
    pub fn draft_mut(&mut self, id: &str) -> Option<&mut Draft> {
        self.drafts.get_mut(id)
    }
    pub(crate) fn edit(&self) {
        if let (Some(live), Some(session), Some(d)) = (&self.live, self.selected(), self.draft()) {
            live.host().edit(session.id.clone(), d.edit.text.clone())
        }
    }
    #[cfg(not(target_arch = "wasm32"))]
    pub(crate) fn attach(&self, id: String, files: Vec<std::path::PathBuf>) {
        if let Some(live) = &self.live
            && self.active(&id, Mode::Browse)
            && !files.is_empty()
        {
            live.host()
                .compose(id, Request::Attachment(AttachmentAction::Add), files)
        }
    }
    pub fn settings(&self) -> Option<&Settings> {
        self.settings.get(&self.selected()?.id)
    }
    pub fn settings_mut(&mut self, id: &str) -> Option<&mut Settings> {
        self.settings.get_mut(id)
    }
    pub(crate) fn submit_settings(&mut self, _id: &str) {
        if let Some(live) = &self.live
            && let Some(form) = self.settings.get_mut(_id)
        {
            for r in form.requests.drain(..) {
                live.host().settings(r)
            }
        }
    }
    pub fn working(&self) -> bool {
        if let Some(live) = &self.live {
            return live.current.transcript.active;
        }
        self.selected()
            .and_then(|s| self.transcript(&s.id))
            .is_some_and(|t| t.streaming() || t.ask().is_some())
    }
    pub fn primary(&self) -> Option<Primary> {
        if self.work_project().is_some_and(|p| {
            p.work.tab == crate::work::Tab::Source && p.work.source.editor.is_some()
        }) {
            return None;
        }
        let Some(session) = self.selected() else {
            return Some(Primary::New);
        };
        if self
            .transcript(&session.id)
            .is_some_and(|t| t.ask().is_some() && t.answer().is_none())
        {
            return Some(Primary::Allow);
        }
        self.draft()
            .is_some_and(Draft::sendable)
            .then_some(Primary::Send)
    }
    fn select(&mut self, id: String) {
        self.work_id = None;
        self.drafts.entry(id.clone()).or_default();
        if self.status.is_none() {
            self.settings
                .entry(id.clone())
                .or_insert_with(crate::fixtures::settings);
        }
        self.selected = Some(id);
        self.mode = Mode::Browse;
    }
    pub(crate) fn selected_row(&self) -> Option<usize> {
        let selected = &self.selected()?.id;
        self.rows
            .iter()
            .position(|row| matches!(row, Row::Session(id) if id == selected))
    }
    pub fn session(&self, id: &str) -> Option<&Session> {
        self.sessions.get(id)
    }
    pub fn mode(&self) -> Mode {
        self.mode
    }
    pub fn is_empty(&self) -> bool {
        self.sessions.is_empty()
    }
    pub fn collapsed(&self, id: &Option<String>) -> bool {
        self.collapsed.contains(id)
    }

    fn group(&mut self) {
        let mut groups = BTreeMap::<_, Vec<_>>::new();
        if self.filter.is_empty() {
            for id in self.projects.keys() {
                groups.insert(Some(id), vec![]);
            }
        }
        for session in self.sessions.values() {
            if self.filter.is_empty() || session.title.to_lowercase().contains(&self.filter) {
                groups
                    .entry(session.project_id.as_ref())
                    .or_default()
                    .push(&session.id);
            }
        }
        self.rows.clear();
        for (project_id, ids) in groups
            .iter()
            .filter(|(id, _)| id.is_some())
            .chain(groups.iter().filter(|(id, _)| id.is_none()))
        {
            let project_id = project_id.cloned();
            let collapsed = self.collapsed(&project_id);
            self.rows.push(Row::Heading {
                project_id,
                count: ids.len(),
            });
            if !collapsed {
                self.rows
                    .extend(ids.iter().map(|id| Row::Session((*id).clone())));
            }
        }
    }

    fn active(&self, id: &str, mode: Mode) -> bool {
        self.mode == mode && self.selected().is_some_and(|s| s.id == id)
    }

    fn create(&mut self, title: String, project_id: Option<String>) {
        let mut n = self.sessions.len() + self.hidden.len();
        while self.sessions.contains_key(&format!("local-{n}"))
            || self.hidden.contains(&format!("local-{n}"))
        {
            n += 1;
        }
        let id = format!("local-{n}");
        self.collapsed.remove(&project_id);
        self.sessions.insert(
            id.clone(),
            Session {
                id: id.clone(),
                title,
                project_id,
                can_fork: true,
            },
        );
        self.select(id);
    }

    pub fn dispatch(&mut self, action: Action) {
        use Action::*;
        if let Some(live) = &self.live {
            match &action {
                Select(id) if self.sessions.contains_key(id) => live.host().action(action.clone()),
                New | NewIn(_) => {
                    let project = match action {
                        NewIn(id) => Some(id),
                        _ => self
                            .work_id
                            .clone()
                            .or_else(|| self.selected().and_then(|s| s.project_id.clone())),
                    };
                    live.host()
                        .action(NewIn(project.unwrap_or_else(|| "-".into())));
                    self.filter.clear();
                    self.group();
                    return;
                }
                Rename(id, title) if self.active(id, Mode::Rename) && !title.trim().is_empty() => {
                    live.host().action(action);
                    self.mode = Mode::Browse;
                    return;
                }
                ConfirmDelete(id) if self.active(id, Mode::Delete) => {
                    live.host().action(action);
                    self.mode = Mode::Browse;
                    return;
                }
                Fork(id) if self.active(id, Mode::Browse) => return live.host().action(action),
                Answer(a)
                    if self.active(&a.session_id, Mode::Browse)
                        && live.current.selected.as_ref() == Some(&a.session_id) =>
                {
                    return live.host().answer(a.clone(), &live.current);
                }
                Begin(_, Mode::Bind) | Bind(..) | Answer(_) => return,
                _ => {}
            }
        }
        match action {
            OpenWork(id) if self.projects.contains_key(&id) => {
                self.mode = Mode::Browse;
                self.work_id = Some(id);
                return;
            }
            BackToSessions if self.work_id.is_some() => {
                let project = self.work_id.take();
                self.collapsed.remove(&project);
                self.filter.clear();
                if !self.selected().is_some_and(|s| s.project_id == project) {
                    self.selected = None;
                    if let Some(session) = self.sessions.values().find(|s| s.project_id == project)
                    {
                        let id = session.id.clone();
                        if let Some(live) = &self.live {
                            live.host().action(Select(id.clone()));
                        }
                        self.select(id);
                    }
                }
            }
            Answer(answer) if self.active(&answer.session_id, Mode::Browse) => {
                if let Some(t) = self.transcripts.get_mut(&answer.session_id) {
                    t.dispatch(answer);
                }
                return;
            }
            Send(id) => return self.compose(id, Draft::send),
            Attachment(id, action) => return self.compose(id, |d, _| d.attachment(action)),
            Recover(id, submission, choice) => {
                return self.compose(id, |d, _| d.resolve(&submission, choice));
            }
            Select(id) if self.sessions.contains_key(&id) => return self.select(id),
            Begin(id, mode) if self.active(&id, Mode::Browse) => {
                if mode == Mode::Rename && self.selected_row().is_none() {
                    self.collapsed.remove(&self.sessions[&id].project_id);
                    self.filter.clear();
                    self.group();
                }
                self.mode = mode;
                return;
            }
            Cancel => {
                self.mode = Mode::Browse;
                return;
            }
            Rename(id, title) if self.active(&id, Mode::Rename) && !title.trim().is_empty() => {
                self.sessions.get_mut(&id).unwrap().title = title.trim().into();
            }
            Bind(id, project)
                if self.active(&id, Mode::Bind) && self.projects.contains_key(&project) =>
            {
                let target = Some(project);
                self.collapsed.remove(&target);
                self.sessions.get_mut(&id).unwrap().project_id = target;
            }
            ConfirmDelete(id) if self.active(&id, Mode::Delete) => {
                self.settings.remove(&id);
                self.hidden.insert(id.clone());
                self.sessions.remove(&id);
                self.transcripts.remove(&id);
                self.drafts.remove(&id);
                self.selected = None;
            }
            Fork(id) if self.active(&id, Mode::Browse) && self.sessions[&id].can_fork => {
                let source = &self.sessions[&id];
                self.create(
                    format!("{} (fork)", source.title),
                    source.project_id.clone(),
                );
            }
            NewIn(id) if self.projects.contains_key(&id) => {
                self.filter.clear();
                self.create("New session".into(), Some(id));
            }
            New => {
                self.filter.clear();
                self.create(
                    "New session".into(),
                    self.work_id
                        .clone()
                        .or_else(|| self.selected().and_then(|s| s.project_id.clone())),
                );
            }
            Toggle(id) => {
                if !self.collapsed.remove(&id) {
                    self.collapsed.insert(id);
                }
            }
            Filter(query) => self.filter = query.trim().to_lowercase(),
            _ => return,
        }
        self.mode = Mode::Browse;
        self.group();
    }

    fn compose(&mut self, id: String, apply: impl FnOnce(&mut Draft, bool) -> Option<Request>) {
        if !self.active(&id, Mode::Browse) {
            return;
        }
        let working = self.working();
        if let Some(request) = self.draft_mut(&id).and_then(|draft| apply(draft, working)) {
            if let Some(live) = &self.live {
                return live.host().compose(id, request, vec![]);
            }
            self.requests.push((id, request));
        }
    }
}

#[cfg(test)]
mod tests {
    use super::{Action::*, *};

    fn session(id: &str) -> Session {
        Session {
            id: id.into(),
            title: id.into(),
            project_id: None,
            can_fork: false,
        }
    }

    #[test]
    fn tombstones_survive_late_pages_and_reload() {
        let mut model = Model::load(vec![], vec![session("a")], BTreeSet::new());
        model.dispatch(Select("a".into()));
        model.dispatch(ConfirmDelete("a".into()));
        assert!(model.selected().is_some());
        model.dispatch(Begin("a".into(), Mode::Delete));
        model.dispatch(ConfirmDelete("a".into()));
        model.page(vec![session("a")]);
        assert!(model.is_empty());
        let restored = Model::load(
            vec![],
            vec![session("a"), session("b")],
            model.hidden().clone(),
        );
        assert!(restored.session("a").is_none());
        assert!(restored.session("b").is_some());
    }

    #[test]
    fn stale_confirmation_and_revoked_fork_cannot_mutate_selection() {
        let mut model = Model::load(
            vec![],
            vec![
                session("a"),
                Session {
                    can_fork: true,
                    ..session("b")
                },
            ],
            BTreeSet::new(),
        );
        model.dispatch(Select("a".into()));
        model.dispatch(Begin("a".into(), Mode::Delete));
        model.dispatch(Select("b".into()));
        model.dispatch(Begin("b".into(), Mode::Delete));
        model.dispatch(ConfirmDelete("a".into()));
        assert!(model.hidden().is_empty());
        model.dispatch(Cancel);
        model.page(vec![session("b")]);
        model.dispatch(Fork("b".into()));
        assert_eq!(model.selected().unwrap().id, "b");
    }
}
