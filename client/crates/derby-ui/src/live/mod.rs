//! Each host has one owner. Rune only sees complete, replaceable projections.
mod journal;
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
    pub status: Status,
}
enum Input {
    Stop,
}

// A single-slot mailbox keeps slow frames from retaining a queue of old transcripts.
#[derive(Clone, Default)]
struct Mailbox(Arc<Mutex<Option<Snapshot>>>);
impl Mailbox {
    fn publish(&self, snapshot: Snapshot, notify: &impl Fn()) {
        let old = self.0.lock().unwrap().replace(snapshot);
        if old.is_none() {
            notify()
        }
    }
}
struct Port {
    rx: mpsc::Receiver<Input>,
    wake: mpsc::Receiver<()>,
    signal: mpsc::SyncSender<()>,
    out: Mailbox,
}
pub struct LiveHost {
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
        let _ = self.tx.send(input);
        let _ = self.signal.try_send(());
    }
    pub(crate) fn take(&self) -> Option<Snapshot> {
        self.out.0.try_lock().ok()?.take()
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
    _transfer: T,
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
    loop {
        driver.pump();
        status = status.observe(driver.state());
        let mut stop = false;
        for input in port.rx.try_iter() {
            match input {
                Input::Stop => stop = true,
            }
        }
        journal
            .flush(&mut driver)
            .map_err(|_| "Cannot save host state")?;
        if stop {
            return Ok(());
        }
        port.out.publish(Snapshot { status }, notify);
        match driver.next_deadline() {
            Some(due) => {
                let _ = port.wake.recv_timeout(due.saturating_sub(start.elapsed()));
            }
            None => {
                let _ = port.wake.recv();
            }
        }
    }
}
