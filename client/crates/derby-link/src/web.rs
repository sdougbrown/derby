use crate::{Failure, Inbound, Inbox, Link, Outbound, Refusal, close_reason};
use crate::{Transfer, TransferResult, TransferTicket, upload};
use std::{cell::Cell, num::NonZeroUsize, rc::Rc};
use wasm_bindgen::{JsCast, closure::Closure};
use web_sys::{CloseEvent, Event, MessageEvent, Url, WebSocket};

pub struct WebTransfer;

fn immediate<T>(value: T) -> std::sync::mpsc::Receiver<T> {
    let (tx, rx) = std::sync::mpsc::channel();
    let _ = tx.send(value);
    rx
}

impl Transfer for WebTransfer {
    fn upload(
        &self,
        request: upload::Request,
        _: Option<std::fs::File>,
    ) -> std::sync::mpsc::Receiver<(upload::Request, TransferResult<upload::Metadata>)> {
        immediate((request, Err(upload::Failure::NotImplementedOnWeb)))
    }
    fn status(&self, _: &str) -> TransferTicket<upload::Metadata> {
        immediate(Err(upload::Failure::NotImplementedOnWeb))
    }
    fn media(&self, _: &str) -> TransferTicket<Vec<u8>> {
        immediate(Err(upload::Failure::NotImplementedOnWeb))
    }
}

type Callback = Closure<dyn FnMut(Event)>;

pub struct WebLink {
    endpoint: String,
    high_water_bytes: NonZeroUsize,
    attempt: Option<Attempt>,
}

struct Attempt {
    socket: WebSocket,
    _callbacks: [Callback; 4],
}

impl WebLink {
    /// Resolve against the page origin, never a different host or a cleartext
    /// origin. The browser supplies the origin and cookies in the upgrade.
    pub fn new(path: &str, high_water_bytes: NonZeroUsize) -> Result<Self, Failure> {
        let location = web_sys::window()
            .ok_or_else(|| protocol("no browser window"))?
            .location();
        let origin = location
            .origin()
            .map_err(|_| protocol("no browser origin"))?;
        if !location
            .href()
            .ok()
            .and_then(|url| Url::new(&url).ok())
            .is_some_and(|page| page.username().is_empty() && page.password().is_empty())
        {
            return Err(protocol("page credentials are not allowed"));
        }
        let endpoint =
            Url::new_with_base(path, &origin).map_err(|_| protocol("invalid endpoint URL"))?;
        if endpoint.protocol() != "https:"
            || endpoint.origin() != origin
            || !endpoint.username().is_empty()
            || !endpoint.password().is_empty()
            || path.contains('#')
        {
            return Err(protocol(
                "expected a same-origin HTTPS URL without credentials or fragment",
            ));
        }
        let endpoint = format!(
            "wss://{}{}{}",
            endpoint.host(),
            endpoint.pathname(),
            endpoint.search()
        );
        Ok(Self {
            endpoint,
            high_water_bytes,
            attempt: None,
        })
    }
    pub fn endpoint(&self) -> &str {
        &self.endpoint
    }
}

impl Link for WebLink {
    fn open(&mut self, inbox: Inbox) -> Result<(), Failure> {
        self.close();
        inbox.push(Inbound::Upgrading);
        let socket = WebSocket::new(&self.endpoint)
            .map_err(|_| Failure::Refused(Refusal::UnverifiableUpgrade))?;
        let opened = Rc::new(Cell::new(false));
        let open = {
            let (inbox, opened) = (inbox.clone(), opened.clone());
            Closure::new(move |_: Event| {
                opened.set(true);
                inbox.push(Inbound::Opened);
            })
        };
        let message = {
            let (inbox, socket) = (inbox.clone(), socket.clone());
            Closure::new(move |event: Event| {
                let event = event.unchecked_into::<MessageEvent>();
                if let Some(text) = event.data().as_string() {
                    if inbox.push(Inbound::Text(text)) {
                        return;
                    }
                } else {
                    inbox.fail(protocol("binary frame"));
                }
                let _ = socket.close();
            })
        };
        let error = {
            let (inbox, opened) = (inbox.clone(), opened.clone());
            Closure::new(move |_: Event| {
                // The browser never exposes the failed upgrade's HTTP status.
                if !opened.get() {
                    inbox.fail(Failure::Refused(Refusal::UnverifiableUpgrade));
                }
            })
        };
        let close = Closure::new(move |event: Event| {
            inbox.fail(if opened.get() {
                let event = event.unchecked_into::<CloseEvent>();
                close_reason(event.code(), event.reason())
            } else {
                Failure::Refused(Refusal::UnverifiableUpgrade)
            });
        });
        socket.set_onopen(Some(open.as_ref().unchecked_ref()));
        socket.set_onmessage(Some(message.as_ref().unchecked_ref()));
        socket.set_onerror(Some(error.as_ref().unchecked_ref()));
        socket.set_onclose(Some(close.as_ref().unchecked_ref()));
        self.attempt = Some(Attempt {
            socket,
            _callbacks: [open, message, error, close],
        });
        Ok(())
    }

    fn writable(&self) -> bool {
        // The browser reports bytes, not queued frames. One bounded frame
        // can cross the high-water mark; no more are queued until it drains.
        self.attempt.as_ref().is_some_and(|a| {
            a.socket.ready_state() == WebSocket::OPEN
                && (a.socket.buffered_amount() as usize) < self.high_water_bytes.get()
        })
    }

    fn send(&mut self, frame: Outbound) -> Result<(), Failure> {
        let Outbound::Text(text) = frame else {
            return Err(protocol("browser WebSocket cannot send pings"));
        };
        let socket = &self
            .attempt
            .as_ref()
            .ok_or_else(|| Failure::Transport("no browser socket".into()))?
            .socket;
        if socket.ready_state() != WebSocket::OPEN {
            return Err(Failure::Transport("browser socket is closing".into()));
        }
        socket
            .send_with_str(&text)
            .map_err(|_| Failure::Transport("browser send failed".into()))
    }

    fn close(&mut self) {
        if let Some(Attempt { socket, _callbacks }) = self.attempt.take() {
            socket.set_onopen(None);
            socket.set_onmessage(None);
            socket.set_onerror(None);
            socket.set_onclose(None);
            // The browser can flush frames already handed to send_with_str.
            // They are in flight, with uncertain outcomes, on the old socket.
            let _ = socket.close();
        }
    }

    // Browsers answer WebSocket pings internally, but cannot initiate them.
    fn supports_ping(&self) -> bool {
        false
    }
}

impl Drop for WebLink {
    fn drop(&mut self) {
        self.close();
    }
}

fn protocol(message: &str) -> Failure {
    Failure::Protocol(message.into())
}
