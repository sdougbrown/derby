//! Host-persisted input receipts. The draft is a projection, not the journal.

use crate::{Command, Connection, Store, server_code};
use derby_wire::{CallResult, Event, Method, Reply, ReplyError, RequestId, poo};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::collections::{BTreeMap, HashSet};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
enum InputKind {
    Prompt,
    Message,
}

/// Immutable journal entry. The host stores this before acknowledging it.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Record {
    submission_id: String,
    kind: InputKind,
    params: Value,
}

impl Record {
    pub fn submission_id(&self) -> &str {
        &self.submission_id
    }
    pub fn session_id(&self) -> &str {
        self.params["session_id"].as_str().unwrap_or_default()
    }
    pub fn params(&self) -> &Value {
        &self.params
    }
    pub fn method(&self) -> Method {
        match self.kind {
            InputKind::Prompt => Method::RunPrompt,
            InputKind::Message => Method::RunMessage,
        }
    }
}

#[derive(Debug, PartialEq, Eq)]
pub enum Effect {
    PersistSubmission(Record),
    ForgetSubmission(String),
}

/// A single-use send or lookup bound to its connection and attachment.
#[derive(Clone, Debug)]
pub struct SubmissionRequest {
    pub(crate) connection: Connection,
    pub(crate) attachment: Option<RequestId>,
    pub(crate) permit: Option<u64>,
    pub(crate) method: Method,
    pub(crate) params: Value,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Acceptance {
    Prompt { run_id: String },
    Message { input_id: String },
}

#[derive(Debug, PartialEq, Eq)]
pub enum Refusal {
    SubmissionConflict,
    InvalidParams,
    Server { code: Option<String> },
}

impl Refusal {
    fn from_code(code: Option<&str>) -> Self {
        match code {
            Some("submission_conflict") => Self::SubmissionConflict,
            Some("invalid_params") => Self::InvalidParams,
            code => Self::Server {
                code: code.map(str::to_owned),
            },
        }
    }
}

#[derive(Debug, PartialEq, Eq)]
pub enum Status {
    Persisting,
    Ready,
    Sending,
    Uncertain(Uncertainty),
    Accepted {
        submission_id: String,
        acceptance: Acceptance,
    },
    Refused(Refusal),
}

#[derive(Debug, PartialEq, Eq)]
pub struct Uncertainty {
    /// None after a restart, or if persistence finished after the connection retired.
    pub original_request: Option<(Connection, RequestId)>,
    pub submission_id: String,
    pub resolution: Resolution,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Resolution {
    Unconfirmed,
    Unknown,
}

#[derive(Debug, PartialEq, Eq)]
pub enum Unavailable {
    Unsupported,
    NotAttached,
    InvalidInput,
    Entropy,
    Sending,
    Uncertain,
    NotUnknown,
}

#[derive(Debug)]
struct Entry {
    record: Record,
    status: Status,
    restored: bool,
    origin: Option<(Connection, RequestId)>,
    persist_on: Option<(Connection, Option<RequestId>)>,
    permit: Option<u64>,
}

impl Entry {
    fn uncertain(&mut self) {
        self.permit = None;
        self.status = Status::Uncertain(Uncertainty {
            original_request: self.origin,
            submission_id: self.record.submission_id.clone(),
            resolution: Resolution::Unconfirmed,
        });
    }
}

#[derive(Debug, Default)]
pub struct Submission {
    draft: Option<Record>,
    draft_outcome: Option<Status>,
    journal: BTreeMap<String, Entry>,
    last_permit: u64,
}

impl Submission {
    pub fn draft(&self) -> Option<&Record> {
        self.draft.as_ref()
    }

    pub fn status(&self) -> Option<&Status> {
        self.draft
            .as_ref()
            .and_then(|d| self.unresolved(d.submission_id()))
            .or(self.draft_outcome.as_ref())
    }

    pub fn unresolved(&self, id: &str) -> Option<&Status> {
        self.journal.get(id).map(|entry| &entry.status)
    }

    pub fn unresolved_records(&self) -> impl Iterator<Item = &Record> {
        self.journal.values().map(|entry| &entry.record)
    }

    pub(crate) fn has_restored(&self) -> bool {
        self.journal.values().any(|entry| entry.restored)
    }

    pub(crate) fn has_unresolved(&self) -> bool {
        !self.journal.is_empty()
    }

    fn insert(&mut self, record: Record, persist_on: Option<(Connection, Option<RequestId>)>) {
        let mut entry = Entry {
            record,
            status: Status::Persisting,
            restored: persist_on.is_none(),
            origin: None,
            persist_on,
            permit: None,
        };
        if persist_on.is_none() {
            entry.uncertain();
        }
        self.draft = Some(entry.record.clone());
        self.draft_outcome = None;
        self.journal
            .insert(entry.record.submission_id.clone(), entry);
    }

    fn authorize(
        &mut self,
        id: &str,
        connection: Connection,
        attachment: Option<RequestId>,
    ) -> Command {
        self.last_permit = self
            .last_permit
            .checked_add(1)
            .expect("submission permits exhausted");
        let entry = self.journal.get_mut(id).expect("unresolved submission");
        entry.permit = Some(self.last_permit);
        let mut params = entry.record.params.clone();
        params["submission_id"] = Value::String(id.into());
        Command::Submission(SubmissionRequest {
            connection,
            attachment,
            permit: entry.permit,
            method: entry.record.method(),
            params,
        })
    }

    pub(crate) fn register_send(
        &mut self,
        id: &str,
        command: &SubmissionRequest,
        request: RequestId,
    ) -> bool {
        let Some(entry) = self.journal.get_mut(id) else {
            return false;
        };
        if command.permit.is_none() || entry.permit != command.permit {
            return false;
        }
        entry.permit = None;
        entry.origin.get_or_insert((command.connection, request));
        entry.status = Status::Sending;
        true
    }

    pub(crate) fn lose(&mut self, id: &str) {
        if let Some(entry) = self.journal.get_mut(id)
            && matches!(entry.status, Status::Sending)
        {
            entry.uncertain();
        }
    }

    pub(crate) fn retire(&mut self) {
        for entry in self.journal.values_mut() {
            if matches!(entry.status, Status::Ready) {
                entry.uncertain();
            }
            entry.permit = None;
        }
    }

    pub(crate) fn forget_restored(&mut self, code: &str) -> Vec<Command> {
        let ids: Vec<_> = self
            .journal
            .iter()
            .filter(|(_, entry)| entry.restored)
            .map(|(id, _)| id.clone())
            .collect();
        ids.into_iter()
            .map(|id| self.settle(&id, Status::Refused(Refusal::from_code(Some(code)))))
            .collect()
    }

    fn settle(&mut self, id: &str, status: Status) -> Command {
        self.journal
            .remove(id)
            .expect("settling an unresolved submission");
        if self
            .draft
            .as_ref()
            .is_some_and(|draft| draft.submission_id() == id)
        {
            if matches!(status, Status::Accepted { .. }) {
                self.draft = None;
            }
            self.draft_outcome = Some(status);
        }
        Command::SubmissionEffect(Effect::ForgetSubmission(id.into()))
    }

    fn accept(&mut self, id: &str, acceptance: Acceptance) -> Command {
        self.settle(
            id,
            Status::Accepted {
                submission_id: id.into(),
                acceptance,
            },
        )
    }

    pub(crate) fn observe(&mut self, event: &Event) -> Option<Command> {
        let (id, method, acceptance) = match event {
            Event::RunStarted(e) if !e.run_id.is_empty() => (
                e.submission_id.as_deref()?,
                Method::RunPrompt,
                Acceptance::Prompt {
                    run_id: e.run_id.clone(),
                },
            ),
            Event::InputQueued(e) if !e.input_id.is_empty() => (
                e.submission_id.as_deref()?,
                Method::RunMessage,
                Acceptance::Message {
                    input_id: e.input_id.clone(),
                },
            ),
            Event::InputDelivered(e) if !e.input_id.is_empty() => (
                e.submission_id.as_deref()?,
                Method::RunMessage,
                Acceptance::Message {
                    input_id: e.input_id.clone(),
                },
            ),
            _ => return None,
        };
        let entry = self.journal.get(id)?;
        (entry.record.method() == method
            && matches!(entry.status, Status::Sending | Status::Uncertain(_)))
        .then(|| self.accept(id, acceptance))
    }

    pub(crate) fn lookups<'a>(
        &'a self,
        session_id: &'a str,
        connection: Connection,
        attachment: Option<RequestId>,
    ) -> impl Iterator<Item = Command> + 'a {
        self.journal.iter().filter_map(move |(id, entry)| {
            if !matches!(entry.status, Status::Uncertain(_)) {
                return None;
            }
            Some(lookup(session_id, id, connection, attachment))
        })
    }

    pub(crate) fn send_reply(
        &mut self,
        id: &str,
        reply: Reply,
        reconcile: impl FnOnce() -> Option<Command>,
    ) -> Option<Command> {
        let entry = self.journal.get_mut(id)?;
        if !matches!(entry.status, Status::Sending) {
            return None;
        }
        match reply.outcome {
            Ok(CallResult::RunPrompt(r)) if !r.run_id.is_empty() => {
                Some(self.accept(id, Acceptance::Prompt { run_id: r.run_id }))
            }
            Ok(CallResult::RunMessage(r)) if !r.input_id.is_empty() => Some(self.accept(
                id,
                Acceptance::Message {
                    input_id: r.input_id,
                },
            )),
            Err(e) if server_code(&e) == Some("submission_conflict") => {
                Some(self.settle(id, Status::Refused(Refusal::SubmissionConflict)))
            }
            Err(e) if server_code(&e) == Some("invalid_params") => {
                // Poo exposes terminality through lookup, not the direct error.
                entry.uncertain();
                reconcile()
            }
            _ => {
                entry.uncertain();
                None
            }
        }
    }

    pub(crate) fn lookup_reply(
        &mut self,
        id: &str,
        outcome: Result<CallResult, ReplyError>,
    ) -> Option<Command> {
        let entry = self.journal.get_mut(id)?;
        if !matches!(entry.status, Status::Uncertain(_) | Status::Sending) {
            return None;
        }
        let Ok(CallResult::SessionSubmission(result)) = outcome else {
            return None;
        };
        match (
            result.status.as_str(),
            entry.record.method(),
            result.run_id,
            result.input_id,
            result.error_code,
        ) {
            ("accepted", Method::RunPrompt, Some(run_id), None, None) if !run_id.is_empty() => {
                Some(self.accept(id, Acceptance::Prompt { run_id }))
            }
            ("accepted", Method::RunMessage, None, Some(input_id), None)
                if !input_id.is_empty() =>
            {
                Some(self.accept(id, Acceptance::Message { input_id }))
            }
            ("refused", _, None, None, Some(code)) if !code.is_empty() => {
                Some(self.settle(id, Status::Refused(Refusal::from_code(Some(&code)))))
            }
            ("unknown", _, None, None, None) => {
                if let Status::Uncertain(uncertainty) = &mut entry.status {
                    uncertainty.resolution = Resolution::Unknown;
                }
                None
            }
            _ => None,
        }
    }
}

pub(crate) fn lookup(
    session_id: &str,
    id: &str,
    connection: Connection,
    attachment: Option<RequestId>,
) -> Command {
    Command::Submission(SubmissionRequest {
        connection,
        attachment,
        permit: None,
        method: Method::SessionSubmission,
        params: json!({"session_id":session_id, "submission_id":id}),
    })
}

fn input(method: Method, params: Value) -> Result<(InputKind, Value), Unavailable> {
    let (kind, params) = match method {
        Method::RunPrompt => {
            let p: poo::PromptParams =
                serde_json::from_value(params).map_err(|_| Unavailable::InvalidInput)?;
            if p.submission_id.is_some() || p.session_id.is_empty() {
                return Err(Unavailable::InvalidInput);
            }
            (InputKind::Prompt, serde_json::to_value(p))
        }
        Method::RunMessage => {
            let mut p: poo::MessageParams =
                serde_json::from_value(params).map_err(|_| Unavailable::InvalidInput)?;
            if p.submission_id.is_some() || p.session_id.is_empty() {
                return Err(Unavailable::InvalidInput);
            }
            if p.mode.as_deref() == Some("steer") {
                p.mode = None;
            }
            (InputKind::Message, serde_json::to_value(p))
        }
        _ => return Err(Unavailable::InvalidInput),
    };
    Ok((kind, params.map_err(|_| Unavailable::InvalidInput)?))
}

impl Store {
    pub(crate) fn submissions_enabled(&self) -> bool {
        self.capabilities.as_ref().and_then(|c| c.input_submissions) == Some(true)
    }

    /// Prepare a prompt or message for persistence. No wire command exists until
    /// the host acknowledges the immutable record with `submission_persisted`.
    pub fn send_input(&mut self, command: Command) -> Result<Command, Unavailable> {
        let Command::Request { method, params } = command else {
            return Err(Unavailable::InvalidInput);
        };
        let (kind, params) = input(method, params)?;
        let connection = self.connection.ok_or(Unavailable::NotAttached)?;
        let id = params["session_id"].as_str().expect("validated input");
        let s = self.attached_submission(id)?;
        if matches!(
            s.submission.status(),
            Some(Status::Persisting | Status::Ready | Status::Sending)
        ) {
            return Err(Unavailable::Sending);
        }
        if s.submission
            .journal
            .values()
            .any(|e| e.record.kind == kind && e.record.params == params)
        {
            return Err(Unavailable::Uncertain);
        }
        let mut entropy = [0; 16];
        getrandom::fill(&mut entropy).map_err(|_| Unavailable::Entropy)?;
        let submission_id = format!("{:032x}", u128::from_be_bytes(entropy));
        let record = Record {
            submission_id,
            kind,
            params,
        };
        s.submission
            .insert(record.clone(), Some((connection, s.confirmed_by)));
        Ok(Command::SubmissionEffect(Effect::PersistSubmission(record)))
    }

    /// Acknowledge a durable write once. An acknowledgment for a retired
    /// attachment keeps the input uncertain; it does not send on another socket.
    pub fn submission_persisted(&mut self, id: &str) -> Option<Command> {
        let live = self.submissions_enabled();
        let (session_id, s) = self
            .sessions
            .iter_mut()
            .find(|(_, s)| s.submission.journal.contains_key(id))?;
        let attached = live && s.subscribed();
        let entry = s.submission.journal.get_mut(id)?;
        let (connection, attachment) = entry.persist_on.take()?;
        if !attached || self.connection != Some(connection) || attachment != s.confirmed_by {
            entry.uncertain();
            return self
                .connection
                .filter(|_| attached)
                .map(|connection| lookup(session_id, id, connection, s.confirmed_by));
        }
        entry.status = Status::Ready;
        Some(s.submission.authorize(id, connection, attachment))
    }

    /// Restore persisted records before initialization. Restoration never sends
    /// input and does not assume the previous process reached the wire.
    pub fn restore_submissions(
        &mut self,
        records: impl IntoIterator<Item = Record>,
    ) -> Result<(), Unavailable> {
        if self.capabilities.is_some() {
            return Err(Unavailable::InvalidInput);
        }
        let records: Vec<_> = records.into_iter().collect();
        let mut ids: HashSet<_> = self
            .sessions
            .values()
            .flat_map(|s| s.submission.journal.keys().map(String::as_str))
            .collect();
        for record in &records {
            let id = record.submission_id();
            if id.trim().is_empty()
                || id.len() > 128
                || !ids.insert(id)
                || !input(record.method(), record.params.clone())
                    .is_ok_and(|(_, normalized)| normalized == record.params)
            {
                return Err(Unavailable::InvalidInput);
            }
        }
        for record in records {
            let s = self.sessions.entry(record.session_id().into()).or_default();
            s.reconnect = true;
            s.submission.insert(record, None);
        }
        Ok(())
    }

    /// Explicit owner consent for this exact persisted submission and no other.
    pub fn resend_input(&mut self, session_id: &str, id: &str) -> Result<Command, Unavailable> {
        let connection = self.connection.ok_or(Unavailable::NotAttached)?;
        let s = self.attached_submission(session_id)?;
        let Some(entry) = s.submission.journal.get(id) else {
            return Err(Unavailable::NotUnknown);
        };
        if !matches!(&entry.status, Status::Uncertain(u) if u.resolution == Resolution::Unknown)
            || entry.permit.is_some()
        {
            return Err(Unavailable::NotUnknown);
        }
        Ok(s.submission.authorize(id, connection, s.confirmed_by))
    }

    fn attached_submission(
        &mut self,
        session_id: &str,
    ) -> Result<&mut crate::Session, Unavailable> {
        if !self.submissions_enabled() {
            return Err(Unavailable::Unsupported);
        }
        self.sessions
            .get_mut(session_id)
            .filter(|s| s.subscribed())
            .ok_or(Unavailable::NotAttached)
    }
}
