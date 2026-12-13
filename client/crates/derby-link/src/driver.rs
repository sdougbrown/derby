use crate::{
    Failure, Inbound, Inbox, Link, MAX_TEXT, Outbound, Refusal, State, Timer, Timing,
    machine::{self, Effect, Event},
};
use derby_state::{Command, Connection, Store};
use derby_wire::{
    CallResult, Incoming, Method, PendingCalls, ReplyError, RequestId, WireError, poo,
};
use rune_core::machine::Seq;
use serde_json::{Value, json};
use std::{
    collections::HashMap,
    num::NonZeroUsize,
    sync::mpsc::{self, Receiver, Sender},
    time::Duration,
    vec::IntoIter,
};

#[derive(Debug, PartialEq, Eq)]
pub enum SubmitError {
    Busy,
    NotAttached,
    ManagedMethod,
    FrameTooLarge,
}

#[derive(Debug)]
pub enum CallError {
    Server(poo::Error),
    InvalidReply(String),
    Disconnected(Failure),
}

type Outcome = Result<CallResult, CallError>;

/// One completion. A disconnect leaves the operation's outcome uncertain.
#[derive(Debug)]
pub struct Ticket {
    pub connection: Connection,
    pub id: RequestId,
    pub result: Receiver<Outcome>,
}

struct AttemptCalls {
    connection: Connection,
    calls: PendingCalls,
    tickets: HashMap<RequestId, Sender<Outcome>>,
}

pub struct Driver<L: Link, C: Fn() -> Duration, R: FnMut() -> u64> {
    link: L,
    clock: C,
    random: R,
    timing: Timing,
    capacity: NonZeroUsize,
    seq: Seq,
    state: State,
    store: Store,
    inbox: Option<Inbox>,
    attempt_calls: Option<AttemptCalls>,
    commands: IntoIter<Command>,
    ping: Option<[u8; 4]>,
}

impl<L: Link, C: Fn() -> Duration, R: FnMut() -> u64> Driver<L, C, R> {
    pub fn new(
        link: L,
        store: Store,
        timing: Timing,
        capacity: NonZeroUsize,
        clock: C,
        random: R,
    ) -> Self {
        let mut seq = Seq::new();
        let state = machine::connecting(&mut seq, 0, clock(), &timing);
        let mut driver = Self {
            link,
            clock,
            random,
            timing,
            capacity,
            seq,
            state,
            store,
            inbox: None,
            attempt_calls: None,
            commands: Vec::new().into_iter(),
            ping: None,
        };
        driver.dial();
        driver
    }

    pub fn state(&self) -> &State {
        &self.state
    }
    pub fn store(&self) -> &Store {
        &self.store
    }
    pub fn connection(&self) -> Option<Connection> {
        self.attempt_calls.as_ref().map(|s| s.connection)
    }

    /// Register and queue one caller-owned request. `Busy` has no store or wire effects.
    pub fn request(&mut self, method: Method, params: Value) -> Result<Ticket, SubmitError> {
        if matches!(
            method,
            Method::Initialize
                | Method::SessionAttach
                | Method::SessionLoad
                | Method::PermissionAsk
        ) {
            return Err(SubmitError::ManagedMethod);
        }
        self.admit()?;
        let s = self.attempt_calls.as_mut().unwrap();
        if s.tickets.len() == self.capacity.get() {
            return Err(SubmitError::Busy);
        }
        // Verify size before allocating the ID; reserve room for the envelope.
        if params.to_string().len() > MAX_TEXT - 128 {
            return Err(SubmitError::FrameTooLarge);
        }
        let id = s.calls.register(method);
        let connection = s.connection;
        let (send, result) = mpsc::channel();
        s.tickets.insert(id, send);
        self.store.sent(connection, id, method, &params);
        self.send(Outbound::Text(request(id, method, params)));
        Ok(Ticket {
            connection,
            id,
            result,
        })
    }

    /// Execute a store action only once its command batch can start. This is
    /// also the entry point for attach, load, and answering an opaque ask.
    pub fn dispatch<T>(
        &mut self,
        action: impl FnOnce(&mut Store, Connection) -> (T, Vec<Command>),
    ) -> Result<T, SubmitError> {
        self.admit()?;
        let (result, commands) = action(
            &mut self.store,
            self.attempt_calls.as_ref().unwrap().connection,
        );
        self.commands = commands.into_iter();
        self.flush();
        Ok(result)
    }

    fn admit(&self) -> Result<(), SubmitError> {
        if !matches!(self.state, State::Attached { .. })
            || self.inbox.as_ref().and_then(Inbox::failure).is_some()
        {
            return Err(SubmitError::NotAttached);
        }
        if self.commands.len() != 0 || self.ping.is_some() || !self.link.writable() {
            return Err(SubmitError::Busy);
        }
        Ok(())
    }

    /// Process a bounded slice of transport work and the clock. A caller with
    /// a scheduled wake can also deliver the exact timer via `wake`.
    pub fn pump(&mut self) {
        self.pump_observed(|_, _| {});
    }

    /// Observe received text before decoding or reducing it. The observation
    /// is scoped to this pump call and includes an accepted overflow prefix.
    pub fn pump_observed(&mut self, mut observe: impl FnMut(Connection, &str)) {
        const SLICE: usize = 64;
        for i in 0..SLICE.saturating_add(self.capacity.get()).saturating_add(3) {
            if let Some(cause) = self.inbox.as_ref().and_then(Inbox::failure) {
                let reply_failure = self.drain(&mut observe);
                let cause = match cause {
                    Failure::Refused(_) | Failure::Unsupported { .. } => cause,
                    _ => reply_failure.unwrap_or(cause),
                };
                self.advance(Event::Failed(cause));
                return;
            }
            if i >= SLICE && !self.keepalive_due() {
                break;
            }
            self.flush();
            if self.inbox.as_ref().and_then(Inbox::failure).is_some() {
                continue;
            }
            if self.commands.len() != 0 {
                break;
            }
            if matches!(self.state, State::Attaching(_))
                && !self
                    .store
                    .has_pending_attach(self.attempt_calls.as_ref().unwrap().connection)
            {
                self.advance(Event::Attached {
                    ping: self.link.supports_ping(),
                });
            }
            let Some(frame) = self.inbox.as_ref().and_then(Inbox::pop) else {
                break;
            };
            match frame {
                Inbound::Upgrading => self.advance(Event::Upgrading),
                Inbound::Opened => self.advance(Event::Opened),
                Inbound::Activity => self.advance(Event::Activity),
                Inbound::Pong(token) => {
                    self.advance(Event::Pong(token));
                    if matches!(
                        self.state,
                        State::Attached {
                            keepalive: crate::Keepalive::Idle(_),
                            ..
                        }
                    ) {
                        self.ping = None;
                    }
                }
                Inbound::Text(text) => {
                    self.advance(Event::Activity);
                    match self.receive(&text, &mut observe) {
                        Ok(commands) => self.commands = commands.into_iter(),
                        Err(cause) => {
                            self.advance(Event::Failed(cause));
                            return;
                        }
                    }
                }
            }
        }
        if let Some(t) = self.state.timer()
            && (self.clock)() >= t.due
        {
            if let State::Attached { keepalive, .. } = self.state {
                let cause =
                    matches!(keepalive, crate::Keepalive::Pong(_)).then_some(Failure::MissedPong);
                if !self.inbox.as_ref().unwrap().at_idle_deadline(cause) {
                    return;
                }
            }
            self.advance(Event::Timer(t));
        }
    }

    fn keepalive_due(&self) -> bool {
        matches!(self.state, State::Attached { .. })
            && self.state.timer().is_some_and(|t| (self.clock)() >= t.due)
    }

    /// Ignore retired timers; otherwise process queued replies before the wake.
    pub fn wake(&mut self, timer: Timer) {
        if self.state.timer() == Some(timer) && (self.clock)() >= timer.due {
            self.pump();
        }
    }

    pub fn stop(&mut self) {
        if let Some(inbox) = &self.inbox {
            inbox.fail(Failure::Stopped);
        }
        let _ = self.drain(&mut |_, _| {});
        self.advance(Event::Stop);
    }

    fn drain(&mut self, observe: &mut impl FnMut(Connection, &str)) -> Option<Failure> {
        let mut terminal = None;
        while let Some(frame) = self.inbox.as_ref().and_then(Inbox::pop) {
            if let Inbound::Text(text) = frame
                // Nothing emitted during a drain may reach this socket or the next.
                && let Err(cause @ (Failure::Unsupported { .. } | Failure::Refused(_))) =
                    self.receive(&text, observe)
            {
                terminal.get_or_insert(cause);
            }
        }
        terminal
    }

    fn advance(&mut self, event: Event) {
        for effect in machine::step(
            &mut self.state,
            &mut self.seq,
            event,
            (self.clock)(),
            &self.timing,
            &mut self.random,
        ) {
            match effect {
                Effect::Dial => self.dial(),
                Effect::Initialize => {
                    self.attempt_calls = Some(AttemptCalls {
                        connection: self.store.connected(),
                        calls: PendingCalls::default(),
                        tickets: HashMap::new(),
                    });
                    self.commands = vec![Store::initialize(
                        "derby".into(),
                        env!("CARGO_PKG_VERSION").into(),
                    )]
                    .into_iter();
                }
                Effect::Ping(token) => self.ping = Some(token),
                Effect::Retire(cause) => {
                    if let Some(inbox) = self.inbox.take() {
                        inbox.fail(cause.clone());
                    }
                    self.link.close();
                    self.commands = Vec::new().into_iter();
                    self.ping = None;
                    if let Some(s) = self.attempt_calls.take() {
                        self.store.disconnected(s.connection);
                        for (_, ticket) in s.tickets {
                            let _ = ticket.send(Err(CallError::Disconnected(cause.clone())));
                        }
                    }
                }
            }
        }
    }

    fn dial(&mut self) {
        let inbox = Inbox::new(self.capacity);
        if let Err(cause) = self.link.open(inbox.clone()) {
            inbox.fail(cause);
        }
        self.inbox = Some(inbox);
    }

    fn flush(&mut self) {
        while self.link.writable() && self.inbox.as_ref().and_then(Inbox::failure).is_none() {
            let frame = if let Some(token) = self.ping.take() {
                Outbound::Ping(token)
            } else {
                let Some(command) = self.commands.next() else {
                    break;
                };
                let s = self.attempt_calls.as_mut().unwrap();
                Outbound::Text(match command {
                    Command::Answer(response) => response.to_string(),
                    Command::Request { method, .. } => {
                        let id = s.calls.register(method);
                        self.store.sent_command(s.connection, id, &command);
                        let Command::Request { params, .. } = command else {
                            unreachable!()
                        };
                        request(id, method, params)
                    }
                })
            };
            self.send(frame);
        }
    }

    fn send(&mut self, frame: Outbound) {
        let result = if matches!(&frame, Outbound::Text(text) if text.len() > MAX_TEXT) {
            Err(Failure::Protocol("text frame too large".into()))
        } else {
            self.link.send(frame)
        };
        if let Err(cause) = result {
            self.inbox.as_ref().unwrap().fail(cause);
        }
    }

    fn receive(
        &mut self,
        text: &str,
        observe: &mut impl FnMut(Connection, &str),
    ) -> Result<Vec<Command>, Failure> {
        let Some(s) = self.attempt_calls.as_mut() else {
            return Ok(vec![]);
        };
        observe(s.connection, text);
        let frame = Incoming::decode(text).map_err(protocol)?;
        let Incoming::Response(response) = frame else {
            return Ok(self.store.incoming(s.connection, frame));
        };
        let reply = s.calls.resolve(response).map_err(protocol)?;
        let initializing = reply.method == Method::Initialize;
        if initializing {
            match &reply.outcome {
                Ok(_) => {}
                Err(ReplyError::Decode(WireError::UnsupportedProtocolVersion { received })) => {
                    return Err(Failure::Unsupported {
                        received: Some(*received),
                    });
                }
                Err(ReplyError::Decode(error)) => return Err(protocol(error)),
                Err(ReplyError::Server(error)) => {
                    let code = error.data.as_ref().map(|data| data.code.clone());
                    return Err(
                        if error.code == -32001
                            || code.as_deref() == Some("protocol_version_unsupported")
                        {
                            Failure::Unsupported { received: None }
                        } else {
                            Failure::Refused(Refusal::Initialize(code))
                        },
                    );
                }
            }
        }
        let ticket = s.tickets.remove(&reply.id);
        let outcome = ticket.as_ref().map(|_| match &reply.outcome {
            Ok(result) => Ok(result.clone()),
            Err(ReplyError::Server(error)) => Err(CallError::Server(error.clone())),
            Err(ReplyError::Decode(error)) => Err(CallError::InvalidReply(error.to_string())),
        });
        let establishes = matches!(
            reply.method,
            Method::SessionAttach
                | Method::SessionLoad
                | Method::SessionCreate
                | Method::SessionFork
        ) && reply.outcome.is_ok();
        let commands = self.store.reply(s.connection, reply);
        let subscribed = establishes && self.store.has_subscription(s.connection);
        if let Some((ticket, outcome)) = ticket.zip(outcome) {
            let _ = ticket.send(outcome);
        }
        if initializing {
            self.advance(Event::Initialized);
        }
        if subscribed {
            self.advance(Event::Subscribed);
        }
        Ok(commands)
    }
}

impl<L: Link, C: Fn() -> Duration, R: FnMut() -> u64> Drop for Driver<L, C, R> {
    fn drop(&mut self) {
        self.stop();
    }
}

fn protocol(error: impl std::fmt::Display) -> Failure {
    Failure::Protocol(error.to_string())
}

fn request(id: RequestId, method: Method, params: Value) -> String {
    json!({"jsonrpc":"2.0", "id":id, "method":method.name(), "params":params}).to_string()
}
