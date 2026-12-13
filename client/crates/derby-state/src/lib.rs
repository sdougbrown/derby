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
    ResumeUnsupported,
    ReplayGap,
    RecoveryBlocked {
        session_id: String,
        reason: &'static str,
    },
}

#[derive(Debug, Default)]
enum Phase {
    #[default]
    Idle,
    Attaching {
        events: Vec<Event>,
        after: Option<i64>,
    },
    Restarting,
    Loading(Vec<Event>),
    Subscribed,
    Closed,
    Recovering(Recovery),
    Blocked,
}

#[derive(Debug, Default)]
struct Pages {
    before: Option<i64>,
    pages: Vec<Vec<poo::HistoryItem>>,
}

#[derive(Clone, Copy, Debug)]
enum Recovery {
    ReplayGap,
    AttachReset,
}

#[derive(Debug, Default)]
pub struct Session {
    opening: Option<i64>,
    // Local generation: the same wire opening can be detached and attached again.
    attachment: u64,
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
        self.attachment += 1;
        let replay = match std::mem::take(&mut self.phase) {
            Phase::Attaching { events, .. } | Phase::Loading(events) => events,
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
            if self.pages.is_some() || self.opening.is_some() && opening != self.opening {
                self.transcript = Transcript::default();
            }
        }
        self.opening = opening;
        self.reconnect = true;
        self.fault = None;
        replay
    }

    fn attach(&mut self, id: &str, live: bool) -> Option<Command> {
        let closed = matches!(self.phase, Phase::Closed);
        if !closed && (self.reconnect || self.seq > 0) && (!live || self.opening.is_none()) {
            self.fault = Some(Fault::ResumeUnsupported);
            return None;
        }
        self.attachment += 1;
        let after = self.opening.filter(|_| !closed).map(|_| self.seq);
        self.phase = Phase::Attaching {
            events: Vec::new(),
            after,
        };
        Some(request(
            Method::SessionAttach,
            poo::AttachParams {
                session_id: id.into(),
                after_seq: after,
            },
        ))
    }

    fn close(&mut self) {
        self.attachment += 1;
        self.retire(Phase::Closed);
        self.reconnect = false;
        self.pages = None;
        self.fault = None;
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
    fn recover(&mut self, id: &str, cause: Recovery) -> Commands {
        // An existing pull can still be in flight when a subscribed stream gaps.
        // Preserve its slot until its reply; recovery issues its own after history.
        let in_flight = self.live.pull == Pull::InFlight;
        self.retire(Phase::Recovering(cause));
        if matches!(cause, Recovery::ReplayGap) {
            self.fault = Some(Fault::ReplayGap);
        }
        if in_flight {
            self.live.pull = Pull::Draining;
        }
        self.pages = Some(Pages::default());
        self.history(id).into_iter().collect()
    }

    fn block(&mut self, id: &str) {
        let reset = matches!(self.phase, Phase::Recovering(Recovery::AttachReset));
        self.retire(Phase::Blocked);
        self.fault = Some(if reset {
            Fault::RecoveryBlocked {
                session_id: id.into(),
                reason: "poo#634",
            }
        } else {
            Fault::ReplayGap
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
    calls: HashMap<RequestId, (Method, Scope)>,
    sessions: BTreeMap<String, Session>,
}

#[derive(Debug)]
enum Scope {
    Connection,
    Attachment(String, u64),
    List(HashMap<String, u64>),
}

impl Scope {
    fn belongs_to(&self, id: &str, attachment: u64) -> bool {
        matches!(self, Self::Attachment(target, generation) if target == id && *generation == attachment)
    }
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
                Phase::Subscribed | Phase::Loading(_) | Phase::Recovering(_) | Phase::Blocked
                    if !shared =>
                {
                    Phase::Closed
                }
                Phase::Recovering(_) | Phase::Blocked | Phase::Closed => {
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
        let live = capabilities.live_state == Some(true);
        self.capabilities = Some(capabilities);
        self.sessions
            .iter_mut()
            .filter_map(|(id, s)| match s.phase {
                Phase::Recovering(_) => {
                    s.pages = Some(Pages::default());
                    s.history(id)
                }
                Phase::Idle if attach && s.reconnect => s.attach(id, live),
                _ => None,
            })
            .collect()
    }

    /// Associate a caller-registered request ID and its target. This also
    /// observes create, close, list and fork requests initiated by the caller.
    /// Use `attach` and `load` to initiate those operations, not this hook.
    pub fn sent(&mut self, connection: Connection, id: RequestId, method: Method, params: &Value) {
        if self.connection != Some(connection) {
            return;
        }
        let scope = match method {
            Method::Initialize | Method::SessionCreate | Method::SessionFork => Scope::Connection,
            Method::SessionList => Scope::List(
                self.sessions
                    .iter()
                    .map(|(id, s)| (id.clone(), s.attachment))
                    .collect(),
            ),
            Method::SessionClose
            | Method::SessionDetach
            | Method::SessionLoad
            | Method::SessionAttach
            | Method::SessionHistory
            | Method::SessionLiveState => {
                let Some((id, s)) = params["session_id"]
                    .as_str()
                    .and_then(|id| self.sessions.get_key_value(id))
                else {
                    return;
                };
                Scope::Attachment(id.clone(), s.attachment)
            }
            _ => return,
        };
        self.calls.insert(id, (method, scope));
    }

    pub fn attach(&mut self, id: &str) -> Option<Command> {
        if self.capabilities.as_ref()?.attach != Some(true) {
            return None;
        }
        let live = self.live_enabled();
        let session = self.sessions.entry(id.into()).or_default();
        if !matches!(session.phase, Phase::Idle | Phase::Closed) {
            return None;
        }
        session.attach(id, live)
    }

    /// Explicitly open a durable session known closed (successful close, private
    /// EOF, attach not_found, or a closed row from session/list). Never retried.
    pub fn load(&mut self, id: &str) -> Option<Command> {
        self.capabilities.as_ref()?;
        let session = self.sessions.get_mut(id)?;
        if !session.durable || !matches!(session.phase, Phase::Closed) {
            return None;
        }
        session.attachment += 1;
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
                let id = event
                    .position()
                    .map(|(id, _)| id)
                    .or_else(|| match event.as_ref() {
                        Event::Unknown(params) => params.get("session_id")?.as_str(),
                        _ => None,
                    });
                if let Some(id) = id
                    && let Some(s) = self.sessions.get_mut(id)
                {
                    match &mut s.phase {
                        // Poo v0.27.0 “Attach”: replay precedes the confirming reply.
                        Phase::Attaching { events, .. } | Phase::Loading(events) => {
                            events.push(*event)
                        }
                        Phase::Subscribed => {
                            let id = id.to_owned();
                            if !event
                                .position()
                                .map(|(_, seq)| seq)
                                .is_some_and(|seq| seq > 0 && s.apply(event, seq))
                            {
                                self.calls.retain(|_, (method, scope)| {
                                    *method != Method::SessionHistory || !matches!(scope, Scope::Attachment(target, _) if target == &id)
                                });
                                return s.recover(&id, Recovery::ReplayGap);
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
                    let pullable = match s.live.pull {
                        Pull::Idle => true,
                        Pull::TooLarge(rev) => s.live.hinted_rev > rev,
                        _ => false,
                    };
                    if pullable && s.live.hinted_rev > s.live.applied_rev() {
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
        let Some((method, scope)) = self.calls.remove(&reply.id) else {
            return vec![];
        };
        if method != reply.method {
            return vec![];
        }
        let live = self.live_enabled();
        match (scope, reply.outcome) {
            (Scope::Connection, Ok(CallResult::Initialize(result))) => {
                return self.initialized(connection, result.capabilities);
            }
            (Scope::List(attachments), Ok(CallResult::SessionList(result))) => {
                for row in result.sessions.into_iter().flatten() {
                    // A list row has no opening; reconcile only if its attachment
                    // has not changed since we sent the query.
                    let current = self.sessions.get(&row.session_id).map(|s| s.attachment);
                    if attachments.get(&row.session_id).copied() != current {
                        continue;
                    }
                    let s = self.sessions.entry(row.session_id.clone()).or_default();
                    s.durable = row.mode != "ephemeral";
                    if !row.open {
                        s.close();
                        if let Some(attachment) = current {
                            self.calls.retain(|_, (_, scope)| {
                                !scope.belongs_to(&row.session_id, attachment)
                            });
                        }
                    }
                }
            }
            (
                Scope::Connection,
                Ok(CallResult::SessionCreate(info) | CallResult::SessionFork(info)),
            ) => {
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
            (Scope::Attachment(id, attachment), outcome) => {
                if let Some(s) = self.sessions.get_mut(&id)
                    && s.attachment == attachment
                {
                    let commands = session_reply(s, &id, method, outcome, live);
                    if s.attachment != attachment {
                        self.calls
                            .retain(|_, (_, scope)| !scope.belongs_to(&id, attachment));
                    }
                    return commands;
                }
            }
            _ => {}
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
    let replay = s.open(opening, boundary, new);
    let mut cursor = s.seq;
    if !replay.iter().all(|event| {
        let Some((_, seq)) = event.position() else {
            return false;
        };
        if seq <= 0 || (seq > cursor && cursor.checked_add(1) != Some(seq)) {
            return false;
        }
        cursor = cursor.max(seq);
        true
    }) {
        return s.recover(id, Recovery::ReplayGap);
    }
    for event in replay {
        let seq = event.position().expect("validated replay position").1;
        s.apply(Box::new(event), seq);
    }
    s.phase = Phase::Subscribed;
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
    if method == Method::SessionLiveState
        && s.live.pull == Pull::Draining
        && !matches!(&outcome, Err(error) if server_code(error) == Some("session_not_found"))
    {
        s.live.pull = Pull::Idle;
        return if s.pages.is_none() {
            vec![s.pull(id)]
        } else {
            vec![]
        };
    }
    match outcome {
        Ok(CallResult::SessionAttach(attached)) => {
            let Phase::Attaching { events, after } = &s.phase else {
                return vec![];
            };
            if attached.session_id != id {
                s.retire(Phase::Idle);
                s.fault = Some(Fault::InvalidReply(method));
                return vec![];
            }
            if i64::try_from(events.len()).ok() != Some(attached.replayed)
                || events
                    .iter()
                    .any(|e| !e.position().is_some_and(|(_, seq)| seq > 0))
            {
                return s.recover(id, Recovery::ReplayGap);
            }
            let opening = Some(attached.opening);
            let new = after.is_none() || s.opening != opening;
            // An after_seq from another opening may have skipped a prefix.
            // Detach first so the partial attachment cannot interleave live frames with replay.
            if new && after.is_some_and(|seq| seq > 0) {
                s.open(opening, attached.history_before_seq, true);
                s.retire(Phase::Restarting);
                return vec![request(
                    Method::SessionDetach,
                    poo::DetachParams {
                        session_id: id.into(),
                    },
                )];
            }
            if after.is_none() && s.seq > 0 {
                s.transcript = Transcript::default();
            }
            return opened(s, id, opening, attached.history_before_seq, new, live);
        }
        Ok(CallResult::SessionLoad(info)) if matches!(s.phase, Phase::Loading(_)) => {
            if info.session_id == id {
                return opened(s, id, info.opening, info.history_before_seq, true, live);
            }
            s.retire(Phase::Idle);
            s.fault = Some(Fault::InvalidReply(method));
        }
        Ok(CallResult::SessionClose(_)) => s.close(),
        Ok(CallResult::SessionDetach(_)) => return detached(s, id, live),
        Ok(CallResult::SessionHistory(result)) => return history_reply(s, id, result, live),
        Ok(CallResult::SessionLiveState(result)) => return live_reply(s, id, result),
        Err(error) => return refused(s, id, method, error, live),
        _ => {}
    }
    vec![]
}

fn detached(s: &mut Session, id: &str, live: bool) -> Commands {
    let restarting = matches!(s.phase, Phase::Restarting);
    s.attachment += 1;
    s.retire(Phase::Idle);
    if restarting {
        return s.attach(id, live).into_iter().collect();
    }
    s.reconnect = false;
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
    if matches!(s.phase, Phase::Recovering(_)) {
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
    if s.live.pull != Pull::InFlight {
        return vec![];
    }
    s.live.pull = Pull::Idle;
    let recovering = matches!(s.phase, Phase::Recovering(_));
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

fn server_code(error: &ReplyError) -> Option<&str> {
    let ReplyError::Server(error) = error else {
        return None;
    };
    Some(&error.data.as_ref()?.code)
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
        Method::SessionAttach | Method::SessionLoad => match (&fault, code) {
            (_, Some("attach_reset")) => return s.recover(id, Recovery::AttachReset),
            (_, Some("session_not_found")) => s.close(),
            (Fault::Refused { .. }, _) if method == Method::SessionLoad => s.close(),
            _ => s.retire(Phase::Idle),
        },
        Method::SessionDetach if matches!(s.phase, Phase::Restarting) => {
            if code == Some("not_attached") {
                return detached(s, id, live);
            }
            s.retire(Phase::Blocked);
        }
        Method::SessionHistory if s.pages.take().is_some() => {
            s.fault = Some(fault);
            return history_finished(s, id, live);
        }
        Method::SessionLiveState if code == Some("session_not_found") => s.close(),
        Method::SessionLiveState if s.live.pull == Pull::InFlight => {
            s.live.fresh = false;
            // Only a machine-readable transient refusal is eligible for a tick.
            s.live.pull = match code {
                Some("busy") => Pull::RetryDue,
                // The error carries no revision. Suppress the hints already
                // seen; only a newer hint can restart this pull.
                Some("live_state_too_large") => Pull::TooLarge(s.live.hinted_rev),
                _ => Pull::Refused,
            };
            if matches!(s.phase, Phase::Recovering(_)) && s.live.pull != Pull::RetryDue {
                s.block(id);
                return vec![];
            }
        }
        _ => return vec![],
    }
    s.fault = Some(fault);
    vec![]
}
