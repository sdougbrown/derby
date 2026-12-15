use crate::{Failure, Inbound, Inbox, Link, MAX_TEXT, Outbound, Refusal, close_reason};
use rune_core::task;
use std::{
    cell::Cell,
    io::{self, ErrorKind, Read, Write},
    net::{TcpStream, ToSocketAddrs},
    num::NonZeroUsize,
    ops::ControlFlow,
    sync::{
        Arc,
        atomic::{AtomicBool, AtomicUsize, Ordering::*},
        mpsc::{self, Receiver, SyncSender},
    },
    thread,
    time::{Duration, Instant},
};
use tungstenite::{
    Error, Message, WebSocket,
    client::IntoClientRequest,
    handshake::HandshakeError,
    http::{HeaderValue, Request},
    protocol::WebSocketConfig,
    stream::MaybeTlsStream,
};
use url::{Host, Url};

mod transfer;
pub use transfer::NativeTransfer;

trait Stream: Read + Write + Send {}
impl<S: Read + Write + Send> Stream for S {}

type Socket<'a> = WebSocket<MaybeTlsStream<BudgetedRead<'a, Box<dyn Stream>>>>;
const DIAL: Duration = Duration::from_secs(10);
const IO_IDLE: Duration = Duration::from_millis(2);
const IO_BATCH: usize = 16;
const READ_BYTES: usize = 64 * 1024;

struct BudgetedRead<'a, S> {
    stream: S,
    remaining: &'a Cell<usize>,
}

impl<S: Read> Read for BudgetedRead<'_, S> {
    fn read(&mut self, buf: &mut [u8]) -> io::Result<usize> {
        let left = self.remaining.get();
        if left == 0 && !buf.is_empty() {
            return Err(ErrorKind::WouldBlock.into());
        }
        let len = buf.len().min(left);
        let read = self.stream.read(&mut buf[..len])?;
        self.remaining.set(left - read);
        Ok(read)
    }
}

impl<S: Write> Write for BudgetedRead<'_, S> {
    fn write(&mut self, buf: &[u8]) -> io::Result<usize> {
        self.stream.write(buf)
    }

    fn flush(&mut self) -> io::Result<()> {
        self.stream.flush()
    }
}

#[derive(Clone)]
enum Endpoint {
    Tcp(Url),
    #[cfg(unix)]
    Unix(std::path::PathBuf),
}

impl Endpoint {
    fn parse(address: &str, test: bool) -> Result<Self, Failure> {
        #[cfg(unix)]
        if !test && let Some(path) = address.strip_prefix("unix:") {
            // This is a literal filesystem path. URL parsing would normalize
            // dot segments and escape spaces, potentially dialing another file.
            if !path.starts_with('/')
                || path[1..].split('/').any(|s| matches!(s, "" | "." | ".."))
                || path.contains(['?', '#'])
                || path.contains(char::is_control)
            {
                return Err(protocol("expected unix:/absolute/path"));
            }
            return Ok(Self::Unix(path.into()));
        }
        let endpoint = Url::parse(address).map_err(protocol)?;
        let loopback = match endpoint.host() {
            Some(Host::Ipv4(ip)) => ip.is_loopback(),
            Some(Host::Ipv6(ip)) => ip.is_loopback(),
            _ => false,
        };
        if !(if test {
            endpoint.scheme() == "ws" && loopback
        } else {
            endpoint.scheme() == "wss"
        }) || endpoint.host().is_none()
            || !endpoint.username().is_empty()
            || endpoint.password().is_some()
            || endpoint.fragment().is_some()
        {
            return Err(protocol(
                "expected a WSS URL without credentials or fragment (WS requires explicit numeric loopback test mode)",
            ));
        }
        Ok(Self::Tcp(endpoint))
    }

    fn request_url(&self) -> &str {
        match self {
            Self::Tcp(url) => url.as_str(),
            #[cfg(unix)]
            Self::Unix(_) => "ws://localhost/ws",
        }
    }

    fn connect(
        &self,
        control: &Control,
        deadline: Instant,
        mode: Mode,
    ) -> Result<Box<dyn Stream>, Failure> {
        match self {
            Self::Tcp(url) => {
                let tcp = connect(url, control, deadline)?;
                match mode {
                    Mode::WebSocket => {
                        tcp.set_nodelay(true).map_err(transport)?;
                        tcp.set_nonblocking(true).map_err(transport)?;
                    }
                    Mode::Transfer(timeout) => {
                        tcp.set_read_timeout(Some(timeout)).map_err(transport)?;
                        tcp.set_write_timeout(Some(timeout)).map_err(transport)?;
                    }
                }
                Ok(Box::new(tcp))
            }
            #[cfg(unix)]
            Self::Unix(path) => {
                let socket = std::os::unix::net::UnixStream::connect(path).map_err(transport)?;
                match mode {
                    Mode::WebSocket => socket.set_nonblocking(true).map_err(transport)?,
                    Mode::Transfer(timeout) => {
                        socket.set_read_timeout(Some(timeout)).map_err(transport)?;
                        socket.set_write_timeout(Some(timeout)).map_err(transport)?;
                    }
                }
                Ok(Box::new(socket))
            }
        }
    }
}

enum Mode {
    WebSocket,
    Transfer(Duration),
}

pub struct NativeLink {
    endpoint: Endpoint,
    test_owner: Option<HeaderValue>,
    capacity: NonZeroUsize,
    dial_busy: Arc<AtomicBool>,
    attempt: Option<Attempt>,
}

struct Attempt {
    control: Arc<Control>,
    tx: SyncSender<Outbound>,
    owner: thread::Thread,
}

#[derive(Default)]
struct Control {
    stopped: AtomicBool,
    queued: AtomicUsize,
}

impl Control {
    fn stop(&self) {
        self.stopped.store(true, Release);
    }
}

impl NativeLink {
    /// Open a `wss://` endpoint or, on Unix, `unix:/absolute/path` to an
    /// owner-only derbyd socket. Unix endpoints are not available on the web.
    pub fn new(endpoint: &str, capacity: NonZeroUsize) -> Result<Self, Failure> {
        Self::endpoint(endpoint, capacity, false, None)
    }

    /// Only for the disposable loopback test host. Never sends this header on TLS links.
    #[doc(hidden)]
    pub fn for_loopback_test(
        endpoint: &str,
        capacity: NonZeroUsize,
        owner: Option<&str>,
    ) -> Result<Self, Failure> {
        let owner = owner
            .map(HeaderValue::from_str)
            .transpose()
            .map_err(protocol)?;
        Self::endpoint(endpoint, capacity, true, owner)
    }

    fn endpoint(
        address: &str,
        capacity: NonZeroUsize,
        test: bool,
        test_owner: Option<HeaderValue>,
    ) -> Result<Self, Failure> {
        Ok(Self {
            endpoint: Endpoint::parse(address, test)?,
            test_owner,
            capacity,
            dial_busy: Arc::default(),
            attempt: None,
        })
    }
}

impl Link for NativeLink {
    fn open(&mut self, inbox: Inbox) -> Result<(), Failure> {
        self.close();
        let mut request = self
            .endpoint
            .request_url()
            .into_client_request()
            .map_err(protocol)?;
        if let Some(value) = self.test_owner.clone() {
            request.headers_mut().insert("x-test-owner", value);
        }
        let endpoint = self.endpoint.clone();
        let control = Arc::new(Control::default());
        let io_control = control.clone();
        let attempt_inbox = inbox.clone();
        let dial_busy = self.dial_busy.clone();
        let (tx, rx) = mpsc::sync_channel(self.capacity.get());
        let (to_owner, from_dispatcher) = mpsc::sync_channel(self.capacity.get());
        let owner = thread::Builder::new()
            .name("derby-link socket".into())
            .spawn(move || {
                let run = || -> Result<(), Failure> {
                    let deadline = Instant::now() + DIAL;
                    let worker = io_control.clone();
                    let stream = dial(&io_control, dial_busy, deadline, move |deadline| {
                        endpoint.connect(&worker, deadline, Mode::WebSocket)
                    })?;
                    let read_budget = Cell::new(0);
                    let socket =
                        upgrade(stream, request, &io_control, &inbox, deadline, &read_budget)?;
                    if inbox.push(Inbound::Opened) {
                        drive_socket(socket, &io_control, &inbox, &from_dispatcher, &read_budget)?;
                    }
                    Ok(())
                };
                if let Err(cause) = run() {
                    inbox.fail(cause);
                }
                io_control.stop();
            })
            .map_err(transport)?;
        let owner = owner.thread().clone();
        let wake = owner.clone();
        let dispatcher = control.clone();
        if let Err(error) = task::serve("derby-link dispatch", rx, move |frame| {
            if dispatcher.stopped.load(Acquire) || to_owner.try_send(frame).is_err() {
                return ControlFlow::Break(());
            }
            wake.unpark();
            ControlFlow::Continue(())
        }) {
            let cause = transport(error);
            attempt_inbox.fail(cause.clone());
            control.stop();
            owner.unpark();
            return Err(cause);
        }
        self.attempt = Some(Attempt { control, tx, owner });
        Ok(())
    }

    fn writable(&self) -> bool {
        self.attempt.as_ref().is_some_and(|a| {
            !a.control.stopped.load(Acquire) && a.control.queued.load(Acquire) < self.capacity.get()
        })
    }

    fn send(&mut self, frame: Outbound) -> Result<(), Failure> {
        let a = self
            .attempt
            .as_ref()
            .ok_or_else(|| transport("no writer"))?;
        a.control.queued.fetch_add(1, AcqRel);
        a.tx.try_send(frame).map_err(|err| {
            a.control.queued.fetch_sub(1, AcqRel);
            transport(err)
        })
    }

    fn close(&mut self) {
        if let Some(attempt) = self.attempt.take() {
            attempt.control.stop();
            attempt.owner.unpark();
        }
    }

    fn supports_ping(&self) -> bool {
        true
    }
}

impl Drop for NativeLink {
    fn drop(&mut self) {
        self.close();
    }
}

fn dial<S: Send + 'static>(
    control: &Control,
    busy: Arc<AtomicBool>,
    deadline: Instant,
    work: impl FnOnce(Instant) -> Result<S, Failure> + Send + 'static,
) -> Result<S, Failure> {
    // The system resolver is not cancellable. Bound the owner's wait and
    // allow at most one stranded resolver per link across attempts.
    if busy.swap(true, AcqRel) {
        return Err(transport("previous address lookup still running"));
    }
    let (send, result) = mpsc::sync_channel(1);
    let worker = busy.clone();
    if let Err(error) = thread::Builder::new()
        .name("derby-link dial".into())
        .spawn(move || {
            let outcome = work(deadline);
            worker.store(false, Release);
            // If the owner stopped or timed out, the unclaimed socket is dropped.
            let _ = send.send(outcome);
        })
    {
        busy.store(false, Release);
        return Err(transport(error));
    }
    loop {
        let left = remaining(control, deadline)?;
        match result.recv_timeout(left.min(IO_IDLE)) {
            Ok(outcome) => {
                remaining(control, deadline)?;
                return outcome;
            }
            Err(mpsc::RecvTimeoutError::Timeout) => {}
            Err(error) => return Err(transport(error)),
        }
    }
}

fn remaining(control: &Control, deadline: Instant) -> Result<Duration, Failure> {
    if control.stopped.load(Acquire) {
        return Err(Failure::Stopped);
    }
    let left = deadline.saturating_duration_since(Instant::now());
    if left.is_zero() {
        return Err(Failure::HandshakeTimeout);
    }
    Ok(left)
}

fn connect(url: &Url, control: &Control, deadline: Instant) -> Result<TcpStream, Failure> {
    let host = url.host_str().unwrap().trim_matches(['[', ']']);
    let port = url.port_or_known_default().unwrap();
    let mut last = transport("no socket addresses");
    for addr in (host, port).to_socket_addrs().map_err(transport)? {
        let left = remaining(control, deadline)?;
        match TcpStream::connect_timeout(&addr, left.min(Duration::from_secs(3))) {
            Ok(tcp) => return Ok(tcp),
            Err(error) => last = transport(error),
        }
    }
    Err(last)
}

fn upgrade<'a>(
    stream: Box<dyn Stream>,
    request: Request<()>,
    control: &Control,
    inbox: &Inbox,
    deadline: Instant,
    read_budget: &'a Cell<usize>,
) -> Result<Socket<'a>, Failure> {
    remaining(control, deadline)?;
    if !inbox.push(Inbound::Upgrading) {
        return Err(Failure::Stopped);
    }
    let config = WebSocketConfig::default()
        .max_frame_size(Some(MAX_TEXT))
        .max_message_size(Some(MAX_TEXT));
    read_budget.set(READ_BYTES);
    let stream = BudgetedRead {
        stream,
        remaining: read_budget,
    };
    let mut upgrade = tungstenite::client_tls_with_config(request, stream, Some(config), None);
    loop {
        match upgrade {
            Ok((socket, _)) => {
                remaining(control, deadline)?;
                return Ok(socket);
            }
            Err(HandshakeError::Failure(error)) => return Err(ws_failure(error)),
            Err(HandshakeError::Interrupted(cursor)) => {
                thread::park_timeout(remaining(control, deadline)?.min(IO_IDLE));
                remaining(control, deadline)?;
                read_budget.set(READ_BYTES);
                upgrade = cursor.handshake();
            }
        }
    }
}

fn drive_socket<S: Read + Write>(
    mut socket: WebSocket<S>,
    control: &Control,
    inbox: &Inbox,
    outbound: &Receiver<Outbound>,
    read_budget: &Cell<usize>,
) -> Result<(), Failure> {
    // A flush owns its queue slot until actual progress, including while the
    // nonblocking codec buffers it. Only one application frame is in the codec.
    let mut writing_since: Option<Instant> = None;
    while !control.stopped.load(Acquire) && inbox.failure().is_none() {
        // A codec read can consume many continuation frames without returning
        // a message. Yield below the codec and resume its partial frame later.
        read_budget.set(READ_BYTES);
        let mut progress = false;
        for _ in 0..IO_BATCH {
            if control.stopped.load(Acquire) || inbox.failure().is_some() {
                return Ok(());
            }
            if writing_since.is_none() {
                let frame = match outbound.try_recv() {
                    Ok(frame) => frame,
                    Err(mpsc::TryRecvError::Empty) => break,
                    Err(mpsc::TryRecvError::Disconnected) => return Ok(()),
                };
                pending(socket.write(match frame {
                    Outbound::Text(text) => Message::Text(text.into()),
                    Outbound::Ping(token) => Message::Ping(token.to_vec().into()),
                }))?;
                writing_since = Some(Instant::now());
                progress = true;
            }
            if pending(socket.flush())? {
                control.queued.fetch_sub(1, AcqRel);
                inbox.notify_writable();
                writing_since = None;
                progress = true;
            } else {
                break;
            }
        }
        for _ in 0..IO_BATCH {
            if control.stopped.load(Acquire) || inbox.failure().is_some() {
                return Ok(());
            }
            let frame = match socket.read() {
                Ok(Message::Text(text)) => Inbound::Text(text.to_string()),
                Ok(Message::Pong(payload)) => match payload.as_ref().try_into() {
                    Ok(token) => Inbound::Pong(token),
                    Err(_) => Inbound::Activity,
                },
                Ok(Message::Ping(_)) => Inbound::Activity,
                Ok(Message::Binary(_)) => return Err(protocol("binary frame")),
                Ok(Message::Close(frame)) => {
                    let cause = frame.map_or_else(
                        || close_reason(1005, String::new()),
                        |f| close_reason(f.code.into(), f.reason.to_string()),
                    );
                    // Publish the peer decision before flushing its auto-reply;
                    // no queued app write may replace it with SendAfterClosing.
                    inbox.fail(cause);
                    let _ = socket.flush();
                    return Ok(());
                }
                Ok(Message::Frame(_)) => unreachable!(),
                Err(Error::Io(ref e)) if e.kind() == ErrorKind::WouldBlock => break,
                Err(e) => return Err(ws_failure(e)),
            };
            if !inbox.push(frame) {
                return Ok(());
            }
            progress = true;
        }
        if writing_since.is_some_and(|started| started.elapsed() >= DIAL) {
            return Err(transport("WebSocket write stalled"));
        }
        if !progress && read_budget.get() != 0 {
            thread::park_timeout(IO_IDLE);
        }
    }
    Ok(())
}

fn pending(result: Result<(), Error>) -> Result<bool, Failure> {
    match result {
        Ok(()) => Ok(true),
        Err(Error::Io(ref e)) if e.kind() == ErrorKind::WouldBlock => Ok(false),
        Err(error) => Err(ws_failure(error)),
    }
}

fn ws_failure(error: Error) -> Failure {
    match error {
        Error::Http(response) => Failure::Refused(Refusal::Http(response.status().as_u16())),
        Error::Tls(_) => Failure::Refused(Refusal::UnverifiableUpgrade),
        Error::Io(ref io) if io.get_ref().is_some_and(|e| e.is::<rustls::Error>()) => {
            Failure::Refused(Refusal::UnverifiableUpgrade)
        }
        Error::Protocol(tungstenite::error::ProtocolError::ResetWithoutClosingHandshake) => {
            transport(error)
        }
        Error::Protocol(_) | Error::Capacity(_) | Error::Utf8(_) | Error::AttackAttempt => {
            protocol(error)
        }
        _ => transport(error),
    }
}

fn protocol(e: impl std::fmt::Display) -> Failure {
    Failure::Protocol(e.to_string())
}
fn transport(e: impl std::fmt::Display) -> Failure {
    Failure::Transport(e.to_string())
}

#[cfg(test)]
#[path = "native_tests.rs"]
mod tests;

#[cfg(all(test, unix))]
mod unix_tests;
