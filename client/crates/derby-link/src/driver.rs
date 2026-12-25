use crate::{
    Failure, Inbound, Inbox, Link, MAX_TEXT, Outbound, Refusal, State, Timer, Timing, Waker,
    machine::{self, Effect, Event},
};
use derby_state::{Command, Connection, Store, submission};
use derby_wire::{
    CallResult, Incoming, Method, PendingCalls, Reply, ReplyError, RequestId, WireError, poo,
};
use rune_core::machine::Seq;
use serde_json::{Value, json};
use std::{
    collections::{HashMap, VecDeque},
    num::NonZeroUsize,
    sync::mpsc::{self, Receiver, Sender},
    time::Duration,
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
    Server(Box<poo::Error>),
    InvalidReply(String),
    ReplyTimeout,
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
    replies: HashMap<RequestId, (Method, Duration)>,
    deferred_submissions: VecDeque<Command>,
}

struct Deadline {
    at: Duration,
    timer: Option<Timer>,
    remaining: usize,
}

const REPLY_TIMEOUT: Duration = Duration::from_secs(30);
const PERSIST_TIMEOUT: Duration = Duration::from_secs(30);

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
    commands: VecDeque<Command>,
    submission_effects: Vec<submission::Effect>,
    pending_persistence: HashMap<String, (submission::Record, Duration)>,
    ping: Option<[u8; 4]>,
    deadline: Option<Deadline>,
    waker: Option<Waker>,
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
            commands: VecDeque::new(),
            submission_effects: Vec::new(),
            pending_persistence: HashMap::new(),
            ping: None,
            deadline: None,
            waker: None,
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
    pub fn fail_room_send(&mut self, room_id: &str, message: String) {
        self.store.fail_room_send(room_id, message);
    }
    pub fn connection(&self) -> Option<Connection> {
        self.attempt_calls.as_ref().map(|s| s.connection)
    }

    /// Signal that a pump may make progress. Coalesce notifications and
    /// schedule timer wakes separately. Browser callbacks must not reenter.
    pub fn set_waker(&mut self, waker: Waker) {
        if let Some(inbox) = &self.inbox {
            inbox.set_waker(waker.clone());
        }
        self.waker = Some(waker);
    }

    /// Register and queue one caller-owned request. Dispatch input through
    /// `Store::send_input` instead. `Busy` has no store or wire effects.
    pub fn request(&mut self, method: Method, params: Value) -> Result<Ticket, SubmitError> {
        if matches!(
            method,
            Method::Initialize
                | Method::SessionAttach
                | Method::SessionLoad
                | Method::PermissionAsk
                | Method::RunPrompt
                | Method::RunMessage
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
        s.replies
            .insert(id, (method, (self.clock)().saturating_add(REPLY_TIMEOUT)));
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
    /// Unjournaled input requests are rejected; other commands in the batch still run.
    pub fn dispatch<T>(
        &mut self,
        action: impl FnOnce(&mut Store, Connection) -> (T, Vec<Command>),
    ) -> Result<T, SubmitError> {
        self.admit()?;
        let (result, mut commands) = action(
            &mut self.store,
            self.attempt_calls.as_ref().unwrap().connection,
        );
        let count = commands.len();
        commands.retain(|command| {
            !matches!(
                command,
                Command::Request {
                    method: Method::RunPrompt | Method::RunMessage,
                    ..
                }
            )
        });
        let rejected = count != commands.len();
        self.enqueue(commands, false);
        self.flush();
        if rejected {
            Err(SubmitError::ManagedMethod)
        } else {
            Ok(result)
        }
    }

    /// Effects for the host's durable submission journal, in reducer order.
    pub fn take_submission_effects(&mut self) -> Vec<submission::Effect> {
        std::mem::take(&mut self.submission_effects)
    }

    /// Deliver the host's persistence acknowledgment even during backpressure or EOF.
    pub fn submission_persisted(&mut self, id: &str) {
        self.pending_persistence
            .retain(|_, (record, _)| record.persistence_id() != id);
        self.submission_effects.retain(|effect| {
            !matches!(effect,
            submission::Effect::PersistSubmission(record) if record.persistence_id() == id)
        });
        if let Some(command) = self.store.submission_persisted(id) {
            self.enqueue([command], false);
            self.flush();
        }
    }

    /// Transfer completions are independent of socket availability and backpressure.
    pub fn upload_reply(
        &mut self,
        request: submission::upload::Request,
        result: Result<submission::upload::Metadata, submission::upload::Failure>,
    ) {
        if let Some(effect) = self.store.upload_reply(request, result) {
            self.enqueue([effect], false);
        }
    }

    pub fn next_upload(&mut self, id: &str) -> Option<submission::upload::Request> {
        self.store.next_upload(id)
    }

    fn enqueue(&mut self, commands: impl IntoIterator<Item = Command>, sealed: bool) {
        for command in commands {
            match command {
                Command::SubmissionEffect(effect) => {
                    match &effect {
                        submission::Effect::PersistSubmission(record) => {
                            self.pending_persistence
                                .entry(record.submission_id().into())
                                .or_insert_with(|| {
                                    (
                                        record.clone(),
                                        (self.clock)().saturating_add(PERSIST_TIMEOUT),
                                    )
                                });
                        }
                        submission::Effect::ForgetSubmission(id) => {
                            self.pending_persistence.remove(id);
                            self.submission_effects.retain(|queued| !matches!(queued,
                                submission::Effect::PersistSubmission(record) if record.submission_id() == id));
                        }
                    }
                    self.submission_effects.push(effect);
                }
                Command::Submission(_) if !sealed && matches!(self.state, State::Attaching(_)) => {
                    self.attempt_calls
                        .as_mut()
                        .unwrap()
                        .deferred_submissions
                        .push_back(command);
                }
                _ if !sealed => self.commands.push_back(command),
                _ => {}
            }
        }
    }

    fn admit(&self) -> Result<(), SubmitError> {
        if !matches!(self.state, State::Attached { .. })
            || self.inbox.as_ref().and_then(Inbox::failure).is_some()
        {
            return Err(SubmitError::NotAttached);
        }
        if !self.commands.is_empty() || self.ping.is_some() || !self.link.writable() {
            return Err(SubmitError::Busy);
        }
        Ok(())
    }

    /// Process a bounded slice of transport work and the clock. A caller with
    /// a scheduled wake can also deliver the exact timer via `wake`.
    pub fn pump(&mut self) {
        self.pump_observed(|_, _| {});
    }

    /// Schedule a call to `pump` at the earliest connection or reply deadline.
    pub fn next_deadline(&self) -> Option<Duration> {
        self.state
            .timer()
            .map(|t| t.due)
            .into_iter()
            .chain(
                self.attempt_calls
                    .iter()
                    .flat_map(|s| s.replies.values().map(|&(_, due)| due)),
            )
            .chain(self.pending_persistence.values().map(|(_, due)| *due))
            .min()
    }

    /// Observe received text before decoding or reducing it. The observation
    /// is scoped to this pump call and includes an accepted overflow prefix.
    pub fn pump_observed(&mut self, mut observe: impl FnMut(Connection, &str)) {
        const SLICE: usize = 64;
        for i in 0..=SLICE {
            if self.deadline.is_some() {
                self.finish_deadline(&mut observe);
                return;
            }
            if let Some(cause) = self.inbox.as_ref().and_then(Inbox::failure) {
                let reply_failure = self.drain(&mut observe);
                let cause = match cause {
                    Failure::Refused(_) | Failure::Unsupported { .. } => cause,
                    _ => reply_failure.unwrap_or(cause),
                };
                self.advance(Event::Failed(cause));
                return;
            }
            let now = (self.clock)();
            self.retry_persistence(now);
            if self.next_deadline().is_some_and(|due| now >= due) {
                self.deadline = Some(Deadline {
                    at: now,
                    timer: self.state.timer().filter(|t| now >= t.due),
                    remaining: self.inbox.as_ref().map_or(0, Inbox::prefix_len),
                });
                self.finish_deadline(&mut observe);
                return;
            }
            if i == SLICE {
                self.notify_input();
                return;
            }
            if !self.prepare_input() {
                return;
            }
            let Some(frame) = self.inbox.as_ref().and_then(Inbox::pop) else {
                return;
            };
            if let Err(cause) = self.apply_input(frame, &mut observe, false) {
                // Receipts dropped on a protocol fault reconcile via lookup, without resending input.
                self.advance(Event::Failed(cause));
                return;
            }
        }
    }

    fn finish_deadline(&mut self, observe: &mut impl FnMut(Connection, &str)) {
        let mut deadline = self.deadline.take().unwrap();
        while deadline.remaining != 0 {
            let sealed = self.inbox.as_ref().and_then(Inbox::failure).is_some();
            if !sealed && !self.prepare_input() {
                // Keep store-command order under backpressure without moving the fence.
                self.deadline = Some(deadline);
                return;
            }
            let frame = self
                .inbox
                .as_ref()
                .and_then(Inbox::pop)
                .expect("deadline prefix");
            deadline.remaining -= 1;
            if let Err(cause) = self.apply_input(frame, observe, sealed) {
                self.advance(Event::Failed(cause));
                return;
            }
        }
        self.expire_replies(deadline.at);
        self.prepare_input();
        if let Some(timer) = deadline.timer {
            self.advance(Event::Timer(timer));
        }
        self.notify_input();
    }

    fn retry_persistence(&mut self, now: Duration) {
        for (record, due) in self.pending_persistence.values_mut() {
            if now < *due {
                continue;
            }
            *due = now.saturating_add(PERSIST_TIMEOUT);
            if !self.submission_effects.iter().any(|effect| matches!(effect,
                submission::Effect::PersistSubmission(queued) if queued.submission_id() == record.submission_id()))
            {
                self.submission_effects.push(submission::Effect::PersistSubmission(record.clone()));
            }
        }
    }

    fn expire_replies(&mut self, at: Duration) {
        let Some(s) = &mut self.attempt_calls else {
            return;
        };
        let mut commands = vec![];
        s.replies.retain(|&id, entry| {
            let (method, due) = *entry;
            if due > at {
                return true;
            }
            s.calls.discard(id);
            if let Some(ticket) = s.tickets.remove(&id) {
                let _ = ticket.send(Err(CallError::ReplyTimeout));
            }
            // No reply is as inconclusive as an unreadable reply.
            commands.extend(self.store.reply(
                s.connection,
                Reply {
                    id,
                    method,
                    outcome: Err(ReplyError::Decode(WireError::InvalidMessage(
                        "reply deadline elapsed",
                    ))),
                },
            ));
            false
        });
        self.enqueue(commands, false);
    }

    fn notify_input(&self) {
        if let Some(inbox) = &self.inbox
            && (inbox.prefix_len() != 0 || inbox.failure().is_some())
        {
            inbox.notify_writable();
        }
    }

    fn prepare_input(&mut self) -> bool {
        self.flush();
        if !self.commands.is_empty() {
            return false;
        }
        // Submission commands aren't bound until the subscription handshake ends.
        if matches!(self.state, State::Attaching(_))
            && !self
                .store
                .has_pending_attach(self.attempt_calls.as_ref().unwrap().connection)
        {
            self.advance(Event::Attached {
                ping: self.link.supports_ping(),
            });
            let calls = self.attempt_calls.as_mut().unwrap();
            self.commands.append(&mut calls.deferred_submissions);
            self.flush();
            if !self.commands.is_empty() {
                return false;
            }
        }
        if matches!(self.state, State::Attached { .. })
            && self.inbox.as_ref().and_then(Inbox::failure).is_none()
            && let Some(calls) = &self.attempt_calls
        {
            let commands = self.store.retry_due(calls.connection);
            self.enqueue(commands, false);
            self.flush();
            if !self.commands.is_empty() {
                return false;
            }
        }
        self.inbox.as_ref().and_then(Inbox::failure).is_none()
    }

    fn apply_input(
        &mut self,
        frame: Inbound,
        observe: &mut impl FnMut(Connection, &str),
        sealed: bool,
    ) -> Result<(), Failure> {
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
                let commands = self.receive(&text, observe)?;
                self.enqueue(commands, sealed);
            }
        }
        Ok(())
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
            if let Inbound::Text(text) = frame {
                match self.receive(&text, observe) {
                    Ok(commands) => self.enqueue(commands, true),
                    Err(cause @ (Failure::Unsupported { .. } | Failure::Refused(_))) => {
                        terminal.get_or_insert(cause);
                    }
                    Err(_) => {}
                }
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
                        replies: HashMap::new(),
                        deferred_submissions: VecDeque::new(),
                    });
                    self.commands.push_back(Store::initialize(
                        "derby".into(),
                        env!("CARGO_PKG_VERSION").into(),
                    ));
                }
                Effect::Ping(token) => self.ping = Some(token),
                Effect::Retire(cause) => {
                    if let Some(inbox) = self.inbox.take() {
                        inbox.fail(cause.clone());
                    }
                    self.link.close();
                    self.commands.clear();
                    self.ping = None;
                    self.deadline = None;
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
        if let Some(waker) = &self.waker {
            inbox.set_waker(waker.clone());
        }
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
                let Some(command) = self.commands.pop_front() else {
                    break;
                };
                let s = self.attempt_calls.as_mut().unwrap();
                Outbound::Text(match command {
                    Command::Answer(response) => response.to_string(),
                    command => {
                        let (method, _) = command
                            .request_parts()
                            .expect("only wire commands are queued");
                        let id = s.calls.register(method);
                        if !self.store.sent_command(s.connection, id, &command) {
                            s.calls.discard(id);
                            continue;
                        }
                        if method != Method::Initialize {
                            s.replies
                                .insert(id, (method, (self.clock)().saturating_add(REPLY_TIMEOUT)));
                        }
                        let (_, params) = command.into_request().unwrap();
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
        let reply = match s.calls.resolve(response) {
            Ok(reply) => reply,
            Err(error) if s.calls.issued(&error.0) => return Ok(vec![]),
            Err(error) => return Err(protocol(error)),
        };
        s.replies.remove(&reply.id);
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
                | Method::HarnessCreate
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
