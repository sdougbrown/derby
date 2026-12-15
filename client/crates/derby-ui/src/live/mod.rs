//! Each host has one owner. Rune only sees complete, replaceable projections.
mod composer;
mod journal;
pub(crate) mod settings;
mod sidebar;
#[cfg(test)]
mod tests;
mod transcript;
use crate::model::Action;
use derby_link::{Driver, Link, NativeLink, Refusal, State, Timing, Transfer};
use derby_state::Store;
use journal::Journal;
pub use journal::state_root;
use std::{
    collections::BTreeMap,
    num::NonZeroUsize,
    path::PathBuf,
    sync::{Arc, Mutex, mpsc},
    time::{Duration, Instant},
};

pub type HostId = String;
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum HostKind {
    Local,
    Remote,
}
#[derive(Clone, Debug)]
pub struct HostDescriptor {
    pub id: HostId,
    pub kind: HostKind,
    pub name: String,
    pub endpoint: String,
    pub identity: Option<String>,
}
const CAPACITY: NonZeroUsize = NonZeroUsize::new(128).unwrap();
impl HostDescriptor {
    fn native(&self) -> Result<NativeLink, &'static str> {
        let prefix = match self.kind {
            HostKind::Local => "unix:/",
            HostKind::Remote => "wss://",
        };
        if self.id.trim().is_empty() || !self.endpoint.starts_with(prefix) {
            return Err("Invalid host");
        }
        NativeLink::new(&self.endpoint, CAPACITY).map_err(|_| "Invalid endpoint")
    }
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
}
enum Input {
    Settings(crate::settings::Request),
    Edit(String, String),
    Compose(String, crate::draft::Request, Vec<PathBuf>),
    Answer(
        crate::transcript::Answer,
        derby_state::Connection,
        serde_json::Value,
    ),
    Action(Action),
    Stop,
}

// A single-slot mailbox keeps slow frames from retaining a queue of old transcripts.
#[derive(Clone, Default)]
struct Mailbox(Arc<Mutex<Option<Snapshot>>>);
impl Mailbox {
    fn publish(&self, snapshot: Snapshot, notify: &impl Fn()) {
        let old = self.0.lock().unwrap().replace(snapshot);
        drop(old);
        notify()
    }
}
struct Port {
    rx: mpsc::Receiver<Input>,
    wake: mpsc::Receiver<()>,
    signal: mpsc::SyncSender<()>,
    out: Mailbox,
}
pub struct LiveHost {
    sent: std::cell::Cell<u64>,
    pub descriptor: HostDescriptor,
    tx: mpsc::Sender<Input>,
    signal: mpsc::SyncSender<()>,
    out: Mailbox,
}
impl LiveHost {
    fn start(
        descriptor: HostDescriptor,
        root: PathBuf,
        notify: impl Fn() + Send + 'static,
    ) -> Self {
        let (host, port) = Self::channels(descriptor.clone());
        std::thread::spawn(move || {
            let start = || {
                let link = descriptor.native()?;
                let transfer = link.transfer().map_err(|_| "Transfers unavailable")?;
                run(link, transfer, &descriptor, root, &port, &notify)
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
    pub(crate) fn action(&self, a: Action) {
        self.send(Input::Action(a))
    }
    pub(crate) fn settings(&self, r: crate::settings::Request) {
        self.send(Input::Settings(r))
    }
    pub(crate) fn edit(&self, id: String, text: String) {
        self.send(Input::Edit(id, text))
    }
    pub(crate) fn compose(&self, id: String, req: crate::draft::Request, files: Vec<PathBuf>) {
        self.send(Input::Compose(id, req, files))
    }
    pub(crate) fn answer(&self, a: crate::transcript::Answer, s: &Snapshot) {
        if let (Some(c), Some(id)) = (s.connection, s.transcript.request(&a.ask_id)) {
            self.send(Input::Answer(a, c, id))
        }
    }
}
impl Drop for LiveHost {
    fn drop(&mut self) {
        self.send(Input::Stop)
    }
}
#[derive(Default)]
pub struct HostManager(BTreeMap<HostId, LiveHost>);
impl HostManager {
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

type Core<L> = Driver<L, Box<dyn Fn() -> Duration>, fn() -> u64>;
fn run<L: Link, T: Transfer>(
    link: L,
    transfer: T,
    host: &HostDescriptor,
    root: PathBuf,
    port: &Port,
    notify: &impl Fn(),
) -> Result<(), &'static str> {
    let mut store = Store::default();
    let mut journal =
        Journal::open(&root, host, &mut store).map_err(|_| "Cannot open host state")?;
    let start = Instant::now();
    let mut driver: Core<L> = Driver::new(
        link,
        store,
        Timing::default(),
        CAPACITY,
        Box::new(move || start.elapsed()),
        || getrandom::u64().unwrap_or_default(),
    );
    driver.set_waker(port.signal.clone());
    let mut status = Status::Connecting;
    let mut sidebar = sidebar::Sidebar::default();
    let mut composer = composer::Composer::new()?;
    let mut through = 0;
    let mut metadata = std::collections::BTreeSet::new();
    loop {
        driver.pump();
        composer.complete(&mut driver);
        let previous = status;
        status = status.observe(driver.state());
        if previous != status && status == Status::Connected {
            metadata.clear();
            sidebar.connect()
        }
        let mut stop = false;
        for input in port.rx.try_iter() {
            through += 1;
            match input {
                Input::Stop => stop = true,
                Input::Settings(req) => {
                    if !settings::submit(&mut driver, req) {
                        sidebar.notice = Some("Cannot change settings right now".into())
                    }
                }
                Input::Edit(id, text) => {
                    journal.edit().drafts.insert(id, text);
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
                Input::Action(a) if status == Status::Connected => sidebar.action(a, &mut journal),
                Input::Action(_) => sidebar.notice = Some("Not connected".into()),
            }
        }
        if status == Status::Connected {
            sidebar.drive(&mut driver, &mut journal);
            if let Some(id) = journal.saved().selected.as_deref() {
                transcript::fetch_metadata(&mut driver, id, &mut metadata);
            }
        }
        journal
            .flush(&mut driver)
            .map_err(|_| "Cannot save host state")?;
        if stop {
            return Ok(());
        }
        if status == Status::Connected {
            composer.start(&mut driver, &journal, &transfer)
        }
        let selected = journal.saved().selected.clone();
        let session = selected.as_ref().and_then(|id| driver.store().session(id));
        let blocked = session.and_then(|s| {
            if s.locked() {
                Some("Session locked")
            } else if !s.subscribed() {
                Some("Session not attached")
            } else {
                None
            }
        });
        let transcript = session.map(transcript::project).unwrap_or_default();
        let editor = selected
            .as_ref()
            .map(|id| composer.project(driver.store(), id, &journal, transcript.active))
            .unwrap_or_default();
        port.out.publish(
            Snapshot {
                status,
                through,
                form: selected
                    .as_ref()
                    .map(|id| settings::project(driver.store(), id, &composer.actions))
                    .unwrap_or_default(),
                selected,
                blocked,
                catalog: sidebar.catalog.clone(),
                transcript,
                editor,
                connection: driver.connection(),
                notice: sidebar.notice.clone(),
            },
            notify,
        );
        match driver
            .next_deadline()
            .into_iter()
            .chain(composer.deadline(start.elapsed()))
            .min()
        {
            Some(due) => {
                let _ = port.wake.recv_timeout(due.saturating_sub(start.elapsed()));
            }
            None => {
                let _ = port.wake.recv();
            }
        }
    }
}
