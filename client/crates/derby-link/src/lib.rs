//! WebSocket I/O for the sans-IO Derby store. The caller owns the driver and
//! pumps it on its event loop; only the driver mutates the store.

mod driver;
mod machine;
#[cfg(not(target_arch = "wasm32"))]
mod native;
mod transfer;
#[cfg(target_arch = "wasm32")]
mod web;

pub use driver::{CallError, Driver, SubmitError, Ticket};
pub use machine::{Keepalive, State, Timer};
#[cfg(not(target_arch = "wasm32"))]
pub use native::{NativeLink, NativeTransfer};
#[cfg(target_arch = "wasm32")]
pub use web::{WebLink, WebTransfer};

use derby_state::submission::upload;
#[cfg(all(not(target_arch = "wasm32"), not(target_os = "ios")))]
pub type UploadFile = std::fs::File;
#[cfg(all(not(target_arch = "wasm32"), target_os = "ios"))]
pub struct UploadFile {
    pub file: std::fs::File,
    pub path: std::path::PathBuf,
}
#[cfg(target_arch = "wasm32")]
pub type UploadFile = web_sys::File;
pub type TransferResult<T> = Result<T, upload::Failure>;
pub type TransferTicket<T> = std::sync::mpsc::Receiver<TransferResult<T>>;

/// Submit without waiting for the server. The host must return the request
/// and its result to the driver; dropping the request signals interruption.
pub trait Transfer {
    fn upload(
        &self,
        request: upload::Request,
        file: Option<UploadFile>,
    ) -> std::sync::mpsc::Receiver<(upload::Request, TransferResult<upload::Metadata>)>;
    fn status(&self, id: &str) -> TransferTicket<upload::Metadata>;
    fn media(&self, id: &str) -> TransferTicket<Vec<u8>>;
}

use std::{
    collections::VecDeque,
    num::NonZeroUsize,
    sync::{Arc, Mutex},
    time::Duration,
};

#[cfg(not(target_arch = "wasm32"))]
pub type Waker = std::sync::mpsc::SyncSender<()>;
#[cfg(target_arch = "wasm32")]
pub type Waker = std::rc::Rc<dyn Fn()>;

const MAX_TEXT: usize = 16 * 1024 * 1024;

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Refusal {
    Http(u16),
    PolicyClose { code: u16, reason: String },
    UnverifiableUpgrade,
    Initialize(Option<String>),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Failure {
    Transport(String),
    Protocol(String),
    Overflow,
    MissedPong,
    HandshakeTimeout,
    Refused(Refusal),
    Unsupported { received: Option<i64> },
    Stopped,
}

pub struct Timing {
    pub handshake: Duration,
    pub backoff_base: Duration,
    pub backoff_cap: Duration,
    pub idle: Duration,
    pub pong: Duration,
}

impl Default for Timing {
    fn default() -> Self {
        Self {
            handshake: Duration::from_secs(15),
            backoff_base: Duration::from_millis(250),
            backoff_cap: Duration::from_secs(30),
            idle: Duration::from_secs(30),
            pong: Duration::from_secs(10),
        }
    }
}

#[derive(Debug)]
pub enum Outbound {
    Text(String),
    Ping([u8; 4]),
}

pub enum Inbound {
    Upgrading,
    Opened,
    Text(String),
    Pong([u8; 4]),
    Activity,
}

/// A fresh inbox per upgrade fences all callbacks from retired attempts.
#[derive(Clone)]
pub struct Inbox(Arc<Mutex<Receive>>);

struct Receive {
    upgrading: bool,
    opened: bool,
    frames: VecDeque<Inbound>,
    capacity: usize,
    failure: Option<Failure>,
    wake: Option<Waker>,
}

impl Receive {
    fn notify(&self) {
        if let Some(wake) = &self.wake {
            #[cfg(not(target_arch = "wasm32"))]
            let _ = wake.try_send(());
            #[cfg(target_arch = "wasm32")]
            wake();
        }
    }
}

impl Inbox {
    fn new(capacity: NonZeroUsize) -> Self {
        Self(Arc::new(Mutex::new(Receive {
            upgrading: false,
            opened: false,
            frames: VecDeque::new(),
            capacity: capacity.get(),
            failure: None,
            wake: None,
        })))
    }

    /// False seals the inbox. On overflow the triggering frame is retained in
    /// one extra slot, so the driver can drain the complete accepted prefix.
    pub fn push(&self, frame: Inbound) -> bool {
        let mut queue = self.0.lock().unwrap();
        if queue.failure.is_some() {
            return false;
        }
        // Send under the lock, so a woken consumer sees the admitted frame.
        queue.notify();
        match frame {
            Inbound::Upgrading => {
                queue.upgrading = true;
                return true;
            }
            Inbound::Opened => {
                queue.opened = true;
                return true;
            }
            _ => {}
        }
        if matches!(&frame, Inbound::Text(text) if text.len() > MAX_TEXT) {
            queue.failure = Some(Failure::Protocol("text frame too large".into()));
            return false;
        }
        queue.frames.push_back(frame);
        if queue.frames.len() > queue.capacity {
            queue.failure = Some(Failure::Overflow);
            false
        } else {
            true
        }
    }

    pub fn fail(&self, failure: Failure) {
        let mut queue = self.0.lock().unwrap();
        if queue.failure.is_none() {
            queue.failure = Some(failure);
            queue.notify();
        }
    }

    fn set_waker(&self, wake: Waker) {
        let mut queue = self.0.lock().unwrap();
        queue.wake = Some(wake);
        queue.notify();
    }

    /// Notify the driver that the transport can accept more output.
    pub fn notify_writable(&self) {
        self.0.lock().unwrap().notify();
    }

    fn failure(&self) -> Option<Failure> {
        self.0.lock().unwrap().failure.clone()
    }

    fn prefix_len(&self) -> usize {
        let queue = self.0.lock().unwrap();
        queue.frames.len() + usize::from(queue.upgrading) + usize::from(queue.opened)
    }

    fn pop(&self) -> Option<Inbound> {
        let mut queue = self.0.lock().unwrap();
        if std::mem::take(&mut queue.upgrading) {
            Some(Inbound::Upgrading)
        } else if std::mem::take(&mut queue.opened) {
            Some(Inbound::Opened)
        } else {
            queue.frames.pop_front()
        }
    }
}

/// Report `Upgrading` when the handshake begins and `Opened` on success.
/// Only the driver calls `open`, `send` and `close`. Once `writable` is true,
/// the next `send` can fail only on transport loss, not on queue capacity.
/// `close` retires all output for this attempt. A transport may still flush
/// frames it already accepted; never send them on a subsequent `open`.
pub trait Link {
    fn open(&mut self, inbox: Inbox) -> Result<(), Failure>;
    fn writable(&self) -> bool;
    fn send(&mut self, frame: Outbound) -> Result<(), Failure>;
    fn close(&mut self);
    fn supports_ping(&self) -> bool;
}

fn close_reason(code: u16, reason: String) -> Failure {
    if matches!(code, 1008 | 4401 | 4403 | 4404) {
        Failure::Refused(Refusal::PolicyClose { code, reason })
    } else {
        let suffix = if reason.is_empty() {
            String::new()
        } else {
            format!(": {reason}")
        };
        Failure::Transport(format!("WebSocket closed ({code}){suffix}"))
    }
}

#[cfg(all(test, not(target_arch = "wasm32")))]
mod tests;
