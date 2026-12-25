//! Each host has one owner. Rune only sees complete, replaceable projections.
mod composer;
mod journal;
pub(crate) mod overview;
mod room;
pub(crate) mod run;
pub(crate) mod settings;
mod sidebar;
#[cfg(test)]
mod tests;
mod transcript;
#[cfg(target_arch = "wasm32")]
mod web;
#[cfg(target_arch = "wasm32")]
pub use web::LiveHost;
pub(crate) mod work;
pub(crate) mod worktrees;
use crate::model::Action;
use derby_link::{CallError, Driver, Link, Refusal, State, Ticket, Timing, Transfer};
use derby_state::Store;
use derby_wire::{CallResult, Method};
use journal::Journal;
#[cfg(not(target_arch = "wasm32"))]
pub use journal::state_root;
use rune::time::Instant;
use serde_json::json;
use std::{
    collections::{BTreeMap, BTreeSet},
    num::NonZeroUsize,
    sync::{Arc, mpsc},
    time::Duration,
};
#[cfg(not(target_arch = "wasm32"))]
use {
    derby_link::NativeLink,
    std::{path::PathBuf, sync::Mutex},
};

#[cfg(all(not(target_arch = "wasm32"), not(target_os = "ios")))]
pub(crate) type PickedFile = PathBuf;
#[cfg(target_os = "ios")]
#[derive(Clone)]
pub(crate) struct PickedFile {
    pub handle: rune::FileHandle,
    pub filename: Option<String>,
    pub media_type: Option<String>,
    pub release: Option<PathBuf>,
}
#[cfg(target_os = "ios")]
impl PickedFile {
    pub(crate) fn picked(handle: rune::FileHandle) -> Self {
        Self {
            handle,
            filename: None,
            media_type: None,
            release: None,
        }
    }

    pub(crate) fn captured(path: PathBuf, filename: String, media_type: String) -> Self {
        let handle = rune::FileHandle::from_path(path.clone()).with_mime(media_type.clone());
        Self {
            handle,
            filename: Some(filename),
            media_type: Some(media_type),
            release: Some(path),
        }
    }
}
#[cfg(target_os = "ios")]
impl Drop for PickedFile {
    fn drop(&mut self) {
        if let Some(path) = &self.release {
            let _ = std::fs::remove_file(path);
        }
    }
}
#[cfg(target_arch = "wasm32")]
pub(crate) type PickedFile = (
    derby_state::submission::upload::File,
    derby_link::UploadFile,
);

pub use derby_hosts::{HostDescriptor, HostId, HostKind};
const CAPACITY: NonZeroUsize = NonZeroUsize::new(128).unwrap();
#[cfg(not(target_arch = "wasm32"))]
fn native(host: &HostDescriptor) -> Result<NativeLink, &'static str> {
    host.validate().map_err(|_| "Invalid host")?;
    NativeLink::new(&host.endpoint, CAPACITY).map_err(|_| "Invalid endpoint")
}
#[derive(Debug, PartialEq, Eq, Clone, Copy, Default)]
pub enum Status {
    #[default]
    Connecting,
    Connected,
    Reconnecting,
    Refused(&'static str),
    Offline(&'static str),
}
impl Status {
    fn observe(self, state: &State) -> Self {
        match state {
            State::Attached { .. } => Self::Connected,
            State::BackingOff { .. } => Self::Reconnecting,
            State::Refused {
                reason: Refusal::Http(401 | 403),
            } => Self::Refused("Owner access required"),
            State::Refused {
                reason: Refusal::UnverifiableUpgrade,
            } => Self::Refused("Cannot verify WebSocket upgrade. Check tailnet access and reload."),
            State::Refused { .. } => Self::Refused("Host denied access"),
            State::Unsupported { .. } => Self::Refused("Unsupported protocol"),
            State::Stopped => Self::Offline("Connection closed"),
            _ if matches!(self, Self::Reconnecting | Self::Connected) => Self::Reconnecting,
            _ => Self::Connecting,
        }
    }
    pub fn label(self) -> String {
        match self {
            Self::Connecting => "Connecting".into(),
            Self::Connected => "Connected".into(),
            Self::Reconnecting => "Reconnecting".into(),
            Self::Refused(reason) => format!("Refused · {reason}"),
            Self::Offline(reason) => format!("Offline · {reason}"),
        }
    }
}
#[derive(Default)]
pub(crate) struct Snapshot {
    #[cfg(not(target_arch = "wasm32"))]
    through: u64,
    pub status: Status,
    pub catalog: Arc<sidebar::Catalog>,
    pub transcript: transcript::Projection,
    pub editor: composer::Editor,
    pub form: settings::Form,
    pub connection: Option<derby_state::Connection>,
    pub selected: Option<String>,
    pub notice: Option<String>,
    pub blocked: Option<&'static str>,
    pub new_project: Option<String>,
    /// The `derby.avenor` capability this connection advertised.
    pub avenor: Option<derby_wire::AvenorCapability>,
    /// The `derby.node` capability this connection advertised.
    pub node: Option<derby_wire::NodeCapability>,
    /// The `derby.harness` capability this connection advertised.
    pub harness: Option<derby_wire::HarnessCapability>,
    /// The `derby.room` capability this connection advertised.
    pub room: Option<derby_wire::RoomCapability>,
    /// The room list catalog for this host.
    pub room_catalog: derby_state::RoomCatalogState,
    /// The room currently watched on this host.
    pub watched_room: Option<derby_state::WatchedRoom>,
    /// Latest terminal send outcomes per room.
    pub room_send_outcomes: BTreeMap<String, derby_state::RoomSendOutcome>,
    /// The selected session's capabilities.
    pub caps: Option<derby_wire::derby::SessionCapsResult>,
    /// The node-info state for this host.
    pub node_info: Option<derby_state::NodeInfoState>,
    /// The harness model catalog states for this host, keyed by harness name.
    pub harness_models: BTreeMap<String, derby_state::HarnessModelsState>,
    /// The harness quota usage state for this host.
    pub harness_usage: Option<derby_state::HarnessUsageState>,
    /// The connected host's poo model catalog.
    pub poo_models: Vec<derby_wire::poo::ModelInfo>,
    /// Whether the lazy new-session creation is in flight.
    pub creating_session: bool,
    /// Why the last lazy new-session creation failed.
    pub create_error: Option<String>,
    /// Whether the lazy new-room creation is in flight.
    pub creating_room: bool,
    /// Why the last lazy new-room creation failed.
    pub room_create_error: Option<String>,
    /// Whether a mid-session promotion to a multi-agent session is in flight.
    pub promoting_room: bool,
    /// Why the last mid-session promotion failed.
    pub room_promote_error: Option<String>,
    /// Monotonic counter incremented on each new promotion failure.
    pub room_promote_error_seq: u64,
    /// ID of the room created by the most recent completed create/promote flow.
    pub last_created_room_id: Option<String>,
}
/// One lazy room creation with its first prompt and per-message targets.
pub struct RoomCreateAndSend {
    pub name: String,
    pub working_dir: String,
    pub heads: Vec<derby_wire::derby::RoomHeadSpec>,
    pub max_depth: Option<i64>,
    pub max_auto: Option<i64>,
    pub parallel_fanout: bool,
    pub prompt: String,
    pub targets: Vec<String>,
}

enum Input {
    Request(work::Request),
    Settings(crate::settings::Request),
    Edit(String, String, Vec<crate::draft::SavedPill>),
    Compose(String, crate::draft::Request, Vec<PickedFile>),
    Answer(
        crate::transcript::Answer,
        derby_state::Connection,
        serde_json::Value,
    ),
    Action(Action),
    RefreshModels,
    RefreshNode,
    RefreshHarnessModels {
        harness: String,
        refresh: bool,
    },
    RefreshHarnessUsage(bool),
    Room(room::Request),
    AutoTitle(String, String),
    Visible(bool),
    #[cfg(not(target_arch = "wasm32"))]
    Stop,
}

// A single-slot mailbox keeps slow frames from retaining a queue of old transcripts.
#[cfg(not(target_arch = "wasm32"))]
#[derive(Clone, Default)]
struct Mailbox(Arc<Mutex<Option<Snapshot>>>);
#[cfg(not(target_arch = "wasm32"))]
impl Mailbox {
    fn publish(&self, snapshot: Snapshot, notify: &impl Fn()) {
        let old = self.0.lock().unwrap().replace(snapshot);
        drop(old);
        notify()
    }
}
#[cfg(not(target_arch = "wasm32"))]
struct Port {
    rx: mpsc::Receiver<Input>,
    wake: mpsc::Receiver<()>,
    signal: mpsc::SyncSender<()>,
    out: Mailbox,
}
#[cfg(not(target_arch = "wasm32"))]
pub struct LiveHost {
    sent: std::cell::Cell<u64>,
    visible: std::cell::Cell<bool>,
    pub descriptor: HostDescriptor,
    tx: mpsc::Sender<Input>,
    signal: mpsc::SyncSender<()>,
    out: Mailbox,
}
#[cfg(not(target_arch = "wasm32"))]
impl LiveHost {
    fn start(
        descriptor: HostDescriptor,
        root: PathBuf,
        notify: impl Fn() + Send + 'static,
    ) -> Self {
        let (host, port) = Self::channels(descriptor.clone());
        std::thread::spawn(move || {
            let start = || {
                let link = native(&descriptor)?;
                let transfer = link.transfer().map_err(|_| "Transfers unavailable")?;
                run(
                    link,
                    transfer,
                    &descriptor,
                    root,
                    &port,
                    SIDEBAR_REFRESH_EVERY,
                    &notify,
                )
            };
            if let Err(reason) = start() {
                port.out.publish(
                    Snapshot {
                        status: Status::Offline(reason),
                        ..Default::default()
                    },
                    &notify,
                )
            }
        });
        host
    }
    fn channels(descriptor: HostDescriptor) -> (Self, Port) {
        let (signal, wake) = mpsc::sync_channel(1);
        let (tx, rx) = mpsc::channel();
        let out = Mailbox::default();
        (
            Self {
                descriptor,
                sent: Default::default(),
                visible: std::cell::Cell::new(true),
                tx,
                signal: signal.clone(),
                out: out.clone(),
            },
            Port {
                rx,
                wake,
                signal,
                out,
            },
        )
    }
    fn send(&self, input: Input) {
        if self.tx.send(input).is_ok() {
            self.sent.set(self.sent.get() + 1);
        }
        let _ = self.signal.try_send(());
    }
    pub(crate) fn take(&self) -> Option<Snapshot> {
        // A snapshot from before the last key press must not unlock a pending send.
        self.out
            .0
            .try_lock()
            .ok()?
            .take()
            .filter(|s| s.through >= self.sent.get() || matches!(s.status, Status::Offline(_)))
    }
}
impl LiveHost {
    pub(crate) fn action(&self, a: Action) {
        self.send(Input::Action(a))
    }
    pub(crate) fn settings(&self, r: crate::settings::Request) {
        self.send(Input::Settings(r))
    }
    pub(crate) fn refresh_models(&self) {
        self.send(Input::RefreshModels)
    }
    pub(crate) fn refresh_node(&self) {
        self.send(Input::RefreshNode)
    }
    pub(crate) fn refresh_harness_models(&self, harness: impl Into<String>, refresh: bool) {
        self.send(Input::RefreshHarnessModels {
            harness: harness.into(),
            refresh,
        })
    }
    pub(crate) fn refresh_harness_usage(&self, refresh: bool) {
        self.send(Input::RefreshHarnessUsage(refresh))
    }
    pub(crate) fn edit(&self, id: String, text: String, pills: Vec<crate::draft::SavedPill>) {
        self.send(Input::Edit(id, text, pills))
    }
    pub(crate) fn compose(&self, id: String, req: crate::draft::Request, files: Vec<PickedFile>) {
        self.send(Input::Compose(id, req, files))
    }
    pub(crate) fn auto_title(&self, id: String, title: String) {
        self.send(Input::AutoTitle(id, title))
    }
    pub(crate) fn set_visible(&self, visible: bool) {
        if self.visible.replace(visible) != visible {
            self.send(Input::Visible(visible));
        }
    }
    pub(crate) fn visible(&self) -> bool {
        self.visible.get()
    }
    pub(crate) fn answer(&self, a: crate::transcript::Answer, s: &Snapshot) {
        if let (Some(c), Some(id)) = (s.connection, s.transcript.request(&a.ask_id)) {
            self.send(Input::Answer(a, c, id))
        }
    }
}
#[cfg(not(target_arch = "wasm32"))]
impl Drop for LiveHost {
    fn drop(&mut self) {
        self.send(Input::Stop)
    }
}
#[derive(Default)]
pub struct HostManager(BTreeMap<HostId, LiveHost>);
impl HostManager {
    #[cfg(not(target_arch = "wasm32"))]
    pub fn connect(
        &mut self,
        descriptor: HostDescriptor,
        root: PathBuf,
        notify: impl Fn() + Send + 'static,
    ) -> &LiveHost {
        self.0
            .entry(descriptor.id.clone())
            .or_insert_with(|| LiveHost::start(descriptor, root, notify))
    }
    pub fn host(&self, id: &HostId) -> Option<&LiveHost> {
        self.0.get(id)
    }
}

pub(crate) const SIDEBAR_REFRESH_EVERY: Duration = Duration::from_secs(15);
type Core<L> = Driver<L, Box<dyn Fn() -> Duration>, fn() -> u64>;
#[cfg(not(target_arch = "wasm32"))]
fn run<L: Link, T: Transfer>(
    link: L,
    transfer: T,
    host: &HostDescriptor,
    root: PathBuf,
    port: &Port,
    refresh_every: Duration,
    notify: &impl Fn(),
) -> Result<(), &'static str> {
    let mut store = Store::default();
    let journal = Journal::open(&root, host, &mut store).map_err(|_| "Cannot open host state")?;
    let mut pump = pump(
        link,
        transfer,
        store,
        journal,
        port.signal.clone(),
        refresh_every,
    )?;
    while let Some((snapshot, deadline)) = pump(&port.rx)? {
        port.out.publish(snapshot, notify);
        match deadline {
            Some(due) => {
                let _ = port
                    .wake
                    .recv_timeout(due.saturating_duration_since(Instant::now()));
            }
            None => {
                let _ = port.wake.recv();
            }
        }
    }
    Ok(())
}

type Step = Result<Option<(Snapshot, Option<Instant>)>, &'static str>;
fn pump<L: Link, T: Transfer>(
    link: L,
    transfer: T,
    store: Store,
    mut journal: Journal,
    signal: derby_link::Waker,
    refresh_every: Duration,
) -> Result<impl FnMut(&mpsc::Receiver<Input>) -> Step, &'static str> {
    let start = Instant::now();
    let mut driver: Core<L> = Driver::new(
        link,
        store,
        Timing::default(),
        CAPACITY,
        Box::new(move || start.elapsed()),
        || getrandom::u64().unwrap_or_default(),
    );
    driver.set_waker(signal);
    let mut status = Status::Connecting;
    let mut sidebar = sidebar::Sidebar::default();
    let mut room = room::Room::default();
    let mut composer = composer::Composer::new()?;
    let mut models_refresh: Option<Ticket> = None;
    let mut poo_models: Vec<derby_wire::poo::ModelInfo> = Vec::new();
    #[cfg(not(target_arch = "wasm32"))]
    let mut through = 0;
    let mut metadata = std::collections::BTreeSet::new();
    let mut visible = true;
    let mut refresh_due: Option<Duration> = None;
    let mut active_runs = BTreeSet::new();
    Ok(move |rx: &mpsc::Receiver<Input>| {
        driver.pump();
        composer.complete(&mut driver);
        if let Some(notice) = composer.notice.take() {
            sidebar.notice = Some(notice);
        }
        if let Some(ticket) = models_refresh.take() {
            match ticket.result.try_recv() {
                Ok(Ok(CallResult::ModelsList(result))) => {
                    poo_models = result.models.unwrap_or_default();
                    let _ = driver.dispatch(|s, _| ((), s.refresh_settings()));
                }
                Ok(Ok(_)) => {}
                Ok(Err(CallError::Server(error))) => {
                    sidebar.notice = Some(format!("Could not refresh models: {}", error.message));
                }
                Ok(Err(_)) => sidebar.notice = Some("Could not refresh models.".into()),
                Err(mpsc::TryRecvError::Empty) => models_refresh = Some(ticket),
                Err(mpsc::TryRecvError::Disconnected) => {}
            }
        }
        let previous = status;
        status = status.observe(driver.state());
        if previous != status && status == Status::Connected {
            metadata.clear();
            sidebar.connect();
            room.connect(&mut driver);
            active_runs.clear();
            refresh_due = visible.then(|| start.elapsed() + refresh_every);
            if models_refresh.is_none() {
                match driver.request(Method::ModelsList, json!({"refresh": false})) {
                    Ok(ticket) => models_refresh = Some(ticket),
                    Err(_) => sidebar.notice = Some("Could not load models.".into()),
                }
            }
        } else if status != Status::Connected {
            active_runs.clear();
            refresh_due = None;
            models_refresh = None;
            if sidebar.creating {
                sidebar.fail_create("Connection lost before the session became ready.".into());
            }
            room.disconnect();
        }
        #[cfg(not(target_arch = "wasm32"))]
        let mut stop = false;
        for input in rx.try_iter() {
            #[cfg(not(target_arch = "wasm32"))]
            {
                through += 1;
            }
            match input {
                #[cfg(not(target_arch = "wasm32"))]
                Input::Stop => stop = true,
                Input::Request(request) => request.submit(&mut driver),
                Input::Settings(req) => {
                    if !settings::submit(&mut driver, req) {
                        sidebar.notice = Some("Cannot change settings right now".into())
                    }
                }
                Input::Edit(id, text, pills) => {
                    journal.edit().drafts.insert(id.clone(), text);
                    journal.edit().draft_pills.insert(id, pills);
                }
                Input::Compose(id, req, files) => {
                    sidebar.notice = composer
                        .submit(&mut driver, &mut journal, &id, req, files)
                        .err()
                        .map(String::from);
                }
                Input::Answer(a, c, id) => {
                    use crate::transcript::Decision;
                    let decision = match a.decision {
                        Decision::Allow => "allow",
                        Decision::Deny => "deny",
                    };
                    let ok = driver.dispatch(|store, _| {
                        let cmd = store.answer(
                            c,
                            &a.session_id,
                            &a.ask_id,
                            &id,
                            derby_wire::poo::AskResult {
                                decision: decision.into(),
                                message: None,
                            },
                        );
                        (cmd.is_some(), cmd.into_iter().collect())
                    });
                    if ok != Ok(true) {
                        sidebar.notice = Some("Permission no longer available".into())
                    }
                }
                Input::Action(Action::Stop(id)) if status == Status::Connected => {
                    if let Err(reason) = composer.stop(&mut driver, &id) {
                        sidebar.notice = Some(reason);
                    }
                }
                Input::Action(a) if status == Status::Connected => sidebar.action(a, &mut journal),
                Input::Action(Action::CreateAndSend { .. }) => {
                    sidebar.fail_create("Not connected.".into())
                }
                Input::Action(_) => sidebar.notice = Some("Not connected".into()),
                Input::RefreshModels if status == Status::Connected => {
                    if models_refresh.is_none() {
                        match driver.request(Method::ModelsList, json!({"refresh": true})) {
                            Ok(ticket) => models_refresh = Some(ticket),
                            Err(_) => sidebar.notice = Some("Could not refresh models.".into()),
                        }
                    }
                }
                Input::RefreshModels => {}
                Input::RefreshNode if status == Status::Connected => {
                    if driver
                        .request(Method::NodeInfo, json!({"refresh": true}))
                        .is_err()
                    {
                        sidebar.notice = Some("Could not refresh node info.".into());
                    }
                }
                Input::RefreshNode => {}
                Input::RefreshHarnessModels { harness, refresh } if status == Status::Connected => {
                    if driver
                        .dispatch(|s, _| {
                            let command = s.request_harness_models(&harness, refresh);
                            ((), command.into_iter().collect())
                        })
                        .is_err()
                    {
                        sidebar.notice = Some("Could not refresh harness models.".into());
                    }
                }
                Input::RefreshHarnessModels { .. } => {}
                Input::RefreshHarnessUsage(refresh) if status == Status::Connected => {
                    if driver
                        .dispatch(|s, _| {
                            let command = s.request_harness_usage(refresh);
                            ((), command.into_iter().collect())
                        })
                        .is_err()
                    {
                        sidebar.notice = Some("Could not refresh harness usage.".into());
                    }
                }
                Input::RefreshHarnessUsage(_) => {}
                Input::Room(request) if status == Status::Connected => {
                    if room.submit(&mut driver, request).is_err() {
                        sidebar.notice = Some("Could not update rooms.".into());
                    }
                }
                Input::Room(request) => {
                    sidebar.notice = Some("Not connected".into());
                    room.fail_request(&mut driver, &request, "Not connected.".into());
                }
                Input::AutoTitle(id, title) if status == Status::Connected => {
                    sidebar.auto_title(id, title)
                }
                Input::AutoTitle(..) => {}
                Input::Visible(now_visible) => {
                    if visible != now_visible {
                        visible = now_visible;
                        if visible {
                            if status == Status::Connected {
                                sidebar.refresh();
                                refresh_due = Some(start.elapsed() + refresh_every);
                            }
                        } else {
                            refresh_due = None;
                        }
                    }
                }
            }
        }
        if status == Status::Connected {
            let now = start.elapsed();
            let current: BTreeSet<String> = driver.store().active_run_ids().into_iter().collect();
            let settled: BTreeSet<String> = driver.store().settled_run_ids().into_iter().collect();
            if active_runs.iter().any(|id| settled.contains(id)) {
                sidebar.refresh();
            }
            active_runs.retain(|id| !settled.contains(id));
            active_runs.extend(current);
            if visible {
                let due = *refresh_due.get_or_insert(now + refresh_every);
                if now >= due {
                    sidebar.refresh();
                    refresh_due = Some(now + refresh_every);
                }
            } else {
                refresh_due = None;
            }
            sidebar.drive(&mut driver, &mut journal, &mut composer);
            room.drive(&mut driver);
            let _ = driver
                .dispatch(|s, _| ((), s.refresh_history(start.elapsed()).into_iter().collect()));
            if let Some(id) = journal.saved().selected.as_deref() {
                transcript::fetch_metadata(&mut driver, id, &mut metadata);
            }
        }
        journal
            .flush(&mut driver)
            .map_err(|_| "Cannot save host state")?;
        #[cfg(not(target_arch = "wasm32"))]
        if stop {
            return Ok(None);
        }
        if status == Status::Connected {
            composer.start(&mut driver, &journal, &transfer)
        }
        let selected = journal.saved().selected.clone();
        if status == Status::Connected
            && let Some(id) = selected.as_deref()
        {
            let _ = driver.dispatch(|s, c| ((), s.focus_runs(c, id).into_iter().collect()));
        }
        let session = selected.as_ref().and_then(|id| driver.store().session(id));
        let blocked = session.and_then(|s| {
            if s.locked() {
                Some("Session locked")
            } else if s.closed() {
                Some("Session closed")
            } else if !s.subscribed() {
                Some("Session not attached")
            } else {
                None
            }
        });
        let transcript = session.map(transcript::project).unwrap_or_default();
        let caps = selected
            .as_ref()
            .and_then(|id| driver.store().session_caps(id));
        let editor = selected
            .as_ref()
            .map(|id| composer.project(driver.store(), id, &journal, transcript.active))
            .unwrap_or_default();
        let snapshot = Snapshot {
            status,
            #[cfg(not(target_arch = "wasm32"))]
            through,
            avenor: driver.store().avenor(),
            node: driver.store().node_capability(),
            harness: driver.store().harness(),
            room: driver.store().room_capability(),
            room_catalog: driver.store().room_catalog().clone(),
            watched_room: driver.store().watched_room().cloned(),
            room_send_outcomes: driver.store().room_send_outcomes().clone(),
            caps,
            node_info: driver.store().node_info_state().cloned(),
            harness_models: driver.store().harness_models_map().clone(),
            harness_usage: driver.store().harness_usage_state().cloned(),
            poo_models: poo_models.clone(),
            creating_session: sidebar.creating,
            create_error: sidebar.create_error.clone(),
            creating_room: room.creating,
            room_create_error: room.create_error.clone(),
            promoting_room: room.promoting,
            room_promote_error: room.promote_error.clone(),
            room_promote_error_seq: room.promote_error_seq,
            last_created_room_id: driver.store().last_created_room().1.map(str::to_owned),
            form: selected
                .as_ref()
                .map(|id| settings::project(driver.store(), id, &composer.actions))
                .unwrap_or_default(),
            selected,
            blocked,
            new_project: journal.saved().new_project.clone(),
            catalog: sidebar.catalog.clone(),
            transcript,
            editor,
            connection: driver.connection(),
            notice: sidebar.notice.clone(),
        };
        let mut deadline = driver
            .next_deadline()
            .into_iter()
            .chain(composer.deadline(start.elapsed()))
            .chain(
                sidebar
                    .deadline()
                    .map(|due| due.saturating_duration_since(Instant::now())),
            )
            .chain(
                driver
                    .store()
                    .history_deadline()
                    .map(|due| due.max(start.elapsed() + Duration::from_millis(10))),
            )
            .min();
        if status == Status::Connected
            && visible
            && let Some(due) = refresh_due
        {
            deadline = Some(deadline.map_or(due, |current| current.min(due)));
        }
        let deadline = deadline.map(|due| start + due);
        Ok(Some((snapshot, deadline)))
    })
}
