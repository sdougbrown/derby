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

/// A quiet session with no activity for this long is hidden by the default
/// sidebar filter.
pub const INACTIVE_AFTER_SECS: i64 = 24 * 60 * 60;

#[derive(Clone, Debug)]
pub struct Session {
    pub id: String,
    pub title: String,
    pub project_id: Option<String>,
    pub harness: Option<HarnessName>,
    pub placement: Option<String>,
    pub room_id: Option<String>,
    pub can_fork: bool,
    pub working_dir: String,
    pub untitled: bool,
    pub live: bool,
    pub running: bool,
    pub active_jobs: i64,
    pub active_feeds: i64,
    pub terminal: bool,
    pub created_at: Option<i64>,
    pub last_activity: Option<i64>,
    pub worktree_id: Option<String>,
    pub worktree_name: Option<String>,
    pub worktree_gone: bool,
}

impl Session {
    pub fn activity_ts(&self) -> Option<i64> {
        self.last_activity.or(self.created_at)
    }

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

/// Sidebar status for one session.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum SessionStatus {
    Waiting,
    Running,
    Errored,
    LiveIdle,
    Idle,
}

pub(crate) fn session_status(model: &Model, session: &Session) -> SessionStatus {
    let transcript = model.transcript(&session.id);
    if transcript.is_some_and(|t| {
        (t.ask().is_some() && t.answer().is_none())
            || t.sub_runs()
                .iter()
                .any(|run| run.state == crate::transcript::RunState::Permission)
    }) {
        return SessionStatus::Waiting;
    }
    if session.running || transcript.is_some_and(|t| t.streaming()) {
        return SessionStatus::Running;
    }
    let blocked = model.blocked.is_some() && model.selected_id() == Some(session.id.as_str());
    if blocked || transcript.is_some_and(|t| t.errored()) {
        return SessionStatus::Errored;
    }
    if session.live {
        return SessionStatus::LiveIdle;
    }
    SessionStatus::Idle
}

pub(crate) fn room_status(room: &derby_wire::derby::RoomSummary) -> SessionStatus {
    if room.pending_permissions > 0 {
        return SessionStatus::Waiting;
    }
    if room.turn_active {
        return SessionStatus::Running;
    }
    if room
        .heads
        .iter()
        .any(|head| head.status == derby_wire::derby::RoomHeadStatus::Errored)
    {
        return SessionStatus::Errored;
    }
    SessionStatus::LiveIdle
}

/// Sidebar urgency order: waiting first, then running/working, errored,
/// live idle, idle.
fn session_rank(status: SessionStatus, session: &Session) -> u8 {
    if status == SessionStatus::Waiting {
        0
    } else if status == SessionStatus::Running
        || session.active_jobs > 0
        || session.active_feeds > 0
    {
        1
    } else if status == SessionStatus::Errored {
        2
    } else if status == SessionStatus::LiveIdle {
        3
    } else {
        4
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

/// Which sessions the sidebar lists.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum SessionFilter {
    #[default]
    Active,
    Waiting,
    Running,
    All,
}

#[derive(Clone, Debug)]
pub enum Action {
    OpenWork(String),
    /// Select and watch one room in the room pane.
    SelectRoom(String),
    /// Expand or collapse one room's head rows in the sidebar.
    ToggleRoom(String),
    /// Create a room and send its first prompt, switching to the room pane.
    CreateRoomAndSend {
        name: String,
        working_dir: String,
        heads: Vec<derby_wire::derby::RoomHeadSpec>,
        max_depth: Option<i64>,
        max_auto: Option<i64>,
        parallel_fanout: bool,
        prompt: String,
        targets: Vec<String>,
    },
    /// Send a message into the selected room.
    SendRoomMessage {
        room_id: String,
        text: String,
        targets: Vec<String>,
    },
    /// Abort the active turn in a room, or a single named agent when `head` is set.
    AbortRoom {
        room_id: String,
        head: Option<String>,
    },
    /// Answer one head permission ask in a room.
    AnswerRoomPermission {
        room_id: String,
        head: String,
        ask_id: String,
        decision: String,
    },
    /// Add an agent to a room from the inline form.
    AddRoomHead {
        room_id: String,
        name: String,
        harness: String,
        model: Option<String>,
        reasoning: Option<String>,
        placement: Option<String>,
        role: Option<String>,
    },
    /// Remove an idle agent from a room (down to 1 remaining agent).
    RemoveRoomHead {
        room_id: String,
        head: String,
    },
    /// Delete a room after confirmation.
    DeleteRoom(String),
    /// Open the inline delete confirmation for a room.
    BeginDeleteRoom(String),
    /// Close the inline room delete confirmation.
    CancelDeleteRoom,
    /// Toggle the inline add-agent form in the multi-agent session pane.
    ToggleRoomAddHead,
    /// Toggle the header Agents popover in the multi-agent session pane.
    ToggleRoomAgents,
    /// Toggle the compact-height footer target picker in the multi-agent composer.
    ToggleRoomCompactTargets,
    /// Select a persisted target (`All` or a single agent) in a multi-agent session.
    SelectRoomTarget {
        room_id: String,
        target: crate::room_target::RoomTarget,
    },
    /// Cycle the persisted target in a multi-agent session (`Alt+Up`/`Alt+Down`).
    CycleRoomTarget {
        room_id: String,
        forward: bool,
    },
    /// Select a persisted target in the multi-agent New Session composer.
    SelectNewRoomTarget(crate::room_target::RoomTarget),
    /// Cycle the persisted target in the multi-agent New Session composer.
    CycleNewRoomTarget(bool),
    /// Toggle the inline `+ Add agent` promotion bar on a 1-agent session.
    ToggleSessionAddAgent,
    /// Choose the harness for the 1-agent session promotion bar.
    SetSessionPromoteHarness(String),
    /// Choose the reasoning level for the 1-agent session promotion bar.
    SetSessionPromoteReasoning(Option<String>),
    /// Choose the placement for the 1-agent session promotion bar.
    SetSessionPromotePlacement(String),
    /// Promote the selected 1-agent session into a multi-agent session.
    PromoteSessionToRoom,
    /// Select the worktree a new session starts in.
    SetNewSessionWorktree(NewSessionWorktree),
    /// Open the Work view's inline new-worktree form.
    WorktreeBeginCreate,
    /// Close the Work view's inline new-worktree form.
    WorktreeCancelCreate,
    /// Create a worktree from the Work view's inline form.
    WorktreeCreate,
    /// Open an inline removal confirmation for one linked worktree.
    WorktreeBeginRemove(String),
    /// Toggle whether removal deletes the worktree's local branch.
    WorktreeSetDeleteBranch(bool),
    /// Close the inline removal confirmation.
    WorktreeCancelRemove,
    /// Confirm removal (or force purge) of one linked worktree.
    WorktreeConfirmRemove {
        worktree_id: String,
        force: bool,
        delete_branch: bool,
    },
    /// Remove every clean merged linked worktree.
    WorktreePruneMerged,
    /// Retry loading the active project's worktrees list.
    WorktreeRefresh,
    /// Choose a room's dispatch mode.
    SetRoomParallel(bool),
    /// Choose the harness for the room pane's add-head form.
    SetRoomAddHeadHarness(String),
    /// Choose one room head's reasoning level.
    SetRoomHeadReasoning {
        index: usize,
        level: Option<String>,
    },
    /// Choose one room head's harness.
    SetRoomHeadHarness {
        index: usize,
        harness: String,
    },
    /// Choose one room head's placement.
    SetRoomHeadPlacement {
        index: usize,
        placement: String,
    },
    /// Toggle a room head's attach-session selector.
    ToggleRoomHeadAttach(usize),
    /// Attach an existing session to one room head.
    SetRoomHeadSession {
        index: usize,
        session_id: Option<String>,
    },
    /// Append a default room head draft.
    AddRoomHeadDraft,
    /// Remove one room head draft.
    RemoveRoomHeadDraft(usize),
    /// Open Work for the remembered or most relevant project, even when none exist yet.
    ShowWork,
    /// Open the Avenor overview for this host.
    OpenOverview,
    /// Switch to the last selected session without clearing its project context.
    ShowSessions,
    BackToSessions,
    /// Open the dedicated new-session setup view.
    ShowNewSession,
    /// Open the new-session view with this project as its location.
    NewSessionIn(String),
    /// Create a session lazily from the new-session screen and send its first prompt.
    CreateAndSend {
        working_dir: String,
        harness: String,
        model: String,
        reasoning: String,
        placement: String,
        prompt: String,
    },
    /// Open the Nodes and Appearance view.
    OpenNodes,
    /// Expand or collapse one session's nested Avenor runs.
    ToggleThread(String),
    SetHarness(String),
    SetPlacement(String),
    /// Choose the new-session model for one harness (or `None` for its default).
    SetNewModel(Option<String>),
    /// Choose the new-session reasoning level for one harness (or `None` for its default).
    SetNewReasoning(Option<String>),
    /// Choose the reasoning level for the room pane's add-head form.
    SetRoomAddHeadReasoning(Option<String>),
    /// Choose the placement for the room pane's add-head form.
    SetRoomAddHeadPlacement(String),
    Select(String),
    Begin(String, Mode),
    Cancel,
    Rename(String, String),
    Bind(String, String),
    ConfirmDelete(String),
    Fork(String),
    Kill(String),
    Share(String),
    Toggle(Section),
    Filter(String),
    SetSessionFilter(SessionFilter),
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
    Room,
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
    Room(String),
    RoomHead {
        room_id: String,
        head: derby_wire::derby::RoomHead,
    },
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
            Self::Room(id) => format!("room-{id}"),
            Self::RoomHead { room_id, head } => format!("room-{room_id}-head-{}", head.name),
            Self::SubRun { session_id, run } => {
                format!("subrun-{session_id}-{}", run.runtime_id)
            }
        }
    }
}

#[derive(Default)]
pub(crate) struct NewSessionDraft {
    pub prompt: rune::TextEdit,
    pub completion: crate::completion::Completion,
    pub harness_models: BTreeMap<String, Option<String>>,
    pub harness_reasoning: BTreeMap<String, Option<String>>,
    pub picker_open: bool,
    pub picker_search: rune::TextEdit,
    pub picker_active: usize,
    pub picker_target: Option<ModelPickerTarget>,
    pub creating: bool,
    pub creating_as_room: bool,
    pub error: Option<String>,
    pub room: RoomDraft,
    pub worktree: NewSessionWorktree,
    pub new_worktree_name: rune::TextEdit,
    pub new_worktree_branch: rune::TextEdit,
    pub worktree_creating: bool,
    pub worktree_error: Option<String>,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum NewSessionWorktree {
    #[default]
    Main,
    Existing(String),
    New,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum ModelPickerTarget {
    Session,
    RoomHead(usize),
    RoomAddHead,
    SessionPromote,
}

pub(crate) struct RoomHeadDraft {
    pub name: rune::TextEdit,
    pub harness: String,
    pub model: Option<String>,
    pub reasoning: Option<String>,
    pub placement: String,
    pub role: rune::TextEdit,
    pub session_id: Option<String>,
    pub attach_open: bool,
}

impl RoomHeadDraft {
    fn new(name: &str, harness: &str) -> Self {
        Self {
            name: rune::TextEdit::new(name),
            harness: harness.into(),
            model: None,
            reasoning: None,
            placement: String::new(),
            role: rune::TextEdit::default(),
            session_id: None,
            attach_open: false,
        }
    }
}

#[derive(Default)]
pub(crate) struct RoomDraft {
    pub name: rune::TextEdit,
    pub parallel: bool,
    pub heads: Vec<RoomHeadDraft>,
    pub target: crate::room_target::RoomTarget,
    pub skipped_mentions: BTreeSet<String>,
}

/// Persistent per-room composer state so drafts, paste pills, target selection,
/// and refusals survive switching rooms and rejected sends.
#[derive(Default)]
pub(crate) struct RoomSessionDraft {
    pub draft: Draft,
    pub target: crate::room_target::RoomTarget,
    pub skipped_mentions: BTreeSet<String>,
    pub sending: bool,
    pub send_seq_baseline: u64,
    pub refusal: Option<String>,
}

/// Inline `+ Add agent` promotion bar state on a 1-agent session.
pub(crate) struct SessionPromoteDraft {
    pub open: bool,
    pub name: rune::TextEdit,
    pub harness: String,
    pub model: Option<String>,
    pub reasoning: Option<String>,
    pub placement: String,
    pub role: rune::TextEdit,
    pub promoting: bool,
    pub error: Option<String>,
    pub seen_error_seq: u64,
    pub pending_target: Option<String>,
    pub origin_session_id: Option<String>,
}

impl Default for SessionPromoteDraft {
    fn default() -> Self {
        Self {
            open: false,
            name: rune::TextEdit::default(),
            harness: "poo".into(),
            model: None,
            reasoning: None,
            placement: String::new(),
            role: rune::TextEdit::default(),
            promoting: false,
            error: None,
            seen_error_seq: 0,
            pending_target: None,
            origin_session_id: None,
        }
    }
}

pub(crate) struct RoomView {
    pub agents_open: bool,
    pub compact_targets_open: bool,
    pub add_open: bool,
    pub add_name: rune::TextEdit,
    pub add_harness: String,
    pub add_model: Option<String>,
    pub add_reasoning: Option<String>,
    pub add_placement: String,
    pub add_role: rune::TextEdit,
    pub add_error: Option<String>,
    pub delete_confirm: bool,
    pub room_id: Option<String>,
}

impl Default for RoomView {
    fn default() -> Self {
        Self {
            agents_open: false,
            compact_targets_open: false,
            add_open: false,
            add_name: rune::TextEdit::default(),
            add_harness: "poo".into(),
            add_model: None,
            add_reasoning: None,
            add_placement: String::new(),
            add_role: rune::TextEdit::default(),
            add_error: None,
            delete_confirm: false,
            room_id: None,
        }
    }
}

impl RoomView {
    fn reset(&mut self, room_id: Option<String>) {
        *self = Self {
            room_id,
            ..Self::default()
        };
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct ModelChoice {
    pub key: String,
    pub value: Option<String>,
    pub label: String,
    pub detail: Option<String>,
}

pub struct Model {
    live: Option<Live>,
    pub(crate) status: Option<String>,
    pub(crate) notice: Option<String>,
    pub(crate) blocked: Option<&'static str>,
    pub(crate) new_project: Option<String>,
    pub(crate) skills: Vec<crate::completion::Skill>,
    pub(crate) host_skills: Vec<crate::completion::Skill>,
    projects: BTreeMap<String, Project>,
    sessions: BTreeMap<String, Session>,
    transcripts: BTreeMap<String, Transcript>,
    drafts: BTreeMap<String, Draft>,
    settings: BTreeMap<String, Settings>,
    pub requests: Vec<(String, Request)>,
    hidden: BTreeSet<String>,
    collapsed: BTreeSet<Section>,
    expanded_threads: BTreeSet<String>,
    expanded_rooms: BTreeSet<String>,
    filter: String,
    session_filter: SessionFilter,
    hidden_inactive_count: usize,
    now_secs: Option<i64>,
    selected: Option<String>,
    selected_room: Option<String>,
    pub(crate) room_view: RoomView,
    pub(crate) room_drafts: BTreeMap<String, RoomSessionDraft>,
    pub(crate) room_send_outcomes: BTreeMap<String, derby_state::RoomSendOutcome>,
    pub(crate) session_promote: SessionPromoteDraft,
    work_id: Option<String>,
    view: ActiveView,
    pub(crate) avenor: Option<derby_wire::AvenorCapability>,
    pub(crate) node: Option<derby_wire::NodeCapability>,
    pub(crate) harness: Option<derby_wire::HarnessCapability>,
    pub(crate) room: Option<derby_wire::RoomCapability>,
    pub(crate) room_catalog: derby_state::RoomCatalogState,
    pub(crate) watched_room: Option<derby_state::WatchedRoom>,
    pub(crate) new_harness: String,
    pub(crate) new_placement: String,
    pub(crate) new_model: rune::TextEdit,
    pub(crate) new_draft: NewSessionDraft,
    pub(crate) poo_models: Vec<derby_wire::poo::ModelInfo>,
    pub(crate) caps: Option<derby_wire::derby::SessionCapsResult>,
    pub(crate) node_info: Option<derby_state::NodeInfoState>,
    pub(crate) harness_models: BTreeMap<String, derby_state::HarnessModelsState>,
    pub(crate) harness_usage: Option<derby_state::HarnessUsageState>,
    pub(crate) overview: Option<crate::overview::Overview>,
    background_attention_waiting: bool,
    mode: Mode,
    pub(crate) runs: crate::live::run::Inspector,
    pub(crate) overview_poll: crate::live::overview::Poller,
    pub(crate) rows: Vec<Row>,
}

#[derive(Clone, Debug)]
struct NewWorktreeRequest {
    project_id: String,
    name: derby_wire::derby::GitCreateWorktreeParamsName,
    branch: Option<derby_wire::derby::GitCreateWorktreeParamsBranch>,
}

fn validate_worktree_name(
    name: &str,
) -> Result<derby_wire::derby::GitCreateWorktreeParamsName, String> {
    if name.is_empty() {
        return Err("Enter a worktree name.".into());
    }
    if name.contains("..") {
        return Err("Worktree name cannot contain ..".into());
    }
    derby_wire::derby::GitCreateWorktreeParamsName::try_from(name).map_err(|_| {
        "Worktree name must start with a letter or digit, use letters, digits, ., _, or -, and be 64 characters or fewer."
            .into()
    })
}

fn validate_worktree_branch(
    branch: &str,
) -> Result<Option<derby_wire::derby::GitCreateWorktreeParamsBranch>, String> {
    if branch.is_empty() {
        return Ok(None);
    }
    derby_wire::derby::GitCreateWorktreeParamsBranch::try_from(branch)
        .map(Some)
        .map_err(|_| "Branch name is too long.".into())
}

fn push_offline_worktree(project: &mut Project, request: &NewWorktreeRequest) -> String {
    let id = unique_worktree_id(&project.work.worktrees);
    let name = request.name.as_str();
    let branch = request
        .branch
        .as_ref()
        .map(|value| value.as_str().to_owned())
        .unwrap_or_else(|| name.to_owned());
    project.work.worktrees.push(crate::work::Worktree {
        id: id.clone(),
        name: format!("{}-{name}", request.project_id),
        path_display: format!("~/_wt/{}-{name}", request.project_id),
        branch: Some(branch),
        head_sha: "0".repeat(40),
        is_main: false,
        dirty: false,
        modified_count: 0,
        untracked_count: 0,
        merged: false,
        prunable: false,
    });
    id
}

pub(crate) fn with_working_dir(action: Action, working_dir: String) -> Action {
    match action {
        Action::CreateAndSend {
            harness,
            model,
            reasoning,
            placement,
            prompt,
            ..
        } => Action::CreateAndSend {
            working_dir,
            harness,
            model,
            reasoning,
            placement,
            prompt,
        },
        Action::CreateRoomAndSend {
            name,
            heads,
            max_depth,
            max_auto,
            parallel_fanout,
            prompt,
            targets,
            ..
        } => Action::CreateRoomAndSend {
            name,
            working_dir,
            heads,
            max_depth,
            max_auto,
            parallel_fanout,
            prompt,
            targets,
        },
        other => other,
    }
}

fn split_working_dir(value: &str) -> (Option<&str>, Option<&str>) {
    if value == "-" {
        return (None, None);
    }
    if let Some((project, worktree)) = value.split_once(':') {
        (Some(project), Some(worktree))
    } else {
        (Some(value), None)
    }
}

fn unique_worktree_id(worktrees: &[crate::work::Worktree]) -> String {
    let mut n = worktrees.len();
    loop {
        let candidate = format!("wt_local_{n:012x}");
        if !worktrees.iter().any(|item| item.id == candidate) {
            return candidate;
        }
        n += 1;
    }
}

struct Live {
    work: crate::live::work::Controller,
    worktrees: crate::live::worktrees::Controller,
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

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
extern "C" {
    #[wasm_bindgen(js_namespace = Date, js_name = now)]
    fn js_date_now_ms() -> f64;
}

fn current_unix_secs() -> i64 {
    #[cfg(target_arch = "wasm32")]
    {
        (js_date_now_ms() / 1000.0) as i64
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        chrono::Utc::now().timestamp()
    }
}

impl Model {
    pub fn live(manager: crate::live::HostManager, id: crate::live::HostId) -> Self {
        assert!(manager.host(&id).is_some());
        let mut model = Self::load(vec![], vec![], BTreeSet::new());
        model.poo_models.clear();
        model.live = Some(Live {
            work: Default::default(),
            worktrees: Default::default(),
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
        let worktree_target = match self.view {
            ActiveView::Work => self.work_id.clone(),
            ActiveView::NewSession => self.new_project.clone(),
            _ => None,
        };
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
        let work_changed = live.work.poll(host, project);
        let next_action = live.worktrees.poll(
            host,
            worktree_target.as_deref(),
            &mut self.projects,
            &mut self.new_draft,
        );
        if let Some(action) = next_action {
            self.dispatch(action);
        }
        work_changed || changed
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
            background_attention_waiting,
            ..
        } = self;
        let Some(live) = live else {
            overview_poll.reset();
            *background_attention_waiting = false;
            return false;
        };
        let host = live.host();
        if !host.visible() {
            return false;
        }
        if let Some(overview) = overview {
            overview_poll.reset_background();
            let changed = overview_poll.poll(host, overview, capability, now, tx);
            *background_attention_waiting = overview
                .attention
                .rows
                .iter()
                .any(|row| row.pending_permission);
            changed
        } else if capability.is_some() {
            overview_poll.reset_overview();
            overview_poll.poll_background_attention(host, background_attention_waiting, now, tx)
        } else {
            overview_poll.reset();
            *background_attention_waiting = false;
            false
        }
    }
    fn poll_host(&mut self, #[cfg(target_arch = "wasm32")] tx: &mut rune::Tx) -> bool {
        let blocked_before = self.blocked;
        let selected_before = self.selected.clone();
        let status_before = selected_before
            .as_deref()
            .and_then(|id| self.sessions.get(id))
            .map(|session| session_status(self, session));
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
        if self.new_project != next.new_project {
            self.new_draft.worktree = NewSessionWorktree::Main;
            self.new_draft.new_worktree_name = rune::TextEdit::default();
            self.new_draft.new_worktree_branch = rune::TextEdit::default();
            self.new_project = next.new_project.clone();
        }
        self.notice = next.notice.clone();
        if matches!(
            next.status,
            crate::live::Status::Refused(_) | crate::live::Status::Offline(_)
        ) {
            self.notice = self.status.clone();
        }
        self.blocked = next.blocked;
        self.skills = next.editor.skills.clone();
        if !self.skills.is_empty() && self.host_skills != self.skills {
            self.host_skills = self.skills.clone();
        }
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
        let room = next.room;
        let room_catalog = next.room_catalog.clone();
        let watched_room = next.watched_room.clone();
        let room_send_outcomes = next.room_send_outcomes.clone();
        let caps = next.caps;
        let node_info = next.node_info.clone();
        let harness_models = next.harness_models.clone();
        let harness_usage = next.harness_usage.clone();
        let poo_models = next.poo_models.clone();
        let creating_session = next.creating_session;
        let create_error = next.create_error.clone();
        let creating_room = next.creating_room;
        let room_create_error = next.room_create_error.clone();
        let promoting_room = next.promoting_room;
        let room_promote_error = next.room_promote_error.clone();
        let room_promote_error_seq = next.room_promote_error_seq;
        let last_created_room_id = next.last_created_room_id.clone();
        live.current = next;
        if self.avenor != avenor {
            self.avenor = avenor;
            if self.avenor.is_none() {
                self.overview = None;
            }
            self.group();
        }
        self.node = node;
        self.harness = harness;
        let rooms_changed = self.room_catalog != room_catalog;
        self.room = room;
        self.room_catalog = room_catalog;
        self.watched_room = watched_room;
        self.room_send_outcomes = room_send_outcomes;
        self.reconcile_room_drafts();
        self.caps = caps;
        self.node_info = node_info;
        self.harness_models = harness_models;
        self.harness_usage = harness_usage;
        self.poo_models = poo_models;
        self.reconcile_new_session_form();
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
        let was_creating = self.new_draft.creating;
        let room_mode = if was_creating {
            self.new_draft.creating_as_room
        } else {
            self.new_session_is_multi_agent()
        };
        let creating = if room_mode {
            creating_room
        } else {
            creating_session
        };
        let create_error = if room_mode {
            room_create_error
        } else {
            create_error
        };
        let combined_creating = creating || self.new_draft.worktree_creating;
        self.new_draft.creating = combined_creating;
        if !combined_creating {
            self.new_draft.creating_as_room = false;
        }
        self.new_draft.error = create_error
            .clone()
            .or_else(|| self.new_draft.worktree_error.clone());
        if was_creating
            && !combined_creating
            && create_error.is_none()
            && self.new_draft.worktree_error.is_none()
        {
            if room_mode {
                let target_room = last_created_room_id.clone().or_else(|| {
                    self.watched_room
                        .as_ref()
                        .map(|watched| watched.detail.room_id.to_string())
                });
                if let Some(room_id) = target_room {
                    self.select_room(room_id);
                }
                self.finish_new_room();
            } else {
                self.finish_new_session();
            }
        }
        let was_promoting = self.session_promote.promoting;
        self.session_promote.promoting = promoting_room;
        let new_promote_error = room_promote_error_seq > self.session_promote.seen_error_seq;
        if new_promote_error {
            self.session_promote.seen_error_seq = room_promote_error_seq;
            self.session_promote.error = room_promote_error.clone();
            self.session_promote.pending_target = None;
            self.session_promote.origin_session_id = None;
        }
        if was_promoting && !promoting_room && !new_promote_error {
            let initial_target = self.session_promote.pending_target.take();
            let origin_session = self.session_promote.origin_session_id.take();
            let seen_error_seq = self.session_promote.seen_error_seq;
            self.session_promote = SessionPromoteDraft {
                seen_error_seq,
                ..SessionPromoteDraft::default()
            };
            let target_room = last_created_room_id.or_else(|| {
                self.watched_room
                    .as_ref()
                    .map(|watched| watched.detail.room_id.to_string())
            });
            if let Some(room_id) = target_room {
                if let Some(target_name) = initial_target {
                    self.room_draft_mut(&room_id).target =
                        crate::room_target::RoomTarget::Agent(target_name);
                }
                let still_on_origin = self.view == ActiveView::Session
                    && origin_session.is_some()
                    && self.selected == origin_session;
                if still_on_origin {
                    self.select_room(room_id);
                }
            }
        }
        if let derby_state::RoomCatalogState::Ready(rooms) = &self.room_catalog
            && let Some(id) = &self.selected_room
            && !rooms.iter().any(|room| room.room_id.to_string() == *id)
            && self
                .watched_room
                .as_ref()
                .is_none_or(|watched| watched.detail.room_id.to_string() != *id)
        {
            self.selected_room = None;
            if self.view == ActiveView::Room {
                self.view = ActiveView::Session;
            }
        }
        let status_after = self
            .selected
            .as_deref()
            .and_then(|id| self.sessions.get(id))
            .map(|session| session_status(self, session));
        if changed
            || rooms_changed
            || self.blocked != blocked_before
            || self.selected != selected_before
            || status_after != status_before
        {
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
            host_skills: vec![],
            projects: projects.into_iter().map(|p| (p.id.clone(), p)).collect(),
            sessions: BTreeMap::new(),
            transcripts: BTreeMap::new(),
            drafts: BTreeMap::new(),
            settings: BTreeMap::new(),
            requests: vec![],
            hidden,
            collapsed: BTreeSet::new(),
            expanded_threads: BTreeSet::new(),
            expanded_rooms: BTreeSet::new(),
            filter: String::new(),
            session_filter: SessionFilter::default(),
            hidden_inactive_count: 0,
            now_secs: None,
            selected: None,
            selected_room: None,
            room_view: RoomView::default(),
            room_drafts: BTreeMap::new(),
            room_send_outcomes: BTreeMap::new(),
            session_promote: SessionPromoteDraft::default(),
            work_id: None,
            view: ActiveView::Session,
            avenor: None,
            node: None,
            harness: None,
            room: None,
            room_catalog: Default::default(),
            watched_room: None,
            new_harness: "poo".into(),
            new_placement: String::new(),
            new_model: rune::TextEdit::default(),
            new_draft: Default::default(),
            poo_models: crate::fixtures::poo_models(),
            caps: None,
            node_info: None,
            harness_models: BTreeMap::new(),
            harness_usage: None,
            overview: None,
            background_attention_waiting: false,
            mode: Mode::Browse,
            runs: Default::default(),
            overview_poll: Default::default(),
            rows: vec![],
        };
        model.new_project = model.projects.keys().next().cloned();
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
        let conversation = self.background_attention_waiting
            || self.overview.as_ref().is_some_and(|overview| {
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

    /// Override the wall clock used by the inactivity predicate, for tests.
    pub fn set_now_secs(&mut self, now_secs: Option<i64>) {
        self.now_secs = now_secs;
        self.group();
    }

    fn now_secs(&self) -> i64 {
        self.now_secs.unwrap_or_else(current_unix_secs)
    }

    pub fn session_filter(&self) -> SessionFilter {
        self.session_filter
    }

    pub(crate) fn set_filters(&mut self, query: &str, session_filter: SessionFilter) {
        self.filter = query.trim().to_lowercase();
        self.session_filter = session_filter;
        self.mode = Mode::Browse;
        self.group();
    }

    fn session_inactive(&self, session: &Session, now_secs: i64) -> bool {
        let quiet = session_status(self, session) == SessionStatus::Idle
            && session.active_jobs == 0
            && session.active_feeds == 0;
        if !quiet {
            return false;
        }
        if session.worktree_gone {
            return true;
        }
        session
            .activity_ts()
            .is_some_and(|ts| now_secs.saturating_sub(ts) >= INACTIVE_AFTER_SECS)
    }

    /// How many inactive sessions the default `Active` filter is currently hiding.
    pub fn hidden_inactive_count(&self) -> usize {
        self.hidden_inactive_count
    }

    fn session_visible(&self, session: &Session, now_secs: i64) -> bool {
        let status = session_status(self, session);
        match self.session_filter {
            SessionFilter::All => true,
            SessionFilter::Waiting => status == SessionStatus::Waiting,
            SessionFilter::Running => {
                status == SessionStatus::Running
                    || session.active_jobs > 0
                    || session.active_feeds > 0
            }
            SessionFilter::Active => {
                self.selected_id() == Some(session.id.as_str())
                    || !self.session_inactive(session, now_secs)
            }
        }
    }

    fn session_matches(&self, session: &Session, query: &str) -> bool {
        if query.is_empty() {
            return true;
        }
        if session.title.to_lowercase().contains(query) {
            return true;
        }
        if session
            .project_id
            .as_deref()
            .and_then(|id| self.projects.get(id))
            .is_some_and(|project| project.name.to_lowercase().contains(query))
        {
            return true;
        }
        let harness = match session.harness.as_ref() {
            None | Some(HarnessName::Poo) => "poo",
            Some(HarnessName::Agy) => "agy",
            Some(HarnessName::Claude) => "claude",
            Some(HarnessName::Codex) => "codex",
        };
        if harness.contains(query) {
            return true;
        }
        if session
            .worktree_name
            .as_deref()
            .is_some_and(|name| name.to_lowercase().contains(query))
        {
            return true;
        }
        let dir = session
            .working_dir
            .trim_end_matches('/')
            .rsplit('/')
            .next()
            .unwrap_or_default();
        dir != "-" && dir.to_lowercase().contains(query)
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

    /// The harness model catalog state this host reported for one harness.
    pub fn harness_models_state(&self, harness: &str) -> Option<&derby_state::HarnessModelsState> {
        self.harness_models.get(harness)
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

    /// Request one harness's model catalog; `refresh` bypasses the host cache.
    pub fn refresh_harness_models(&mut self, harness: &str, refresh: bool) {
        if let Some(live) = &self.live {
            live.host().refresh_harness_models(harness, refresh);
        }
    }

    /// Request the harness quota usage; `refresh` bypasses the host cache.
    pub fn refresh_harness_usage(&mut self, refresh: bool) {
        if let Some(live) = &self.live {
            live.host().refresh_harness_usage(refresh);
        }
    }

    /// The advertised `derby.room` capability, when the host supports rooms.
    pub fn room_capability(&self) -> Option<derby_wire::RoomCapability> {
        self.room
    }

    /// The room list catalog for this host.
    pub fn room_catalog(&self) -> &derby_state::RoomCatalogState {
        &self.room_catalog
    }

    /// The room currently watched on this host.
    pub fn watched_room(&self) -> Option<&derby_state::WatchedRoom> {
        self.watched_room.as_ref()
    }

    /// Fetch the room list from this host.
    pub fn refresh_rooms(&mut self) {
        if let Some(live) = &self.live {
            live.host().room_list();
        }
    }

    /// Watch one room and page its journal after `after_seq`.
    pub fn open_room(&mut self, room_id: &str, after_seq: Option<i64>) {
        if let Some(live) = &self.live {
            live.host().open_room(room_id, after_seq);
        }
    }

    /// Create a room with one or more head specs.
    pub fn create_room(
        &mut self,
        name: &str,
        working_dir: &str,
        heads: Vec<derby_wire::derby::RoomHeadSpec>,
        max_depth: Option<i64>,
        max_auto: Option<i64>,
        parallel_fanout: bool,
    ) {
        if let Some(live) = &self.live {
            live.host().create_room(
                name,
                working_dir,
                heads,
                max_depth,
                max_auto,
                parallel_fanout,
            );
        }
    }

    /// Add one head to a room.
    pub fn add_room_head(&mut self, room_id: &str, head: derby_wire::derby::RoomHeadSpec) {
        if let Some(live) = &self.live {
            live.host().add_room_head(room_id, head);
        }
    }

    /// Remove one idle head from a room.
    pub fn remove_room_head(&mut self, room_id: &str, head: &str) {
        if let Some(live) = &self.live {
            live.host().remove_room_head(room_id, head);
        }
    }

    /// Send a message into a room, optionally targeting named heads.
    pub fn send_room_message(&mut self, room_id: &str, text: &str, targets: Vec<String>) {
        if let Some(live) = &self.live {
            live.host().send_room_message(room_id, text, targets);
        }
    }

    /// Abort the active turn in a room, or a single named head when `head` is set.
    pub fn abort_room(&mut self, room_id: &str, head: Option<String>) {
        if let Some(live) = &self.live {
            live.host().abort_room(room_id, head);
        }
    }

    /// Answer one head permission ask in a room.
    pub fn answer_room_permission(
        &mut self,
        room_id: &str,
        head: &str,
        ask_id: &str,
        decision: &str,
    ) {
        if let Some(live) = &self.live {
            live.host()
                .answer_room_permission(room_id, head, ask_id, decision);
        }
    }

    /// Delete a room.
    pub fn delete_room(&mut self, room_id: &str) {
        if let Some(live) = &self.live {
            live.host().delete_room(room_id);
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
        self.placement_options_for_harness(&self.new_harness)
    }

    pub(crate) fn placement_options_for_harness(
        &self,
        harness: &str,
    ) -> Option<(&[derby_wire::derby::NodePlacement], bool)> {
        if !matches!(harness, "agy" | "claude" | "codex") {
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

    /// Evaluate the declarative Umpire availability model for the New Session /
    /// New Room form against current draft values and host capabilities.
    pub(crate) fn new_session_form(&self) -> derby_state::new_session_form::NewSessionFormView {
        self.new_session_form_with_placement(
            (!self.new_placement.is_empty()).then(|| self.new_placement.clone()),
        )
    }

    fn new_session_form_with_placement(
        &self,
        placement: Option<String>,
    ) -> derby_state::new_session_form::NewSessionFormView {
        use derby_state::new_session_form::{
            NewSessionConditions, NewSessionForm, NewSessionValues,
        };
        let worktree = match self.new_draft.worktree {
            NewSessionWorktree::Main => "main",
            NewSessionWorktree::Existing(_) => "existing",
            NewSessionWorktree::New => "new",
        };
        let selected_model = self.new_selected_model();
        let selected_reasoning = self.new_selected_reasoning();
        let values = NewSessionValues {
            agent_count: self.new_session_agent_count(),
            worktree: worktree.into(),
            new_worktree_name: self.new_draft.new_worktree_name.text.clone(),
            new_worktree_branch: self.new_draft.new_worktree_branch.text.clone(),
            harness: self.new_harness.clone(),
            model: selected_model.clone(),
            reasoning: selected_reasoning,
            placement,
            room_name: self.new_draft.room.name.text.clone(),
        };
        let project_has_worktrees = self
            .new_project
            .as_deref()
            .and_then(|id| self.project(Some(id)))
            .is_some_and(|project| !project.work.worktrees.is_empty());
        let harness_choices = self.harness_choices();
        let has_harnesses = harness_choices.is_some();
        let available_harnesses = harness_choices.unwrap_or_else(|| vec!["poo".into()]);
        let agy_catalog_ready = matches!(
            self.harness_models.get("agy"),
            Some(derby_state::HarnessModelsState::Ready(result)) if result.error.is_none()
        ) || matches!(
            self.harness_models.get("agy"),
            Some(derby_state::HarnessModelsState::Idle | derby_state::HarnessModelsState::Loading)
        );
        let reasoning_levels =
            self.reasoning_levels_for(&self.new_harness, selected_model.as_deref());
        let (has_placements, placements_stale, placement_ids) = match self.node_info.as_ref() {
            Some(derby_state::NodeInfoState::Ready(info)) if !info.placements.is_empty() => (
                true,
                info.placements_stale.unwrap_or(false),
                info.placements
                    .iter()
                    .map(|p| p.id.as_str().to_owned())
                    .collect(),
            ),
            _ => (false, false, Vec::new()),
        };
        let has_agy_usage = self.harness_usage.is_some();
        let conditions = NewSessionConditions {
            rooms_supported: self.room_capability().is_some(),
            project_has_worktrees,
            has_harnesses,
            available_harnesses,
            agy_catalog_ready,
            reasoning_levels,
            has_placements,
            placements_stale,
            placement_ids,
            has_agy_usage,
        };
        NewSessionForm::global()
            .evaluate(&values, &conditions)
            .expect("new_session.umpire.json evaluation must succeed")
    }

    pub(crate) fn new_session_is_multi_agent(&self) -> bool {
        self.new_draft.room.heads.len() > 1
    }

    pub(crate) fn new_session_agent_count(&self) -> usize {
        self.new_draft.room.heads.len().max(1)
    }

    fn collapse_new_session_to_single_agent(&mut self) {
        if let Some(first) = self.new_draft.room.heads.first() {
            let harness = first.harness.clone();
            let model = first.model.clone();
            let reasoning = first.reasoning.clone();
            let placement = first.placement.clone();
            self.new_harness = harness.clone();
            if harness == "agy" {
                self.new_model = rune::TextEdit::new(model.as_deref().unwrap_or_default());
            }
            self.new_draft.harness_models.insert(harness.clone(), model);
            self.new_draft.harness_reasoning.insert(harness, reasoning);
            self.new_placement = placement;
        }
        self.new_draft.room.heads.clear();
        self.new_draft.room.target = crate::room_target::RoomTarget::All;
        self.new_draft.room.skipped_mentions.clear();
        self.new_draft.completion = Default::default();
    }

    fn reconcile_new_session_form(&mut self) {
        let mut view = self.new_session_form();
        let mut recheck = false;
        if !view.multi_agent_fair() && self.new_session_is_multi_agent() {
            self.collapse_new_session_to_single_agent();
            recheck = true;
        }
        if recheck {
            view = self.new_session_form();
            recheck = false;
        }
        if !view.worktree_visible() && self.new_draft.worktree != NewSessionWorktree::Main {
            self.new_draft.worktree = NewSessionWorktree::Main;
            self.new_draft.new_worktree_name = rune::TextEdit::default();
            self.new_draft.new_worktree_branch = rune::TextEdit::default();
        }
        if !self.new_session_is_multi_agent() {
            if self.new_harness != "poo" && (!view.harness_fair() || !view.harness_visible()) {
                self.new_harness = "poo".into();
                self.new_draft.completion = Default::default();
                recheck = true;
            }
            if recheck {
                view = self.new_session_form();
            }
            if !self.new_placement.is_empty()
                && (!view.placement_enabled() || !view.placement_fair())
            {
                self.new_placement.clear();
            }
            if self.new_selected_reasoning().is_some()
                && (!view.reasoning_enabled() || !view.reasoning_fair())
            {
                self.new_draft.harness_reasoning.remove(&self.new_harness);
            }
        }
        self.refresh_new_session_prompt();
    }

    /// The reasoning levels a harness/model pair declares.
    pub(crate) fn reasoning_levels_for(&self, harness: &str, model: Option<&str>) -> Vec<String> {
        match harness {
            "poo" => {
                let Some(name) = model else {
                    return vec![];
                };
                self.poo_models
                    .iter()
                    .find(|model| model.name == name)
                    .and_then(|model| model.reasoning_levels.clone())
                    .unwrap_or_default()
            }
            "agy" => ["low", "medium", "high", "xhigh"]
                .into_iter()
                .map(str::to_owned)
                .collect(),
            "claude" => ["low", "medium", "high", "xhigh", "max"]
                .into_iter()
                .map(str::to_owned)
                .collect(),
            "codex" => ["off", "minimal", "low", "medium", "high", "xhigh", "max"]
                .into_iter()
                .map(str::to_owned)
                .collect(),
            _ => vec![],
        }
    }

    pub(crate) fn new_selected_model(&self) -> Option<String> {
        self.new_draft
            .harness_models
            .get(&self.new_harness)
            .cloned()
            .flatten()
    }

    pub(crate) fn new_selected_reasoning(&self) -> Option<String> {
        self.new_draft
            .harness_reasoning
            .get(&self.new_harness)
            .cloned()
            .flatten()
    }

    fn harness_supported(&self, harness: &str) -> bool {
        self.harness_choices()
            .is_some_and(|choices| choices.iter().any(|choice| choice == harness))
    }

    /// The available harness names for a room head or session setup.
    pub(crate) fn room_harness_choices(&self) -> Vec<String> {
        self.harness_choices().unwrap_or_else(|| vec!["poo".into()])
    }

    pub(crate) fn picker_harness(&self, target: ModelPickerTarget) -> String {
        match target {
            ModelPickerTarget::Session => self.new_harness.clone(),
            ModelPickerTarget::RoomHead(index) => self
                .new_draft
                .room
                .heads
                .get(index)
                .map(|head| head.harness.clone())
                .unwrap_or_default(),
            ModelPickerTarget::RoomAddHead => self.room_view.add_harness.clone(),
            ModelPickerTarget::SessionPromote => self.session_promote.harness.clone(),
        }
    }

    pub(crate) fn picker_model(&self, target: ModelPickerTarget) -> Option<String> {
        match target {
            ModelPickerTarget::Session => self.new_selected_model(),
            ModelPickerTarget::RoomHead(index) => self
                .new_draft
                .room
                .heads
                .get(index)
                .and_then(|head| head.model.clone()),
            ModelPickerTarget::RoomAddHead => self.room_view.add_model.clone(),
            ModelPickerTarget::SessionPromote => self.session_promote.model.clone(),
        }
    }

    /// Whether the model control is a searchable picker (true) or the agy
    /// free-text fallback (false).
    pub(crate) fn new_model_picker_available(&self) -> bool {
        self.new_session_form().model_picker_enabled()
    }

    pub(crate) fn new_model_picker_available_for(&self, target: ModelPickerTarget) -> bool {
        if target == ModelPickerTarget::Session {
            return self.new_session_form().model_picker_enabled();
        }
        let harness = self.picker_harness(target);
        match harness.as_str() {
            "poo" => true,
            "agy" => match self.harness_models.get("agy") {
                Some(derby_state::HarnessModelsState::Failed(_)) => false,
                Some(derby_state::HarnessModelsState::Ready(result)) if result.error.is_some() => {
                    false
                }
                Some(_) => self.harness_supported("agy"),
                None => false,
            },
            "claude" | "codex" => self.harness_supported(&harness),
            _ => false,
        }
    }

    /// The muted note shown with the free-text agy model fallback.
    pub(crate) fn new_model_fallback_note(&self) -> Option<String> {
        if self.new_harness != "agy" || self.new_model_picker_available() {
            return None;
        }
        match self.harness_models.get("agy") {
            Some(derby_state::HarnessModelsState::Failed(message)) => Some(message.clone()),
            Some(derby_state::HarnessModelsState::Ready(result)) => {
                if let Some(error) = &result.error {
                    Some(error.to_string())
                } else if result.models.is_empty() {
                    Some("No models available.".into())
                } else {
                    None
                }
            }
            _ => None,
        }
    }

    /// The label on the new-session model trigger.
    pub(crate) fn new_model_trigger_label_for(&self, target: ModelPickerTarget) -> String {
        let harness = self.picker_harness(target);
        if harness == "poo" {
            return self
                .picker_model(target)
                .unwrap_or_else(|| "Default model".into());
        }
        if let Some(id) = &self.picker_model(target) {
            if let Some(derby_state::HarnessModelsState::Ready(result)) =
                self.harness_models.get(&harness)
                && let Some(model) = result.models.iter().find(|model| model.id.as_str() == id)
            {
                return model.label.to_string();
            }
            return id.clone();
        }
        "Default model".into()
    }

    fn model_choice_prefix(target: ModelPickerTarget) -> String {
        match target {
            ModelPickerTarget::Session => "new-model-option".to_owned(),
            ModelPickerTarget::RoomHead(index) => format!("room-head-{index}-model-option"),
            ModelPickerTarget::RoomAddHead => "room-add-head-model-option".to_owned(),
            ModelPickerTarget::SessionPromote => "session-promote-model-option".to_owned(),
        }
    }

    /// The default and catalog choices for the new-session model picker.
    pub(crate) fn new_model_choices_for(&self, target: ModelPickerTarget) -> Vec<ModelChoice> {
        let prefix = Self::model_choice_prefix(target);
        let harness = self.picker_harness(target);
        let mut choices = vec![ModelChoice {
            key: format!("{prefix}-default"),
            value: None,
            label: "Default model".into(),
            detail: None,
        }];
        if harness == "poo" {
            for model in &self.poo_models {
                if !model
                    .ops
                    .as_ref()
                    .is_some_and(|ops| ops.iter().any(|op| op == "chat"))
                {
                    continue;
                }
                choices.push(ModelChoice {
                    key: format!("{prefix}-{}", model.name),
                    value: Some(model.name.clone()),
                    label: model.name.clone(),
                    detail: (model.model_id != model.name).then(|| model.model_id.clone()),
                });
            }
        } else if let Some(derby_state::HarnessModelsState::Ready(result)) =
            self.harness_models.get(&harness)
            && result.error.is_none()
        {
            for model in &result.models {
                let id = model.id.as_str().to_owned();
                choices.push(ModelChoice {
                    key: format!("{prefix}-{id}"),
                    value: Some(id.clone()),
                    label: model.label.to_string(),
                    detail: Some(id),
                });
            }
        }
        choices
    }

    /// The new-session model choices matching the picker search.
    pub(crate) fn new_model_filtered_choices_for(
        &self,
        target: ModelPickerTarget,
    ) -> Vec<ModelChoice> {
        let trimmed = self.new_draft.picker_search.text.trim();
        let query = trimmed.to_lowercase();
        let choices = self.new_model_choices_for(target);
        let exact = choices
            .iter()
            .filter(|choice| choice.value.is_some())
            .any(|choice| choice.value.as_deref() == Some(trimmed) || choice.label == trimmed);
        let mut hits = choices
            .into_iter()
            .filter_map(|choice| {
                let rank = crate::settings::rank(&choice.label, &query).or_else(|| {
                    choice
                        .detail
                        .as_deref()
                        .and_then(|detail| crate::settings::rank(detail, &query))
                })?;
                Some((rank, choice))
            })
            .collect::<Vec<_>>();
        hits.sort_by(|(a, ac), (b, bc)| a.cmp(b).then_with(|| ac.label.cmp(&bc.label)));
        let mut out: Vec<ModelChoice> = hits.into_iter().map(|(_, choice)| choice).collect();
        if self.picker_harness(target) != "poo" && !trimmed.is_empty() && !exact {
            out.push(ModelChoice {
                key: format!("{}-custom", Self::model_choice_prefix(target)),
                value: Some(trimmed.to_owned()),
                label: format!("Use \"{trimmed}\""),
                detail: Some("Custom model ID".into()),
            });
        }
        out
    }

    pub(crate) fn open_model_picker(&mut self, target: ModelPickerTarget) {
        if !self.new_model_picker_available_for(target) {
            return;
        }
        self.new_draft.picker_open = true;
        self.new_draft.picker_target = Some(target);
        self.new_draft.picker_search = rune::TextEdit::default();
        self.new_draft.picker_active = 0;
        let harness = self.picker_harness(target);
        self.ensure_harness_catalog_for(&harness);
    }

    pub(crate) fn close_new_model_picker(&mut self) {
        self.new_draft.picker_open = false;
        self.new_draft.picker_target = None;
        self.new_draft.picker_search = rune::TextEdit::default();
        self.new_draft.picker_active = 0;
    }

    /// Fetch one harness's catalog while it is idle, plus agy usage while it is idle.
    pub(crate) fn ensure_harness_catalog_for(&mut self, harness: &str) {
        if harness == "poo" {
            return;
        }
        if matches!(
            self.harness_models.get(harness),
            Some(derby_state::HarnessModelsState::Idle)
        ) {
            self.refresh_harness_models(harness, false);
        }
        if harness == "agy"
            && matches!(
                self.harness_usage,
                Some(derby_state::HarnessUsageState::Idle)
            )
        {
            self.refresh_harness_usage(false);
        }
    }

    fn finish_new_session(&mut self) {
        self.new_draft.prompt = rune::TextEdit::default();
        self.new_draft.completion = Default::default();
        self.new_draft.picker_open = false;
        self.new_draft.picker_target = None;
        self.new_draft.picker_search = rune::TextEdit::default();
        self.new_draft.picker_active = 0;
        self.new_draft.creating = false;
        self.new_draft.error = None;
        self.new_draft.worktree = NewSessionWorktree::Main;
        self.new_draft.new_worktree_name = rune::TextEdit::default();
        self.new_draft.new_worktree_branch = rune::TextEdit::default();
        self.new_draft.worktree_creating = false;
        self.new_draft.worktree_error = None;
    }

    fn finish_new_room(&mut self) {
        self.finish_new_session();
        self.new_draft.room = RoomDraft::default();
    }

    fn new_room_head_names(&self) -> Vec<String> {
        self.new_draft
            .room
            .heads
            .iter()
            .map(|head| head.name.text.trim().to_owned())
            .filter(|name| !name.is_empty())
            .collect()
    }

    fn room_head_specs(&self) -> Result<Vec<derby_wire::derby::RoomHeadSpec>, String> {
        let heads = &self.new_draft.room.heads;
        if heads.is_empty() {
            return Err("Add at least one agent.".into());
        }
        if heads.len() > 32 {
            return Err("A session can have at most 32 agents.".into());
        }
        let mut names = BTreeSet::new();
        let mut specs = Vec::with_capacity(heads.len());
        for head in heads {
            let raw = head.name.text.trim();
            let name = derby_wire::derby::RoomHeadName::try_from(raw)
                .map_err(|_| format!("Agent name “{raw}” is not valid."))?;
            if !names.insert(name.to_string().to_lowercase()) {
                return Err(format!("Agent name “{raw}” is used more than once."));
            }
            let role = head.role.text.trim();
            let role = (!role.is_empty()).then(|| role.to_owned());
            if let Some(session_id) = head
                .session_id
                .as_deref()
                .map(str::trim)
                .filter(|id| !id.is_empty())
            {
                specs.push(derby_wire::derby::RoomHeadSpec {
                    name,
                    harness: None,
                    model: None,
                    reasoning: None,
                    placement: None,
                    role,
                    session_id: Some(session_id.to_owned()),
                });
                continue;
            }
            let harness = derby_wire::derby::HarnessName::try_from(head.harness.as_str())
                .map_err(|_| format!("Agent “{raw}” has an unknown harness."))?;
            let model = head
                .model
                .as_deref()
                .map(str::trim)
                .filter(|model| !model.is_empty())
                .map(str::to_owned);
            let levels = self.reasoning_levels_for(&head.harness, model.as_deref());
            let reasoning = head
                .reasoning
                .as_ref()
                .filter(|level| levels.iter().any(|declared| declared == *level))
                .cloned();
            let placement = if harness != derby_wire::derby::HarnessName::Poo
                && !head.placement.is_empty()
                && self
                    .placement_options_for_harness(&head.harness)
                    .is_some_and(|(placements, stale)| {
                        !stale
                            && placements
                                .iter()
                                .any(|entry| entry.id.as_str() == head.placement)
                    }) {
                Some(head.placement.clone())
            } else {
                None
            };
            specs.push(derby_wire::derby::RoomHeadSpec {
                name,
                harness: Some(harness),
                model,
                reasoning,
                placement,
                role,
                session_id: None,
            });
        }
        Ok(specs)
    }

    fn new_room_action(&mut self, working_dir: String) -> Result<Action, String> {
        let head_names = self.new_room_head_names();
        let pills: Vec<_> = self.new_draft.prompt.pills().map(|(r, _)| r).collect();
        if !crate::room_target::has_message_content(
            &self.new_draft.prompt.text,
            &head_names,
            &pills,
            &self.new_draft.room.skipped_mentions,
        ) {
            return Err("Type a message to start the session.".into());
        }
        let prompt = self.new_draft.prompt.text.clone();
        let heads = self.room_head_specs()?;
        let prompt_name = prompt
            .lines()
            .next()
            .unwrap_or_default()
            .trim()
            .chars()
            .take(48)
            .collect::<String>();
        let prompt_name = prompt_name.trim_end().to_owned();
        let configured = self.new_draft.room.name.text.trim().to_owned();
        let name = if configured.is_empty() {
            if prompt_name.is_empty() {
                "Session".into()
            } else {
                prompt_name
            }
        } else {
            configured
        };
        let eff = crate::room_target::effective_target(
            &self.new_draft.prompt.text,
            &head_names,
            &pills,
            &self.new_draft.room.target,
            &self.new_draft.room.skipped_mentions,
        );
        let targets = match eff {
            crate::room_target::EffectiveTarget::All => head_names,
            crate::room_target::EffectiveTarget::Agents(list) => list,
        };
        Ok(Action::CreateRoomAndSend {
            name,
            working_dir,
            heads,
            max_depth: None,
            max_auto: None,
            parallel_fanout: self.new_draft.room.parallel,
            prompt,
            targets,
        })
    }

    fn new_session_action(&self, working_dir: String) -> Option<Action> {
        let prompt = self.new_draft.prompt.text.clone();
        if prompt.trim().is_empty() || self.new_draft.creating {
            return None;
        }
        let form = self.new_session_form();
        let harness = if form.harness_visible() && form.harness_fair() {
            self.new_harness.clone()
        } else {
            "poo".into()
        };
        let model = if form.model_picker_enabled() {
            self.new_draft
                .harness_models
                .get(&harness)
                .cloned()
                .flatten()
                .unwrap_or_default()
        } else if form.model_input_enabled() {
            self.new_model.text.trim().to_owned()
        } else {
            String::new()
        };
        let levels =
            self.reasoning_levels_for(&harness, (!model.is_empty()).then_some(model.as_str()));
        let reasoning = if form.reasoning_enabled() && form.reasoning_fair() {
            self.new_draft
                .harness_reasoning
                .get(&harness)
                .cloned()
                .flatten()
                .filter(|level| levels.iter().any(|declared| declared == level))
                .unwrap_or_default()
        } else {
            String::new()
        };
        let placement = if !self.new_placement.is_empty()
            && form.placement_enabled()
            && form.placement_fair()
        {
            self.new_placement.clone()
        } else {
            String::new()
        };
        Some(Action::CreateAndSend {
            working_dir,
            harness,
            model,
            reasoning,
            placement,
            prompt,
        })
    }

    /// The host's sessions offered for attaching to a room head.
    pub(crate) fn session_choices(&self) -> Vec<(String, String)> {
        self.sessions
            .values()
            .map(|session| (session.id.clone(), session.title.clone()))
            .collect()
    }

    fn new_session_target(&self) -> Result<(String, Option<NewWorktreeRequest>), String> {
        let Some(project_id) = self.new_project.clone() else {
            return Ok(("-".into(), None));
        };
        match &self.new_draft.worktree {
            NewSessionWorktree::Main => Ok((project_id, None)),
            NewSessionWorktree::Existing(id) => Ok((format!("{project_id}:{id}"), None)),
            NewSessionWorktree::New => {
                let name = validate_worktree_name(self.new_draft.new_worktree_name.text.trim())?;
                let branch =
                    validate_worktree_branch(self.new_draft.new_worktree_branch.text.trim())?;
                Ok((
                    project_id.clone(),
                    Some(NewWorktreeRequest {
                        project_id,
                        name,
                        branch,
                    }),
                ))
            }
        }
    }

    fn dispatch_or_create_worktree(
        &mut self,
        action: Action,
        new_worktree: Option<NewWorktreeRequest>,
    ) {
        let Some(request) = new_worktree else {
            self.dispatch(action);
            return;
        };
        self.new_draft.creating = true;
        self.new_draft.worktree_creating = true;
        self.new_draft.error = None;
        self.new_draft.worktree_error = None;
        if let Some(live) = &mut self.live {
            let host = live.manager.host(&live.id).unwrap();
            match live.worktrees.start_create(
                host,
                &request.project_id,
                request.name.clone(),
                request.branch.clone(),
                crate::live::worktrees::Origin::NewSession(action),
            ) {
                Ok(()) => return,
                Err(error) => {
                    self.new_draft.creating = false;
                    self.new_draft.worktree_creating = false;
                    self.new_draft.error = Some(error.into());
                    self.new_draft.worktree_error = self.new_draft.error.clone();
                    return;
                }
            }
        }
        let id = {
            let Some(project) = self.projects.get_mut(&request.project_id) else {
                self.new_draft.creating = false;
                self.new_draft.worktree_creating = false;
                self.new_draft.error = Some("Project not found.".into());
                self.new_draft.worktree_error = self.new_draft.error.clone();
                return;
            };
            push_offline_worktree(project, &request)
        };
        let working_dir = format!("{}:{}", request.project_id, id);
        self.new_draft.worktree_creating = false;
        self.dispatch(with_working_dir(action, working_dir));
    }

    /// Submit the new-session screen's composer, creating the session or room lazily.
    pub(crate) fn send_new_session(&mut self) {
        if self.new_draft.creating || self.new_draft.prompt.text.trim().is_empty() {
            return;
        }
        let (working_dir, new_worktree) = match self.new_session_target() {
            Ok(target) => target,
            Err(error) => {
                self.new_draft.error = Some(error.clone());
                self.new_draft.worktree_error = Some(error);
                return;
            }
        };
        if self.new_session_is_multi_agent() {
            match self.new_room_action(working_dir) {
                Ok(action) => {
                    self.new_draft.worktree_error = None;
                    self.dispatch_or_create_worktree(action, new_worktree);
                }
                Err(error) => {
                    self.new_draft.error = Some(error);
                }
            }
            return;
        }
        if let Some(action) = self.new_session_action(working_dir) {
            self.new_draft.worktree_error = None;
            self.dispatch_or_create_worktree(action, new_worktree);
        }
    }
    fn set_new_project(&mut self, project: Option<String>) {
        if self.new_project != project {
            self.new_draft.worktree = NewSessionWorktree::Main;
            self.new_draft.new_worktree_name = rune::TextEdit::default();
            self.new_draft.new_worktree_branch = rune::TextEdit::default();
        }
        self.new_project = project;
    }

    fn work_git_mut(&mut self) -> Option<&mut crate::work::git::Git> {
        let id = self.work_id.clone()?;
        Some(&mut self.projects.get_mut(&id)?.work.git)
    }

    fn start_worktree_create(&mut self) {
        let Some(project_id) = self.work_id.clone() else {
            return;
        };
        let (raw_name, raw_branch) = match self.projects.get(&project_id) {
            Some(project) => (
                project.work.git.new_worktree.name.text.trim().to_owned(),
                project.work.git.new_worktree.branch.text.trim().to_owned(),
            ),
            None => return,
        };
        let name = match validate_worktree_name(&raw_name) {
            Ok(name) => name,
            Err(error) => {
                if let Some(project) = self.projects.get_mut(&project_id) {
                    project.work.git.new_worktree.error = Some(error);
                }
                return;
            }
        };
        let branch = match validate_worktree_branch(&raw_branch) {
            Ok(branch) => branch,
            Err(error) => {
                if let Some(project) = self.projects.get_mut(&project_id) {
                    project.work.git.new_worktree.error = Some(error);
                }
                return;
            }
        };
        let request = NewWorktreeRequest {
            project_id: project_id.clone(),
            name,
            branch,
        };
        let started = if let Some(live) = &mut self.live {
            let host = live.manager.host(&live.id).unwrap();
            Some(live.worktrees.start_create(
                host,
                &request.project_id,
                request.name.clone(),
                request.branch.clone(),
                crate::live::worktrees::Origin::Work,
            ))
        } else {
            None
        };
        let Some(project) = self.projects.get_mut(&project_id) else {
            return;
        };
        match started {
            Some(Ok(())) => {
                project.work.git.new_worktree.creating = true;
                project.work.git.new_worktree.error = None;
            }
            Some(Err(error)) => {
                project.work.git.new_worktree.creating = false;
                project.work.git.new_worktree.error = Some(error.into());
            }
            None => {
                push_offline_worktree(project, &request);
                project.work.git.new_worktree = Default::default();
            }
        }
    }

    fn start_worktree_remove(&mut self, worktree_id: String, force: bool, delete_branch: bool) {
        let Some(project_id) = self.work_id.clone() else {
            return;
        };
        let live_started = if let Some(live) = &mut self.live {
            let host = live.manager.host(&live.id).unwrap();
            Some(
                live.worktrees
                    .start_remove(host, &project_id, &worktree_id, force, delete_branch),
            )
        } else {
            None
        };
        let Some(project) = self.projects.get_mut(&project_id) else {
            return;
        };
        if let Some(started) = live_started {
            if let Some(removal) = project.work.git.remove_worktree.as_mut() {
                if removal.worktree_id == worktree_id {
                    removal.pending = started;
                    removal.error = if started {
                        None
                    } else {
                        Some("A worktree change is already in progress.".into())
                    };
                }
            }
            return;
        }
        let Some(index) = project
            .work
            .worktrees
            .iter()
            .position(|item| item.id == worktree_id)
        else {
            return;
        };
        let worktree = project.work.worktrees[index].clone();
        if worktree.dirty && !force {
            if let Some(removal) = project.work.git.remove_worktree.as_mut() {
                removal.force_offer = true;
                removal.busy = false;
                removal.error = Some(format!(
                    "worktree has {} modified and {} untracked item(s)",
                    worktree.modified_count, worktree.untracked_count
                ));
            }
            return;
        }
        project.work.worktrees.remove(index);
        if project.work.worktree_id.as_deref() == Some(worktree_id.as_str()) {
            project.work.select_worktree(None);
        }
        project.work.git.remove_worktree = None;
        project.work.git.worktree_notice = None;
    }

    fn start_prune_merged(&mut self) {
        let Some(project_id) = self.work_id.clone() else {
            return;
        };
        let ids: Vec<String> = self
            .projects
            .get(&project_id)
            .map(|project| {
                project
                    .work
                    .worktrees
                    .iter()
                    .filter(|item| !item.is_main && item.merged && !item.dirty)
                    .map(|item| item.id.clone())
                    .collect()
            })
            .unwrap_or_default();
        if ids.is_empty() {
            return;
        }
        if let Some(live) = &mut self.live {
            let host = live.manager.host(&live.id).unwrap();
            live.worktrees.start_prune(host, &project_id, ids);
            return;
        }
        if let Some(project) = self.projects.get_mut(&project_id) {
            let selected = project.work.worktree_id.clone();
            project
                .work
                .worktrees
                .retain(|item| !ids.contains(&item.id));
            if selected.is_some_and(|id| ids.contains(&id)) {
                project.work.select_worktree(None);
            }
            project.work.git.remove_worktree = None;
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

    /// Skills available for autocomplete/highlighting on the New Session screen
    /// when a Poo agent is selected (cached from opened sessions on this host).
    pub(crate) fn new_session_skills(&self) -> &[crate::completion::Skill] {
        let has_poo = if self.new_session_is_multi_agent() {
            self.new_draft
                .room
                .heads
                .iter()
                .any(|head| head.harness == "poo")
        } else {
            self.new_harness == "poo"
        };
        if !has_poo {
            return &[];
        }
        if !self.host_skills.is_empty() {
            &self.host_skills
        } else {
            &self.skills
        }
    }

    /// Skills available for autocomplete/highlighting in the watched multi-agent session.
    pub(crate) fn room_skills(&self) -> &[crate::completion::Skill] {
        let has_poo = self.watched_room.as_ref().is_some_and(|watched| {
            watched
                .detail
                .heads
                .iter()
                .any(|head| head.harness == derby_wire::derby::HarnessName::Poo)
        });
        if !has_poo {
            return &[];
        }
        if !self.host_skills.is_empty() {
            &self.host_skills
        } else {
            &self.skills
        }
    }

    pub(crate) fn room_draft(&self, room_id: &str) -> Option<&RoomSessionDraft> {
        self.room_drafts.get(room_id)
    }

    pub(crate) fn room_draft_mut(&mut self, room_id: &str) -> &mut RoomSessionDraft {
        self.room_drafts.entry(room_id.to_owned()).or_default()
    }

    pub(crate) fn room_agent_names(&self, room_id: &str) -> Vec<String> {
        if let Some(watched) = self
            .watched_room
            .as_ref()
            .filter(|w| w.detail.room_id.to_string() == room_id)
        {
            return watched
                .detail
                .heads
                .iter()
                .map(|head| head.name.to_string())
                .collect();
        }
        self.room_summary(room_id)
            .map(|summary| {
                summary
                    .heads
                    .iter()
                    .map(|head| head.name.to_string())
                    .collect()
            })
            .unwrap_or_default()
    }

    pub(crate) fn refresh_room_draft(&mut self, room_id: &str) {
        let skills = self.room_skills().to_vec();
        let agent_names = self.room_agent_names(room_id);
        let entry = self.room_drafts.entry(room_id.to_owned()).or_default();
        crate::completion::sync(&mut entry.draft);
        let pills: Vec<_> = entry.draft.edit.pills().map(|(r, _)| r).collect();
        crate::room_target::prune_skipped_mentions(
            &entry.draft.edit.text,
            &agent_names,
            &pills,
            &mut entry.skipped_mentions,
        );
        crate::room_target::apply_room_marks(
            &mut entry.draft.edit,
            &skills,
            &agent_names,
            &entry.skipped_mentions,
        );
    }

    fn reconcile_room_drafts(&mut self) {
        let outcomes = self.room_send_outcomes.clone();
        for (room_id, outcome) in outcomes {
            if let Some(entry) = self.room_drafts.get_mut(&room_id)
                && entry.sending
                && outcome.seq > entry.send_seq_baseline
            {
                entry.sending = false;
                if outcome.error.is_none() {
                    entry.draft = Draft::default();
                    entry.skipped_mentions.clear();
                    entry.refusal = None;
                } else {
                    entry.refusal = outcome.error.clone();
                }
            }
        }
        if let Some(watched) = &self.watched_room {
            let room_id = watched.detail.room_id.to_string();
            let names: Vec<String> = watched
                .detail
                .heads
                .iter()
                .map(|h| h.name.to_string())
                .collect();
            let skills = self.room_skills().to_vec();
            if let Some(entry) = self.room_drafts.get_mut(&room_id) {
                entry.target = crate::room_target::reconcile_target(&entry.target, &names);
                let pills: Vec<_> = entry.draft.edit.pills().map(|(r, _)| r).collect();
                crate::room_target::prune_skipped_mentions(
                    &entry.draft.edit.text,
                    &names,
                    &pills,
                    &mut entry.skipped_mentions,
                );
                crate::room_target::apply_room_marks(
                    &mut entry.draft.edit,
                    &skills,
                    &names,
                    &entry.skipped_mentions,
                );
            }
        }
    }

    pub(crate) fn refresh_new_session_prompt(&mut self) {
        let skills = self.new_session_skills().to_vec();
        let agent_names = self.new_room_head_names();
        crate::completion::sync_edit(&self.new_draft.prompt, &mut self.new_draft.completion);
        let pills: Vec<_> = self.new_draft.prompt.pills().map(|(r, _)| r).collect();
        crate::room_target::prune_skipped_mentions(
            &self.new_draft.prompt.text,
            &agent_names,
            &pills,
            &mut self.new_draft.room.skipped_mentions,
        );
        if self.new_session_is_multi_agent() {
            crate::room_target::apply_room_marks(
                &mut self.new_draft.prompt,
                &skills,
                &agent_names,
                &self.new_draft.room.skipped_mentions,
            );
        } else {
            crate::draft::apply_skill_marks(&mut self.new_draft.prompt, &skills);
        }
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
    /// Short status label for the working indicator above the composer, when
    /// the selected session is actively sending, running, thinking, settling,
    /// or waiting for a provider limit reset.
    pub fn working_label(&self) -> Option<&'static str> {
        let selected = self.selected()?;
        let transcript = self.transcript(&selected.id);
        if transcript.is_some_and(|t| t.ask().is_some()) {
            return None;
        }
        let thinking = transcript.is_some_and(|t| {
            matches!(
                t.entries.last(),
                Some(crate::transcript::Entry::Reasoning {
                    streaming: true,
                    ..
                })
            )
        });
        let sending = self
            .draft()
            .is_some_and(|d| matches!(d.status(), crate::draft::Status::Sending));
        if let Some(live) = &self.live {
            let proj = &live.current.transcript;
            if proj.limit_wait {
                return Some("Waiting for rate limit");
            }
            if proj.active {
                return Some(if thinking { "Thinking" } else { "Working" });
            }
            return match proj.run_phase.as_deref() {
                Some("settling") => Some("Finishing"),
                Some("reserved" | "pending") => Some("Working"),
                _ if sending => Some("Working"),
                _ => None,
            };
        }
        if transcript.is_some_and(Transcript::streaming) {
            Some(if thinking { "Thinking" } else { "Working" })
        } else if sending {
            Some("Working")
        } else {
            None
        }
    }
    pub fn primary(&self) -> Option<Primary> {
        if self.work_project().is_some_and(|p| {
            p.work.tab == crate::work::Tab::Source && p.work.source.editor.is_some()
        }) {
            return None;
        }
        if self.view == ActiveView::Room {
            if self
                .watched_room
                .as_ref()
                .is_some_and(|watched| !watched.detail.pending_asks.is_empty())
            {
                return Some(Primary::Allow);
            }
            return Some(Primary::Send);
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
        if self.selected.as_deref() != Some(id.as_str()) {
            self.session_promote.open = false;
            self.session_promote.error = None;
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
        self.group();
    }
    pub fn selected_room_id(&self) -> Option<&str> {
        self.selected_room.as_deref()
    }

    pub(crate) fn room_expanded(&self, room_id: &str) -> bool {
        self.expanded_rooms.contains(room_id)
    }

    pub(crate) fn open_fixture_room(&mut self, room_id: &str) {
        self.selected_room = Some(room_id.to_owned());
        self.room_view.room_id = Some(room_id.to_owned());
        self.view = ActiveView::Room;
        self.mode = Mode::Browse;
        self.group();
    }

    pub(crate) fn room_summary(&self, room_id: &str) -> Option<&derby_wire::derby::RoomSummary> {
        let derby_state::RoomCatalogState::Ready(rooms) = &self.room_catalog else {
            return None;
        };
        rooms
            .iter()
            .find(|room| room.room_id.to_string() == room_id)
    }

    fn select_room(&mut self, room_id: String) {
        if self.room_view.room_id.as_deref() != Some(room_id.as_str()) {
            self.room_view.reset(Some(room_id.clone()));
        }
        self.selected_room = Some(room_id.clone());
        self.view = ActiveView::Room;
        self.mode = Mode::Browse;
        self.work_id = None;
        self.overview = None;
        if self.live.is_some() {
            self.open_room(&room_id, None);
        } else if self
            .watched_room
            .as_ref()
            .is_none_or(|watched| watched.detail.room_id.to_string() != room_id)
        {
            let summary = self.room_summary(&room_id).cloned();
            if let Some(summary) = summary {
                self.watched_room = Some(watched_from_summary(&summary));
            }
        }
    }

    pub(crate) fn selected_row(&self) -> Option<usize> {
        if self.view == ActiveView::Room {
            let room = self.selected_room.as_deref()?;
            return self
                .rows
                .iter()
                .position(|row| matches!(row, Row::Room(id) if id == room));
        }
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
            && !matches!(&self.room_catalog, derby_state::RoomCatalogState::Ready(rooms) if !rooms.is_empty())
    }
    pub fn collapsed(&self, id: &Section) -> bool {
        self.collapsed.contains(id)
    }

    fn group(&mut self) {
        let now_secs = self.now_secs();
        let room_list: Vec<derby_wire::derby::RoomSummary> = match &self.room_catalog {
            derby_state::RoomCatalogState::Ready(rooms) => rooms.clone(),
            _ => vec![],
        };
        let room_ids: BTreeSet<String> = room_list
            .iter()
            .map(|room| room.room_id.to_string())
            .collect();
        let mut groups = BTreeMap::<Section, Vec<Row>>::new();
        if self.filter.is_empty() {
            for id in self.projects.keys() {
                groups.insert(Section::Project(id.clone()), vec![]);
            }
        }
        let mut sessions_by_section = BTreeMap::<Section, Vec<String>>::new();
        let mut hidden_inactive = 0usize;
        for session in self.sessions.values() {
            if session
                .room_id
                .as_deref()
                .is_some_and(|room_id| room_ids.contains(room_id))
            {
                continue;
            }
            if !self.session_matches(session, &self.filter) {
                continue;
            }
            if !self.session_visible(session, now_secs) {
                if self.session_filter == SessionFilter::Active {
                    hidden_inactive += 1;
                }
                continue;
            }
            sessions_by_section
                .entry(session.section())
                .or_default()
                .push(session.id.clone());
        }
        self.hidden_inactive_count = hidden_inactive;
        for ids in sessions_by_section.values_mut() {
            ids.sort_by_key(|id| {
                let session = &self.sessions[id];
                let status = session_status(self, session);
                (
                    session_rank(status, session),
                    std::cmp::Reverse(session.activity_ts().unwrap_or(0)),
                    id.clone(),
                )
            });
        }
        for (section, ids) in sessions_by_section {
            groups
                .entry(section)
                .or_default()
                .extend(ids.into_iter().map(Row::Session));
        }
        for room in room_list {
            let room_visible = match self.session_filter {
                SessionFilter::All | SessionFilter::Active => true,
                SessionFilter::Waiting => room_status(&room) == SessionStatus::Waiting,
                SessionFilter::Running => room_status(&room) == SessionStatus::Running,
            };
            if !room_visible {
                continue;
            }
            if !self.filter.is_empty() {
                let name_matches = room.name.to_lowercase().contains(&self.filter);
                let head_matches = room
                    .heads
                    .iter()
                    .any(|head| head.name.to_string().to_lowercase().contains(&self.filter));
                if !name_matches && !head_matches {
                    continue;
                }
            }
            let section = match &room.project_id {
                Some(project_id) if self.projects.contains_key(project_id.as_str()) => {
                    Section::Project(project_id.to_string())
                }
                Some(_) | None => Section::Isolated,
            };
            let room_id = room.room_id.to_string();
            let expanded = self.expanded_rooms.contains(&room_id);
            let rows = groups.entry(section).or_default();
            rows.push(Row::Room(room_id.clone()));
            if expanded {
                for head in &room.heads {
                    rows.push(Row::RoomHead {
                        room_id: room_id.clone(),
                        head: head.clone(),
                    });
                }
            }
        }
        self.rows.clear();
        for (section, items) in groups.iter() {
            let collapsed = self.collapsed(section);
            let count = items
                .iter()
                .filter(|row| !matches!(row, Row::RoomHead { .. }))
                .count();
            self.rows.push(Row::Heading {
                section: section.clone(),
                count,
            });
            if !collapsed {
                for row in items {
                    match row {
                        Row::Session(id) => {
                            self.rows.push(Row::Session(id.clone()));
                            if self.expanded_threads.contains(id)
                                && let Some(transcript) = self.transcripts.get(id)
                            {
                                for run in transcript.sub_runs() {
                                    self.rows.push(Row::SubRun {
                                        session_id: id.clone(),
                                        run,
                                    });
                                }
                            }
                        }
                        Row::Room(id) => self.rows.push(Row::Room(id.clone())),
                        Row::RoomHead { room_id, head } => {
                            self.rows.push(Row::RoomHead {
                                room_id: room_id.clone(),
                                head: head.clone(),
                            });
                        }
                        Row::Heading { .. } | Row::SubRun { .. } => {}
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
                room_id: None,
                can_fork: true,
                working_dir: "-".into(),
                untitled: false,
                live: false,
                running: false,
                active_jobs: 0,
                active_feeds: 0,
                terminal: false,
                created_at: None,
                last_activity: None,
                worktree_id: None,
                worktree_name: None,
                worktree_gone: false,
            },
        );
        self.select(id);
    }

    pub fn dispatch(&mut self, action: Action) {
        use Action::*;
        if let Some(live) = &self.live {
            match &action {
                Select(id) if self.sessions.contains_key(id) => live.host().action(action.clone()),
                NewSessionIn(id) if self.projects.contains_key(id) => {
                    live.host().action(SetNewProject(Some(id.clone())));
                    self.set_new_project(Some(id.clone()));
                    self.mode = Mode::Browse;
                    self.overview = None;
                    self.view = ActiveView::NewSession;
                    let harness = self.new_harness.clone();
                    self.ensure_harness_catalog_for(&harness);
                    return;
                }
                CreateAndSend { prompt, .. } if !prompt.trim().is_empty() => {
                    if self.new_draft.creating {
                        return;
                    }
                    self.new_draft.creating = true;
                    self.new_draft.creating_as_room = false;
                    self.new_draft.error = None;
                    self.new_draft.worktree_error = None;
                    live.host().action(action.clone());
                    return;
                }
                CreateRoomAndSend {
                    name,
                    working_dir,
                    heads,
                    max_depth,
                    max_auto,
                    parallel_fanout,
                    prompt,
                    targets,
                } if !prompt.trim().is_empty() => {
                    if self.new_draft.creating {
                        return;
                    }
                    self.new_draft.creating = true;
                    self.new_draft.creating_as_room = true;
                    self.new_draft.error = None;
                    self.new_draft.worktree_error = None;
                    live.host()
                        .create_room_and_send(crate::live::RoomCreateAndSend {
                            name: name.clone(),
                            working_dir: working_dir.clone(),
                            heads: heads.clone(),
                            max_depth: *max_depth,
                            max_auto: *max_auto,
                            parallel_fanout: *parallel_fanout,
                            prompt: prompt.clone(),
                            targets: targets.clone(),
                        });
                    return;
                }
                SetNewProject(project) => {
                    live.host().action(SetNewProject(project.clone()));
                    self.set_new_project(project.clone());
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
                let harness = self.new_harness.clone();
                self.ensure_harness_catalog_for(&harness);
                return;
            }
            NewSessionIn(id) if self.projects.contains_key(&id) => {
                self.mode = Mode::Browse;
                self.overview = None;
                self.new_project = Some(id);
                self.view = ActiveView::NewSession;
                let harness = self.new_harness.clone();
                self.ensure_harness_catalog_for(&harness);
                return;
            }
            SelectRoom(id) => return self.select_room(id),
            ToggleRoom(id) => {
                if !self.expanded_rooms.remove(&id) {
                    self.expanded_rooms.insert(id);
                }
                self.group();
                return;
            }
            ToggleRoomAddHead => {
                let open = !self.room_view.add_open;
                self.room_view.add_open = open;
                self.room_view.add_error = None;
                if open {
                    self.room_view.agents_open = false;
                    self.room_view.compact_targets_open = false;
                    let harness = if self.room_view.add_harness.is_empty() {
                        self.room_view.add_harness = "poo".into();
                        "poo".to_owned()
                    } else {
                        self.room_view.add_harness.clone()
                    };
                    self.ensure_harness_catalog_for(&harness);
                    if self.room_view.add_name.text.trim().is_empty()
                        && let Some(room_id) = self.selected_room.clone()
                    {
                        let existing = self.room_agent_names(&room_id);
                        let suggested = crate::room_target::unique_agent_name(&existing, &harness);
                        self.room_view.add_name = rune::TextEdit::new(&suggested);
                    }
                }
                return;
            }
            ToggleRoomAgents => {
                self.room_view.agents_open = !self.room_view.agents_open;
                if self.room_view.agents_open {
                    self.room_view.compact_targets_open = false;
                }
                return;
            }
            ToggleRoomCompactTargets => {
                self.room_view.compact_targets_open = !self.room_view.compact_targets_open;
                if self.room_view.compact_targets_open {
                    self.room_view.agents_open = false;
                }
                return;
            }
            BeginDeleteRoom(id) => {
                self.selected_room = Some(id.clone());
                self.room_view.delete_confirm = true;
                self.room_view.agents_open = false;
                return;
            }
            CancelDeleteRoom => {
                self.room_view.delete_confirm = false;
                return;
            }
            SelectRoomTarget { room_id, target } => {
                let agent_names = self.room_agent_names(&room_id);
                let skills = self.room_skills().to_vec();
                let entry = self.room_drafts.entry(room_id).or_default();
                entry.target = crate::room_target::reconcile_target(&target, &agent_names);
                let pills: Vec<_> = entry.draft.edit.pills().map(|(r, _)| r).collect();
                crate::room_target::skip_current_mentions(
                    &entry.draft.edit.text,
                    &agent_names,
                    &pills,
                    &mut entry.skipped_mentions,
                );
                crate::room_target::apply_room_marks(
                    &mut entry.draft.edit,
                    &skills,
                    &agent_names,
                    &entry.skipped_mentions,
                );
                self.room_view.compact_targets_open = false;
                return;
            }
            CycleRoomTarget { room_id, forward } => {
                let agent_names = self.room_agent_names(&room_id);
                let skills = self.room_skills().to_vec();
                let entry = self.room_drafts.entry(room_id).or_default();
                entry.target =
                    crate::room_target::cycle_target(&entry.target, &agent_names, forward);
                let pills: Vec<_> = entry.draft.edit.pills().map(|(r, _)| r).collect();
                crate::room_target::skip_current_mentions(
                    &entry.draft.edit.text,
                    &agent_names,
                    &pills,
                    &mut entry.skipped_mentions,
                );
                crate::room_target::apply_room_marks(
                    &mut entry.draft.edit,
                    &skills,
                    &agent_names,
                    &entry.skipped_mentions,
                );
                return;
            }
            SelectNewRoomTarget(target) => {
                let agent_names = self.new_room_head_names();
                self.new_draft.room.target =
                    crate::room_target::reconcile_target(&target, &agent_names);
                let pills: Vec<_> = self.new_draft.prompt.pills().map(|(r, _)| r).collect();
                crate::room_target::skip_current_mentions(
                    &self.new_draft.prompt.text,
                    &agent_names,
                    &pills,
                    &mut self.new_draft.room.skipped_mentions,
                );
                self.refresh_new_session_prompt();
                return;
            }
            CycleNewRoomTarget(forward) => {
                let agent_names = self.new_room_head_names();
                self.new_draft.room.target = crate::room_target::cycle_target(
                    &self.new_draft.room.target,
                    &agent_names,
                    forward,
                );
                let pills: Vec<_> = self.new_draft.prompt.pills().map(|(r, _)| r).collect();
                crate::room_target::skip_current_mentions(
                    &self.new_draft.prompt.text,
                    &agent_names,
                    &pills,
                    &mut self.new_draft.room.skipped_mentions,
                );
                self.refresh_new_session_prompt();
                return;
            }
            ToggleSessionAddAgent => {
                if self.working() || self.room_capability().is_none() {
                    return;
                }
                let open = !self.session_promote.open;
                self.session_promote.open = open;
                self.session_promote.error = None;
                if open {
                    let current_harness = self
                        .selected()
                        .and_then(|session| session.harness)
                        .map(|h| h.to_string())
                        .unwrap_or_else(|| "poo".into());
                    let default_harness = self
                        .room_harness_choices()
                        .into_iter()
                        .find(|choice| choice != &current_harness)
                        .unwrap_or_else(|| current_harness.clone());
                    self.session_promote.harness = default_harness.clone();
                    self.session_promote.model = None;
                    self.session_promote.reasoning = None;
                    self.session_promote.placement.clear();
                    self.session_promote.role = rune::TextEdit::default();
                    let suggested = crate::room_target::unique_agent_name(
                        std::slice::from_ref(&current_harness),
                        &default_harness,
                    );
                    self.session_promote.name = rune::TextEdit::new(&suggested);
                    self.ensure_harness_catalog_for(&default_harness);
                } else {
                    self.close_new_model_picker();
                }
                return;
            }
            SetSessionPromoteHarness(harness) => {
                if !self.room_harness_choices().contains(&harness) {
                    return;
                }
                let old_harness = self.session_promote.harness.clone();
                if old_harness != harness {
                    let current_harness = self
                        .selected()
                        .and_then(|session| session.harness)
                        .map(|h| h.to_string())
                        .unwrap_or_else(|| "poo".into());
                    if crate::room_target::is_default_harness_name(
                        &self.session_promote.name.text,
                        &old_harness,
                    ) {
                        let suggested = crate::room_target::unique_agent_name(
                            std::slice::from_ref(&current_harness),
                            &harness,
                        );
                        self.session_promote.name = rune::TextEdit::new(&suggested);
                    }
                    self.session_promote.model = None;
                    self.session_promote.reasoning = None;
                    self.session_promote.placement.clear();
                    self.session_promote.harness = harness.clone();
                    self.close_new_model_picker();
                }
                self.ensure_harness_catalog_for(&harness);
                return;
            }
            SetSessionPromoteReasoning(level) => {
                let harness = self.session_promote.harness.clone();
                let model = self.session_promote.model.clone();
                let levels = self.reasoning_levels_for(&harness, model.as_deref());
                if level.is_none() || level.as_ref().is_some_and(|level| levels.contains(level)) {
                    self.session_promote.reasoning = level;
                }
                return;
            }
            SetSessionPromotePlacement(placement) => {
                let harness = self.session_promote.harness.clone();
                let valid = placement.is_empty()
                    || self.placement_options_for_harness(&harness).is_some_and(
                        |(placements, stale)| {
                            !stale
                                && placements
                                    .iter()
                                    .any(|entry| entry.id.as_str() == placement)
                        },
                    );
                if valid {
                    self.session_promote.placement = placement;
                }
                return;
            }
            PromoteSessionToRoom => {
                self.promote_selected_session();
                return;
            }
            SetNewSessionWorktree(worktree) => {
                self.new_draft.worktree = worktree;
                self.new_draft.error = None;
                self.new_draft.worktree_error = None;
                return;
            }
            WorktreeBeginCreate => {
                if let Some(git) = self.work_git_mut() {
                    git.new_worktree.open = true;
                    git.new_worktree.error = None;
                }
                return;
            }
            WorktreeCancelCreate => {
                if let Some(git) = self.work_git_mut() {
                    git.new_worktree = crate::work::git::NewWorktreeForm::default();
                }
                return;
            }
            WorktreeCreate => {
                self.start_worktree_create();
                return;
            }
            WorktreeBeginRemove(worktree_id) => {
                if let Some(git) = self.work_git_mut() {
                    git.remove_worktree = Some(crate::work::git::WorktreeRemoval {
                        worktree_id,
                        delete_branch: true,
                        force_offer: false,
                        busy: false,
                        pending: false,
                        error: None,
                    });
                    git.worktree_notice = None;
                }
                return;
            }
            WorktreeSetDeleteBranch(delete) => {
                if let Some(git) = self.work_git_mut()
                    && let Some(removal) = git.remove_worktree.as_mut()
                {
                    removal.delete_branch = delete;
                }
                return;
            }
            WorktreeCancelRemove => {
                if let Some(git) = self.work_git_mut() {
                    git.remove_worktree = None;
                }
                return;
            }
            WorktreeConfirmRemove {
                worktree_id,
                force,
                delete_branch,
            } => {
                self.start_worktree_remove(worktree_id, force, delete_branch);
                return;
            }
            WorktreePruneMerged => {
                self.start_prune_merged();
                return;
            }
            WorktreeRefresh => {
                if let Some(git) = self.work_git_mut() {
                    git.worktrees_error = None;
                }
                if let Some(live) = &mut self.live {
                    live.worktrees.request_refresh();
                }
                return;
            }
            SendRoomMessage {
                room_id,
                text,
                targets,
            } => {
                if text.trim().is_empty() {
                    return;
                }
                if self.live.is_some() {
                    let baseline = self
                        .room_send_outcomes
                        .get(&room_id)
                        .map_or(0, |outcome| outcome.seq);
                    {
                        let entry = self.room_drafts.entry(room_id.clone()).or_default();
                        if entry.sending {
                            return;
                        }
                        entry.sending = true;
                        entry.send_seq_baseline = baseline;
                        entry.refusal = None;
                    }
                    self.send_room_message(&room_id, &text, targets);
                } else {
                    self.fixture_room_send(&room_id, &text, targets);
                    let entry = self.room_drafts.entry(room_id).or_default();
                    entry.draft = Draft::default();
                    entry.skipped_mentions.clear();
                    entry.refusal = None;
                    entry.sending = false;
                }
                return;
            }
            AbortRoom { room_id, head } => {
                if self.live.is_some() {
                    self.abort_room(&room_id, head);
                } else {
                    self.fixture_room_abort(&room_id, head.as_deref());
                }
                return;
            }
            RemoveRoomHead { room_id, head } => {
                if self.live.is_some() {
                    self.remove_room_head(&room_id, &head);
                } else {
                    self.fixture_remove_room_head(&room_id, &head);
                    self.group();
                }
                return;
            }
            AnswerRoomPermission {
                room_id,
                head,
                ask_id,
                decision,
            } => {
                if self.live.is_some() {
                    self.answer_room_permission(&room_id, &head, &ask_id, &decision);
                } else {
                    self.fixture_answer_permission(&room_id, &head, &ask_id, &decision);
                }
                return;
            }
            AddRoomHead {
                room_id,
                name,
                harness,
                model,
                reasoning,
                placement,
                role,
            } => {
                let raw = name.trim();
                let Ok(parsed_name) = derby_wire::derby::RoomHeadName::try_from(raw) else {
                    self.room_view.add_error = Some(format!("Agent name “{raw}” is not valid."));
                    return;
                };
                let Ok(parsed_harness) = derby_wire::derby::HarnessName::try_from(harness.as_str())
                else {
                    self.room_view.add_error = Some("Unknown harness.".into());
                    return;
                };
                let duplicate = self
                    .watched_room
                    .as_ref()
                    .filter(|watched| watched.detail.room_id.to_string() == room_id)
                    .is_some_and(|watched| {
                        watched
                            .detail
                            .heads
                            .iter()
                            .any(|head| head.name.to_string().eq_ignore_ascii_case(raw))
                    })
                    || self.room_summary(&room_id).is_some_and(|summary| {
                        summary
                            .heads
                            .iter()
                            .any(|head| head.name.to_string().eq_ignore_ascii_case(raw))
                    });
                if duplicate {
                    self.room_view.add_error = Some(format!("Agent name “{raw}” is already used."));
                    return;
                }
                let role = role
                    .as_deref()
                    .map(str::trim)
                    .filter(|role| !role.is_empty())
                    .map(str::to_owned);
                let model = model
                    .map(|model| model.trim().to_owned())
                    .filter(|model| !model.is_empty());
                let levels = self.reasoning_levels_for(&harness, model.as_deref());
                let reasoning =
                    reasoning.filter(|level| levels.iter().any(|declared| declared == level));
                let placement = placement
                    .map(|placement| placement.trim().to_owned())
                    .filter(|placement| {
                        parsed_harness != derby_wire::derby::HarnessName::Poo
                            && !placement.is_empty()
                            && self.placement_options_for_harness(&harness).is_some_and(
                                |(placements, stale)| {
                                    !stale
                                        && placements
                                            .iter()
                                            .any(|entry| entry.id.as_str() == placement)
                                },
                            )
                    });
                let spec = derby_wire::derby::RoomHeadSpec {
                    name: parsed_name,
                    harness: Some(parsed_harness),
                    model,
                    reasoning,
                    placement,
                    role,
                    session_id: None,
                };
                if self.live.is_some() {
                    self.add_room_head(&room_id, spec);
                } else {
                    self.fixture_add_room_head(&room_id, &spec);
                    self.group();
                }
                self.room_view.add_name = rune::TextEdit::default();
                self.room_view.add_model = None;
                self.room_view.add_reasoning = None;
                self.room_view.add_placement.clear();
                self.room_view.add_role = rune::TextEdit::default();
                self.room_view.add_open = false;
                self.room_view.add_error = None;
                self.close_new_model_picker();
                return;
            }
            DeleteRoom(room_id) => {
                if self.live.is_some() {
                    self.delete_room(&room_id);
                } else {
                    self.fixture_delete_room(&room_id);
                    self.group();
                }
                self.room_view.delete_confirm = false;
                return;
            }
            SetRoomParallel(parallel) => {
                self.new_draft.room.parallel = parallel;
                return;
            }
            SetRoomAddHeadHarness(harness) => {
                if !self.room_harness_choices().contains(&harness) {
                    return;
                }
                let old_harness = self.room_view.add_harness.clone();
                if old_harness != harness {
                    if crate::room_target::is_default_harness_name(
                        &self.room_view.add_name.text,
                        &old_harness,
                    ) && let Some(room_id) = self.selected_room.clone()
                    {
                        let existing = self.room_agent_names(&room_id);
                        let suggested = crate::room_target::unique_agent_name(&existing, &harness);
                        self.room_view.add_name = rune::TextEdit::new(&suggested);
                    }
                    self.room_view.add_model = None;
                    self.room_view.add_reasoning = None;
                    self.room_view.add_placement.clear();
                    self.room_view.add_harness = harness.clone();
                    self.close_new_model_picker();
                }
                self.ensure_harness_catalog_for(&harness);
                return;
            }
            SetRoomAddHeadReasoning(level) => {
                let harness = self.room_view.add_harness.clone();
                let model = self.room_view.add_model.clone();
                let levels = self.reasoning_levels_for(&harness, model.as_deref());
                let allowed =
                    level.is_none() || level.as_ref().is_some_and(|level| levels.contains(level));
                if allowed {
                    self.room_view.add_reasoning = level;
                }
                return;
            }
            SetRoomAddHeadPlacement(placement) => {
                let harness = self.room_view.add_harness.clone();
                let valid = placement.is_empty()
                    || self.placement_options_for_harness(&harness).is_some_and(
                        |(placements, stale)| {
                            !stale
                                && placements
                                    .iter()
                                    .any(|entry| entry.id.as_str() == placement)
                        },
                    );
                if valid {
                    self.room_view.add_placement = placement;
                }
                return;
            }
            SetRoomHeadReasoning { index, level } => {
                let (harness, model) = self
                    .new_draft
                    .room
                    .heads
                    .get(index)
                    .map(|head| (head.harness.clone(), head.model.clone()))
                    .unwrap_or_default();
                let levels = self.reasoning_levels_for(&harness, model.as_deref());
                if (level.is_none() || level.as_ref().is_some_and(|level| levels.contains(level)))
                    && let Some(head) = self.new_draft.room.heads.get_mut(index)
                {
                    head.reasoning = level;
                }
                return;
            }
            SetRoomHeadHarness { index, harness } => {
                if !self.room_harness_choices().contains(&harness) {
                    return;
                }
                let other_names: Vec<String> = self
                    .new_draft
                    .room
                    .heads
                    .iter()
                    .enumerate()
                    .filter(|(i, _)| *i != index)
                    .map(|(_, head)| head.name.text.trim().to_owned())
                    .collect();
                if let Some(head) = self.new_draft.room.heads.get_mut(index) {
                    let old_harness = head.harness.clone();
                    let changed = old_harness != harness;
                    head.harness = harness.clone();
                    if changed {
                        if crate::room_target::is_default_harness_name(
                            &head.name.text,
                            &old_harness,
                        ) {
                            let suggested =
                                crate::room_target::unique_agent_name(&other_names, &harness);
                            head.name = rune::TextEdit::new(&suggested);
                        }
                        head.model = None;
                        head.reasoning = None;
                        head.placement.clear();
                    }
                }
                self.ensure_harness_catalog_for(&harness);
                self.refresh_new_session_prompt();
                return;
            }
            SetRoomHeadPlacement { index, placement } => {
                let harness = self
                    .new_draft
                    .room
                    .heads
                    .get(index)
                    .map(|head| head.harness.clone())
                    .unwrap_or_default();
                let valid = placement.is_empty()
                    || self.placement_options_for_harness(&harness).is_some_and(
                        |(placements, stale)| {
                            !stale
                                && placements
                                    .iter()
                                    .any(|entry| entry.id.as_str() == placement)
                        },
                    );
                if !valid {
                    return;
                }
                if let Some(head) = self.new_draft.room.heads.get_mut(index) {
                    head.placement = placement;
                }
                return;
            }
            ToggleRoomHeadAttach(index) => {
                if let Some(head) = self.new_draft.room.heads.get_mut(index) {
                    head.attach_open = !head.attach_open;
                }
                return;
            }
            SetRoomHeadSession { index, session_id } => {
                if let Some(head) = self.new_draft.room.heads.get_mut(index) {
                    head.session_id = session_id.filter(|id| !id.trim().is_empty());
                    head.attach_open = false;
                }
                return;
            }
            AddRoomHeadDraft => {
                if self.room_capability().is_none() || self.new_draft.creating {
                    return;
                }
                if self.new_draft.room.heads.len() <= 1 {
                    let first_harness = self.new_harness.clone();
                    let first_name = crate::room_target::unique_agent_name(&[], &first_harness);
                    let mut first = RoomHeadDraft::new(&first_name, &first_harness);
                    first.model = if first_harness == "agy"
                        && self.new_session_form().model_input_enabled()
                    {
                        let typed = self.new_model.text.trim();
                        (!typed.is_empty()).then(|| typed.to_owned())
                    } else {
                        self.new_selected_model()
                    };
                    first.reasoning = self.new_selected_reasoning();
                    first.placement = self.new_placement.clone();

                    let second_harness = self
                        .room_harness_choices()
                        .into_iter()
                        .find(|choice| choice != &first_harness)
                        .unwrap_or_else(|| first_harness.clone());
                    let second_name = crate::room_target::unique_agent_name(
                        std::slice::from_ref(&first_name),
                        &second_harness,
                    );
                    let second = RoomHeadDraft::new(&second_name, &second_harness);

                    self.new_draft.room.heads = vec![first, second];
                    self.new_draft.room.target = crate::room_target::RoomTarget::All;
                    self.new_draft.room.skipped_mentions.clear();
                    self.new_draft.error = None;
                    self.close_new_model_picker();
                    self.ensure_harness_catalog_for(&second_harness);
                } else if self.new_draft.room.heads.len() < 32 {
                    let existing = self.new_room_head_names();
                    let harness = "poo".to_owned();
                    let name = crate::room_target::unique_agent_name(&existing, &harness);
                    self.new_draft
                        .room
                        .heads
                        .push(RoomHeadDraft::new(&name, &harness));
                }
                self.reconcile_new_session_form();
                return;
            }
            RemoveRoomHeadDraft(index) => {
                if self.new_draft.creating {
                    return;
                }
                let heads = &mut self.new_draft.room.heads;
                if index < heads.len() {
                    heads.remove(index);
                }
                if self.new_draft.room.heads.len() <= 1 {
                    self.collapse_new_session_to_single_agent();
                } else {
                    let remaining = self.new_room_head_names();
                    self.new_draft.room.target = crate::room_target::reconcile_target(
                        &self.new_draft.room.target,
                        &remaining,
                    );
                }
                if let Some(target) = self.new_draft.picker_target {
                    let stale = match target {
                        ModelPickerTarget::RoomHead(open) => {
                            !self.new_session_is_multi_agent() || open >= index
                        }
                        _ => false,
                    };
                    if stale {
                        self.close_new_model_picker();
                    }
                }
                self.reconcile_new_session_form();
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
                let target = self.work_target();
                if let Some(project_id) = target.as_deref()
                    && let Some(session) = self
                        .selected
                        .as_deref()
                        .and_then(|id| self.sessions.get(id))
                    && session.project_id.as_deref() == Some(project_id)
                    && !session.worktree_gone
                    && let Some(worktree_id) = session.worktree_id.clone()
                    && let Some(project) = self.projects.get_mut(project_id)
                    && !project
                        .work
                        .source
                        .editor
                        .as_ref()
                        .is_some_and(|editor| editor.dirty() || editor.saving)
                {
                    project.work.select_worktree(Some(worktree_id));
                }
                self.work_id = target;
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
                    self.group();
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
                self.set_new_project(project);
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
            CreateAndSend {
                working_dir,
                harness,
                placement,
                prompt,
                ..
            } => {
                if prompt.trim().is_empty() {
                    return;
                }
                let (project_key, worktree_key) = split_working_dir(&working_dir);
                let project = project_key.map(str::to_owned);
                let worktree = match (project_key, worktree_key) {
                    (Some(project_id), Some(worktree_id)) => {
                        self.project(Some(project_id)).and_then(|project| {
                            project
                                .work
                                .worktrees
                                .iter()
                                .find(|item| item.id == worktree_id)
                                .map(|item| {
                                    (
                                        item.id.clone(),
                                        item.name.clone(),
                                        item.branch.clone(),
                                        item.path_display.clone(),
                                    )
                                })
                        })
                    }
                    _ => None,
                };
                self.filter.clear();
                self.create("New session".into(), project);
                let id = self.selected.clone().unwrap();
                if let Some((worktree_id, worktree_name, branch, path)) = worktree {
                    if let Some(session) = self.sessions.get_mut(&id) {
                        session.worktree_id = Some(worktree_id);
                        session.worktree_name = branch.or(Some(worktree_name));
                        session.working_dir = path;
                    }
                }
                if let Ok(parsed) = HarnessName::try_from(harness.as_str())
                    && parsed != HarnessName::Poo
                {
                    self.set_session_harness(&id, Some(parsed));
                    self.set_session_placement(&id, (!placement.is_empty()).then_some(placement));
                }
                self.transcripts
                    .entry(id)
                    .or_default()
                    .entries
                    .push(crate::transcript::Entry::User(prompt));
                self.finish_new_session();
            }
            CreateRoomAndSend {
                name,
                working_dir,
                heads,
                parallel_fanout,
                prompt,
                targets,
                ..
            } => {
                if prompt.trim().is_empty() {
                    return;
                }
                self.fixture_create_room(
                    &name,
                    &working_dir,
                    &heads,
                    parallel_fanout,
                    &prompt,
                    &targets,
                );
                self.finish_new_room();
                self.group();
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
                let changed = self.new_harness != harness;
                self.new_harness = harness;
                if changed {
                    self.new_draft.completion = Default::default();
                    self.close_new_model_picker();
                }
                self.reconcile_new_session_form();
                let harness = self.new_harness.clone();
                self.ensure_harness_catalog_for(&harness);
                return;
            }
            SetPlacement(placement)
                if placement.is_empty() || {
                    let view = self.new_session_form_with_placement(Some(placement.clone()));
                    view.placement_enabled() && view.placement_fair()
                } =>
            {
                self.new_placement = placement;
                return;
            }
            SetNewModel(value) => {
                let target = self
                    .new_draft
                    .picker_target
                    .unwrap_or(ModelPickerTarget::Session);
                match target {
                    ModelPickerTarget::Session => {
                        let harness = self.new_harness.clone();
                        let levels = self.reasoning_levels_for(&harness, value.as_deref());
                        self.new_draft.harness_models.insert(harness.clone(), value);
                        let keep = self
                            .new_draft
                            .harness_reasoning
                            .get(&harness)
                            .cloned()
                            .flatten()
                            .is_some_and(|level| levels.contains(&level));
                        if !keep {
                            self.new_draft.harness_reasoning.insert(harness, None);
                        }
                    }
                    ModelPickerTarget::RoomHead(index) => {
                        let harness = self
                            .new_draft
                            .room
                            .heads
                            .get(index)
                            .map(|head| head.harness.clone())
                            .unwrap_or_default();
                        let levels = self.reasoning_levels_for(&harness, value.as_deref());
                        if let Some(head) = self.new_draft.room.heads.get_mut(index) {
                            head.model = value;
                            if !head.reasoning.as_ref().is_some_and(|level| {
                                levels.iter().any(|declared| declared == level)
                            }) {
                                head.reasoning = None;
                            }
                        }
                    }
                    ModelPickerTarget::RoomAddHead => {
                        let harness = self.room_view.add_harness.clone();
                        let levels = self.reasoning_levels_for(&harness, value.as_deref());
                        let keep = self
                            .room_view
                            .add_reasoning
                            .as_ref()
                            .is_some_and(|level| levels.contains(level));
                        if !keep {
                            self.room_view.add_reasoning = None;
                        }
                        self.room_view.add_model = value;
                    }
                    ModelPickerTarget::SessionPromote => {
                        let harness = self.session_promote.harness.clone();
                        let levels = self.reasoning_levels_for(&harness, value.as_deref());
                        let keep = self
                            .session_promote
                            .reasoning
                            .as_ref()
                            .is_some_and(|level| levels.contains(level));
                        if !keep {
                            self.session_promote.reasoning = None;
                        }
                        self.session_promote.model = value;
                    }
                }
                self.close_new_model_picker();
                return;
            }
            SetNewReasoning(level) => {
                let target = self
                    .new_draft
                    .picker_target
                    .unwrap_or(ModelPickerTarget::Session);
                match target {
                    ModelPickerTarget::RoomHead(index) => {
                        let (harness, model) = self
                            .new_draft
                            .room
                            .heads
                            .get(index)
                            .map(|head| (head.harness.clone(), head.model.clone()))
                            .unwrap_or_default();
                        let levels = self.reasoning_levels_for(&harness, model.as_deref());
                        let allowed = level.is_none()
                            || level.as_ref().is_some_and(|level| levels.contains(level));
                        if allowed {
                            if let Some(head) = self.new_draft.room.heads.get_mut(index) {
                                head.reasoning = level;
                            }
                            self.close_new_model_picker();
                        }
                    }
                    ModelPickerTarget::RoomAddHead | ModelPickerTarget::SessionPromote => {
                        self.close_new_model_picker();
                    }
                    ModelPickerTarget::Session => {
                        let harness = self.new_harness.clone();
                        let model = self.new_selected_model();
                        let levels = self.reasoning_levels_for(&harness, model.as_deref());
                        if level.is_none()
                            || level.as_ref().is_some_and(|level| levels.contains(level))
                        {
                            self.new_draft.harness_reasoning.insert(harness, level);
                            self.close_new_model_picker();
                        }
                    }
                }
                return;
            }
            Filter(query) => self.filter = query.trim().to_lowercase(),
            SetSessionFilter(filter) => self.session_filter = filter,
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

fn fixture_timestamp() -> derby_wire::derby::Timestamp {
    "2026-12-24T12:00:00Z".parse().expect("fixture timestamp")
}

fn watched_from_summary(summary: &derby_wire::derby::RoomSummary) -> derby_state::WatchedRoom {
    let detail = derby_wire::derby::RoomDetail {
        active_heads: vec![],
        created_at: summary.created_at.clone(),
        heads: summary.heads.clone(),
        max_auto: std::num::NonZeroU64::new(6).expect("non-zero"),
        max_depth: std::num::NonZeroU64::new(2).expect("non-zero"),
        name: summary.name.clone(),
        parallel_fanout: false,
        pending_asks: vec![],
        project_id: summary.project_id.clone(),
        room_id: summary.room_id.clone(),
        turn_active: summary.turn_active,
        updated_at: summary.updated_at.clone(),
        working_dir: summary.working_dir.clone(),
    };
    derby_state::WatchedRoom {
        detail,
        events: vec![],
        next_seq: 0,
        has_more: false,
        streams: BTreeMap::new(),
        sending: false,
        error: None,
    }
}

fn summary_from_detail(
    detail: &derby_wire::derby::RoomDetail,
    pending_permissions: u64,
) -> derby_wire::derby::RoomSummary {
    derby_wire::derby::RoomSummary {
        created_at: detail.created_at.clone(),
        head_count: detail.heads.len() as u64,
        heads: detail.heads.clone(),
        name: detail.name.clone(),
        pending_permissions,
        project_id: detail.project_id.clone(),
        room_id: detail.room_id.clone(),
        turn_active: detail.turn_active,
        updated_at: detail.updated_at.clone(),
        working_dir: detail.working_dir.clone(),
    }
}

impl Model {
    fn put_room_summary(&mut self, summary: derby_wire::derby::RoomSummary) {
        match &mut self.room_catalog {
            derby_state::RoomCatalogState::Ready(rooms) => {
                if let Some(existing) = rooms
                    .iter_mut()
                    .find(|room| room.room_id == summary.room_id)
                {
                    *existing = summary;
                } else {
                    rooms.push(summary);
                }
            }
            _ => self.room_catalog = derby_state::RoomCatalogState::Ready(vec![summary]),
        }
    }

    fn fixture_create_room(
        &mut self,
        name: &str,
        working_dir: &str,
        heads: &[derby_wire::derby::RoomHeadSpec],
        parallel_fanout: bool,
        prompt: &str,
        targets: &[String],
    ) {
        let mut n = 0usize;
        let room_id = loop {
            let id = format!("rm-DEV{n:0>23}");
            if self.room_summary(&id).is_none() {
                break id;
            }
            n += 1;
        };
        let (project_key, worktree_key) = split_working_dir(working_dir);
        let project_id = project_key
            .filter(|id| self.projects.contains_key(*id))
            .and_then(|id| derby_wire::derby::ProjectId::try_from(id.to_owned()).ok());
        let worktree = match (project_key, worktree_key) {
            (Some(project), Some(worktree_id)) => self.project(Some(project)).and_then(|project| {
                project
                    .work
                    .worktrees
                    .iter()
                    .find(|item| item.id == worktree_id)
                    .map(|item| {
                        (
                            Some(item.id.clone()),
                            item.branch.clone().or_else(|| Some(item.name.clone())),
                            item.path_display.clone(),
                        )
                    })
            }),
            _ => None,
        };
        let stored_dir = if working_dir == "-" {
            "-".to_owned()
        } else if let Some((_, _, path)) = &worktree {
            path.clone()
        } else if let Some(project) = project_key.and_then(|id| self.project(Some(id))) {
            project.path.clone()
        } else {
            working_dir.to_owned()
        };
        let mut used_ids: BTreeSet<String> = self.sessions.keys().cloned().collect();
        let mut fresh_id = |head: &str| {
            let mut counter = used_ids.len();
            loop {
                let id = format!("local-head-{head}-{counter}");
                if !used_ids.contains(&id) {
                    used_ids.insert(id.clone());
                    return id;
                }
                counter += 1;
            }
        };
        let mut room_heads = Vec::with_capacity(heads.len());
        for spec in heads {
            let session_id = if let Some(existing) = spec
                .session_id
                .as_deref()
                .filter(|id| !id.trim().is_empty())
            {
                existing.trim().to_owned()
            } else {
                let id = fresh_id(&spec.name.to_string());
                self.sessions.insert(
                    id.clone(),
                    Session {
                        id: id.clone(),
                        title: spec.name.to_string(),
                        project_id: project_id.as_ref().map(|p| p.to_string()),
                        harness: spec.harness,
                        placement: spec.placement.clone(),
                        room_id: Some(room_id.clone()),
                        can_fork: true,
                        working_dir: stored_dir.clone(),
                        untitled: false,
                        live: false,
                        running: false,
                        active_jobs: 0,
                        active_feeds: 0,
                        terminal: false,
                        created_at: None,
                        last_activity: None,
                        worktree_id: worktree.as_ref().and_then(|(id, _, _)| id.clone()),
                        worktree_name: worktree.as_ref().and_then(|(_, name, _)| name.clone()),
                        worktree_gone: false,
                    },
                );
                id
            };
            let Ok(session_id) = derby_wire::derby::SessionId::try_from(session_id) else {
                continue;
            };
            let harness = spec.harness.unwrap_or(derby_wire::derby::HarnessName::Poo);
            room_heads.push(derby_wire::derby::RoomHead {
                active_tool: None,
                harness,
                model: spec.model.clone(),
                name: spec.name.clone(),
                placement: spec.placement.clone(),
                queued_count: None,
                reasoning: spec.reasoning.clone(),
                role: spec.role.clone(),
                session_id,
                status: derby_wire::derby::RoomHeadStatus::Idle,
                steer: Some(harness == derby_wire::derby::HarnessName::Poo),
            });
        }
        let Ok(room_id_value) = derby_wire::derby::RoomId::try_from(room_id.clone()) else {
            return;
        };
        let detail = derby_wire::derby::RoomDetail {
            active_heads: vec![],
            created_at: fixture_timestamp(),
            heads: room_heads,
            max_auto: std::num::NonZeroU64::new(6).expect("non-zero"),
            max_depth: std::num::NonZeroU64::new(2).expect("non-zero"),
            name: if name.trim().is_empty() {
                "Room".into()
            } else {
                name.trim().into()
            },
            parallel_fanout,
            pending_asks: vec![],
            project_id,
            room_id: room_id_value,
            turn_active: false,
            updated_at: fixture_timestamp(),
            working_dir: stored_dir,
        };
        let event = derby_wire::derby::RoomEvent {
            at: fixture_timestamp(),
            author: "human".into(),
            body: prompt.to_owned(),
            deliveries: vec![],
            depth: 0,
            id: "ev_1".into(),
            kind: derby_wire::derby::RoomEventKind::HumanInput,
            mode: None,
            parents: vec![],
            seq: std::num::NonZeroU64::new(1).expect("non-zero"),
            stop_reason: None,
            targets: targets.to_vec(),
        };
        let summary = summary_from_detail(&detail, 0);
        self.put_room_summary(summary);
        self.watched_room = Some(derby_state::WatchedRoom {
            detail,
            events: vec![event],
            next_seq: 1,
            has_more: false,
            streams: BTreeMap::new(),
            sending: false,
            error: None,
        });
        self.room_view.reset(Some(room_id.clone()));
        self.selected_room = Some(room_id);
        self.view = ActiveView::Room;
        self.mode = Mode::Browse;
        self.overview = None;
        self.work_id = None;
        self.filter.clear();
    }

    fn fixture_room_send(&mut self, room_id: &str, text: &str, targets: Vec<String>) {
        let summary = {
            let Some(watched) = self
                .watched_room
                .as_mut()
                .filter(|watched| watched.detail.room_id.to_string() == room_id)
            else {
                return;
            };
            let seq = watched
                .events
                .iter()
                .map(|event| event.seq.get())
                .max()
                .unwrap_or(0)
                .max(watched.next_seq.max(0) as u64)
                + 1;
            watched.events.push(derby_wire::derby::RoomEvent {
                at: fixture_timestamp(),
                author: "human".into(),
                body: text.to_owned(),
                deliveries: vec![],
                depth: 0,
                id: format!("ev_{seq}"),
                kind: derby_wire::derby::RoomEventKind::HumanInput,
                mode: None,
                parents: vec![],
                seq: std::num::NonZeroU64::new(seq).expect("non-zero"),
                stop_reason: None,
                targets,
            });
            watched.next_seq = seq as i64;
            summary_from_detail(&watched.detail, watched.detail.pending_asks.len() as u64)
        };
        self.put_room_summary(summary);
    }

    fn fixture_room_abort(&mut self, room_id: &str, head: Option<&str>) {
        let summary = {
            let Some(watched) = self
                .watched_room
                .as_mut()
                .filter(|watched| watched.detail.room_id.to_string() == room_id)
            else {
                return;
            };
            match head {
                Some(target) => {
                    for item in &mut watched.detail.heads {
                        if item.name.to_string().eq_ignore_ascii_case(target)
                            && matches!(
                                item.status,
                                derby_wire::derby::RoomHeadStatus::Working
                                    | derby_wire::derby::RoomHeadStatus::Waiting
                            )
                        {
                            item.status = derby_wire::derby::RoomHeadStatus::Idle;
                            item.active_tool = None;
                        }
                    }
                    watched
                        .detail
                        .active_heads
                        .retain(|name| !name.eq_ignore_ascii_case(target));
                    watched.streams.remove(target);
                    watched.detail.turn_active = watched.detail.heads.iter().any(|item| {
                        matches!(
                            item.status,
                            derby_wire::derby::RoomHeadStatus::Working
                                | derby_wire::derby::RoomHeadStatus::Waiting
                        )
                    });
                }
                None => {
                    watched.detail.turn_active = false;
                    watched.detail.active_heads.clear();
                    for item in &mut watched.detail.heads {
                        if matches!(
                            item.status,
                            derby_wire::derby::RoomHeadStatus::Working
                                | derby_wire::derby::RoomHeadStatus::Waiting
                        ) {
                            item.status = derby_wire::derby::RoomHeadStatus::Idle;
                        }
                        item.active_tool = None;
                    }
                    watched.streams.clear();
                }
            }
            summary_from_detail(&watched.detail, watched.detail.pending_asks.len() as u64)
        };
        self.put_room_summary(summary);
    }

    fn fixture_remove_room_head(&mut self, room_id: &str, head_name: &str) {
        let updated = {
            let Some(watched) = self
                .watched_room
                .as_mut()
                .filter(|watched| watched.detail.room_id.to_string() == room_id)
            else {
                return;
            };
            if watched.detail.heads.len() <= 1 {
                watched.error = Some("A session must keep at least one agent.".into());
                return;
            }
            let Some(index) = watched
                .detail
                .heads
                .iter()
                .position(|h| h.name.to_string().eq_ignore_ascii_case(head_name))
            else {
                return;
            };
            if matches!(
                watched.detail.heads[index].status,
                derby_wire::derby::RoomHeadStatus::Working
                    | derby_wire::derby::RoomHeadStatus::Waiting
            ) {
                watched.error = Some(format!("Stop {head_name} first."));
                return;
            }
            watched.detail.heads.remove(index);
            watched.streams.remove(head_name);
            watched.error = None;
            summary_from_detail(&watched.detail, watched.detail.pending_asks.len() as u64)
        };
        let remaining: Vec<String> = updated.heads.iter().map(|h| h.name.to_string()).collect();
        if let Some(entry) = self.room_drafts.get_mut(room_id) {
            entry.target = crate::room_target::reconcile_target(&entry.target, &remaining);
        }
        self.put_room_summary(updated);
    }

    fn promote_selected_session(&mut self) {
        if self.working() || self.room_capability().is_none() || self.session_promote.promoting {
            return;
        }
        let Some(session) = self.selected().cloned() else {
            return;
        };
        if session.room_id.is_some() {
            return;
        }
        let head1_harness = session
            .harness
            .map(|h| h.to_string())
            .unwrap_or_else(|| "poo".into());
        let Ok(head1_name) = derby_wire::derby::RoomHeadName::try_from(head1_harness.as_str())
        else {
            self.session_promote.error = Some("Could not derive primary agent name.".into());
            return;
        };
        let raw_name = self.session_promote.name.text.trim().to_owned();
        let Ok(head2_name) = derby_wire::derby::RoomHeadName::try_from(raw_name.as_str()) else {
            self.session_promote.error = Some(format!("Agent name “{raw_name}” is not valid."));
            return;
        };
        if head2_name
            .to_string()
            .eq_ignore_ascii_case(&head1_name.to_string())
        {
            self.session_promote.error = Some(format!("Agent name “{raw_name}” is already used."));
            return;
        }
        let harness_str = self.session_promote.harness.clone();
        let Ok(parsed_harness) = derby_wire::derby::HarnessName::try_from(harness_str.as_str())
        else {
            self.session_promote.error = Some("Unknown harness.".into());
            return;
        };
        let model = self
            .session_promote
            .model
            .as_deref()
            .map(str::trim)
            .filter(|m| !m.is_empty())
            .map(str::to_owned);
        let levels = self.reasoning_levels_for(&harness_str, model.as_deref());
        let reasoning = self
            .session_promote
            .reasoning
            .as_ref()
            .filter(|level| levels.iter().any(|declared| declared == *level))
            .cloned();
        let placement = (!self.session_promote.placement.is_empty()
            && parsed_harness != derby_wire::derby::HarnessName::Poo
            && self
                .placement_options_for_harness(&harness_str)
                .is_some_and(|(placements, stale)| {
                    !stale
                        && placements
                            .iter()
                            .any(|entry| entry.id.as_str() == self.session_promote.placement)
                }))
        .then(|| self.session_promote.placement.clone());
        let role = self.session_promote.role.text.trim();
        let role = (!role.is_empty()).then(|| role.to_owned());

        let working_dir = match (&session.project_id, &session.worktree_id) {
            (Some(project_id), Some(worktree_id)) => format!("{project_id}:{worktree_id}"),
            (Some(project_id), None) => project_id.clone(),
            (None, _) => "-".into(),
        };
        let room_name = if session.title.trim().is_empty() {
            "Session".into()
        } else {
            session.title.clone()
        };
        let head1 = derby_wire::derby::RoomHeadSpec {
            name: head1_name.clone(),
            harness: None,
            model: None,
            reasoning: None,
            placement: None,
            role: None,
            session_id: Some(session.id.clone()),
        };
        let head2 = derby_wire::derby::RoomHeadSpec {
            name: head2_name,
            harness: Some(parsed_harness),
            model,
            reasoning,
            placement,
            role,
            session_id: None,
        };
        let original_name = head1_name.to_string();
        if let Some(live) = &self.live {
            self.session_promote.error = None;
            self.session_promote.promoting = true;
            self.session_promote.pending_target = Some(original_name);
            self.session_promote.origin_session_id = Some(session.id.clone());
            live.host()
                .promote_to_room(room_name, working_dir, vec![head1, head2]);
        } else {
            self.fixture_promote_session(
                &session,
                room_name,
                working_dir,
                vec![head1, head2],
                original_name,
            );
            self.session_promote = SessionPromoteDraft::default();
            self.group();
        }
        self.close_new_model_picker();
    }

    fn fixture_promote_session(
        &mut self,
        session: &Session,
        name: String,
        working_dir: String,
        heads: Vec<derby_wire::derby::RoomHeadSpec>,
        original_target: String,
    ) {
        self.fixture_create_room(&name, &working_dir, &heads, false, "", &[]);
        if let Some(room_id) = self.selected_room.clone() {
            if let Some(watched) = &mut self.watched_room {
                watched.events.clear();
                watched.next_seq = 0;
            }
            if let Some(orig) = self.sessions.get_mut(&session.id) {
                orig.room_id = Some(room_id.clone());
            }
            self.room_draft_mut(&room_id).target =
                crate::room_target::RoomTarget::Agent(original_target);
        }
    }

    fn fixture_answer_permission(
        &mut self,
        room_id: &str,
        head: &str,
        ask_id: &str,
        decision: &str,
    ) {
        let summary = {
            let Some(watched) = self
                .watched_room
                .as_mut()
                .filter(|watched| watched.detail.room_id.to_string() == room_id)
            else {
                return;
            };
            let Some(index) = watched
                .detail
                .pending_asks
                .iter()
                .position(|ask| ask.ask_id.to_string() == ask_id)
            else {
                return;
            };
            let ask = watched.detail.pending_asks.remove(index);
            let still_waiting = watched
                .detail
                .pending_asks
                .iter()
                .any(|pending| pending.head.to_string() == head);
            if !still_waiting
                && let Some(state) = watched
                    .detail
                    .heads
                    .iter_mut()
                    .find(|state| state.name.to_string() == head)
                && state.status == derby_wire::derby::RoomHeadStatus::Waiting
            {
                state.status = derby_wire::derby::RoomHeadStatus::Idle;
            }
            let seq = watched
                .events
                .iter()
                .map(|event| event.seq.get())
                .max()
                .unwrap_or(0)
                .max(watched.next_seq.max(0) as u64)
                + 1;
            watched.events.push(derby_wire::derby::RoomEvent {
                at: fixture_timestamp(),
                author: "room".into(),
                body: format!("Permission {decision} for {head}: {}", ask.tool),
                deliveries: vec![],
                depth: 0,
                id: format!("ev_{seq}"),
                kind: derby_wire::derby::RoomEventKind::System,
                mode: None,
                parents: vec![],
                seq: std::num::NonZeroU64::new(seq).expect("non-zero"),
                stop_reason: None,
                targets: vec![],
            });
            watched.next_seq = seq as i64;
            summary_from_detail(&watched.detail, watched.detail.pending_asks.len() as u64)
        };
        self.put_room_summary(summary);
    }

    fn fixture_add_room_head(&mut self, room_id: &str, spec: &derby_wire::derby::RoomHeadSpec) {
        let head_name = spec.name.to_string();
        let mut session_id = format!("local-head-{room_id}-{head_name}");
        while self.sessions.contains_key(&session_id) {
            session_id.push('x');
        }
        let Some(summary) = self.room_summary(room_id).cloned() else {
            return;
        };
        self.sessions.insert(
            session_id.clone(),
            Session {
                id: session_id.clone(),
                title: head_name.clone(),
                project_id: summary.project_id.as_ref().map(|p| p.to_string()),
                harness: spec.harness,
                placement: spec.placement.clone(),
                room_id: Some(room_id.to_owned()),
                can_fork: true,
                working_dir: summary.working_dir.clone(),
                untitled: false,
                live: false,
                running: false,
                active_jobs: 0,
                active_feeds: 0,
                terminal: false,
                created_at: None,
                last_activity: None,
                worktree_id: None,
                worktree_name: None,
                worktree_gone: false,
            },
        );
        let Ok(session_id) = derby_wire::derby::SessionId::try_from(session_id) else {
            return;
        };
        let harness = spec.harness.unwrap_or(derby_wire::derby::HarnessName::Poo);
        let head = derby_wire::derby::RoomHead {
            active_tool: None,
            harness,
            model: spec.model.clone(),
            name: spec.name.clone(),
            placement: spec.placement.clone(),
            queued_count: None,
            reasoning: spec.reasoning.clone(),
            role: spec.role.clone(),
            session_id,
            status: derby_wire::derby::RoomHeadStatus::Idle,
            steer: Some(harness == derby_wire::derby::HarnessName::Poo),
        };
        let updated = {
            let mut next_summary = summary;
            next_summary.heads.push(head.clone());
            next_summary.head_count = next_summary.heads.len() as u64;
            if let Some(watched) = self
                .watched_room
                .as_mut()
                .filter(|watched| watched.detail.room_id.to_string() == room_id)
            {
                watched.detail.heads.push(head);
                summary_from_detail(&watched.detail, watched.detail.pending_asks.len() as u64)
            } else {
                next_summary
            }
        };
        self.put_room_summary(updated);
    }

    fn fixture_delete_room(&mut self, room_id: &str) {
        if let derby_state::RoomCatalogState::Ready(rooms) = &mut self.room_catalog {
            rooms.retain(|room| room.room_id.to_string() != room_id);
        }
        if self
            .watched_room
            .as_ref()
            .is_some_and(|watched| watched.detail.room_id.to_string() == room_id)
        {
            self.watched_room = None;
        }
        if self.selected_room.as_deref() == Some(room_id) {
            self.selected_room = None;
            if self.view == ActiveView::Room {
                self.view = ActiveView::Session;
            }
        }
        self.expanded_rooms.remove(room_id);
        self.room_drafts.remove(room_id);
        self.room_view.delete_confirm = false;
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
            room_id: None,
            can_fork: false,
            working_dir: "-".into(),
            untitled: false,
            live: false,
            running: false,
            active_jobs: 0,
            active_feeds: 0,
            terminal: false,
            created_at: None,
            last_activity: None,
            worktree_id: None,
            worktree_name: None,
            worktree_gone: false,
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
    fn switching_to_a_model_without_reasoning_clears_the_chosen_level() {
        let mut model = Model::load(vec![], vec![], BTreeSet::new());
        model.dispatch(SetNewModel(Some("deepseek-v4".into())));
        model.dispatch(SetNewReasoning(Some("high".into())));
        assert_eq!(model.new_selected_reasoning().as_deref(), Some("high"));
        model.dispatch(SetNewModel(Some("gemini-flash".into())));
        assert_eq!(model.new_selected_reasoning(), None);
        model.dispatch(SetNewReasoning(Some("high".into())));
        assert_eq!(model.new_selected_reasoning(), None);
    }

    fn visible_ids(model: &Model) -> Vec<String> {
        model
            .rows
            .iter()
            .filter_map(|row| match row {
                Row::Session(id) => Some(id.clone()),
                _ => None,
            })
            .collect()
    }

    fn open_ask(model: &mut Model, id: &str) {
        model
            .transcript_mut(id)
            .unwrap()
            .open(crate::transcript::Ask {
                ask_id: format!("ask-{id}"),
                run_id: format!("run-{id}"),
                tool: "bash".into(),
                summary: "Run the tests".into(),
                related_handle: None,
                disclosure: Default::default(),
            });
    }

    fn error_session(model: &mut Model, id: &str) {
        model
            .transcript_mut(id)
            .unwrap()
            .entries
            .push(crate::transcript::Entry::Tool(
                crate::transcript::ToolCall {
                    run_id: "run".into(),
                    handle: "call".into(),
                    tool: "bash".into(),
                    summary: "Run the tests".into(),
                    arguments: "{}".into(),
                    result: Some(Err("failed".into())),
                    disclosure: Default::default(),
                },
            ));
    }

    #[test]
    fn sidebar_sorts_waiting_running_errored_live_and_idle_then_recency() {
        let mut model = Model::load(
            vec![],
            vec![
                Session {
                    last_activity: Some(400),
                    ..session("idle_new")
                },
                Session {
                    last_activity: Some(200),
                    ..session("idle_old")
                },
                Session {
                    last_activity: Some(150),
                    ..session("idle_a")
                },
                Session {
                    last_activity: Some(150),
                    ..session("idle_b")
                },
                Session {
                    live: true,
                    last_activity: Some(300),
                    ..session("live")
                },
                Session {
                    last_activity: Some(999),
                    ..session("errored")
                },
                Session {
                    active_jobs: 1,
                    last_activity: Some(50),
                    ..session("jobs")
                },
                Session {
                    running: true,
                    last_activity: Some(100),
                    ..session("running")
                },
                Session {
                    last_activity: Some(10),
                    ..session("waiting")
                },
            ],
            BTreeSet::new(),
        );
        open_ask(&mut model, "waiting");
        error_session(&mut model, "errored");
        model.set_now_secs(Some(1000));
        assert_eq!(
            visible_ids(&model),
            vec![
                "waiting", "running", "jobs", "errored", "live", "idle_new", "idle_old", "idle_a",
                "idle_b",
            ]
        );
    }

    #[test]
    fn idle_sessions_auto_hide_after_a_day() {
        let now = 10 * INACTIVE_AFTER_SECS;
        let old = now - INACTIVE_AFTER_SECS - 1;
        let mut model = Model::load(
            vec![],
            vec![
                Session {
                    last_activity: Some(old),
                    ..session("old")
                },
                Session {
                    created_at: Some(old),
                    ..session("created_old")
                },
                Session {
                    live: true,
                    last_activity: Some(old),
                    ..session("live")
                },
                Session {
                    running: true,
                    last_activity: Some(old),
                    ..session("running")
                },
                Session {
                    last_activity: Some(old),
                    ..session("streaming")
                },
                Session {
                    active_jobs: 1,
                    last_activity: Some(old),
                    ..session("jobs")
                },
                Session {
                    last_activity: Some(old),
                    ..session("waiting")
                },
                Session {
                    last_activity: Some(old),
                    ..session("errored")
                },
                session("fixture"),
            ],
            BTreeSet::new(),
        );
        open_ask(&mut model, "waiting");
        error_session(&mut model, "errored");
        model
            .transcript_mut("streaming")
            .unwrap()
            .entries
            .push(crate::transcript::Entry::message("working", true));
        model.set_now_secs(Some(now));
        assert_eq!(
            visible_ids(&model),
            vec![
                "waiting",
                "jobs",
                "running",
                "streaming",
                "errored",
                "live",
                "fixture"
            ]
        );
        assert_eq!(model.hidden_inactive_count(), 2);

        model.dispatch(Select("old".into()));
        assert!(visible_ids(&model).contains(&"old".into()));
        assert_eq!(model.hidden_inactive_count(), 1);

        model.dispatch(SetSessionFilter(SessionFilter::All));
        assert_eq!(visible_ids(&model).len(), 9);
        assert_eq!(model.hidden_inactive_count(), 0);

        model.dispatch(SetSessionFilter(SessionFilter::Active));
        assert!(visible_ids(&model).contains(&"old".into()));
        assert!(!visible_ids(&model).contains(&"created_old".into()));
        assert_eq!(model.hidden_inactive_count(), 1);

        model.dispatch(Filter("no-match".into()));
        assert_eq!(model.hidden_inactive_count(), 0);
        model.dispatch(Filter("created_old".into()));
        assert_eq!(model.hidden_inactive_count(), 1);
    }

    #[test]
    fn hidden_inactive_count_matches_grouped_rows_without_clock_drift() {
        let start = 10 * INACTIVE_AFTER_SECS;
        let mut model = Model::load(
            vec![],
            vec![Session {
                last_activity: Some(start - INACTIVE_AFTER_SECS + 10),
                ..session("borderline")
            }],
            BTreeSet::new(),
        );
        model.set_now_secs(Some(start));
        assert_eq!(visible_ids(&model), vec!["borderline"]);
        assert_eq!(model.hidden_inactive_count(), 0);

        // Simulate wall clock advancing past the 24h threshold without a dispatch/re-group.
        model.now_secs = Some(start + 20);
        assert_eq!(visible_ids(&model), vec!["borderline"]);
        assert_eq!(model.hidden_inactive_count(), 0);

        model.group();
        assert!(visible_ids(&model).is_empty());
        assert_eq!(model.hidden_inactive_count(), 1);
    }

    #[test]
    fn room_filter_visibility_and_member_exclusion_from_hidden_inactive_count() {
        let now = 10 * INACTIVE_AFTER_SECS;
        let old = now - INACTIVE_AFTER_SECS - 1;
        let ts: derby_wire::derby::Timestamp =
            chrono::DateTime::parse_from_rfc3339("2026-12-20T00:00:00Z")
                .unwrap()
                .with_timezone(&chrono::Utc)
                .into();
        let make_room = |id: &str, name: &str, pending_permissions: u64, turn_active: bool| {
            derby_wire::derby::RoomSummary {
                created_at: ts.clone(),
                head_count: 0,
                heads: vec![],
                name: name.into(),
                pending_permissions,
                project_id: None,
                room_id: derby_wire::derby::RoomId::try_from(id).unwrap(),
                turn_active,
                updated_at: ts.clone(),
                working_dir: "-".into(),
            }
        };
        let mut model = Model::load(
            vec![],
            vec![
                Session {
                    room_id: Some("rm-01ARZ3NDEKTSV4RRFFQ69G5FA1".into()),
                    last_activity: Some(old),
                    ..session("member_idle")
                },
                Session {
                    room_id: Some("rm-01ARZ3NDEKTSV4RRFFQ69G5FA2".into()),
                    last_activity: Some(old),
                    ..session("member_running")
                },
                Session {
                    last_activity: Some(old),
                    ..session("standalone_old")
                },
                Session {
                    last_activity: Some(now - 60),
                    ..session("standalone_recent")
                },
            ],
            BTreeSet::new(),
        );
        model.room_catalog = derby_state::RoomCatalogState::Ready(vec![
            make_room("rm-01ARZ3NDEKTSV4RRFFQ69G5FA0", "Waiting room", 1, false),
            make_room("rm-01ARZ3NDEKTSV4RRFFQ69G5FA1", "Idle room", 0, false),
            make_room("rm-01ARZ3NDEKTSV4RRFFQ69G5FA2", "Running room", 0, true),
        ]);
        model.set_now_secs(Some(now));

        let visible_rooms = |m: &Model| -> Vec<String> {
            m.rows
                .iter()
                .filter_map(|row| match row {
                    Row::Room(id) => Some(id.clone()),
                    _ => None,
                })
                .collect()
        };

        assert_eq!(visible_rooms(&model).len(), 3);
        assert_eq!(visible_ids(&model), vec!["standalone_recent"]);
        assert_eq!(model.hidden_inactive_count(), 1);

        model.dispatch(SetSessionFilter(SessionFilter::Waiting));
        assert_eq!(visible_rooms(&model), vec!["rm-01ARZ3NDEKTSV4RRFFQ69G5FA0"]);
        assert_eq!(model.hidden_inactive_count(), 0);

        model.dispatch(SetSessionFilter(SessionFilter::Running));
        assert_eq!(visible_rooms(&model), vec!["rm-01ARZ3NDEKTSV4RRFFQ69G5FA2"]);
        assert_eq!(model.hidden_inactive_count(), 0);

        model.dispatch(SetSessionFilter(SessionFilter::Active));
        assert_eq!(visible_rooms(&model).len(), 3);
        assert_eq!(model.hidden_inactive_count(), 1);
    }

    #[test]
    fn answering_permission_updates_waiting_filter_and_sort_order() {
        let mut model = Model::load(
            vec![],
            vec![
                Session {
                    last_activity: Some(10),
                    ..session("waiting")
                },
                Session {
                    running: true,
                    last_activity: Some(200),
                    ..session("running")
                },
            ],
            BTreeSet::new(),
        );
        open_ask(&mut model, "waiting");
        model.set_now_secs(Some(1000));
        model.dispatch(Select("waiting".into()));
        model.dispatch(SetSessionFilter(SessionFilter::Waiting));
        assert_eq!(visible_ids(&model), vec!["waiting"]);

        model.dispatch(Answer(crate::transcript::Answer {
            session_id: "waiting".into(),
            ask_id: "ask-waiting".into(),
            decision: crate::transcript::Decision::Allow,
        }));
        assert!(visible_ids(&model).is_empty());

        model.dispatch(SetSessionFilter(SessionFilter::Active));
        assert_eq!(visible_ids(&model), vec!["running", "waiting"]);
    }

    #[test]
    fn waiting_and_running_filters_select_their_sessions() {
        let mut model = Model::load(
            vec![],
            vec![
                session("idle"),
                Session {
                    active_feeds: 1,
                    ..session("feeds")
                },
                Session {
                    active_jobs: 1,
                    ..session("jobs")
                },
                Session {
                    running: true,
                    ..session("running")
                },
                session("waiting"),
            ],
            BTreeSet::new(),
        );
        open_ask(&mut model, "waiting");
        model.set_now_secs(Some(1000));

        model.dispatch(SetSessionFilter(SessionFilter::Waiting));
        assert_eq!(visible_ids(&model), vec!["waiting"]);

        model.dispatch(SetSessionFilter(SessionFilter::Running));
        assert_eq!(visible_ids(&model), vec!["feeds", "jobs", "running"]);

        model.dispatch(SetSessionFilter(SessionFilter::All));
        assert_eq!(
            visible_ids(&model),
            vec!["waiting", "feeds", "jobs", "running", "idle"]
        );
    }

    fn text_filter_session(
        id: &str,
        title: &str,
        project_id: Option<&str>,
        harness: Option<HarnessName>,
    ) -> Session {
        Session {
            title: title.into(),
            project_id: project_id.map(String::from),
            harness,
            ..session(id)
        }
    }

    #[test]
    fn text_filter_matches_title_project_harness_and_working_dir() {
        let project = Project {
            id: "atlas".into(),
            name: "Atlas Workspace".into(),
            path: "~/Code/atlas".into(),
            work: Default::default(),
        };
        let mut model = Model::load(
            vec![project],
            vec![
                text_filter_session("title", "Fix cache invalidation", None, None),
                text_filter_session("project", "Misc", Some("atlas"), None),
                text_filter_session("claude", "Other", None, Some(HarnessName::Claude)),
                text_filter_session("codex", "Other", None, Some(HarnessName::Codex)),
                Session {
                    title: "Dir".into(),
                    working_dir: "/srv/unique-dir-name".into(),
                    ..session("dir")
                },
            ],
            BTreeSet::new(),
        );
        model.set_now_secs(Some(1000));
        for (query, expected) in [
            ("CACHE", vec!["title"]),
            ("workspace", vec!["project"]),
            ("claude", vec!["claude"]),
            ("codex", vec!["codex"]),
            ("unique-dir", vec!["dir"]),
        ] {
            model.dispatch(Filter(query.into()));
            assert_eq!(visible_ids(&model), expected, "query {query}");
        }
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
