use crate::{Failure, Inbound, Inbox, Link, MAX_TEXT, Outbound, Refusal, close_reason};
use rune_core::task;
use std::{
    io::ErrorKind,
    net::{Shutdown, TcpStream, ToSocketAddrs},
    num::NonZeroUsize,
    ops::ControlFlow,
    sync::{
        Arc, Mutex,
        atomic::{AtomicBool, AtomicUsize, Ordering::*},
        mpsc::{self, SyncSender},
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

type Socket = WebSocket<MaybeTlsStream<TcpStream>>;
const DIAL: Duration = Duration::from_secs(10);
const READ_SLICE: Duration = Duration::from_millis(10);

pub struct NativeLink {
    endpoint: Url,
    test_owner: Option<HeaderValue>,
    capacity: NonZeroUsize,
    attempt: Option<Attempt>,
}

struct Attempt {
    control: Arc<Control>,
    tx: SyncSender<Outbound>,
}

#[derive(Default)]
struct Control {
    stopped: AtomicBool,
    queued: AtomicUsize,
    tcp: Mutex<Option<TcpStream>>,
}

impl Control {
    fn stop(&self) {
        self.stopped.store(true, Release);
        if let Some(tcp) = self.tcp.lock().unwrap().take() {
            let _ = tcp.shutdown(Shutdown::Both);
        }
    }
}

impl NativeLink {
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
        Ok(Self {
            endpoint,
            test_owner,
            capacity,
            attempt: None,
        })
    }
}

impl Link for NativeLink {
    fn open(&mut self, inbox: Inbox) -> Result<(), Failure> {
        self.close();
        let mut request = self
            .endpoint
            .as_str()
            .into_client_request()
            .map_err(protocol)?;
        if let Some(value) = self.test_owner.clone() {
            request.headers_mut().insert("x-test-owner", value);
        }
        let endpoint = self.endpoint.clone();
        let control = Arc::new(Control::default());
        let reader = control.clone();
        let (tx, rx) = mpsc::sync_channel(self.capacity.get());
        thread::Builder::new()
            .name("derby-link reader".into())
            .spawn(move || {
                let run = || -> Result<(), Failure> {
                    let socket =
                        Arc::new(Mutex::new(upgrade(&endpoint, request, &reader, &inbox)?));
                    let writer_socket = socket.clone();
                    let writer = reader.clone();
                    let writer_inbox = inbox.clone();
                    task::serve("derby-link writer", rx, move |frame| {
                        let result = {
                            let mut socket = writer_socket.lock().unwrap();
                            if writer.stopped.load(Acquire) {
                                return ControlFlow::Break(());
                            }
                            socket.send(match frame {
                                Outbound::Text(text) => Message::Text(text.into()),
                                Outbound::Ping(token) => Message::Ping(token.to_vec().into()),
                            })
                        };
                        writer.queued.fetch_sub(1, AcqRel);
                        if let Err(error) = result {
                            writer_inbox.fail(ws_failure(error));
                            writer.stop();
                            return ControlFlow::Break(());
                        }
                        ControlFlow::Continue(())
                    })
                    .map_err(transport)?;
                    if inbox.push(Inbound::Opened) {
                        read(&socket, &reader, &inbox)?;
                    }
                    Ok(())
                };
                if let Err(cause) = run() {
                    inbox.fail(cause);
                }
                reader.stop();
            })
            .map_err(transport)?;
        self.attempt = Some(Attempt { control, tx });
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

fn upgrade(
    url: &Url,
    request: Request<()>,
    control: &Control,
    inbox: &Inbox,
) -> Result<Socket, Failure> {
    let host = url.host_str().unwrap().trim_matches(['[', ']']);
    let port = url.port_or_known_default().unwrap();
    let deadline = Instant::now() + DIAL;
    let mut last = transport("no socket addresses");
    for addr in (host, port).to_socket_addrs().map_err(transport)? {
        let left = deadline.saturating_duration_since(Instant::now());
        if left.is_zero() || control.stopped.load(Acquire) {
            break;
        }
        let tcp = match TcpStream::connect_timeout(&addr, left) {
            Ok(tcp) => tcp,
            Err(error) => {
                last = transport(error);
                continue;
            }
        };
        tcp.set_nodelay(true).map_err(transport)?;
        tcp.set_read_timeout(Some(DIAL)).map_err(transport)?;
        tcp.set_write_timeout(Some(DIAL)).map_err(transport)?;
        {
            let mut slot = control.tcp.lock().unwrap();
            if control.stopped.load(Acquire) {
                return Err(Failure::Stopped);
            }
            *slot = Some(tcp.try_clone().map_err(transport)?);
        }
        if !inbox.push(Inbound::Upgrading) {
            return Err(Failure::Stopped);
        }
        let config = WebSocketConfig::default()
            .max_frame_size(Some(MAX_TEXT))
            .max_message_size(Some(MAX_TEXT));
        let (mut socket, _) = tungstenite::client_tls_with_config(request, tcp, Some(config), None)
            .map_err(|error| match error {
                HandshakeError::Failure(error) => ws_failure(error),
                HandshakeError::Interrupted(_) => Failure::HandshakeTimeout,
            })?;
        let tcp = match socket.get_mut() {
            MaybeTlsStream::Plain(tcp) => tcp,
            MaybeTlsStream::Rustls(tls) => &mut tls.sock,
            _ => unreachable!(),
        };
        tcp.set_read_timeout(Some(READ_SLICE)).map_err(transport)?;
        tcp.set_write_timeout(Some(DIAL)).map_err(transport)?;
        return Ok(socket);
    }
    Err(last)
}

fn read(socket: &Mutex<Socket>, control: &Control, inbox: &Inbox) -> Result<(), Failure> {
    while !control.stopped.load(Acquire) {
        // Tungstenite (and rustls underneath it) has one duplex codec. Let the
        // writer take it between bounded blocking reads. Tungstenite itself
        // also flushes automatic pong/close control replies from this codec.
        let result = socket.lock().unwrap().read();
        let frame = match result {
            Ok(Message::Text(text)) => Inbound::Text(text.to_string()),
            Ok(Message::Pong(payload)) => match payload.as_ref().try_into() {
                Ok(token) => Inbound::Pong(token),
                Err(_) => Inbound::Activity,
            },
            Ok(Message::Ping(_)) => Inbound::Activity,
            Ok(Message::Binary(_)) => return Err(protocol("binary frame")),
            Ok(Message::Close(frame)) => {
                let _ = socket.lock().unwrap().flush();
                return Err(close_reason(frame.map_or(1005, |f| f.code.into())));
            }
            Ok(Message::Frame(_)) => unreachable!(),
            Err(Error::Io(ref e))
                if matches!(e.kind(), ErrorKind::WouldBlock | ErrorKind::TimedOut) =>
            {
                if control.queued.load(Acquire) != 0 {
                    thread::sleep(Duration::from_millis(1));
                }
                continue;
            }
            Err(e) => return Err(ws_failure(e)),
        };
        if !inbox.push(frame) {
            break;
        }
        if control.queued.load(Acquire) != 0 {
            thread::yield_now();
        }
    }
    Ok(())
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
