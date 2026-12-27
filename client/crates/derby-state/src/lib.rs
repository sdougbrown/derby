//! Sans-IO session projection. Feed frames in receive order, and register each
//! request with the same connection's `PendingCalls` before writing it. Use
//! `Store::sent_command` for returned commands and `Store::sent` for caller
//! requests. Dispatch returned commands before delivering the next input.
//! On transport loss, retire that table after draining input.

pub mod actions;
mod go_quote;
mod live;
pub mod new_session_form;
mod room;
pub mod settings;
pub mod submission;
mod tail;
mod transcript;

use settings::{OwnedView, Settings, ViewOperation};

use derby_wire::{
    AvenorCapability, CallResult, Event, HarnessCapability, Incoming, Method, NodeCapability,
    Notification, Reply, ReplyError, RequestId, RoomCapability, ServerRequest,
    derby::{
        AvenorRunsResultSupervisor, HarnessModelsResult, HarnessUsageResult, NodeInfo,
        SessionCapsResult,
    },
    poo,
};
use live::Refresh;
pub use live::{AvenorStatus, Live, Runs};
pub use room::{RoomCatalogState, RoomHeadStream, RoomSendOutcome, WatchedRoom};
use serde_json::{Value, json};
use std::collections::{BTreeMap, HashMap};
pub use transcript::{AttachmentMetadata, Entry, MetadataStatus};
use transcript::{InputKey, Transcript};

/// A store-issued token. Request IDs from distinct connections can coincide.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Connection(u64);

/// A durable load whose outcome was not confirmed on its original connection.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct UncertainLoad {
    pub connection: Connection,
    pub request: RequestId,
}

#[derive(Debug)]
pub enum Command {
    Request { method: Method, params: Value },
    Answer(Value),
    Submission(submission::SubmissionRequest),
    SubmissionEffect(submission::Effect),
}

impl Command {
    pub fn request_parts(&self) -> Option<(Method, &Value)> {
        match self {
            Self::Request { method, params } => Some((*method, params)),
            Self::Submission(request) => Some((request.method, &request.params)),
            _ => None,
        }
    }

    pub fn into_request(self) -> Option<(Method, Value)> {
        match self {
            Self::Request { method, params } => Some((method, params)),
            Self::Submission(request) => Some((request.method, request.params)),
            _ => None,
        }
    }
}

type Commands = Vec<Command>;

#[derive(Debug, PartialEq, Eq)]
pub enum Fault {
    Refused {
        method: Method,
        code: Option<String>,
    },
    InvalidReply(Method),
    ResumeUnsupported,
    ReplayGap,
    RecoveryBlocked {
        session_id: String,
        reason: &'static str,
    },
}

/// The node-info section state for one host connection.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum NodeInfoState {
    Loading,
    Ready(Box<NodeInfo>),
    Failed(String),
}

/// The harness model catalog state for one host connection.
#[derive(Clone, Debug, PartialEq)]
pub enum HarnessModelsState {
    Idle,
    Loading,
    Ready(Box<HarnessModelsResult>),
    Failed(String),
}

/// The harness quota usage state for one host connection.
#[derive(Clone, Debug, PartialEq)]
pub enum HarnessUsageState {
    Idle,
    Loading,
    Ready(Box<HarnessUsageResult>),
    Failed(String),
}

#[derive(Debug, Default)]
enum Phase {
    #[default]
    Idle,
    Restarting,
    Subscribed,
    Closed,
    Locked,
    Recovering(Recovery),
    Blocked,
}

#[derive(Debug, Default)]
struct Pages {
    before: Option<i64>,
    pages: Vec<Vec<poo::HistoryItem>>,
}

#[derive(Debug)]
enum Recovery {
    ReplayGap,
    Omitted,
    Reset(Box<Reset>),
}

#[derive(Debug)]
struct Reset {
    boundary: poo::AttachRecovery,
    transcript: Transcript,
    snapshot: Option<poo::LiveState>,
}

impl Recovery {
    fn pages(&mut self) -> Pages {
        match self {
            Self::Reset(reset) => {
                reset.transcript = Transcript::default();
                reset.snapshot = None;
                Pages {
                    before: Some(reset.boundary.history_before_seq),
                    pages: vec![],
                }
            }
            _ => Pages::default(),
        }
    }
}

#[derive(Debug, Default)]
enum CapsState {
    #[default]
    NotRequested,
    Pending,
    Ready(SessionCapsResult),
    Failed,
}

#[derive(Debug, Default)]
pub struct Session {
    id: String,
    opening: Option<i64>,
    // The reply that confirmed or retired the attachment on this connection.
    confirmed_by: Option<RequestId>,
    opened_by: Option<RequestId>,
    uncertain_load: Option<UncertainLoad>,
    settings: Settings,
    submission: submission::Submission,
    seq: i64,
    phase: Phase,
    reconnect: bool,
    durable: bool,
    skip_thinking: bool,
    pages: Option<Pages>,
    tail: tail::Tail,
    transcript: Transcript,
    asks: BTreeMap<String, ServerRequest>,
    live: Live,
    fault: Option<Fault>,
    skills: Vec<poo::SkillInfo>,
    caps: CapsState,
}

impl Session {
    pub fn opening(&self) -> Option<i64> {
        self.opening
    }
    pub fn seq(&self) -> i64 {
        self.seq
    }
    pub fn subscribed(&self) -> bool {
        matches!(self.phase, Phase::Subscribed)
    }
    /// Another poo process holds the durable session. Only `Store::load` retries.
    pub fn locked(&self) -> bool {
        matches!(self.phase, Phase::Locked)
    }
    /// The session was closed and holds no live attachment.
    pub fn closed(&self) -> bool {
        matches!(self.phase, Phase::Closed)
    }
    pub fn rows(&self) -> &[Vec<Entry>] {
        self.transcript.rows()
    }
    pub fn attachment_metadata(&self, seq: i64, input_id: &str) -> Option<&AttachmentMetadata> {
        self.transcript.metadata(&InputKey {
            seq,
            input_id: input_id.into(),
        })
    }
    pub fn asks(&self) -> &BTreeMap<String, ServerRequest> {
        &self.asks
    }
    pub fn live(&self) -> &Live {
        &self.live
    }
    pub fn settings(&self) -> &Settings {
        &self.settings
    }
    /// The skills a session created or loaded on this connection offers.
    pub fn skills(&self) -> &[poo::SkillInfo] {
        &self.skills
    }
    /// The session's host-advertised capabilities, or safe defaults when the
    /// host has not answered (or does not support `derby/session.caps`).
    pub fn caps(&self) -> SessionCapsResult {
        match &self.caps {
            CapsState::Ready(caps) => *caps,
            _ if self.id.starts_with("av-") => restrictive_caps(),
            _ => native_caps(),
        }
    }
    /// Phase of the run carried by the last confirmed live snapshot, if any.
    pub fn run_phase(&self) -> Option<&str> {
        let state = self.live.confirmed_snapshot()?;
        live::run(state).map(|run| run.phase.as_str())
    }
    /// Whether a confirmed live snapshot says a run is active.
    pub fn active_run(&self) -> Option<bool> {
        self.run_phase().map(|phase| phase == "active")
    }
    /// Provider limit wait carried by the last confirmed live snapshot, if any.
    pub fn limit_wait(&self) -> Option<&poo::LiveLimitWait> {
        live::limit_wait(self.live.confirmed_snapshot()?)
    }
    /// Admission carried by the last confirmed live snapshot, if any.
    pub fn live_admission(&self) -> Option<&str> {
        Some(match self.live.confirmed_snapshot()? {
            poo::LiveState::Full(state) => state.admission.as_str(),
            poo::LiveState::Summary(state) => state.admission.as_str(),
            poo::LiveState::Minimal(state) => state.admission.as_str(),
        })
    }
    pub fn submission(&self) -> &submission::Submission {
        &self.submission
    }
    pub fn fault(&self) -> Option<&Fault> {
        self.fault.as_ref()
    }

    pub fn uncertain_load(&self) -> Option<UncertainLoad> {
        self.uncertain_load
    }

    fn retire(&mut self, phase: Phase) {
        self.tail = Default::default();
        self.submission.retire();
        self.phase = phase;
        self.asks.clear();
        self.live.fresh = false;
        self.live.refresh = Refresh::Ready;
    }

    fn confirm(&mut self, call: RequestId, opening: Option<i64>, boundary: Option<i64>, new: bool) {
        self.tail = Default::default();
        self.tail.wake();
        self.confirmed_by = Some(call);
        if new || self.opened_by.is_none() {
            self.opened_by = Some(call);
        }
        if new {
            self.seq = 0;
            self.asks.clear();
            self.live = Live::default();
            self.settings.retire();
            self.pages = boundary.filter(|&n| n > 0).map(|before| Pages {
                before: Some(before),
                pages: vec![],
            });
            if self.pages.is_some() || self.opening.is_some() && opening != self.opening {
                self.transcript = Transcript::default();
            }
        }
        self.opening = opening;
        self.reconnect = true;
        self.fault = None;
    }

    fn attach(&mut self, id: &str, live: bool) -> Option<Command> {
        let closed = matches!(self.phase, Phase::Closed);
        if !closed && (self.reconnect || self.seq > 0) && (!live || self.opening.is_none()) {
            self.fault = Some(Fault::ResumeUnsupported);
            return None;
        }
        let after = self.opening.filter(|_| !closed).map(|_| self.seq);
        Some(request(
            Method::SessionAttach,
            poo::AttachParams {
                session_id: id.into(),
                after_seq: after,
            },
        ))
    }

    fn close(&mut self, call: RequestId) {
        self.confirmed_by = Some(call);
        self.retire(Phase::Closed);
        self.live = Live::default();
        self.reconnect = false;
        self.pages = None;
        self.fault = None;
    }

    fn history(&self, id: &str) -> Option<Command> {
        Some(request(
            Method::SessionHistory,
            poo::HistoryParams {
                session_id: id.into(),
                before_seq: self.pages.as_ref()?.before,
                limit: None,
                include_thinking: (!self.skip_thinking).then_some(true),
            },
        ))
    }

    fn pull(&self, id: &str) -> Command {
        request(
            Method::SessionLiveState,
            poo::LiveStateParams {
                session_id: id.into(),
            },
        )
    }

    fn recover(&mut self, id: &str, mut cause: Recovery) -> Commands {
        if matches!(cause, Recovery::ReplayGap) {
            self.fault = Some(Fault::ReplayGap);
        }
        self.pages = Some(cause.pages());
        self.retire(Phase::Recovering(cause));
        self.history(id).into_iter().collect()
    }

    fn attach_reset(
        &mut self,
        id: &str,
        call: RequestId,
        method: Method,
        boundary: Option<poo::AttachRecovery>,
    ) -> Commands {
        let Some(boundary) = boundary else {
            self.confirmed_by = Some(call);
            return self.recover(id, Recovery::Omitted);
        };
        if boundary.opening <= 0
            || boundary.history_before_seq <= 0
            || boundary.retained_after_seq < 0
            || boundary.after_seq < boundary.retained_after_seq
        {
            self.fail_recovery(Fault::InvalidReply(method));
            return vec![];
        }
        let opening = Some(boundary.opening);
        self.confirm(call, opening, None, self.opening != opening);
        self.recover(
            id,
            Recovery::Reset(Box::new(Reset {
                boundary,
                transcript: Transcript::default(),
                snapshot: None,
            })),
        )
    }

    fn fail_recovery(&mut self, fault: Fault) {
        self.pages = None;
        self.retire(Phase::Blocked);
        self.fault = Some(fault);
    }

    fn block(&mut self, id: &str) {
        let fault = if matches!(self.phase, Phase::Recovering(Recovery::Omitted)) {
            Fault::RecoveryBlocked {
                session_id: id.into(),
                reason: "recovery_omitted",
            }
        } else {
            Fault::ReplayGap
        };
        self.fail_recovery(fault);
    }

    fn apply(&mut self, event: Box<Event>, seq: i64, commands: &mut Commands) -> bool {
        if seq <= self.seq {
            return true;
        }
        if self.seq.checked_add(1) != Some(seq) {
            return false;
        }
        if let Event::PermissionAnswered(e) = event.as_ref() {
            self.asks.remove(&e.ask_id);
        }
        commands.extend(self.submission.observe(&event));
        if tail::input_run(&event).is_some() {
            self.tail.wake();
        }
        self.transcript.push(Entry::Event(event));
        self.seq = seq;
        true
    }
}

fn reconcile_attach(id: &str) -> Command {
    // A successful attach adopts the opening; not_found confirms absence.
    request(
        Method::SessionAttach,
        poo::AttachParams {
            session_id: id.into(),
            after_seq: None,
        },
    )
}

fn load_session(id: &str) -> Command {
    request(
        Method::SessionLoad,
        poo::LoadParams {
            session_id: id.into(),
            session_dir: None,
        },
    )
}

fn request(method: Method, params: impl serde::Serialize) -> Command {
    Command::Request {
        method,
        params: json!(params),
    }
}

fn node_info_request(refresh: bool) -> Command {
    if refresh {
        request(Method::NodeInfo, json!({"refresh": true}))
    } else {
        request(Method::NodeInfo, json!({}))
    }
}

fn harness_models_request(harness: &str, refresh: bool) -> Command {
    if refresh {
        request(
            Method::HarnessModels,
            json!({"harness": harness, "refresh": true}),
        )
    } else {
        request(Method::HarnessModels, json!({"harness": harness}))
    }
}

fn harness_usage_request(refresh: bool) -> Command {
    if refresh {
        request(
            Method::HarnessUsage,
            json!({"harness": "agy", "refresh": true}),
        )
    } else {
        request(Method::HarnessUsage, json!({"harness": "agy"}))
    }
}

/// Native poo sessions keep every control enabled.
pub fn native_caps() -> SessionCapsResult {
    SessionCapsResult {
        attachments: true,
        configure_model: true,
        fork: true,
        interrupt: true,
        steer: true,
        subthreads: true,
    }
}

/// Avenor sessions may interrupt until their capabilities arrive.
fn restrictive_caps() -> SessionCapsResult {
    SessionCapsResult {
        attachments: false,
        configure_model: false,
        fork: false,
        interrupt: true,
        steer: false,
        subthreads: false,
    }
}

#[derive(Debug, Default)]
pub struct Store {
    generation: u64,
    connection: Option<Connection>,
    capabilities: Option<poo::Capabilities>,
    /// The extension's `derby.avenor` capability, when this connection advertised one.
    avenor: Option<AvenorCapability>,
    read_state: bool,
    read_revision: u64,
    /// The extension's `derby.node` capability, when this connection advertised one.
    node: Option<NodeCapability>,
    /// The extension's `derby.harness` capability, when this connection advertised one.
    harness: Option<HarnessCapability>,
    /// The extension's `derby.room` capability, when this connection advertised one.
    room: Option<RoomCapability>,
    /// The node snapshot state for this host connection.
    node_info: Option<NodeInfoState>,
    /// The harness model catalog states for this host connection, keyed by harness name.
    harness_models: BTreeMap<String, HarnessModelsState>,
    /// The harness quota usage state for this host connection.
    harness_usage: Option<HarnessUsageState>,
    /// The room catalog and watched room state for this host connection.
    rooms: room::Rooms,
    /// The session whose run tree the view last asked about.
    runs_focus: Option<String>,
    operations: HashMap<RequestId, Operation>,
    pending_create_events: HashMap<String, Vec<Event>>,
    sessions: BTreeMap<String, Session>,
    selected: Option<String>,
    view: Option<OwnedView>,
    view_fault: Option<Fault>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
struct Confirmation {
    opening: Option<i64>,
    by: Option<RequestId>,
    opened_by: Option<RequestId>,
}

impl Session {
    fn confirmation(&self) -> Confirmation {
        Confirmation {
            opening: self.opening,
            by: self.confirmed_by,
            opened_by: self.opened_by,
        }
    }

    fn recovering(&self) -> bool {
        matches!(self.phase, Phase::Recovering(_))
    }
}

#[derive(Debug)]
struct Operation {
    method: Method,
    target: Option<Target>,
    kind: OperationKind,
}

#[derive(Debug)]
struct Target {
    session: String,
    confirmed: Confirmation,
    // A close or detach sent during an attach/load can retire its result.
    establishing: Option<RequestId>,
}

#[derive(Debug)]
enum OperationKind {
    Other,
    Attach {
        after: Option<i64>,
        replay: Vec<Event>,
        reconcile: Option<UncertainLoad>,
        recovery: bool,
    },
    Load {
        replay: Vec<Event>,
    },
    Detach {
        restart: bool,
    },
    History {
        before: Option<i64>,
        recovery: bool,
    },
    HistoryTail,
    Pull {
        rev: Option<i64>,
        recovery: bool,
    },
    Attachments {
        key: InputKey,
        offset: i64,
    },
    SendInput {
        submission_id: String,
    },
    Submission {
        submission_id: String,
    },
    List(HashMap<String, (Confirmation, Option<UncertainLoad>)>),
    View(ViewOperation),
    Runs,
    NodeInfo,
    HarnessModels(String),
    HarnessUsage,
    Caps,
    Room(room::RoomOperation),
}

impl Operation {
    fn replay(&mut self) -> Option<&mut Vec<Event>> {
        match &mut self.kind {
            OperationKind::Attach { replay, .. } | OperationKind::Load { replay } => Some(replay),
            _ => None,
        }
    }

    fn targets(&self, id: &str) -> bool {
        self.target
            .as_ref()
            .is_some_and(|target| target.session == id)
    }

    fn looks_up(&self, session: &str, confirmed: Confirmation, id: &str) -> bool {
        matches!(&self.kind, OperationKind::Submission { submission_id } if submission_id == id)
            && self
                .target
                .as_ref()
                .is_some_and(|t| t.session == session && t.confirmed == confirmed)
    }

    fn establishes(&self, id: &str) -> bool {
        self.targets(id)
            && matches!(
                self.kind,
                OperationKind::Attach { .. } | OperationKind::Load { .. }
            )
    }
}

fn pull_pending(
    operations: &HashMap<RequestId, Operation>,
    id: &str,
    opening: Option<i64>,
) -> bool {
    operations.values().any(|op| {
        matches!(op.kind, OperationKind::Pull { .. })
            && op
                .target
                .as_ref()
                .is_some_and(|t| t.session == id && t.confirmed.opening == opening)
    })
}

fn runs_pending(operations: &HashMap<RequestId, Operation>, id: &str) -> bool {
    operations
        .values()
        .any(|op| matches!(op.kind, OperationKind::Runs) && op.targets(id))
}

fn runs_request(id: &str, watch: bool) -> Command {
    request(
        Method::AvenorRuns,
        json!({"session_id": id, "watch": watch}),
    )
}

fn room_id_param(params: &Value) -> String {
    params["room_id"].as_str().unwrap_or_default().to_owned()
}

impl Store {
    pub fn capabilities(&self) -> Option<&poo::Capabilities> {
        self.capabilities.as_ref()
    }

    /// A change invalidates the bindings snapshot, including in-flight pages.
    pub fn read_revision(&self) -> Option<u64> {
        self.read_state.then_some(self.read_revision)
    }

    /// The extension's `derby.avenor` capability for this connection, when the
    /// server advertised one.
    pub fn avenor(&self) -> Option<AvenorCapability> {
        self.avenor
    }

    /// The extension's `derby.node` capability for this connection, when the
    /// server advertised one.
    pub fn node_capability(&self) -> Option<NodeCapability> {
        self.node
    }

    /// The extension's `derby.harness` capability for this connection, when the
    /// server advertised one.
    pub fn harness(&self) -> Option<HarnessCapability> {
        self.harness.clone()
    }

    /// The node-info state for this host, if the host advertised `derby.node`.
    pub fn node_info_state(&self) -> Option<&NodeInfoState> {
        self.node_info.as_ref()
    }

    /// The most recent node snapshot for this host, once it has loaded.
    pub fn node_info(&self) -> Option<&NodeInfo> {
        match self.node_info.as_ref()? {
            NodeInfoState::Ready(info) => Some(info.as_ref()),
            _ => None,
        }
    }

    /// The harness model catalog state for every advertised harness.
    pub fn harness_models_map(&self) -> &BTreeMap<String, HarnessModelsState> {
        &self.harness_models
    }

    /// The harness model catalog state for one harness, if the host advertised
    /// `derby.harness.models` for it.
    pub fn harness_models_state(&self, harness: &str) -> Option<&HarnessModelsState> {
        self.harness_models.get(harness)
    }

    /// The most recent harness model catalog for one harness, once it has loaded.
    pub fn harness_models(&self, harness: &str) -> Option<&HarnessModelsResult> {
        match self.harness_models.get(harness)? {
            HarnessModelsState::Ready(models) => Some(models.as_ref()),
            _ => None,
        }
    }

    /// The harness quota usage state, if the host advertised `derby.harness.usage`.
    pub fn harness_usage_state(&self) -> Option<&HarnessUsageState> {
        self.harness_usage.as_ref()
    }

    /// The most recent harness quota usage, once it has loaded.
    pub fn harness_usage(&self) -> Option<&HarnessUsageResult> {
        match self.harness_usage.as_ref()? {
            HarnessUsageState::Ready(usage) => Some(usage.as_ref()),
            _ => None,
        }
    }

    /// Request one harness's model catalog, reusing a ready or in-flight read
    /// unless `refresh` is true.
    pub fn request_harness_models(&mut self, harness: &str, refresh: bool) -> Option<Command> {
        let state = self.harness_models.get(harness)?;
        if !refresh
            && matches!(
                state,
                HarnessModelsState::Loading | HarnessModelsState::Ready(_)
            )
        {
            return None;
        }
        self.harness_models
            .insert(harness.to_owned(), HarnessModelsState::Loading);
        Some(harness_models_request(harness, refresh))
    }

    /// Request the harness quota usage, reusing a ready or in-flight read
    /// unless `refresh` is true.
    pub fn request_harness_usage(&mut self, refresh: bool) -> Option<Command> {
        let state = self.harness_usage.as_ref()?;
        if !refresh
            && matches!(
                state,
                HarnessUsageState::Loading | HarnessUsageState::Ready(_)
            )
        {
            return None;
        }
        self.harness_usage = Some(HarnessUsageState::Loading);
        Some(harness_usage_request(refresh))
    }

    fn sync_harness_catalog(&mut self) {
        let Some(capability) = self.harness.clone() else {
            self.harness_models.clear();
            self.harness_usage = None;
            return;
        };
        if capability.models {
            self.harness_models
                .retain(|harness, _| capability.harnesses.contains(harness));
            for harness in &capability.harnesses {
                self.harness_models
                    .entry(harness.clone())
                    .or_insert(HarnessModelsState::Idle);
            }
        } else {
            self.harness_models.clear();
        }
        let usage = capability.usage && capability.harnesses.iter().any(|harness| harness == "agy");
        if !usage {
            self.harness_usage = None;
        } else if self.harness_usage.is_none() {
            self.harness_usage = Some(HarnessUsageState::Idle);
        }
    }

    pub fn session(&self, id: &str) -> Option<&Session> {
        self.sessions.get(id)
    }

    pub fn session_caps(&self, id: &str) -> Option<SessionCapsResult> {
        self.sessions.get(id).map(Session::caps)
    }

    /// Sessions whose confirmed live snapshot reports an active run.
    pub fn active_run_ids(&self) -> Vec<String> {
        self.sessions
            .iter()
            .filter(|(_, session)| session.active_run() == Some(true))
            .map(|(id, _)| id.clone())
            .collect()
    }

    /// Sessions with a confirmed live snapshot and no active run.
    pub fn settled_run_ids(&self) -> Vec<String> {
        self.sessions
            .iter()
            .filter(|(_, session)| {
                session.active_run() != Some(true) && session.live.confirmed_snapshot().is_some()
            })
            .map(|(id, _)| id.clone())
            .collect()
    }

    pub fn connected(&mut self) -> Connection {
        if let Some(old) = self.connection {
            self.disconnected(old);
        }
        self.generation = self
            .generation
            .checked_add(1)
            .expect("connection tokens exhausted");
        let connection = Connection(self.generation);
        self.connection = Some(connection);
        connection
    }

    pub fn disconnected(&mut self, connection: Connection) {
        if self.connection != Some(connection) {
            return;
        }
        let shared = self.capabilities.take().and_then(|c| c.attach) == Some(true);
        self.connection = None;
        self.view = None;
        self.view_fault = None;
        self.pending_create_events.clear();
        for state in self.harness_models.values_mut() {
            *state = HarnessModelsState::Idle;
        }
        self.harness_usage = self.harness_usage.as_ref().map(|_| HarnessUsageState::Idle);
        for (request, op) in self.operations.drain() {
            if let OperationKind::Room(room::RoomOperation::Send { ref room_id }) = op.kind {
                self.rooms.fail_send(
                    room_id,
                    "Connection lost before the message was confirmed.".into(),
                );
            }
            let Some(s) = op
                .target
                .and_then(|target| self.sessions.get_mut(&target.session))
            else {
                continue;
            };
            match op.kind {
                OperationKind::Load { .. } => {
                    s.uncertain_load = Some(UncertainLoad {
                        connection,
                        request,
                    })
                }
                OperationKind::View(ViewOperation::Submit(_)) => {
                    s.settings.lose_submit(connection, request)
                }
                _ => {}
            }
        }
        for session in self.sessions.values_mut() {
            session.caps = match session.caps {
                CapsState::Ready(caps) => CapsState::Ready(caps),
                CapsState::NotRequested | CapsState::Pending | CapsState::Failed => {
                    CapsState::NotRequested
                }
            };
            session.settings.retire();
            let phase = match session.phase {
                Phase::Subscribed | Phase::Recovering(_) | Phase::Blocked if !shared => {
                    Phase::Closed
                }
                Phase::Recovering(_) | Phase::Blocked | Phase::Closed | Phase::Locked => {
                    std::mem::take(&mut session.phase)
                }
                _ => Phase::Idle,
            };
            session.confirmed_by = None;
            session.opened_by = None;
            session.live.runs.reconnect();
            session.retire(phase);
        }
    }

    pub fn initialized(
        &mut self,
        connection: Connection,
        capabilities: poo::Capabilities,
    ) -> Commands {
        if self.connection != Some(connection) || self.capabilities.is_some() {
            return vec![];
        }
        let attach = capabilities.attach == Some(true);
        let live = capabilities.live_state == Some(true);
        self.capabilities = Some(capabilities);
        let mut commands = Vec::new();
        let mut list = false;
        let submissions = self.submissions_enabled();
        for (id, s) in &mut self.sessions {
            let resolving = submissions && s.submission.needs_attachment();
            if s.uncertain_load.is_some() {
                if attach && !resolving {
                    commands.push(reconcile_attach(id));
                } else if !attach {
                    list = true;
                }
                continue;
            }
            commands.extend(match s.phase {
                Phase::Recovering(ref mut cause) => {
                    s.pages = Some(cause.pages());
                    s.history(id)
                }
                Phase::Idle if attach && s.reconnect && !resolving => s.attach(id, live),
                _ => None,
            });
        }
        if list {
            commands.push(request(
                Method::SessionList,
                poo::ListParams {
                    before: None,
                    limit: None,
                    live_only: None,
                },
            ));
        }
        commands.extend(self.resolve_submissions(None, None));
        if self.node.is_some_and(|capability| capability.version == 1) {
            self.node_info = Some(NodeInfoState::Loading);
            commands.push(node_info_request(false));
        }
        if self.supports_rooms() && self.rooms.watched.is_some() {
            let (room_id, after_seq) = {
                let watched = self.rooms.watched.as_mut().unwrap();
                watched.streams.clear();
                (watched.detail.room_id.to_string(), watched.next_seq)
            };
            commands.push(self.request_room_list());
            commands.push(self.request_room_get(&room_id, Some(after_seq), true));
        }
        commands.extend(self.drive_view());
        commands
    }

    /// Associate a caller-registered request ID and its target. This also
    /// observes create, close, list and fork requests initiated by the caller.
    /// Use `attach` and `load` to initiate those operations, not this hook.
    pub fn sent(&mut self, connection: Connection, id: RequestId, method: Method, params: &Value) {
        self.register(connection, id, method, params, false, None);
    }

    /// Bind a returned request to its own ID. A refused registration must not go on the wire.
    pub fn sent_command(
        &mut self,
        connection: Connection,
        id: RequestId,
        command: &Command,
    ) -> bool {
        if self.is_pending(connection, id) {
            return false;
        }
        let Some((method, params)) = command.request_parts() else {
            return false;
        };
        let submission = match command {
            Command::Submission(request) if request.connection == connection => Some(request),
            Command::Submission(_) => return false,
            _ => None,
        };
        self.register(connection, id, method, params, true, submission);
        self.is_pending(connection, id)
    }

    fn register(
        &mut self,
        connection: Connection,
        id: RequestId,
        method: Method,
        params: &Value,
        emitted: bool,
        submission: Option<&submission::SubmissionRequest>,
    ) {
        if self.connection != Some(connection) || self.operations.contains_key(&id) {
            return;
        }
        let session = params["session_id"].as_str();
        let target = session.and_then(|id| {
            self.sessions.get(id).map(|s| Target {
                session: id.into(),
                confirmed: s.confirmation(),
                establishing: if matches!(method, Method::SessionClose | Method::SessionDetach) {
                    self.establishing(id)
                } else {
                    None
                },
            })
        });
        let s = session.and_then(|id| self.sessions.get(id));
        let recovery = s.is_some_and(Session::recovering);
        if s.is_some_and(Session::locked)
            && (method == Method::SessionAttach
                || method == Method::SessionLoad && submission.is_some())
        {
            return;
        }
        if emitted
            && matches!(method, Method::SessionAttach | Method::SessionLoad)
            && session.is_some_and(|id| self.establishing(id).is_some())
        {
            return;
        }
        let kind = match method {
            Method::Initialize
            | Method::SessionCreate
            | Method::SessionFork
            | Method::HarnessCreate
            | Method::SessionClose => OperationKind::Other,
            Method::SessionCaps => OperationKind::Caps,
            Method::SessionList => OperationKind::List(
                self.sessions
                    .iter()
                    .map(|(id, s)| (id.clone(), (s.confirmation(), s.uncertain_load)))
                    .collect(),
            ),
            Method::SessionAttach => OperationKind::Attach {
                after: params["after_seq"].as_i64(),
                replay: Vec::new(),
                reconcile: s.and_then(|s| s.uncertain_load).filter(|_| emitted),
                recovery: emitted && recovery,
            },
            Method::SessionLoad => OperationKind::Load { replay: Vec::new() },
            Method::SessionDetach => OperationKind::Detach {
                restart: emitted && s.is_some_and(|s| matches!(s.phase, Phase::Restarting)),
            },
            Method::SessionHistory if emitted && params["limit"].is_number() => {
                let Some(s) = session
                    .filter(|id| Some(*id) == self.selected_session())
                    .and_then(|id| self.sessions.get_mut(id))
                else {
                    return;
                };
                if !s.subscribed() || s.pages.is_some() || s.tail.pending.is_some() {
                    return;
                }
                s.tail.pending = Some(id);
                OperationKind::HistoryTail
            }
            Method::SessionHistory if emitted => OperationKind::History {
                before: params["before_seq"].as_i64(),
                recovery,
            },
            Method::SessionLiveState if emitted => OperationKind::Pull {
                rev: s.and_then(|s| s.live.hinted_rev.max(s.live.applied_rev())),
                recovery,
            },
            Method::SessionEventAttachments if emitted => {
                let (Some(seq), Some(input_id), Some(offset)) = (
                    params["seq"].as_i64(),
                    params["input_id"].as_str(),
                    params["offset"].as_i64(),
                ) else {
                    return;
                };
                OperationKind::Attachments {
                    key: InputKey {
                        seq,
                        input_id: input_id.into(),
                    },
                    offset,
                }
            }
            Method::SessionHistory | Method::SessionLiveState => OperationKind::Other,
            Method::AvenorRuns => {
                let Some(s) = session.and_then(|id| self.sessions.get_mut(id)) else {
                    return;
                };
                if params["watch"] == true {
                    s.live.runs.watching = true;
                }
                s.live.runs.dirty = false;
                OperationKind::Runs
            }
            // The run inspector owns these tickets; the store only routes them.
            Method::AvenorRunEvents | Method::AvenorRunResult => OperationKind::Other,
            Method::NodeInfo => OperationKind::NodeInfo,
            Method::HarnessModels => OperationKind::HarnessModels(
                params["harness"].as_str().unwrap_or_default().to_owned(),
            ),
            Method::HarnessUsage => OperationKind::HarnessUsage,
            Method::RoomList => OperationKind::Room(room::RoomOperation::List),
            Method::RoomCreate => OperationKind::Room(room::RoomOperation::Create),
            Method::RoomGet => OperationKind::Room(room::RoomOperation::Get {
                room_id: room_id_param(params),
                after_seq: params["after_seq"].as_i64(),
            }),
            Method::RoomAddHead => OperationKind::Room(room::RoomOperation::AddHead {
                room_id: room_id_param(params),
            }),
            Method::RoomRemoveHead => OperationKind::Room(room::RoomOperation::RemoveHead {
                room_id: room_id_param(params),
            }),
            Method::RoomSend => OperationKind::Room(room::RoomOperation::Send {
                room_id: room_id_param(params),
            }),
            Method::RoomAbort => OperationKind::Room(room::RoomOperation::Abort {
                room_id: room_id_param(params),
            }),
            Method::RoomAnswerPermission => {
                OperationKind::Room(room::RoomOperation::AnswerPermission {
                    room_id: room_id_param(params),
                })
            }
            Method::RoomDelete => OperationKind::Room(room::RoomOperation::Delete {
                room_id: room_id_param(params),
            }),
            Method::RunPrompt | Method::RunMessage | Method::SessionSubmission if emitted => {
                let (Some(command), Some(session), Some(submission_id)) =
                    (submission, session, params["submission_id"].as_str())
                else {
                    return;
                };
                let Some(s) = self.sessions.get_mut(session) else {
                    return;
                };
                if !s.subscribed() || s.confirmed_by != command.attachment {
                    return;
                }
                if method == Method::SessionSubmission {
                    if !s.submission.needs_lookup(submission_id)
                        || self
                            .operations
                            .values()
                            .any(|op| op.looks_up(session, s.confirmation(), submission_id))
                    {
                        return;
                    }
                    OperationKind::Submission {
                        submission_id: submission_id.into(),
                    }
                } else {
                    if !s.submission.register_send(submission_id, command, id) {
                        return;
                    }
                    OperationKind::SendInput {
                        submission_id: submission_id.into(),
                    }
                }
            }
            _ => {
                let Some(view) = session.and_then(|id| self.view_operation(method, id, params))
                else {
                    return;
                };
                OperationKind::View(view)
            }
        };
        if matches!(kind, OperationKind::Load { .. })
            && let Some(s) = session.and_then(|id| self.sessions.get_mut(id))
        {
            if s.locked() {
                s.phase = Phase::Closed;
                s.fault = None;
            }
            s.submission.resume_missing();
        }
        self.operations.entry(id).or_insert(Operation {
            method,
            target,
            kind,
        });
    }

    /// Whether a store-managed request is awaiting its own reply.
    pub fn is_pending(&self, connection: Connection, id: RequestId) -> bool {
        self.connection == Some(connection) && self.operations.contains_key(&id)
    }

    /// Whether this connection is still establishing a session subscription.
    pub fn has_pending_attach(&self, connection: Connection) -> bool {
        self.connection == Some(connection)
            && self.operations.values().any(|op| {
                matches!(
                    op.kind,
                    OperationKind::Attach { .. } | OperationKind::Load { .. }
                )
            })
    }

    /// Whether the store has confirmed any session subscription on this connection.
    pub fn has_subscription(&self, connection: Connection) -> bool {
        self.connection == Some(connection) && self.sessions.values().any(Session::subscribed)
    }

    fn has_pending_create(&self) -> bool {
        self.operations.values().any(|op| {
            matches!(
                op.method,
                Method::SessionCreate | Method::SessionFork | Method::HarnessCreate
            )
        })
    }

    fn establishing(&self, id: &str) -> Option<RequestId> {
        self.operations
            .iter()
            .find_map(|(&key, op)| op.establishes(id).then_some(key))
    }

    /// Pull the run tree for the focused session, and refresh it when focus returns.
    /// At most one pull is in flight; a hint or focus change meanwhile marks it dirty.
    pub fn focus_runs(&mut self, connection: Connection, id: &str) -> Option<Command> {
        if self.connection != Some(connection) || self.avenor.is_none() {
            return None;
        }
        let (watch, pending) = {
            let s = self.sessions.get(id)?;
            if !s.subscribed() {
                return None;
            }
            (!s.live.runs.watching, runs_pending(&self.operations, id))
        };
        let focus_changed = self.runs_focus.as_deref() != Some(id);
        if !watch && !focus_changed {
            return None;
        }
        self.runs_focus = Some(id.into());
        if pending {
            if let Some(s) = self.sessions.get_mut(id) {
                s.live.runs.dirty = true;
            }
            return None;
        }
        Some(runs_request(id, watch))
    }

    pub fn attach(&mut self, id: &str) -> Option<Command> {
        if self.establishing(id).is_some() {
            return None;
        }
        if self.capabilities.as_ref()?.attach != Some(true) {
            return None;
        }
        let live = self.live_enabled();
        let submissions = self.submissions_enabled();
        let session = self.sessions.entry(id.into()).or_default();
        session.id = id.into();
        if submissions && session.submission.needs_attachment() {
            return session.submission_attachment(id, true, live);
        }
        if submissions
            && session.submission.has_unresolved()
            && matches!(session.phase, Phase::Closed)
            && matches!(&session.fault, Some(Fault::Refused { method: Method::SessionAttach, code: Some(code) }) if code == "session_not_found")
        {
            return Some(load_session(id));
        }
        if session.uncertain_load.is_some() {
            return Some(reconcile_attach(id));
        }
        if matches!(session.phase, Phase::Blocked) {
            if session.opened_by.is_some() {
                session.opening = None;
                session.seq = 0;
                session.reconnect = false;
                session.transcript = Transcript::default();
                session.retire(Phase::Restarting);
                return Some(request(
                    Method::SessionDetach,
                    poo::DetachParams {
                        session_id: id.into(),
                    },
                ));
            }
            return Some(reconcile_attach(id));
        }
        if !matches!(session.phase, Phase::Idle | Phase::Closed) {
            return None;
        }
        session.attach(id, live)
    }

    /// Open a listed session, explicitly retry a lock, or probe storage for a journaled input.
    pub fn load(&mut self, id: &str) -> Option<Command> {
        let capabilities = self.capabilities.as_ref()?;
        if self.establishing(id).is_some() {
            return None;
        }
        let session = self.sessions.get(id)?;
        if session.uncertain_load.is_some() {
            return None;
        }
        let unresolved = session.submission.has_unresolved();
        let eligible = match session.phase {
            // On a live session load attaches with replay and returns SessionInfo
            // (including skills). Only attach can resume from an existing cursor.
            Phase::Idle => {
                capabilities.attach == Some(true)
                    && session.opening.is_none()
                    && !session.reconnect
                    && session.seq == 0
                    && !unresolved
            }
            Phase::Closed | Phase::Locked => session.durable || unresolved,
            _ => false,
        };
        eligible.then(|| load_session(id))
    }

    /// Start or explicitly resume an attachment metadata read. Dispatch the
    /// returned command before the next store input, like `attach` or `load`.
    pub fn fetch_attachment_metadata(&self, id: &str, seq: i64, input_id: &str) -> Option<Command> {
        let s = self.sessions.get(id)?;
        let key = InputKey {
            seq,
            input_id: input_id.into(),
        };
        let meta = s.transcript.metadata(&key)?;
        if !s.subscribed() || meta.status != MetadataStatus::Pending
            || self.operations.values().any(|op| {
                op.target.as_ref().is_some_and(|t| t.session == id && t.confirmed == s.confirmation())
                    && matches!(&op.kind, OperationKind::Attachments { key: pending, .. } if pending == &key)
            })
        {
            return None;
        }
        Some(attachment_page(
            id,
            key,
            i64::try_from(meta.items.len()).ok()?,
        ))
    }

    /// Responses go through `PendingCalls::resolve` and then `reply` instead.
    pub fn incoming(&mut self, connection: Connection, frame: Incoming) -> Commands {
        if self.connection != Some(connection) || self.capabilities.is_none() {
            return vec![];
        }
        let live = self.live_enabled();
        match frame {
            Incoming::Notification(Notification::Event(event)) => {
                let id = event
                    .position()
                    .map(|(id, _)| id)
                    .or_else(|| match event.as_ref() {
                        Event::Unknown(params) => params.get("session_id")?.as_str(),
                        _ => None,
                    });
                if let Some(id) = id {
                    // Poo v0.27.0 “Attach”: replay belongs to the call, not the session.
                    if let Some(key) = self.establishing(id) {
                        self.operations
                            .get_mut(&key)
                            .unwrap()
                            .replay()
                            .unwrap()
                            .push(*event);
                    } else if let Some(s) = self.sessions.get_mut(id)
                        && s.subscribed()
                    {
                        let id = id.to_owned();
                        let mut commands = vec![];
                        if !event
                            .position()
                            .map(|(_, seq)| seq)
                            .is_some_and(|seq| seq > 0 && s.apply(event, seq, &mut commands))
                        {
                            return s.recover(&id, Recovery::ReplayGap);
                        }
                        return commands;
                    } else if self.has_pending_create()
                        && self.sessions.get(id).is_none_or(|s| {
                            matches!(s.phase, Phase::Idle)
                                && s.opening.is_none()
                                && s.opened_by.is_none()
                        })
                    {
                        const MAX_PENDING_SESSIONS: usize = 8;
                        const MAX_PENDING_EVENTS: usize = 64;
                        if self.pending_create_events.contains_key(id)
                            || self.pending_create_events.len() < MAX_PENDING_SESSIONS
                        {
                            let queue =
                                self.pending_create_events.entry(id.to_owned()).or_default();
                            if queue.len() < MAX_PENDING_EVENTS {
                                queue.push(*event);
                            }
                        }
                    }
                }
            }
            Incoming::Notification(Notification::ViewUpdate(update)) => {
                return self.view_update(*update);
            }
            Incoming::Notification(Notification::LiveStateChanged(hint)) if live => {
                if let Some(s) = self.sessions.get_mut(&hint.session_id)
                    && s.subscribed()
                    && s.opening == Some(hint.opening)
                {
                    s.live.hinted_rev = s.live.hinted_rev.max(Some(hint.rev));
                    return hinted_pull(&self.operations, s, &hint.session_id)
                        .into_iter()
                        .collect();
                }
            }
            Incoming::ServerRequest(request) => {
                let params = &request.params;
                if let Some(s) = self.sessions.get_mut(&params.session_id)
                    && s.subscribed()
                {
                    let id = params.ask_id.clone();
                    s.transcript.push(Entry::Ask(Box::new(params.clone())));
                    s.asks.insert(id, request);
                }
            }
            Incoming::Notification(Notification::PermissionResolved(resolved)) => {
                if let Some(s) = self.sessions.get_mut(&resolved.session_id) {
                    s.asks.remove(&resolved.ask_id);
                }
            }
            Incoming::Notification(Notification::RoomEvent(event)) => {
                self.rooms.apply_event(&event);
            }
            Incoming::Notification(Notification::RoomStream(stream)) => {
                self.rooms.apply_stream(&stream);
            }
            Incoming::Notification(Notification::SessionReadStateChanged(_)) if self.read_state => {
                self.read_revision = self.read_revision.wrapping_add(1);
            }
            Incoming::Notification(Notification::RoomState(state)) => {
                self.rooms.apply_state(&state);
            }
            Incoming::Notification(Notification::Unknown { method, params })
                if self.avenor.is_some() && method == "derby/avenor.changed" =>
            {
                let Some(id) = params
                    .as_ref()
                    .and_then(|params| params["session_id"].as_str())
                else {
                    return vec![];
                };
                let Some(s) = self.sessions.get_mut(id).filter(|s| s.live.runs.watching) else {
                    return vec![];
                };
                s.live.runs.dirty = true;
                if runs_pending(&self.operations, id) {
                    return vec![];
                }
                return vec![runs_request(id, false)];
            }
            _ => {}
        }
        vec![]
    }

    /// Use the displayed prompt's connection and opaque ID, not the ID of a
    /// replacement prompt for the same logical ask. An answer is never retried.
    pub fn answer(
        &mut self,
        connection: Connection,
        session_id: &str,
        ask_id: &str,
        request_id: &Value,
        result: poo::AskResult,
    ) -> Option<Command> {
        if self.connection != Some(connection)
            || !matches!(result.decision.as_str(), "allow" | "deny")
        {
            return None;
        }
        let asks = &mut self.sessions.get_mut(session_id)?.asks;
        let ask = asks.get(ask_id)?;
        if ask.id() != request_id {
            return None;
        }
        let response = ask.reply(Ok(json!(result))).ok()?;
        asks.remove(ask_id);
        Some(Command::Answer(response))
    }

    fn live_enabled(&self) -> bool {
        self.capabilities.as_ref().and_then(|c| c.live_state) == Some(true)
    }

    pub fn retry_due(&mut self, connection: Connection) -> Commands {
        if self.connection != Some(connection) {
            return vec![];
        }
        let mut commands = self.resolve_submissions(None, None);
        if self.live_enabled() {
            commands.extend(
                self.sessions
                    .iter()
                    .filter(|(id, s)| {
                        s.live.refresh == Refresh::RetryDue
                            && !pull_pending(&self.operations, id, s.opening)
                    })
                    .map(|(id, s)| s.pull(id)),
            );
        }
        commands
    }

    pub fn reply(&mut self, connection: Connection, reply: Reply) -> Commands {
        if self.connection != Some(connection) {
            return vec![];
        }
        if self
            .operations
            .get(&reply.id)
            .is_none_or(|op| op.method != reply.method)
        {
            return vec![];
        }
        let Operation { target, kind, .. } = self.operations.remove(&reply.id).unwrap();
        let refresh = target
            .as_ref()
            .filter(|_| {
                matches!(
                    reply.method,
                    Method::SessionLiveState | Method::SessionConfigure | Method::ViewFormSubmit
                )
            })
            .map(|target| target.session.clone());
        let mut commands = match kind {
            OperationKind::View(op) => target
                .map(|target| self.view_reply(connection, target, op, reply))
                .unwrap_or_default(),
            OperationKind::SendInput { submission_id } => target.map_or_else(Vec::new, |target| {
                let mut commands = Vec::new();
                if let Some(s) = self.sessions.get_mut(&target.session) {
                    if s.confirmation() == target.confirmed && s.subscribed()
                        && let Ok(CallResult::RunPrompt(result)) = &reply.outcome
                        && !result.run_id.is_empty() {
                        s.tail.accept(&result.run_id);
                    }
                    let scope = (connection, s.confirmed_by);
                    commands.extend(s.submission.send_reply(
                        &submission_id,
                        (connection, reply.id),
                        scope,
                        reply,
                    ));
                }
                commands.extend(self.resolve_submissions(Some(&target.session), Some(&submission_id)));
                commands
            }),
            OperationKind::Submission { submission_id } => target
                .and_then(|target| self.sessions.get_mut(&target.session).filter(|s| s.confirmation() == target.confirmed))
                .and_then(|s| {
                    if s.submission.needs_lookup(&submission_id)
                        && matches!(&reply.outcome, Err(error) if matches!(server_code(error), Some("session_not_found" | "session_closed" | "not_attached")))
                    {
                        s.confirmed_by = Some(reply.id);
                        s.retire(Phase::Idle);
                    }
                    s.submission.lookup_reply(&submission_id, reply.outcome)
                })
                .into_iter()
                .collect(),
            kind => self.session_operation_reply(target, kind, reply, connection),
        };
        if let Some(id) = refresh {
            self.refresh_settings_live(&id, &mut commands);
        }
        commands.extend(self.drive_view());
        commands
    }

    fn session_operation_reply(
        &mut self,
        target: Option<Target>,
        kind: OperationKind,
        reply: Reply,
        connection: Connection,
    ) -> Commands {
        let call = reply.id;
        let live = self.live_enabled();
        match (kind, reply.outcome) {
            (_, Ok(CallResult::Initialize(result))) => {
                self.read_state = result.read_state;
                self.avenor = result.avenor.filter(|capability| capability.version == 1);
                self.node = result.node.filter(|capability| capability.version == 1);
                self.harness = result.harness.filter(|capability| capability.version == 1);
                self.room = result.room.filter(|capability| capability.version == 1);
                if self.node.is_none() {
                    self.node_info = None;
                }
                if self.room.is_none() {
                    self.rooms = room::Rooms::default();
                }
                self.sync_harness_catalog();
                self.initialized(connection, result.poo.capabilities)
            }
            (OperationKind::NodeInfo, outcome) => {
                self.node_info = Some(match outcome {
                    Ok(CallResult::NodeInfo(info)) => NodeInfoState::Ready(info),
                    Ok(_) => NodeInfoState::Failed("unexpected node info reply".into()),
                    Err(ReplyError::Server(error)) => NodeInfoState::Failed(error.message.clone()),
                    Err(ReplyError::Decode(error)) => NodeInfoState::Failed(error.to_string()),
                });
                vec![]
            }
            (OperationKind::HarnessModels(harness), outcome) => {
                if let Some(state) = self.harness_models.get_mut(&harness) {
                    *state = match outcome {
                        Ok(CallResult::HarnessModels(models)) => HarnessModelsState::Ready(models),
                        Ok(_) => {
                            HarnessModelsState::Failed("unexpected harness models reply".into())
                        }
                        Err(ReplyError::Server(error)) => {
                            HarnessModelsState::Failed(error.message.clone())
                        }
                        Err(ReplyError::Decode(error)) => {
                            HarnessModelsState::Failed(error.to_string())
                        }
                    };
                }
                vec![]
            }
            (OperationKind::HarnessUsage, outcome) => {
                self.harness_usage = Some(match outcome {
                    Ok(CallResult::HarnessUsage(usage)) => HarnessUsageState::Ready(usage),
                    Ok(_) => HarnessUsageState::Failed("unexpected harness usage reply".into()),
                    Err(ReplyError::Server(error)) => {
                        HarnessUsageState::Failed(error.message.clone())
                    }
                    Err(ReplyError::Decode(error)) => HarnessUsageState::Failed(error.to_string()),
                });
                vec![]
            }
            (OperationKind::Room(operation), outcome) => self.room_reply(operation, outcome),
            (OperationKind::List(observed), Ok(CallResult::SessionList(result))) => {
                for row in result.sessions.into_iter().flatten() {
                    let id = row.session_id;
                    let current = self
                        .sessions
                        .get(&id)
                        .map(|s| (s.confirmation(), s.uncertain_load));
                    if observed.get(&id).copied() != current {
                        continue;
                    }
                    let establishing = self.establishing(&id).is_some();
                    let s = self.sessions.entry(id.clone()).or_default();
                    s.id = id;
                    s.durable = row.mode != "ephemeral";
                    if !row.open && !establishing && !s.locked() {
                        s.uncertain_load = None;
                        s.close(call);
                    }
                }
                vec![]
            }
            (_, Ok(CallResult::SessionCreate(info) | CallResult::SessionFork(info))) => {
                let replay = self
                    .pending_create_events
                    .remove(&info.session_id)
                    .unwrap_or_default();
                if !self.has_pending_create() {
                    self.pending_create_events.clear();
                }
                let s = self.sessions.entry(info.session_id.clone()).or_default();
                s.id = info.session_id.clone();
                created(
                    s,
                    call,
                    Created {
                        id: &info.session_id,
                        mode: &info.mode,
                        opening: info.opening,
                        boundary: info.history_before_seq,
                        skills: info.skills.clone().unwrap_or_default(),
                    },
                    replay,
                    live,
                    &self.operations,
                    self.harness.is_some(),
                )
            }
            (_, Ok(CallResult::HarnessCreate(info))) => {
                let id = info.session_id.to_string();
                let replay = self.pending_create_events.remove(&id).unwrap_or_default();
                if !self.has_pending_create() {
                    self.pending_create_events.clear();
                }
                let s = self.sessions.entry(id.clone()).or_default();
                s.id = id.clone();
                created(
                    s,
                    call,
                    Created {
                        id: &id,
                        mode: info.mode.as_str(),
                        opening: info.opening.map(|opening| opening.get() as i64),
                        boundary: info
                            .history_before_seq
                            .map(|boundary| boundary.get() as i64),
                        skills: vec![],
                    },
                    replay,
                    live,
                    &self.operations,
                    self.harness.is_some(),
                )
            }
            // A fork refusal belongs to the requested child, not the source session.
            (_, Err(_))
                if matches!(
                    reply.method,
                    Method::SessionCreate | Method::SessionFork | Method::HarnessCreate
                ) =>
            {
                if !self.has_pending_create() {
                    self.pending_create_events.clear();
                }
                vec![]
            }
            (OperationKind::Runs, outcome) => {
                let Some(target) = target else {
                    return vec![];
                };
                let Some(s) = self.sessions.get_mut(&target.session) else {
                    return vec![];
                };
                match outcome {
                    Ok(CallResult::AvenorRuns(result)) => {
                        let available = result.supervisor == AvenorRunsResultSupervisor::Available;
                        s.live.runs.accept(result);
                        if available && std::mem::take(&mut s.live.runs.dirty) {
                            return vec![runs_request(&target.session, false)];
                        }
                    }
                    Ok(_) => {}
                    Err(ReplyError::Server(error)) => s.live.runs.fail(error.message),
                    Err(ReplyError::Decode(_)) => {
                        s.live.runs.fail("Could not read the run tree.".into())
                    }
                }
                vec![]
            }
            (kind, outcome) => {
                let Some(target) = target else {
                    return vec![];
                };
                let id = target.session.as_str();
                let Some(s) = self.sessions.get_mut(id) else {
                    return vec![];
                };
                if s.locked() {
                    return vec![];
                }
                // Close ends the opening, even if a detach already retired its subscription.
                let same_opening = s.opening == target.confirmed.opening
                    && s.opened_by == target.confirmed.opened_by;
                let raced_open = target.establishing.is_some()
                    && (target.establishing == s.confirmed_by
                        || reply.method == Method::SessionClose
                            && target.establishing == s.opened_by);
                let same_scope = s.confirmation() == target.confirmed
                    || raced_open
                    || reply.method == Method::SessionClose && same_opening;
                if !same_scope {
                    // A previous attachment's pull can still occupy this opening's slot.
                    if live
                        && reply.method == Method::SessionLiveState
                        && s.opening == target.confirmed.opening
                        && !pull_pending(&self.operations, id, s.opening)
                    {
                        if s.recovering() && s.pages.is_none() {
                            return history_finished(s, id, live, &self.operations);
                        }
                        if s.subscribed() && !s.live.fresh && s.live.refresh == Refresh::Ready {
                            return vec![s.pull(id)];
                        }
                    }
                    return vec![];
                }
                if s.recovering() {
                    match (&kind, &outcome) {
                        (
                            OperationKind::Attach {
                                recovery: false, ..
                            }
                            | OperationKind::Load { .. },
                            _,
                        ) => return vec![],
                        (OperationKind::Detach { .. }, Ok(_))
                            if !matches!(s.phase, Phase::Recovering(Recovery::ReplayGap))
                                && !target
                                    .establishing
                                    .and_then(|id| self.operations.get(&id))
                                    .is_some_and(|op| {
                                        matches!(
                                            op.kind,
                                            OperationKind::Attach { recovery: true, .. }
                                        )
                                    }) =>
                        {
                            return vec![];
                        }
                        _ => {}
                    }
                }
                let reconcile = match &kind {
                    OperationKind::Attach { reconcile, .. } => *reconcile,
                    _ => None,
                };
                if let Some(original) = reconcile {
                    if s.uncertain_load != Some(original) {
                        return vec![];
                    }
                    if matches!(&outcome, Ok(CallResult::SessionAttach(info)) if info.session_id == id)
                        || matches!(&outcome, Err(error) if matches!(server_code(error), Some("session_not_found" | "session_closed" | "attach_reset")))
                    {
                        s.uncertain_load = None;
                    }
                }
                // A load reply that cannot be trusted leaves the load's effect
                // unknown, whether it failed to decode or names another session.
                if reply.method == Method::SessionLoad
                    && (matches!(&outcome, Err(ReplyError::Decode(_)))
                        || matches!(&outcome, Ok(CallResult::SessionLoad(info)) if info.session_id != id))
                {
                    s.uncertain_load = Some(UncertainLoad {
                        connection,
                        request: call,
                    });
                }
                let attach_miss = reply.method == Method::SessionAttach
                    && matches!(&outcome, Err(error) if matches!(server_code(error), Some("session_not_found" | "session_closed")));
                let missing = matches!(reply.method, Method::SessionAttach | Method::SessionLoad)
                    && matches!(&outcome, Err(error) if server_code(error) == Some("session_not_found"));
                let probe_storage = self
                    .capabilities
                    .as_ref()
                    .is_some_and(|c| c.input_submissions == Some(true))
                    && attach_miss
                    && s.submission.needs_attachment();
                let was_subscribed = s.subscribed();
                let reply = Reply {
                    id: call,
                    method: reply.method,
                    outcome,
                };
                let mut commands = session_reply(
                    s,
                    id,
                    kind,
                    reply,
                    &self.operations,
                    live,
                    self.harness.is_some(),
                );
                if missing {
                    commands.extend(s.submission.missing());
                }
                if probe_storage && matches!(s.phase, Phase::Closed) {
                    // An attach only checks the hub; one storage probe may still find it.
                    commands.push(submission::SubmissionRequest::establish(
                        connection,
                        load_session(id),
                    ));
                } else if s.subscribed() && (!was_subscribed || s.confirmed_by == Some(call)) {
                    s.submission.resume_missing();
                    commands.extend(self.resolve_submissions(Some(id), None));
                }
                commands
            }
        }
    }
}

/// Poo v0.27.0 “Openings and the history boundary”: a load starts at event
/// seq 1, regardless of the record cursor used to page the prior history.
struct Created<'a> {
    id: &'a str,
    mode: &'a str,
    opening: Option<i64>,
    boundary: Option<i64>,
    skills: Vec<poo::SkillInfo>,
}

fn created(
    s: &mut Session,
    call: RequestId,
    info: Created<'_>,
    replay: Vec<Event>,
    live: bool,
    operations: &HashMap<RequestId, Operation>,
    harness: bool,
) -> Commands {
    s.durable = info.mode != "ephemeral";
    s.skills = info.skills;
    s.confirm(call, info.opening, info.boundary, true);
    opened(s, info.id, replay, live, operations, harness)
}

fn opened(
    s: &mut Session,
    id: &str,
    replay: Vec<Event>,
    live: bool,
    operations: &HashMap<RequestId, Operation>,
    harness: bool,
) -> Commands {
    if !replay_contiguous(&replay, s.seq) {
        return s.recover(id, Recovery::ReplayGap);
    }
    s.id = id.into();
    let mut commands = vec![];
    for event in replay {
        let seq = event.position().expect("validated replay position").1;
        s.apply(Box::new(event), seq, &mut commands);
    }
    s.phase = Phase::Subscribed;
    commands.extend(s.history(id));
    if live && s.opening.is_some() && !s.live.fresh && !pull_pending(operations, id, s.opening) {
        commands.push(s.pull(id));
    }
    if harness && matches!(s.caps, CapsState::NotRequested | CapsState::Failed) {
        s.caps = CapsState::Pending;
        commands.push(request(Method::SessionCaps, json!({"session_id": id})));
    }
    commands
}

fn replay_contiguous(replay: &[Event], mut cursor: i64) -> bool {
    replay.iter().all(|event| {
        let Some((_, seq)) = event.position() else {
            return false;
        };
        if seq <= 0 || (seq > cursor && cursor.checked_add(1) != Some(seq)) {
            return false;
        }
        cursor = cursor.max(seq);
        true
    })
}

fn session_reply(
    s: &mut Session,
    id: &str,
    kind: OperationKind,
    reply: Reply,
    operations: &HashMap<RequestId, Operation>,
    live: bool,
    harness: bool,
) -> Commands {
    let Reply {
        id: call,
        method,
        outcome,
    } = reply;
    let recovery_attach = matches!(kind, OperationKind::Attach { recovery: true, .. });
    let can_close = || !operations.values().any(|op| op.establishes(id));
    match (kind, outcome) {
        (OperationKind::Attach { after, replay, .. }, Ok(CallResult::SessionAttach(attached)))
            if attached.session_id == id =>
        {
            let opening = Some(attached.opening);
            let new = after.is_none() || s.opening != opening;
            if after.is_none() && (s.seq > 0 || matches!(s.phase, Phase::Blocked)) {
                s.transcript = Transcript::default();
            }
            s.confirm(call, opening, attached.history_before_seq, new);
            if i64::try_from(replay.len()).ok() != Some(attached.replayed)
                || replay
                    .iter()
                    .any(|e| !e.position().is_some_and(|(_, seq)| seq > 0))
            {
                return s.recover(id, Recovery::ReplayGap);
            }
            // An after_seq from another opening may have skipped a prefix.
            // Detach first so the partial attachment cannot interleave live frames with replay.
            if new && after.is_some_and(|seq| seq > 0) {
                s.retire(Phase::Restarting);
                return vec![request(
                    Method::SessionDetach,
                    poo::DetachParams {
                        session_id: id.into(),
                    },
                )];
            }
            if recovery_attach
                && !new
                && let Phase::Recovering(Recovery::Reset(reset)) = &mut s.phase
            {
                let cursor = reset.boundary.after_seq;
                if after != Some(cursor) || !replay_contiguous(&replay, cursor) {
                    return s.recover(id, Recovery::ReplayGap);
                }
                if let Some(snapshot) = reset.snapshot.take() {
                    s.transcript = std::mem::take(&mut reset.transcript);
                    s.seq = cursor;
                    s.settings.observe_live(&snapshot);
                    s.live.replace(snapshot);
                } else {
                    s.fail_recovery(Fault::InvalidReply(method));
                    return vec![];
                }
            }
            opened(s, id, replay, live, operations, harness)
        }
        (OperationKind::Load { replay }, Ok(CallResult::SessionLoad(info)))
            if info.session_id == id =>
        {
            s.durable = info.mode != "ephemeral";
            s.skills = info.skills.clone().unwrap_or_default();
            s.confirm(call, info.opening, info.history_before_seq, true);
            opened(s, id, replay, live, operations, harness)
        }
        (OperationKind::Caps, outcome) => {
            match outcome {
                Ok(CallResult::SessionCaps(caps)) => s.caps = CapsState::Ready(caps),
                Err(error) => {
                    log::warn!("session caps unavailable for {id}: {error:?}");
                    s.caps = CapsState::Failed;
                }
                Ok(_) => {
                    log::warn!("session caps reply for {id} had an unexpected shape");
                    s.caps = CapsState::Failed;
                }
            }
            vec![]
        }
        (_, Ok(CallResult::SessionAttach(_) | CallResult::SessionLoad(_))) => {
            if recovery_attach {
                s.fail_recovery(Fault::InvalidReply(method));
            } else {
                s.fault = Some(Fault::InvalidReply(method));
            }
            vec![]
        }
        (_, Ok(CallResult::SessionClose(_))) => {
            s.close(call);
            vec![]
        }
        (OperationKind::Detach { restart }, Ok(CallResult::SessionDetach(_))) => {
            detached(s, id, call, restart, live)
        }
        (OperationKind::Detach { restart: true }, Err(error))
            if server_code(&error) == Some("not_attached") =>
        {
            detached(s, id, call, true, live)
        }
        (OperationKind::HistoryTail, outcome) => {
            if !s.skip_thinking && matches!(&outcome, Err(error) if history_refused_thinking(error))
            {
                s.skip_thinking = true;
                if let Some(command) = s.tail.retry_without_thinking(id, call) {
                    return vec![command];
                }
            }
            s.tail.reply(id, call, outcome, &mut s.transcript)
        }
        (OperationKind::History { before, recovery }, outcome) => {
            if recovery != s.recovering()
                || !s.pages.as_ref().is_some_and(|pages| pages.before == before)
            {
                return vec![];
            }
            match outcome {
                Ok(CallResult::SessionHistory(result)) => {
                    history_reply(s, id, result, live, operations)
                }
                Err(error) => {
                    if !s.skip_thinking && history_refused_thinking(&error) {
                        s.skip_thinking = true;
                        return s.history(id).into_iter().collect();
                    }
                    if recovery && server_code(&error) == Some("session_not_found") {
                        s.close(call);
                        return vec![];
                    }
                    if server_code(&error) == Some("session_closed") && can_close() {
                        s.close(call);
                        return vec![];
                    }
                    if matches!(s.phase, Phase::Recovering(Recovery::Reset(_))) {
                        s.fail_recovery(fault(method, error));
                        return vec![];
                    }
                    s.pages = None;
                    s.fault = Some(fault(method, error));
                    history_finished(s, id, live, operations)
                }
                _ => vec![],
            }
        }
        (OperationKind::Pull { rev, recovery }, outcome) => {
            if recovery != s.recovering() {
                // A pull sent before a gap cannot satisfy the recovery refresh.
                if s.pages.is_none() {
                    return history_finished(s, id, live, operations);
                }
            } else {
                match outcome {
                    Ok(CallResult::SessionLiveState(state)) => {
                        return live_reply(s, id, call, state, operations);
                    }
                    Err(error) if server_code(&error) == Some("session_not_found") => {
                        s.close(call);
                    }
                    Err(error) if server_code(&error) == Some("session_closed") && can_close() => {
                        s.close(call)
                    }
                    Err(error) => return live_refused(s, id, rev, error, operations),
                    _ => {}
                }
            }
            vec![]
        }
        (OperationKind::Attachments { key, offset }, outcome) => {
            attachment_reply(s, id, key, offset, outcome)
        }
        // View-owned reads: their tickets carry both the result and the refusal.
        (OperationKind::Other, _)
            if matches!(
                method,
                Method::SessionHistory
                    | Method::SessionLiveState
                    | Method::AvenorRunEvents
                    | Method::AvenorRunResult
            ) =>
        {
            vec![]
        }
        (_, Err(error)) => {
            match (method, server_code(&error)) {
                (Method::SessionAttach | Method::SessionLoad, Some("attach_reset")) => {
                    let boundary = match error {
                        ReplyError::Server(error) => error
                            .data
                            .and_then(|data| data.recovery)
                            .map(|boundary| *boundary),
                        _ => None,
                    };
                    return s.attach_reset(id, call, method, boundary);
                }
                (Method::SessionAttach, Some("session_closed")) if can_close() => {
                    s.close(call);
                    return vec![];
                }
                (Method::SessionAttach, Some("session_not_found")) => {
                    s.close(call);
                    if recovery_attach {
                        return vec![];
                    }
                }
                (Method::SessionLoad, Some("session_locked")) => {
                    s.close(call);
                    s.phase = Phase::Locked;
                }
                (Method::SessionLoad, _) if matches!(&error, ReplyError::Server(_)) => {
                    s.close(call)
                }
                (Method::SessionLoad, _) => s.retire(Phase::Idle),
                (Method::SessionDetach, _) if matches!(s.phase, Phase::Restarting) => {
                    s.retire(Phase::Blocked)
                }
                _ => {}
            }
            let fault = fault(method, error);
            if s.recovering() && recovery_attach {
                s.fail_recovery(fault);
            } else if !s.recovering() {
                s.fault = Some(fault);
            }
            vec![]
        }
        _ => vec![],
    }
}

fn detached(s: &mut Session, id: &str, call: RequestId, restart: bool, live: bool) -> Commands {
    if s.recovering() {
        s.pages = None;
    }
    s.confirmed_by = Some(call);
    s.retire(Phase::Idle);
    if restart {
        return s.attach(id, live).into_iter().collect();
    }
    s.reconnect = false;
    vec![]
}

fn attachment_page(id: &str, key: InputKey, offset: i64) -> Command {
    request(
        Method::SessionEventAttachments,
        poo::EventAttachmentsParams {
            session_id: id.into(),
            seq: key.seq,
            input_id: key.input_id,
            offset: Some(offset),
        },
    )
}

fn attachment_reply(
    s: &mut Session,
    id: &str,
    key: InputKey,
    offset: i64,
    outcome: Result<CallResult, ReplyError>,
) -> Commands {
    if !s.subscribed() {
        return vec![];
    }
    let Some(meta) = s.transcript.metadata_mut(&key) else {
        return vec![];
    };
    if meta.status != MetadataStatus::Pending
        || i64::try_from(meta.items.len()).ok() != Some(offset)
    {
        return vec![];
    }
    let method = Method::SessionEventAttachments;
    match outcome {
        Ok(CallResult::SessionEventAttachments(result)) => {
            let items = result.attachments.unwrap_or_default();
            let end = i64::try_from(items.len())
                .ok()
                .and_then(|len| offset.checked_add(len));
            let valid = match result.next_offset {
                Some(next) => end == Some(next) && next > offset && next < meta.count,
                None => end == Some(meta.count),
            };
            if !valid {
                s.fault = Some(Fault::InvalidReply(method));
                return vec![];
            }
            meta.items.extend(items);
            if matches!(&s.fault, Some(Fault::InvalidReply(m) | Fault::Refused { method: m, .. }) if *m == method)
            {
                s.fault = None;
            }
            if let Some(next) = result.next_offset {
                return vec![attachment_page(id, key, next)];
            }
            meta.status = MetadataStatus::Complete;
        }
        Err(error) if server_code(&error) == Some("event_not_found") => {
            meta.status = MetadataStatus::MetadataExpired;
        }
        Err(error) => s.fault = Some(fault(method, error)),
        _ => {}
    }
    vec![]
}

fn valid_page(items: &[poo::HistoryItem], before: Option<i64>, more: bool) -> bool {
    !(items.windows(2).any(|pair| pair[0].seq >= pair[1].seq)
        || items.first().is_some_and(|item| item.seq <= 0)
        || items
            .last()
            .is_some_and(|item| before.is_some_and(|n| item.seq >= n))
        || (more && items.is_empty()))
}

fn history_reply(
    s: &mut Session,
    id: &str,
    result: poo::HistoryResult,
    live: bool,
    operations: &HashMap<RequestId, Operation>,
) -> Commands {
    let Some(pages) = &mut s.pages else {
        return vec![];
    };
    let items = result.items.unwrap_or_default();
    if !valid_page(&items, pages.before, result.has_more) {
        let fault = Fault::InvalidReply(Method::SessionHistory);
        if matches!(s.phase, Phase::Recovering(Recovery::Reset(_))) {
            s.fail_recovery(fault);
            return vec![];
        }
        s.pages = None;
        s.fault = Some(fault);
        return history_finished(s, id, live, operations);
    }
    pages.before = items.first().map(|item| item.seq);
    pages.pages.push(items);
    if result.has_more {
        return s.history(id).into_iter().collect();
    }
    if let Some(pages) = s.pages.take() {
        if let Phase::Recovering(Recovery::Reset(reset)) = &mut s.phase {
            reset.transcript.prepend(pages.pages, false);
        } else {
            s.transcript.prepend(pages.pages, s.subscribed());
        }
    }
    history_finished(s, id, live, operations)
}

fn history_finished(
    s: &mut Session,
    id: &str,
    live: bool,
    operations: &HashMap<RequestId, Operation>,
) -> Commands {
    if s.recovering() {
        if !live {
            if matches!(s.phase, Phase::Recovering(Recovery::Reset(_))) {
                s.fail_recovery(Fault::ResumeUnsupported);
            } else {
                s.block(id);
            }
        } else if !matches!(&s.phase, Phase::Recovering(Recovery::Reset(reset)) if reset.snapshot.is_some())
            && !pull_pending(operations, id, s.opening)
        {
            return vec![s.pull(id)];
        }
    }
    vec![]
}

/// Poo v0.27.0 “Live state”: the hint is a revision, not a patch; a newer
/// hint can arrive during a pull. Only a snapshot can move the applied rev.
fn live_reply(
    s: &mut Session,
    id: &str,
    call: RequestId,
    result: poo::LiveStateResult,
    operations: &HashMap<RequestId, Operation>,
) -> Commands {
    s.live.refresh = Refresh::Ready;
    if let Phase::Recovering(Recovery::Reset(reset)) = &mut s.phase {
        if live::session_id(&result.state) != id || result.opening <= 0 {
            s.fail_recovery(Fault::InvalidReply(Method::SessionLiveState));
            return vec![];
        }
        if s.opening != Some(result.opening) {
            // Nothing was attached by the reset. Start the new opening from zero.
            s.confirm(call, Some(result.opening), None, true);
            s.retire(Phase::Idle);
            return s.attach(id, true).into_iter().collect();
        }
        if Some(live::rev(&result.state)) < s.live.applied_rev() {
            s.fail_recovery(Fault::InvalidReply(Method::SessionLiveState));
            return vec![];
        }
        reset.snapshot = Some(result.state);
        return vec![request(
            Method::SessionAttach,
            poo::AttachParams {
                session_id: id.into(),
                after_seq: Some(reset.boundary.after_seq),
            },
        )];
    }
    let recovering = s.recovering();
    if s.opening == Some(result.opening)
        && live::session_id(&result.state) == id
        && Some(live::rev(&result.state)) >= s.live.applied_rev()
    {
        s.settings.observe_live(&result.state);
        s.live.replace(result.state);
        if !recovering {
            if s.fault == Some(Fault::InvalidReply(Method::SessionLiveState))
                || matches!(
                    s.fault,
                    Some(Fault::Refused {
                        method: Method::SessionLiveState,
                        ..
                    })
                )
            {
                s.fault = None;
            }
            return hinted_pull(operations, s, id).into_iter().collect();
        }
    }
    if recovering {
        s.block(id);
    }
    vec![]
}

fn history_refused_thinking(error: &ReplyError) -> bool {
    matches!(error, ReplyError::Server(server)
    if server.data.as_ref().is_some_and(|data| {
        data.code == "unknown_field"
            && data
                .detail
                .as_deref()
                .is_some_and(|detail| detail.contains("include_thinking"))
    }))
}

fn server_code(error: &ReplyError) -> Option<&str> {
    let ReplyError::Server(error) = error else {
        return None;
    };
    Some(&error.data.as_ref()?.code)
}

fn fault(method: Method, error: ReplyError) -> Fault {
    match error {
        ReplyError::Server(error) => Fault::Refused {
            method,
            code: error.data.map(|data| data.code),
        },
        ReplyError::Decode(_) => Fault::InvalidReply(method),
    }
}

fn hinted_pull(
    operations: &HashMap<RequestId, Operation>,
    s: &Session,
    id: &str,
) -> Option<Command> {
    let eligible = match s.live.refresh {
        Refresh::Ready => true,
        Refresh::TooLarge(attempted) => s.live.hinted_rev > attempted,
        _ => false,
    };
    (eligible
        && s.live.hinted_rev > s.live.applied_rev()
        && !pull_pending(operations, id, s.opening))
    .then(|| s.pull(id))
}

fn live_refused(
    s: &mut Session,
    id: &str,
    rev: Option<i64>,
    error: ReplyError,
    operations: &HashMap<RequestId, Operation>,
) -> Commands {
    s.live.fresh = false;
    s.live.refresh = match server_code(&error) {
        Some("busy") => Refresh::RetryDue,
        Some("live_state_too_large") => Refresh::TooLarge(rev),
        _ => Refresh::Refused,
    };
    if s.recovering() && s.live.refresh != Refresh::RetryDue {
        if matches!(s.phase, Phase::Recovering(Recovery::Reset(_))) {
            s.fail_recovery(fault(Method::SessionLiveState, error));
        } else {
            s.block(id);
        }
        return vec![];
    }
    s.fault = Some(fault(Method::SessionLiveState, error));
    hinted_pull(operations, s, id).into_iter().collect()
}
