//! Session list projection. The fixture reducer stands in for the service; the
//! view sends stable session/project IDs, never virtual row positions.
use crate::{
    draft::{AttachmentAction, Draft, Recovery, Request},
    settings::Settings,
    transcript::{Answer, Transcript},
};
use derby_wire::derby::HarnessName;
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
    pub harness: Option<HarnessName>,
    pub placement: Option<String>,
    pub can_fork: bool,
    pub working_dir: String,
    pub untitled: bool,
    pub live: bool,
    pub running: bool,
    pub active_jobs: i64,
    pub active_feeds: i64,
    pub terminal: bool,
}

impl Session {
    pub(crate) fn can_rename(&self) -> bool {
        matches!(self.harness.as_ref(), None | Some(HarnessName::Poo))
    }

    pub(crate) fn section(&self) -> Section {
        if let Some(id) = &self.project_id {
            Section::Project(id.clone())
        } else if self.terminal {
            Section::Terminal
        } else {
            Section::Isolated
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Section {
    Project(String),
    Isolated,
    Terminal,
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
    /// Open Work for the remembered or most relevant project, even when none exist yet.
    ShowWork,
    /// Open the Avenor overview for this host.
    OpenOverview,
    /// Switch to the last selected session without clearing its project context.
    ShowSessions,
    BackToSessions,
    /// Open the dedicated new-session setup view.
    ShowNewSession,
    /// Open the Nodes and Appearance view.
    OpenNodes,
    /// Expand or collapse one session's nested Avenor runs.
    ToggleThread(String),
    NewIn(String),
    /// Live-only create request carrying the chosen new-session harness and model.
    CreateIn {
        working_dir: String,
        harness: String,
        model: String,
        placement: String,
    },
    SetHarness(String),
    SetPlacement(String),
    Select(String),
    Begin(String, Mode),
    Cancel,
    Rename(String, String),
    Bind(String, String),
    ConfirmDelete(String),
    Fork(String),
    Kill(String),
    Share(String),
    New,
    Toggle(Section),
    Filter(String),
    Answer(Answer),
    Send(String),
    Stop(String),
    Attachment(String, AttachmentAction),
    Recover(String, String, Recovery),
    SetNewProject(Option<String>),
    ToggleReasoning,
    /// Open the run inspector for one supervisor runtime in a session.
    OpenRun(String, String),
    CloseRun,
    RegisterProject {
        project_id: String,
        root_path: String,
        name: String,
    },
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Primary {
    New,
    Allow,
    Send,
}

/// The top-level pane the window is showing. The nav rail drives this.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum ActiveView {
    #[default]
    Session,
    NewSession,
    Overview,
    Work,
    Nodes,
}

pub(crate) enum Row {
    Heading {
        section: Section,
        count: usize,
    },
    Session(String),
    SubRun {
        session_id: String,
        run: crate::transcript::RunRow,
    },
}

impl Row {
    pub fn key(&self) -> String {
        match self {
            Self::Heading {
                section: Section::Project(id),
                ..
            } => format!("group-{id}"),
            Self::Heading {
                section: Section::Isolated,
                ..
            } => "unbound".into(),
            Self::Heading {
                section: Section::Terminal,
                ..
            } => "terminal".into(),
            Self::Session(id) => format!("session-{id}"),
            Self::SubRun { session_id, run } => {
                format!("subrun-{session_id}-{}", run.runtime_id)
            }
        }
    }
}

pub struct Model {
    live: Option<Live>,
    pub(crate) status: Option<String>,
    pub(crate) notice: Option<String>,
    pub(crate) blocked: Option<&'static str>,
    pub(crate) new_project: Option<String>,
    pub(crate) skills: Vec<crate::completion::Skill>,
    projects: BTreeMap<String, Project>,
    sessions: BTreeMap<String, Session>,
    transcripts: BTreeMap<String, Transcript>,
    drafts: BTreeMap<String, Draft>,
    settings: BTreeMap<String, Settings>,
    pub requests: Vec<(String, Request)>,
    hidden: BTreeSet<String>,
    collapsed: BTreeSet<Section>,
    expanded_threads: BTreeSet<String>,
    filter: String,
    selected: Option<String>,
    work_id: Option<String>,
    view: ActiveView,
    pub(crate) avenor: Option<derby_wire::AvenorCapability>,
    pub(crate) node: Option<derby_wire::NodeCapability>,
    pub(crate) harness: Option<derby_wire::HarnessCapability>,
    pub(crate) new_harness: String,
    pub(crate) new_placement: String,
    pub(crate) new_model: rune::TextEdit,
    pub(crate) caps: Option<derby_wire::derby::SessionCapsResult>,
    pub(crate) node_info: Option<derby_state::NodeInfoState>,
    pub(crate) harness_models: Option<derby_state::HarnessModelsState>,
    pub(crate) harness_usage: Option<derby_state::HarnessUsageState>,
    pub(crate) overview: Option<crate::overview::Overview>,
    mode: Mode,
    pub(crate) runs: crate::live::run::Inspector,
    pub(crate) overview_poll: crate::live::overview::Poller,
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

/// The tree's row for one runtime, live or folded under a finished group.
fn run_row(
    transcripts: &BTreeMap<String, Transcript>,
    session: &str,
    runtime_id: &str,
) -> Option<crate::transcript::RunRow> {
    let entries = &transcripts.get(session)?.entries;
    entries.iter().find_map(|entry| match entry {
        crate::transcript::Entry::Run(run) if run.runtime_id == runtime_id => Some(run.clone()),
        crate::transcript::Entry::RunGroup { rows, .. } => rows
            .iter()
            .find(|run| run.runtime_id == runtime_id)
            .cloned(),
        _ => None,
    })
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
    pub(crate) fn set_visible(&self, visible: bool) {
        if let Some(live) = &self.live {
            live.host().set_visible(visible);
        }
    }

    pub(crate) fn poll(&mut self, #[cfg(target_arch = "wasm32")] tx: &mut rune::Tx) -> bool {
        #[cfg(target_arch = "wasm32")]
        let changed = self.poll_host(tx);
        #[cfg(not(target_arch = "wasm32"))]
        let changed = self.poll_host();
        let Some(live) = &mut self.live else {
            return false;
        };
        let row = match (self.runs.session(), self.runs.row()) {
            (Some(session), Some(row)) => run_row(&self.transcripts, session, &row.runtime_id),
            _ => None,
        };
        let host = live.manager.host(&live.id).unwrap();
        self.runs.poll(host, row.as_ref());
        let project = self
            .work_id
            .as_ref()
            .and_then(|id| self.projects.get_mut(id));
        live.work.poll(host, project) || changed
    }

    /// The open run inspector, if any. It belongs to the conversation pane.
    pub(crate) fn inspecting(&self) -> Option<&crate::live::run::Inspector> {
        Some(&self.runs).filter(|runs| runs.row().is_some())
    }

    /// Drive the overview's reads. `now` is the app clock in seconds.
    pub(crate) fn poll_overview(&mut self, now: f64, tx: &mut rune::Tx) -> bool {
        let capability = self.avenor;
        let Self {
            live,
            overview,
            overview_poll,
            ..
        } = self;
        let (Some(live), Some(overview)) = (live, overview) else {
            overview_poll.reset();
            return false;
        };
        overview_poll.poll(live.host(), overview, capability, now, tx)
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
        self.new_project = next.new_project.clone();
        self.notice = next.notice.clone();
        if matches!(
            next.status,
            crate::live::Status::Refused(_) | crate::live::Status::Offline(_)
        ) {
            self.notice = self.status.clone();
        }
        self.blocked = next.blocked;
        self.skills = next.editor.skills.clone();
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
            let edited =
                draft.edit.text != next.editor.text || draft.saved_pills() != next.editor.pills;
            if (selection_changed || !draft.editable()) && edited {
                draft.set_edit(&next.editor.text, &next.editor.pills);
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
        if let Some(id) = &selected
            && let Some(draft) = self.drafts.get_mut(id)
        {
            draft.refresh_mentions(&self.skills);
        }
        let avenor = next.avenor;
        let node = next.node;
        let harness = next.harness.clone();
        let caps = next.caps;
        let node_info = next.node_info.clone();
        let harness_models = next.harness_models.clone();
        let harness_usage = next.harness_usage.clone();
        live.current = next;
        if self.avenor != avenor {
            self.avenor = avenor;
            if self.avenor.is_none() {
                self.overview = None;
            }
            self.group();
        }
        self.node = node;
        if self.harness != harness {
            self.harness = harness;
            self.reset_harness();
        }
        self.caps = caps;
        self.node_info = node_info;
        self.harness_models = harness_models;
        self.harness_usage = harness_usage;
        self.reset_placement();
        if (selection_changed || changed) && self.selected != selected {
            self.selected = None;
            self.mode = Mode::Browse;
            if let Some(id) = selected
                && let Some(row) = self.sessions.get(&id)
            {
                self.collapsed.remove(&row.section());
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
            new_project: None,
            skills: vec![],
            projects: projects.into_iter().map(|p| (p.id.clone(), p)).collect(),
            sessions: BTreeMap::new(),
            transcripts: BTreeMap::new(),
            drafts: BTreeMap::new(),
            settings: BTreeMap::new(),
            requests: vec![],
            hidden,
            collapsed: BTreeSet::new(),
            expanded_threads: BTreeSet::new(),
            filter: String::new(),
            selected: None,
            work_id: None,
            view: ActiveView::Session,
            avenor: None,
            node: None,
            harness: None,
            new_harness: "poo".into(),
            new_placement: String::new(),
            new_model: rune::TextEdit::default(),
            caps: None,
            node_info: None,
            harness_models: None,
            harness_usage: None,
            overview: None,
            mode: Mode::Browse,
            runs: Default::default(),
            overview_poll: Default::default(),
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
        (self.view == ActiveView::Work)
            .then(|| self.project(self.work_id.as_deref()))
            .flatten()
    }
    /// The top-level view the window currently shows.
    pub fn view(&self) -> ActiveView {
        self.view
    }
    pub(crate) fn set_view(&mut self, view: ActiveView) {
        self.view = view;
    }
    /// The project Work should open for: the remembered one, then the selected
    /// session's project, then the new-session location, then the first project.
    fn work_target(&self) -> Option<String> {
        self.work_id
            .clone()
            .or_else(|| {
                self.selected
                    .as_deref()
                    .and_then(|id| self.sessions.get(id))
                    .and_then(|session| session.project_id.clone())
            })
            .or_else(|| self.new_project.clone())
            .or_else(|| self.projects.keys().next().cloned())
    }
    /// Whether any known conversation or session is waiting for a decision.
    pub(crate) fn attention_waiting(&self) -> bool {
        let conversation = self.overview.as_ref().is_some_and(|overview| {
            overview
                .attention
                .rows
                .iter()
                .any(|row| row.pending_permission)
        });
        let ask = self.sessions.keys().any(|id| {
            self.transcripts.get(id).is_some_and(|transcript| {
                transcript.ask().is_some() && transcript.answer().is_none()
            })
        });
        conversation || ask
    }
    pub(crate) fn thread_expanded(&self, id: &str) -> bool {
        self.expanded_threads.contains(id)
    }
    /// The Avenor overview screen, when it is open.
    pub fn overview(&self) -> Option<&crate::overview::Overview> {
        self.overview.as_ref()
    }
    pub(crate) fn overview_mut(&mut self) -> Option<&mut crate::overview::Overview> {
        self.overview.as_mut()
    }
    /// The open group's detail, when the groups board has one.
    pub(crate) fn group_detail_mut(&mut self) -> Option<&mut crate::overview::GroupDetail> {
        self.overview.as_mut()?.groups.detail.as_mut()
    }
    /// Whether this host advertises the Avenor surface.
    pub(crate) fn avenor(&self) -> Option<derby_wire::AvenorCapability> {
        self.avenor
    }

    /// The node-info state this host reported.
    pub(crate) fn node_info(&self) -> Option<&derby_state::NodeInfoState> {
        self.node_info.as_ref()
    }

    /// The harness model catalog state this host reported.
    pub fn harness_models(&self) -> Option<&derby_state::HarnessModelsState> {
        self.harness_models.as_ref()
    }

    /// The harness quota usage state this host reported.
    pub fn harness_usage(&self) -> Option<&derby_state::HarnessUsageState> {
        self.harness_usage.as_ref()
    }

    /// Ask this host for a fresh node snapshot.
    pub(crate) fn refresh_node(&mut self) {
        if let Some(live) = &self.live {
            live.host().refresh_node();
        }
    }

    /// Request the harness model catalog; `refresh` bypasses the host cache.
    pub fn refresh_harness_models(&mut self, refresh: bool) {
        if let Some(live) = &self.live {
            live.host().refresh_harness_models(refresh);
        }
    }

    /// Request the harness quota usage; `refresh` bypasses the host cache.
    pub fn refresh_harness_usage(&mut self, refresh: bool) {
        if let Some(live) = &self.live {
            live.host().refresh_harness_usage(refresh);
        }
    }

    /// The advertised harness choices, or `None` when the host does not
    /// advertise `derby.harness` with at least one harness.
    pub fn harness_choices(&self) -> Option<Vec<String>> {
        let capability = self.harness.as_ref()?;
        if capability.harnesses.is_empty() {
            return None;
        }
        let mut choices = vec!["poo".to_string()];
        for harness in &capability.harnesses {
            if harness != "poo" && !choices.contains(harness) {
                choices.push(harness.clone());
            }
        }
        Some(choices)
    }

    pub fn new_harness(&self) -> &str {
        &self.new_harness
    }

    /// The placement choices for the selected harness, with whether the
    /// recorded supervisor policy is stale. Hidden when agy is not selected or
    /// the node reports no placements.
    pub(crate) fn placement_options(&self) -> Option<(&[derby_wire::derby::NodePlacement], bool)> {
        if self.new_harness != "agy" {
            return None;
        }
        let derby_state::NodeInfoState::Ready(info) = self.node_info.as_ref()? else {
            return None;
        };
        if info.placements.is_empty() {
            return None;
        }
        Some((&info.placements, info.placements_stale.unwrap_or(false)))
    }

    pub fn new_placement(&self) -> &str {
        &self.new_placement
    }

    pub(crate) fn new_model_edit(&self) -> &rune::TextEdit {
        &self.new_model
    }

    pub(crate) fn new_model_edit_mut(&mut self) -> &mut rune::TextEdit {
        &mut self.new_model
    }

    /// The selected session's capabilities, with native defaults while they
    /// are unknown or when the host does not support `derby/session.caps`.
    pub fn caps(&self) -> derby_wire::derby::SessionCapsResult {
        self.caps.unwrap_or_else(derby_state::native_caps)
    }

    fn reset_harness(&mut self) {
        let allowed = self
            .harness_choices()
            .is_some_and(|choices| choices.contains(&self.new_harness));
        if !allowed {
            self.new_harness = "poo".into();
        }
    }

    fn reset_placement(&mut self) {
        let keep = self.placement_options().is_some_and(|(placements, stale)| {
            !stale
                && !self.new_placement.is_empty()
                && placements
                    .iter()
                    .any(|placement| placement.id.as_str() == self.new_placement)
        });
        if !keep {
            self.new_placement.clear();
        }
    }

    fn selected_placement(&self) -> String {
        let keep = self.placement_options().is_some_and(|(placements, stale)| {
            !stale
                && !self.new_placement.is_empty()
                && placements
                    .iter()
                    .any(|placement| placement.id.as_str() == self.new_placement)
        });
        if keep {
            self.new_placement.clone()
        } else {
            String::new()
        }
    }

    fn create_action(&self, working_dir: String) -> Action {
        let harness = self
            .harness_choices()
            .filter(|choices| choices.contains(&self.new_harness))
            .map_or_else(|| "poo".into(), |_| self.new_harness.clone());
        let model = if harness == "poo" {
            String::new()
        } else {
            self.new_model.text.trim().to_owned()
        };
        let placement = if harness == "poo" {
            String::new()
        } else {
            self.selected_placement()
        };
        Action::CreateIn {
            working_dir,
            harness,
            model,
            placement,
        }
    }
    pub fn work_mut(&mut self) -> Option<&mut crate::work::Work> {
        Some(&mut self.projects.get_mut(self.work_id.as_ref()?)?.work)
    }
    pub fn selected(&self) -> Option<&Session> {
        if self.view != ActiveView::Session {
            return None;
        }
        self.session(self.selected.as_deref()?)
    }
    pub(crate) fn selected_id(&self) -> Option<&str> {
        self.selected.as_deref()
    }
    pub fn transcript(&self, id: &str) -> Option<&Transcript> {
        self.transcripts.get(id)
    }
    pub fn transcript_mut(&mut self, id: &str) -> Option<&mut Transcript> {
        self.session(id)?;
        Some(self.transcripts.entry(id.into()).or_default())
    }
    pub fn share_text(&self, id: &str) -> Option<String> {
        let title = self.session(id)?.title.clone();
        let transcript = self.transcript(id)?;
        let mut out = title;
        for entry in &transcript.entries {
            let line = match entry {
                crate::transcript::Entry::User(text) => format!("You: {text}"),
                crate::transcript::Entry::Message { source, .. } => source.as_str().to_owned(),
                crate::transcript::Entry::Reasoning { source, .. } => {
                    format!("Reasoning: {}", source.as_str())
                }
                crate::transcript::Entry::Tool(tool) => match &tool.result {
                    Some(Ok(result)) if !result.trim().is_empty() => {
                        format!("Tool {}:\n{result}", tool.tool)
                    }
                    Some(Err(error)) if !error.trim().is_empty() => {
                        format!("Tool {} failed: {error}", tool.tool)
                    }
                    _ => format!("Tool {}: {}", tool.tool, tool.summary),
                },
                crate::transcript::Entry::Retired { tool, resolution } => {
                    let outcome = match resolution {
                        crate::transcript::Resolution::Allowed => "allowed",
                        crate::transcript::Resolution::Denied => "denied",
                        crate::transcript::Resolution::Expired => "expired",
                    };
                    format!("Tool {tool}: {outcome}")
                }
                crate::transcript::Entry::Compaction(notice)
                | crate::transcript::Entry::Handoff(notice) => notice.summary.clone(),
                crate::transcript::Entry::Unknown(text) => text.clone(),
                _ => continue,
            };
            if !out.is_empty() {
                out.push_str("\n\n");
            }
            out.push_str(&line);
            if out.len() > 100_000 {
                let cut = out.floor_char_boundary(100_000);
                out.truncate(cut);
                out.push('…');
                break;
            }
        }
        (!out.trim().is_empty()).then_some(out)
    }
    pub fn draft(&self) -> Option<&Draft> {
        self.drafts.get(&self.selected()?.id)
    }
    pub fn draft_mut(&mut self, id: &str) -> Option<&mut Draft> {
        self.drafts.get_mut(id)
    }
    pub(crate) fn skills(&self) -> &[crate::completion::Skill] {
        &self.skills
    }
    #[cfg(not(target_arch = "wasm32"))]
    pub(crate) fn local_files(&self) -> bool {
        self.live.as_ref().is_none_or(|live| {
            live.manager
                .host(&live.id)
                .is_some_and(|host| host.descriptor.kind == crate::live::HostKind::Local)
        })
    }
    pub(crate) fn edit(&mut self) {
        if let Some(id) = self.selected().map(|session| session.id.clone()) {
            self.edit_session(&id);
        }
    }
    pub(crate) fn edit_session(&mut self, id: &str) {
        if let Some(draft) = self.drafts.get_mut(id) {
            if self.selected.as_deref() == Some(id) {
                crate::completion::sync(draft);
                draft.refresh_mentions(&self.skills);
            }
            if let Some(live) = &self.live {
                live.host()
                    .edit(id.into(), draft.edit.text.clone(), draft.saved_pills());
            }
        }
    }
    #[cfg(target_arch = "wasm32")]
    pub(crate) fn web_host(&self) -> Option<&crate::live::LiveHost> {
        self.live.as_ref().map(Live::host)
    }
    pub(crate) fn refresh_models(&self) {
        if let Some(live) = &self.live {
            live.host().refresh_models();
        }
    }
    pub(crate) fn attach(&self, id: String, files: Vec<crate::live::PickedFile>) {
        if !self.caps().attachments {
            return;
        }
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
        if self.runs.session() != Some(id.as_str()) {
            self.runs.close();
        }
        self.work_id = None;
        self.overview = None;
        self.view = ActiveView::Session;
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

    pub(crate) fn set_session_harness(&mut self, id: &str, harness: Option<HarnessName>) {
        if let Some(session) = self.sessions.get_mut(id) {
            session.harness = harness;
        }
    }

    pub(crate) fn set_session_placement(&mut self, id: &str, placement: Option<String>) {
        if let Some(session) = self.sessions.get_mut(id) {
            session.placement = placement;
        }
    }
    pub fn mode(&self) -> Mode {
        self.mode
    }
    pub fn is_empty(&self) -> bool {
        self.sessions.is_empty()
    }
    pub fn collapsed(&self, id: &Section) -> bool {
        self.collapsed.contains(id)
    }

    fn group(&mut self) {
        let mut groups = BTreeMap::<_, Vec<_>>::new();
        if self.filter.is_empty() {
            for id in self.projects.keys() {
                groups.insert(Section::Project(id.clone()), vec![]);
            }
        }
        for session in self.sessions.values() {
            if self.filter.is_empty() || session.title.to_lowercase().contains(&self.filter) {
                groups
                    .entry(session.section())
                    .or_default()
                    .push(&session.id);
            }
        }
        self.rows.clear();
        for (section, ids) in groups.iter() {
            let collapsed = self.collapsed(section);
            self.rows.push(Row::Heading {
                section: section.clone(),
                count: ids.len(),
            });
            if !collapsed {
                for id in ids.iter() {
                    self.rows.push(Row::Session((*id).clone()));
                    if self.expanded_threads.contains(*id)
                        && let Some(transcript) = self.transcripts.get(*id)
                    {
                        for run in transcript.sub_runs() {
                            self.rows.push(Row::SubRun {
                                session_id: (*id).clone(),
                                run,
                            });
                        }
                    }
                }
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
        self.collapsed.remove(
            &project_id
                .clone()
                .map_or(Section::Isolated, Section::Project),
        );
        self.sessions.insert(
            id.clone(),
            Session {
                id: id.clone(),
                title,
                project_id,
                harness: None,
                placement: None,
                can_fork: true,
                working_dir: "-".into(),
                untitled: false,
                live: false,
                running: false,
                active_jobs: 0,
                active_feeds: 0,
                terminal: false,
            },
        );
        self.select(id);
    }

    pub fn dispatch(&mut self, action: Action) {
        use Action::*;
        if let Some(live) = &self.live {
            match &action {
                Select(id) if self.sessions.contains_key(id) => live.host().action(action.clone()),
                NewIn(id) => {
                    let action = self.create_action(id.clone());
                    live.host().action(action);
                    self.view = ActiveView::Session;
                    self.overview = None;
                    self.work_id = None;
                    self.filter.clear();
                    self.group();
                    return;
                }
                New => {
                    let action =
                        self.create_action(self.new_project.clone().unwrap_or_else(|| "-".into()));
                    live.host().action(action);
                    self.view = ActiveView::Session;
                    self.overview = None;
                    self.work_id = None;
                    self.filter.clear();
                    self.group();
                    return;
                }
                SetNewProject(project) => {
                    self.new_project = project.clone();
                    live.host().action(SetNewProject(project.clone()));
                    return;
                }
                RegisterProject { .. } => {
                    live.host().action(action.clone());
                    return;
                }
                Rename(id, title)
                    if self.active(id, Mode::Rename)
                        && self.sessions.get(id).is_some_and(Session::can_rename)
                        && !title.trim().is_empty() =>
                {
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
                Kill(id) if self.sessions.contains_key(id) => {
                    live.host().action(action);
                    return;
                }
                Stop(id) if self.sessions.contains_key(id) => {
                    live.host().action(action);
                    return;
                }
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
            ShowSessions => {
                self.mode = Mode::Browse;
                self.work_id = None;
                self.overview = None;
                self.view = ActiveView::Session;
                return;
            }
            ShowNewSession => {
                self.mode = Mode::Browse;
                self.overview = None;
                self.view = ActiveView::NewSession;
                return;
            }
            OpenNodes => {
                self.mode = Mode::Browse;
                self.overview = None;
                self.view = ActiveView::Nodes;
                return;
            }
            ShowWork => {
                self.mode = Mode::Browse;
                self.overview = None;
                self.work_id = self.work_target();
                self.view = ActiveView::Work;
                return;
            }
            OpenOverview => {
                self.mode = Mode::Browse;
                self.work_id = None;
                self.view = ActiveView::Overview;
                self.overview = self
                    .avenor
                    .is_some()
                    .then(crate::overview::Overview::default);
                return;
            }
            OpenWork(id) if self.projects.contains_key(&id) => {
                self.mode = Mode::Browse;
                self.overview = None;
                self.work_id = Some(id);
                self.view = ActiveView::Work;
                return;
            }
            BackToSessions if self.overview.is_some() || self.view == ActiveView::Overview => {
                self.overview = None;
                self.view = ActiveView::Session;
            }
            BackToSessions if self.work_id.is_some() || self.view == ActiveView::Work => {
                let project = self.work_id.take();
                if let Some(id) = &project {
                    self.collapsed.remove(&Section::Project(id.clone()));
                }
                self.filter.clear();
                self.view = ActiveView::Session;
                if let Some(project) = &project
                    && !self
                        .selected()
                        .is_some_and(|s| s.project_id.as_deref() == Some(project.as_str()))
                {
                    self.selected = None;
                    if let Some(session) = self
                        .sessions
                        .values()
                        .find(|s| s.project_id.as_deref() == Some(project.as_str()))
                    {
                        let id = session.id.clone();
                        if let Some(live) = &self.live {
                            live.host().action(Select(id.clone()));
                        }
                        self.select(id);
                    }
                }
            }
            BackToSessions if self.view != ActiveView::Session => {
                self.view = ActiveView::Session;
            }
            Answer(answer) if self.active(&answer.session_id, Mode::Browse) => {
                if let Some(t) = self.transcripts.get_mut(&answer.session_id) {
                    t.dispatch(answer);
                }
                return;
            }
            Send(id) => {
                let title = self.auto_title(&id);
                let sent = self.compose(id.clone(), Draft::send);
                if sent
                    && let Some(title) = title
                    && let Some(live) = &self.live
                {
                    live.host().auto_title(id, title);
                }
                return;
            }
            SetNewProject(project) => {
                self.new_project = project;
                return;
            }
            RegisterProject { .. } => {
                self.notice = Some("Adding folders is only available on a live host.".into());
                return;
            }
            Attachment(id, action) => {
                self.compose(id, |d, _| d.attachment(action));
                return;
            }
            Recover(id, submission, choice) => {
                self.compose(id, |d, _| d.resolve(&submission, choice));
                return;
            }
            Select(id) if self.sessions.contains_key(&id) => return self.select(id),
            Begin(id, mode)
                if self.active(&id, Mode::Browse)
                    && (mode != Mode::Rename
                        || self.sessions.get(&id).is_some_and(Session::can_rename)) =>
            {
                if mode == Mode::Rename && self.selected_row().is_none() {
                    self.collapsed.remove(&self.sessions[&id].section());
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
            Rename(id, title)
                if self.active(&id, Mode::Rename)
                    && self.sessions.get(&id).is_some_and(Session::can_rename)
                    && !title.trim().is_empty() =>
            {
                self.sessions.get_mut(&id).unwrap().title = title.trim().into();
            }
            Bind(id, project)
                if self.active(&id, Mode::Bind) && self.projects.contains_key(&project) =>
            {
                let target = Some(project);
                self.collapsed
                    .remove(&Section::Project(target.clone().unwrap()));
                let session = self.sessions.get_mut(&id).unwrap();
                session.project_id = target;
                session.terminal = false;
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
            Kill(id) if self.sessions.contains_key(&id) => {
                if let Some(transcript) = self.transcripts.get_mut(&id) {
                    transcript.stop();
                }
            }
            Stop(id) if self.sessions.contains_key(&id) => {
                if let Some(transcript) = self.transcripts.get_mut(&id) {
                    transcript.stop();
                }
            }
            NewIn(id) if self.projects.contains_key(&id) => {
                self.filter.clear();
                self.create("New session".into(), Some(id));
            }
            New => {
                self.filter.clear();
                self.create(
                    "New session".into(),
                    self.new_project
                        .clone()
                        .or_else(|| self.work_id.clone())
                        .or_else(|| {
                            self.selected
                                .as_deref()
                                .and_then(|id| self.sessions.get(id))
                                .and_then(|session| session.project_id.clone())
                        }),
                );
            }
            Toggle(id) => {
                if !self.collapsed.remove(&id) {
                    self.collapsed.insert(id);
                }
            }
            ToggleThread(id) => {
                if !self.expanded_threads.remove(&id) {
                    self.expanded_threads.insert(id);
                }
                self.group();
                return;
            }
            OpenRun(session, runtime_id) => {
                let Some(row) = run_row(&self.transcripts, &session, &runtime_id) else {
                    return;
                };
                self.runs.open(&session, row);
                return;
            }
            CloseRun => {
                self.runs.close();
                return;
            }
            SetHarness(harness)
                if self
                    .harness_choices()
                    .is_some_and(|choices| choices.contains(&harness)) =>
            {
                self.new_harness = harness;
                self.reset_placement();
                return;
            }
            SetPlacement(placement)
                if placement.is_empty()
                    || self.placement_options().is_some_and(|(placements, stale)| {
                        !stale
                            && placements
                                .iter()
                                .any(|entry| entry.id.as_str() == placement)
                    }) =>
            {
                self.new_placement = placement;
                return;
            }
            Filter(query) => self.filter = query.trim().to_lowercase(),
            _ => return,
        }
        self.mode = Mode::Browse;
        self.group();
    }

    fn compose(
        &mut self,
        id: String,
        apply: impl FnOnce(&mut Draft, bool) -> Option<Request>,
    ) -> bool {
        if !self.active(&id, Mode::Browse) {
            return false;
        }
        let working = self.working();
        if let Some(request) = self.draft_mut(&id).and_then(|draft| apply(draft, working)) {
            if let Some(live) = &self.live {
                live.host().compose(id, request, vec![]);
            } else {
                self.requests.push((id, request));
            }
            return true;
        }
        false
    }

    fn auto_title(&self, id: &str) -> Option<String> {
        let session = self.sessions.get(id)?;
        if !session.untitled || !session.can_rename() {
            return None;
        }
        let prompt = self
            .drafts
            .get(id)
            .map_or(String::new(), |draft| draft.expanded_text());
        Some(session_title(
            session,
            self.project(session.project_id.as_deref()),
            &prompt,
        ))
    }
}

fn slug_words(text: &str) -> Vec<String> {
    text.split(|c: char| !c.is_ascii_alphanumeric())
        .map(str::to_ascii_lowercase)
        .filter(|part| !part.is_empty())
        .collect()
}

fn token_slug(text: &str) -> String {
    let mut out = String::new();
    for part in slug_words(text) {
        if !out.is_empty() {
            out.push('-');
        }
        out.push_str(&part);
    }
    let trimmed = out.trim_matches('-');
    trimmed
        .chars()
        .take(32)
        .collect::<String>()
        .trim_end_matches('-')
        .to_owned()
}

fn digits_after(lower: &str, mut index: usize, allow_hash: bool) -> Option<String> {
    let bytes = lower.as_bytes();
    if allow_hash && index < bytes.len() && bytes[index] == b'#' {
        index += 1;
    } else if allow_hash {
        while index < bytes.len() && bytes[index] == b' ' {
            index += 1;
        }
        if index < bytes.len() && bytes[index] == b'#' {
            index += 1;
        }
    }
    let start = index;
    while index < bytes.len() && bytes[index].is_ascii_digit() {
        index += 1;
    }
    (index > start).then(|| lower[start..index].to_owned())
}

fn issue_or_pr(prompt: &str) -> Option<String> {
    let lower = prompt.to_ascii_lowercase();
    for (needle, prefix) in [
        ("/issues/", "issue"),
        ("/pull/", "pr"),
        ("/merge_requests/", "pr"),
    ] {
        if let Some(at) = lower.find(needle)
            && let Some(number) = digits_after(&lower, at + needle.len(), false)
        {
            return Some(format!("{prefix}-{number}"));
        }
    }
    for (needle, prefix) in [
        ("pull request", "pr"),
        ("merge request", "pr"),
        ("issue", "issue"),
        ("pr", "pr"),
    ] {
        let mut from = 0;
        while let Some(offset) = lower[from..].find(needle) {
            let at = from + offset;
            let before = lower[..at].chars().next_back();
            let after = lower[at + needle.len()..].chars().next();
            let word_start = before.is_none_or(|c| !c.is_ascii_alphanumeric());
            let word_end = after.is_none_or(|c| !c.is_ascii_alphanumeric());
            if word_start && word_end {
                let rest = at + needle.len();
                let bytes = lower.as_bytes();
                let mut cursor = rest;
                while cursor < bytes.len() && bytes[cursor] == b' ' {
                    cursor += 1;
                }
                if cursor < bytes.len()
                    && bytes[cursor] == b'#'
                    && let Some(number) = digits_after(&lower, cursor, true)
                {
                    return Some(format!("{prefix}-{number}"));
                }
            }
            from = at + needle.len();
        }
    }
    let hash = lower.find('#')?;
    digits_after(&lower, hash, true).map(|number| format!("issue-{number}"))
}

fn keyword(prompt: &str) -> Option<String> {
    const STOP: &[&str] = &[
        "the", "and", "for", "with", "from", "this", "that", "please", "can", "you", "why", "how",
        "what", "does", "are", "was", "were", "will", "would", "could", "should", "have", "has",
        "had", "our", "your", "into", "about", "after", "before", "there", "their", "then", "than",
        "but", "not", "all", "any", "its", "it's", "let", "lets", "help", "need", "want", "use",
        "using", "make", "sure", "look", "check", "review", "update",
    ];
    let mut words = Vec::new();
    for word in slug_words(prompt) {
        if word.len() < 3
            || word.bytes().all(|byte| byte.is_ascii_digit())
            || STOP.contains(&word.as_str())
            || words.contains(&word)
        {
            continue;
        }
        words.push(word);
        if words.len() == 2 {
            break;
        }
    }
    (!words.is_empty()).then(|| words.join("-"))
}

fn session_title(session: &Session, project: Option<&Project>, prompt: &str) -> String {
    let base = project
        .map(|p| p.name.clone())
        .or_else(|| {
            let name = session
                .working_dir
                .trim_end_matches('/')
                .rsplit('/')
                .next()
                .unwrap_or_default();
            (name != "-" && !name.is_empty() && !name.starts_with("session-"))
                .then(|| name.to_owned())
        })
        .map(|name| token_slug(&name))
        .filter(|name| !name.is_empty())
        .unwrap_or_else(|| "untitled".into());
    let mut parts = vec![base];
    if let Some(reference) = issue_or_pr(prompt) {
        parts.push(reference);
    }
    if let Some(word) = keyword(prompt) {
        parts.push(word);
    }
    let title = parts.join("-");
    let mut title: String = title.chars().take(80).collect();
    while title.ends_with('-') {
        title.pop();
    }
    title
}

/// Turn a picked folder into a Derby project slug and display name.
pub(crate) fn folder_project(path: &std::path::Path) -> Option<(String, String)> {
    let name = path
        .file_name()
        .and_then(|name| name.to_str())
        .map(str::trim)
        .filter(|name| !name.is_empty())?
        .chars()
        .filter(|c| !c.is_control())
        .take(128)
        .collect::<String>();
    let slug = token_slug(&name);
    if slug.is_empty() {
        return None;
    }
    Some((slug, name))
}

#[cfg(test)]
mod tests {
    use super::{Action::*, *};

    fn session(id: &str) -> Session {
        Session {
            id: id.into(),
            title: id.into(),
            project_id: None,
            harness: None,
            placement: None,
            can_fork: false,
            working_dir: "-".into(),
            untitled: false,
            live: false,
            running: false,
            active_jobs: 0,
            active_feeds: 0,
            terminal: false,
        }
    }

    #[test]
    fn first_prompt_names_an_untitled_session_from_project_reference_and_keyword() {
        let project = Project {
            id: "derby".into(),
            name: "Derby".into(),
            path: "~/Code/derby".into(),
            work: Default::default(),
        };
        let session = Session {
            id: "s".into(),
            title: "Untitled".into(),
            project_id: Some("derby".into()),
            can_fork: false,
            working_dir: "/tmp/workspace".into(),
            untitled: true,
            ..session("s")
        };
        assert_eq!(
            session_title(&session, Some(&project), "Fix the flaky test in PR #42"),
            "derby-pr-42-fix-flaky"
        );
        assert_eq!(
            session_title(&session, Some(&project), "Why does the cache leak #17?"),
            "derby-issue-17-cache-leak"
        );
        let isolated = Session {
            project_id: None,
            working_dir: "/tmp/.derby/workspaces/session-abc".into(),
            ..session.clone()
        };
        assert_eq!(
            session_title(&isolated, None, "Review cache invalidation"),
            "untitled-cache-invalidation"
        );
        let folder = Session {
            working_dir: "/Users/me/Code/notes".into(),
            ..session
        };
        assert_eq!(
            session_title(&folder, None, "Summarize this"),
            "notes-summarize"
        );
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
