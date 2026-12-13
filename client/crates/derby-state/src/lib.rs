//! Sans-IO session projection. Feed frames in receive order, and register each
//! request with the same connection's `PendingCalls` before writing it. On
//! transport loss, retire that table and notify the store after draining input.

mod live;
mod transcript;

use derby_wire::{
    CallResult, Event, Incoming, Method, Notification, Reply, ReplyError, Request, RequestId,
    ServerRequest, poo,
};
use live::Pull;
pub use live::{AvenorStatus, Live};
use serde_json::{Value, json};
use std::collections::{BTreeMap, HashMap};
pub use transcript::Entry;
use transcript::Transcript;

/// A store-issued token. Request IDs from distinct connections can coincide.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Connection(u64);

#[derive(Debug)]
pub enum Command {
    Request { method: Method, params: Value },
    Answer(Value),
}

type Commands = Vec<Command>;

#[derive(Debug, PartialEq, Eq)]
pub enum Fault {
    Refused {
        method: Method,
        code: Option<String>,
    },
    InvalidReply(Method),
    RecoveryBlocked {
        session_id: String,
        reason: &'static str,
    },
}

#[derive(Debug, Default)]
enum Phase {
    #[default]
    Idle,
    Attaching(Vec<Event>),
    Loading(Vec<Event>),
    Subscribed,
    Closed,
    Recovering,
    Blocked,
}

#[derive(Debug, Default)]
struct Pages {
    before: Option<i64>,
    pages: Vec<Vec<poo::HistoryItem>>,
}

#[derive(Debug, Default)]
pub struct Session {
    opening: Option<i64>,
    seq: i64,
    phase: Phase,
    reconnect: bool,
    durable: bool,
    pages: Option<Pages>,
    transcript: Transcript,
    asks: BTreeMap<String, ServerRequest>,
    live: Live,
    fault: Option<Fault>,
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
    pub fn rows(&self) -> &[Vec<Entry>] {
        self.transcript.rows()
    }
    pub fn asks(&self) -> &BTreeMap<String, ServerRequest> {
        &self.asks
    }
    pub fn live(&self) -> &Live {
        &self.live
    }
    pub fn fault(&self) -> Option<&Fault> {
        self.fault.as_ref()
    }

    fn retire(&mut self, phase: Phase) {
        self.phase = phase;
        self.asks.clear();
        self.live.fresh = false;
        self.live.pull = Pull::Idle;
    }

    fn open(&mut self, opening: Option<i64>, boundary: Option<i64>, new: bool) -> Vec<Event> {
        let replay = match std::mem::replace(&mut self.phase, Phase::Subscribed) {
            Phase::Attaching(events) | Phase::Loading(events) => events,
            _ => Vec::new(),
        };
        if new {
            self.seq = 0;
            self.asks.clear();
            self.live = Live::default();
            self.pages = boundary.filter(|&n| n > 0).map(|before| Pages {
                before: Some(before),
                pages: vec![],
            });
            if self.pages.is_some() {
                self.transcript = Transcript::default();
            }
        }
        self.opening = opening;
        self.reconnect = true;
        self.fault = None;
        replay
    }

    fn attach(&mut self, id: &str) -> Command {
        if matches!(self.phase, Phase::Closed) {
            self.opening = None;
        }
        self.phase = Phase::Attaching(Vec::new());
        request(
            Method::SessionAttach,
            poo::AttachParams {
                session_id: id.into(),
                after_seq: self.opening.map(|_| self.seq),
            },
        )
    }

    fn history(&self, id: &str) -> Option<Command> {
        Some(request(
            Method::SessionHistory,
            poo::HistoryParams {
                session_id: id.into(),
                before_seq: self.pages.as_ref()?.before,
                limit: None,
            },
        ))
    }

    fn pull(&mut self, id: &str) -> Command {
        self.live.pull = Pull::InFlight;
        request(
            Method::SessionLiveState,
            poo::LiveStateParams {
                session_id: id.into(),
            },
        )
    }

    /// Poo v0.27.0 “Attach” prescribes history and live state after reset.
    /// Neither provides a safe reattach cursor: `core/history.go:196` uses
    /// record sequence numbers, whereas `wire/session.go:143–179` numbers
    /// events independently. Omitting after_seq retries from zero, which
    /// `wire/replay.go:85–92` rejects after eviction and which can overflow
    /// the queue even without eviction (`wire/session.go:253–255`). Report
    /// poo#634 instead of claiming continuity or parsing the error prose.
    fn recover(&mut self, id: &str) -> Commands {
        // An existing pull can still be in flight when a subscribed stream gaps.
        // Preserve its slot until its reply; recovery issues its own after history.
        let in_flight = self.live.pull == Pull::InFlight;
        self.retire(Phase::Recovering);
        if in_flight {
            self.live.pull = Pull::Draining;
        }
        self.pages = Some(Pages::default());
        self.history(id).into_iter().collect()
    }

    fn block(&mut self, id: &str) {
        self.retire(Phase::Blocked);
        self.fault = Some(Fault::RecoveryBlocked {
            session_id: id.into(),
            reason: "poo#634",
        });
    }

    fn apply(&mut self, event: Box<Event>, seq: i64) -> bool {
        if seq <= self.seq {
            return true;
        }
        if self.seq.checked_add(1) != Some(seq) {
            return false;
        }
        if let Event::PermissionAnswered(e) = event.as_ref() {
            self.asks.remove(&e.ask_id);
        }
        self.transcript.push(Entry::Event(event));
        self.seq = seq;
        true
    }
}

fn request(method: Method, params: impl serde::Serialize) -> Command {
    Command::Request {
        method,
        params: json!(params),
    }
}

#[derive(Debug, Default)]
pub struct Store {
    generation: u64,
    connection: Option<Connection>,
    capabilities: Option<poo::Capabilities>,
    calls: HashMap<RequestId, (Method, String)>,
    sessions: BTreeMap<String, Session>,
}

impl Store {
    pub fn session(&self, id: &str) -> Option<&Session> {
        self.sessions.get(id)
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
        self.calls.clear();
        for session in self.sessions.values_mut() {
            let phase = match session.phase {
                Phase::Subscribed | Phase::Loading(_) | Phase::Recovering | Phase::Blocked
                    if !shared =>
                {
                    Phase::Closed
                }
                Phase::Recovering | Phase::Blocked | Phase::Closed => {
                    std::mem::take(&mut session.phase)
                }
                _ => Phase::Idle,
            };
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
        self.capabilities = Some(capabilities);
        self.sessions
            .iter_mut()
            .filter_map(|(id, s)| match s.phase {
                Phase::Recovering => {
                    s.pages = Some(Pages::default());
                    s.history(id)
                }
                Phase::Idle if attach && s.reconnect => Some(s.attach(id)),
                _ => None,
            })
            .collect()
    }

    /// Associate a caller-registered request ID and its target. This also
    /// observes create, close, list and fork requests initiated by the caller.
    /// Use `attach` and `load` to initiate those operations, not this hook.
    pub fn sent(&mut self, connection: Connection, id: RequestId, method: Method, params: &Value) {
        if self.connection == Some(connection)
            && matches!(
                method,
                Method::Initialize
                    | Method::SessionCreate
                    | Method::SessionFork
                    | Method::SessionList
                    | Method::SessionClose
                    | Method::SessionDetach
                    | Method::SessionLoad
                    | Method::SessionAttach
                    | Method::SessionHistory
                    | Method::SessionLiveState
            )
        {
            self.calls.insert(
                id,
                (
                    method,
                    params["session_id"].as_str().unwrap_or_default().into(),
                ),
            );
        }
    }

    pub fn attach(&mut self, id: &str) -> Option<Command> {
        if self.capabilities.as_ref()?.attach != Some(true) {
            return None;
        }
        let session = self.sessions.entry(id.into()).or_default();
        matches!(session.phase, Phase::Idle | Phase::Closed).then(|| session.attach(id))
    }

    /// Explicitly open a durable session known closed (successful close, private
    /// EOF, attach not_found, or a closed row from session/list). Never retried.
    pub fn load(&mut self, id: &str) -> Option<Command> {
        self.capabilities.as_ref()?;
        let session = self.sessions.get_mut(id)?;
        if !session.durable || !matches!(session.phase, Phase::Closed) {
            return None;
        }
        session.phase = Phase::Loading(Vec::new());
        Some(request(
            Method::SessionLoad,
            poo::LoadParams {
                session_id: id.into(),
                session_dir: None,
            },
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
                if let Some((id, seq)) = event.position()
                    && let Some(s) = self.sessions.get_mut(id)
                {
                    match &mut s.phase {
                        // Poo v0.27.0 “Attach”: replay precedes the confirming reply.
                        Phase::Attaching(events) | Phase::Loading(events) => events.push(*event),
                        Phase::Subscribed => {
                            let id = id.to_owned();
                            if !s.apply(event, seq) {
                                self.calls.retain(|_, (method, target)| {
                                    *method != Method::SessionHistory || target != &id
                                });
                                return s.recover(&id);
                            }
                        }
                        _ => {}
                    }
                }
            }
            Incoming::Notification(Notification::LiveStateChanged(hint)) if live => {
                if let Some(s) = self.sessions.get_mut(&hint.session_id)
                    && s.subscribed()
                    && s.opening == Some(hint.opening)
                {
                    s.live.hinted_rev = s.live.hinted_rev.max(Some(hint.rev));
                    if s.live.pull == Pull::Idle && s.live.hinted_rev > s.live.applied_rev() {
                        return vec![s.pull(&hint.session_id)];
                    }
                }
            }
            Incoming::ServerRequest(request) => {
                if let Request::PermissionAsk(params) = &request.request
                    && let Some(s) = self.sessions.get_mut(&params.session_id)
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
        if self.connection != Some(connection) || !self.live_enabled() {
            return vec![];
        }
        self.sessions
            .iter_mut()
            .filter(|(_, s)| s.live.pull == Pull::RetryDue)
            .map(|(id, s)| s.pull(id))
            .collect()
    }

    pub fn reply(&mut self, connection: Connection, reply: Reply) -> Commands {
        if self.connection != Some(connection) {
            return vec![];
        }
        let Some((method, id)) = self.calls.remove(&reply.id) else {
            return vec![];
        };
        if method != reply.method {
            return vec![];
        }
        let live = self.live_enabled();
        if matches!(method, Method::SessionClose | Method::SessionDetach) && reply.outcome.is_ok() {
            self.calls.retain(|_, (_, target)| target != &id);
        }
        match reply.outcome {
            Ok(CallResult::Initialize(result)) => {
                return self.initialized(connection, result.capabilities);
            }
            Ok(CallResult::SessionList(result)) => {
                for row in result.sessions.into_iter().flatten() {
                    let s = self.sessions.entry(row.session_id).or_default();
                    s.durable = row.mode != "ephemeral";
                    if !row.open && matches!(s.phase, Phase::Idle | Phase::Blocked) {
                        s.retire(Phase::Closed);
                    }
                }
            }
            Ok(CallResult::SessionCreate(info) | CallResult::SessionFork(info)) => {
                let s = self.sessions.entry(info.session_id.clone()).or_default();
                s.durable = info.mode != "ephemeral";
                return opened(
                    s,
                    &info.session_id,
                    info.opening,
                    info.history_before_seq,
                    true,
                    live,
                );
            }
            outcome => {
                if let Some(s) = self.sessions.get_mut(&id) {
                    return session_reply(s, &id, method, outcome, live);
                }
            }
        }
        vec![]
    }
}

/// Poo v0.27.0 “Openings and the history boundary”: a load starts at event
/// seq 1, regardless of the record cursor used to page the prior history.
fn opened(
    s: &mut Session,
    id: &str,
    opening: Option<i64>,
    boundary: Option<i64>,
    new: bool,
    live: bool,
) -> Commands {
    for event in s.open(opening, boundary, new) {
        let seq = event.position().expect("buffered event has a position").1;
        if !s.apply(Box::new(event), seq) {
            return s.recover(id);
        }
    }
    let mut commands: Commands = s.history(id).into_iter().collect();
    if live && opening.is_some() {
        commands.push(s.pull(id));
    }
    commands
}

fn session_reply(
    s: &mut Session,
    id: &str,
    method: Method,
    outcome: Result<CallResult, ReplyError>,
    live: bool,
) -> Commands {
    match outcome {
        Ok(CallResult::SessionAttach(attached)) if matches!(s.phase, Phase::Attaching(_)) => {
            if attached.session_id == id {
                let new = s.opening != Some(attached.opening);
                // The old after_seq may have skipped even a wholly silent replay.
                if new && s.opening.is_some() && s.seq > 0 {
                    s.open(Some(attached.opening), attached.history_before_seq, true);
                    return s.recover(id);
                }
                return opened(
                    s,
                    id,
                    Some(attached.opening),
                    attached.history_before_seq,
                    new,
                    live,
                );
            }
            s.retire(Phase::Idle);
            s.fault = Some(Fault::InvalidReply(method));
        }
        Ok(CallResult::SessionLoad(info)) if matches!(s.phase, Phase::Loading(_)) => {
            if info.session_id == id {
                return opened(s, id, info.opening, info.history_before_seq, true, live);
            }
            s.retire(Phase::Idle);
            s.fault = Some(Fault::InvalidReply(method));
        }
        Ok(CallResult::SessionClose(_)) => {
            s.retire(Phase::Closed);
            s.reconnect = false;
        }
        Ok(CallResult::SessionDetach(_)) => {
            s.retire(Phase::Idle);
            s.reconnect = false;
        }
        Ok(CallResult::SessionHistory(result)) => return history_reply(s, id, result, live),
        Ok(CallResult::SessionLiveState(result)) => return live_reply(s, id, result),
        Err(error) => return refused(s, id, method, error, live),
        _ => {}
    }
    vec![]
}

fn history_reply(s: &mut Session, id: &str, result: poo::HistoryResult, live: bool) -> Commands {
    let Some(pages) = &mut s.pages else {
        return vec![];
    };
    let items = result.items.unwrap_or_default();
    if items.windows(2).any(|pair| pair[0].seq >= pair[1].seq)
        || items.first().is_some_and(|item| item.seq <= 0)
        || items
            .last()
            .is_some_and(|item| pages.before.is_some_and(|n| item.seq >= n))
        || (result.has_more && items.is_empty())
    {
        s.pages = None;
        s.fault = Some(Fault::InvalidReply(Method::SessionHistory));
        return history_finished(s, id, live);
    }
    pages.before = items.first().map(|item| item.seq);
    pages.pages.push(items);
    if result.has_more {
        return s.history(id).into_iter().collect();
    }
    if let Some(pages) = s.pages.take() {
        s.transcript.prepend(pages.pages, s.subscribed());
    }
    history_finished(s, id, live)
}

fn history_finished(s: &mut Session, id: &str, live: bool) -> Commands {
    if matches!(s.phase, Phase::Recovering) {
        if !live {
            s.block(id);
        } else if s.live.pull != Pull::Draining {
            return vec![s.pull(id)];
        }
    }
    vec![]
}

/// Poo v0.27.0 “Live state”: the hint is a revision, not a patch; a newer
/// hint can arrive during a pull. Only a snapshot can move the applied rev.
fn live_reply(s: &mut Session, id: &str, result: poo::LiveStateResult) -> Commands {
    if s.live.pull == Pull::Draining {
        s.live.pull = Pull::Idle;
        return if s.pages.is_none() {
            vec![s.pull(id)]
        } else {
            vec![]
        };
    }
    if s.live.pull != Pull::InFlight {
        return vec![];
    }
    s.live.pull = Pull::Idle;
    let recovering = matches!(s.phase, Phase::Recovering);
    if s.opening == Some(result.opening)
        && live::session_id(&result.state) == id
        && Some(live::rev(&result.state)) >= s.live.applied_rev()
    {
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
            if s.live.hinted_rev > s.live.applied_rev() {
                return vec![s.pull(id)];
            }
        }
    }
    if recovering {
        s.block(id);
    }
    vec![]
}

fn refused(s: &mut Session, id: &str, method: Method, error: ReplyError, live: bool) -> Commands {
    let fault = match error {
        ReplyError::Server(error) => Fault::Refused {
            method,
            code: error.data.map(|data| data.code),
        },
        ReplyError::Decode(_) => Fault::InvalidReply(method),
    };
    let code = match &fault {
        Fault::Refused { code, .. } => code.as_deref(),
        _ => None,
    };
    match method {
        Method::SessionAttach | Method::SessionLoad => match code {
            Some("attach_reset") => return s.recover(id),
            Some("session_not_found") if method == Method::SessionAttach => s.retire(Phase::Closed),
            _ => s.retire(Phase::Idle),
        },
        Method::SessionHistory if s.pages.take().is_some() => {
            s.fault = Some(fault);
            return history_finished(s, id, live);
        }
        Method::SessionLiveState if s.live.pull == Pull::Draining => {
            s.live.pull = Pull::Idle;
            return if s.pages.is_none() {
                vec![s.pull(id)]
            } else {
                vec![]
            };
        }
        Method::SessionLiveState if s.live.pull == Pull::InFlight => {
            s.live.fresh = false;
            // Only a machine-readable transient refusal is eligible for a tick.
            s.live.pull = if code == Some("busy") {
                Pull::RetryDue
            } else {
                Pull::Refused
            };
            if matches!(s.phase, Phase::Recovering) && s.live.pull == Pull::Refused {
                s.block(id);
                return vec![];
            }
        }
        _ => return vec![],
    }
    s.fault = Some(fault);
    vec![]
}
