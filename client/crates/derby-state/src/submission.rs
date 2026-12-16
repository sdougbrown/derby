//! Host-persisted input receipts. The draft is a projection, not the journal.

pub mod upload;

use crate::{
    Command, Commands, Connection, Phase, Session, Store, load_session, reconcile_attach,
    server_code,
};
use derby_wire::{CallResult, Event, Method, Reply, ReplyError, RequestId, poo};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::{
    collections::{BTreeMap, HashSet},
    sync::{Arc, Weak},
};

#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
enum InputKind {
    Prompt,
    Message,
}

/// Replace atomically by submission ID in effect order. Once submitted the input is immutable.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Record {
    submission_id: String,
    kind: InputKind,
    params: Value,
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    uploads: Vec<upload::Upload>,
    #[serde(default)]
    revision: u64,
    #[serde(default)]
    draft: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    refusal: Option<Refusal>,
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
    pub fn refusal(&self) -> Option<&Refusal> {
        self.refusal.as_ref()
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

/// A submission operation bound to its connection and, for sends and lookups,
/// to the session attachment it uses.
#[derive(Clone, Debug)]
pub struct SubmissionRequest {
    pub(crate) connection: Connection,
    pub(crate) attachment: Option<RequestId>,
    permit: Permit,
    _retry: Option<Arc<()>>,
    pub(crate) method: Method,
    pub(crate) params: Value,
}

impl SubmissionRequest {
    pub(crate) fn establish(connection: Connection, command: Command) -> Command {
        let (method, params) = command.into_request().expect("establishment request");
        Command::Submission(Self {
            connection,
            attachment: None,
            permit: Permit::Establish,
            _retry: None,
            method,
            params,
        })
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Acceptance {
    Prompt { run_id: String },
    Message { input_id: String },
}

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum Refusal {
    UnsupportedAttachment,
    SubmissionConflict,
    InvalidParams,
    Server { code: Option<String> },
}

impl Refusal {
    fn from_code(code: Option<&str>) -> Self {
        match code {
            Some("unsupported_attachment") => Self::UnsupportedAttachment,
            Some("submission_conflict") => Self::SubmissionConflict,
            Some("invalid_params") => Self::InvalidParams,
            code => Self::Server {
                code: code.map(str::to_owned),
            },
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Status {
    Draft,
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

#[derive(Clone, Debug, PartialEq, Eq)]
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
    /// The session could not be found. The owner can discard the record,
    /// or reconcile it by establishing the session again.
    SessionMissing,
}

#[derive(Debug, PartialEq, Eq)]
pub enum Unavailable {
    AttachmentRefsUnsupported,
    AttachmentsNotReady,
    UploadRefused(upload::Failure),
    Refused(Refusal),
    Unsupported,
    NotAttached,
    InvalidInput,
    Entropy,
    Sending,
    Uncertain,
    NotUnknown,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Permit {
    Ready,
    Resend(u64),
    Lookup,
    Establish,
}

type Scope = (Connection, Option<RequestId>);
type Call = (Connection, RequestId);

#[derive(Debug)]
enum Lifecycle {
    Draft {
        persisting: bool,
    },
    Persisting {
        scope: Option<Scope>,
    },
    Ready {
        retry: Option<(Scope, Weak<()>)>,
    },
    InFlight {
        connection: Connection,
        request: RequestId,
        direct: bool,
    },
    Uncertain {
        cause: Cause,
    },
    /// A persisted prompt waiting for the session to finish settling.
    WaitingAdmission,
    Settled {
        outcome: Outcome,
    },
}

#[derive(Debug)]
enum Cause {
    Unconfirmed {
        original_request: Option<Call>,
    },
    Unknown {
        original_request: Option<Call>,
        consent: Option<u64>,
    },
    SessionMissing {
        original_request: Option<Call>,
    },
}

#[derive(Debug)]
enum Outcome {
    Accepted(Acceptance),
    Refused(Refusal),
    Discarded,
}

impl Outcome {
    fn status(&self, id: &str) -> Option<Status> {
        match self {
            Self::Accepted(acceptance) => Some(Status::Accepted {
                submission_id: id.into(),
                acceptance: acceptance.clone(),
            }),
            Self::Refused(refusal) => Some(Status::Refused(refusal.clone())),
            Self::Discarded => None,
        }
    }
}

enum Step {
    Persisted(Option<Scope>),
    Prepare(Scope, Weak<()>),
    RetireOffer(Scope),
    Bind { call: Call, permit: Permit },
    Consent(u64),
    Retire,
    Unconfirmed(Call),
    Unknown,
    Admit,
    Resolve(Outcome),
    Missing,
    Resume,
    Discard,
}

#[derive(Debug)]
struct Entry {
    record: Record,
    lifecycle: Lifecycle,
    transfer: Weak<()>,
    /// This record was translated from a steer after its run ended.
    translated: bool,
}

impl Entry {
    fn step(&mut self, step: Step) -> bool {
        use Cause::{Unconfirmed, Unknown};
        use Lifecycle::{Draft, InFlight, Persisting, Ready, Settled, Uncertain, WaitingAdmission};

        self.lifecycle = match (&self.lifecycle, step) {
            (Persisting { scope: Some(scope) }, Step::Persisted(Some(live))) if *scope == live => {
                Ready { retry: None }
            }
            (Persisting { .. }, Step::Retire) => Persisting { scope: None },
            (Persisting { .. }, Step::Persisted(_)) => Uncertain {
                cause: Unconfirmed {
                    original_request: None,
                },
            },
            (Ready { retry }, Step::Prepare(scope, offer))
                if retry
                    .as_ref()
                    .is_none_or(|(sent_on, _)| sent_on.0 != scope.0) =>
            {
                Ready {
                    retry: Some((scope, offer)),
                }
            }
            (
                Ready {
                    retry: Some((sent_on, offer)),
                },
                Step::RetireOffer(scope),
            ) if sent_on.0 == scope.0 && (*sent_on != scope || offer.upgrade().is_none()) => {
                Uncertain {
                    cause: Unconfirmed {
                        original_request: None,
                    },
                }
            }
            (
                Ready { .. },
                Step::Bind {
                    call: (connection, request),
                    permit: Permit::Ready,
                },
            ) => InFlight {
                connection,
                request,
                direct: true,
            },
            (
                Uncertain {
                    cause:
                        Unknown {
                            original_request, ..
                        },
                },
                Step::Consent(consent),
            ) => Uncertain {
                cause: Unknown {
                    original_request: *original_request,
                    consent: Some(consent),
                },
            },
            (
                Uncertain {
                    cause:
                        Unknown {
                            consent: Some(expected),
                            ..
                        },
                },
                Step::Bind {
                    call: (connection, request),
                    permit: Permit::Resend(consent),
                },
            ) if *expected == consent => InFlight {
                connection,
                request,
                direct: false,
            },
            (
                Uncertain {
                    cause:
                        Unknown {
                            original_request,
                            consent: Some(_),
                        },
                },
                Step::Retire,
            ) => Uncertain {
                cause: Unknown {
                    original_request: *original_request,
                    consent: None,
                },
            },
            (
                InFlight {
                    connection,
                    request,
                    ..
                },
                Step::Retire,
            ) => Uncertain {
                cause: Unconfirmed {
                    original_request: Some((*connection, *request)),
                },
            },
            (
                InFlight {
                    connection,
                    request,
                    ..
                },
                Step::Unconfirmed(call),
            ) if (*connection, *request) == call => Uncertain {
                cause: Unconfirmed {
                    original_request: Some(call),
                },
            },
            (
                Uncertain {
                    cause: Unconfirmed { original_request },
                },
                Step::Unknown,
            ) => {
                self.record.reconcile_uploads();
                Uncertain {
                    cause: Unknown {
                        original_request: *original_request,
                        consent: None,
                    },
                }
            }
            (WaitingAdmission, Step::Admit) => Ready { retry: None },
            (InFlight { .. } | Uncertain { .. }, Step::Resolve(outcome)) => Settled { outcome },
            (Uncertain { cause }, Step::Missing) => Uncertain {
                cause: Cause::SessionMissing {
                    original_request: match cause {
                        Unconfirmed { original_request }
                        | Unknown {
                            original_request, ..
                        }
                        | Cause::SessionMissing { original_request } => *original_request,
                    },
                },
            },
            (Ready { .. }, Step::Missing) => Uncertain {
                cause: Cause::SessionMissing {
                    original_request: None,
                },
            },
            (
                Uncertain {
                    cause: Cause::SessionMissing { original_request },
                },
                Step::Resume,
            ) => Uncertain {
                cause: Unconfirmed {
                    original_request: *original_request,
                },
            },
            (
                Draft { .. }
                | Uncertain { .. }
                | Ready { .. }
                | Persisting { .. }
                | WaitingAdmission,
                Step::Discard,
            ) => Settled {
                outcome: Outcome::Discarded,
            },
            _ => return false,
        };
        true
    }

    fn translate_to_prompt(&mut self, scope: Scope) {
        self.record.kind = InputKind::Prompt;
        if let Some(params) = self.record.params.as_object_mut() {
            params.remove("mode");
        }
        self.record.revision += 1;
        self.translated = true;
        self.lifecycle = Lifecycle::Persisting { scope: Some(scope) };
    }

    fn status(&self) -> Option<Status> {
        Some(match &self.lifecycle {
            Lifecycle::Draft { persisting: true } => Status::Persisting,
            Lifecycle::Draft { .. }
                if self.record.refusal == Some(Refusal::UnsupportedAttachment) =>
            {
                Status::Ready
            }
            Lifecycle::Draft { .. } => self
                .record
                .refusal
                .clone()
                .map(Status::Refused)
                .unwrap_or(Status::Draft),
            Lifecycle::Persisting { .. } => Status::Persisting,
            Lifecycle::Ready { .. } => Status::Ready,
            Lifecycle::InFlight { .. } | Lifecycle::WaitingAdmission => Status::Sending,
            Lifecycle::Uncertain { cause } => {
                let (original_request, resolution) = match cause {
                    Cause::Unconfirmed { original_request } => {
                        (*original_request, Resolution::Unconfirmed)
                    }
                    Cause::Unknown {
                        original_request, ..
                    } => (*original_request, Resolution::Unknown),
                    Cause::SessionMissing { original_request } => {
                        (*original_request, Resolution::SessionMissing)
                    }
                };
                Status::Uncertain(Uncertainty {
                    original_request,
                    submission_id: self.record.submission_id.clone(),
                    resolution,
                })
            }
            Lifecycle::Settled { outcome } => return outcome.status(self.record.submission_id()),
        })
    }

    fn needs_lookup(&self) -> bool {
        matches!(
            self.lifecycle,
            Lifecycle::Uncertain {
                cause: Cause::Unconfirmed { .. }
            }
        )
    }

    fn send(
        &self,
        (connection, attachment): Scope,
        permit: Permit,
        retry: Option<Arc<()>>,
    ) -> Command {
        let mut params = self.record.params.clone();
        params["submission_id"] = Value::String(self.record.submission_id.clone());
        Command::Submission(SubmissionRequest {
            connection,
            attachment,
            permit,
            _retry: retry,
            method: self.record.method(),
            params,
        })
    }
}

#[derive(Debug, Default)]
pub struct Submission {
    draft: Option<Record>,
    draft_outcome: Option<Status>,
    journal: BTreeMap<String, Entry>,
    last_consent: u64,
}

impl Submission {
    pub fn draft(&self) -> Option<&Record> {
        let draft = self.draft.as_ref()?;
        Some(
            self.journal
                .get(draft.submission_id())
                .map_or(draft, |entry| &entry.record),
        )
    }

    pub fn status(&self) -> Option<Status> {
        self.draft
            .as_ref()
            .and_then(|d| self.unresolved(d.submission_id()))
            .or_else(|| self.draft_outcome.clone())
    }

    pub fn unresolved(&self, id: &str) -> Option<Status> {
        self.journal.get(id)?.status()
    }

    pub fn unresolved_records(&self) -> impl Iterator<Item = &Record> {
        self.journal.values().map(|entry| &entry.record)
    }

    pub(crate) fn has_unresolved(&self) -> bool {
        !self.journal.is_empty()
    }

    pub(crate) fn needs_attachment(&self) -> bool {
        self.journal.values().any(|entry| {
            entry.needs_lookup()
                || matches!(
                    entry.lifecycle,
                    Lifecycle::Ready { .. } | Lifecycle::WaitingAdmission
                )
        })
    }

    fn insert(&mut self, record: Record, scope: Option<Scope>) {
        let lifecycle = match scope {
            _ if record.draft => Lifecycle::Draft {
                persisting: scope.is_some(),
            },
            Some(scope) => Lifecycle::Persisting { scope: Some(scope) },
            None => Lifecycle::Uncertain {
                cause: Cause::Unconfirmed {
                    original_request: None,
                },
            },
        };
        self.draft = Some(record.clone());
        self.draft_outcome = None;
        self.journal.insert(
            record.submission_id.clone(),
            Entry {
                record,
                lifecycle,
                transfer: Weak::new(),
                translated: false,
            },
        );
    }

    pub(crate) fn register_send(
        &mut self,
        id: &str,
        command: &SubmissionRequest,
        request: RequestId,
    ) -> bool {
        self.journal.get_mut(id).is_some_and(|entry| {
            entry.step(Step::Bind {
                call: (command.connection, request),
                permit: command.permit,
            })
        })
    }

    pub(crate) fn needs_lookup(&self, id: &str) -> bool {
        self.journal.get(id).is_some_and(Entry::needs_lookup)
    }

    pub(crate) fn retire(&mut self) {
        for entry in self.journal.values_mut() {
            entry.step(Step::Retire);
        }
    }

    pub(crate) fn resume_missing(&mut self) {
        for entry in self.journal.values_mut() {
            entry.step(Step::Resume);
        }
    }

    pub(crate) fn missing(&mut self) -> Commands {
        let ids: Vec<_> = self.journal.keys().cloned().collect();
        ids.into_iter()
            .filter_map(|id| self.advance(&id, Step::Missing))
            .collect()
    }

    fn advance(&mut self, id: &str, step: Step) -> Option<Command> {
        let entry = self.journal.get_mut(id)?;
        if !entry.step(step) {
            return None;
        }
        let Lifecycle::Settled { outcome } = &entry.lifecycle else {
            return None;
        };
        if let Outcome::Refused(reason) = outcome
            && !entry.record.uploads.is_empty()
        {
            entry.record.refusal = Some(reason.clone());
            return Some(entry.persist_draft());
        }
        if self
            .draft
            .as_ref()
            .is_some_and(|draft| draft.submission_id() == id)
        {
            if matches!(outcome, Outcome::Accepted(_)) {
                self.draft = None;
            }
            self.draft_outcome = outcome.status(id);
        }
        self.journal.remove(id);
        Some(Command::SubmissionEffect(Effect::ForgetSubmission(
            id.into(),
        )))
    }

    fn accept(&mut self, id: &str, acceptance: Acceptance) -> Option<Command> {
        if !self.journal.contains_key(id) {
            log::debug!("ignoring acceptance for untracked submission {id}");
        }
        self.advance(id, Step::Resolve(Outcome::Accepted(acceptance)))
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
        if self
            .journal
            .get(id)
            .is_some_and(|entry| entry.record.method() != method)
        {
            return None;
        }
        self.accept(id, acceptance)
    }

    pub(crate) fn send_reply(
        &mut self,
        id: &str,
        call: Call,
        scope: Scope,
        reply: Reply,
    ) -> Option<Command> {
        match reply.outcome {
            Ok(CallResult::RunPrompt(r)) if !r.run_id.is_empty() => {
                self.accept(id, Acceptance::Prompt { run_id: r.run_id })
            }
            Ok(CallResult::RunMessage(r)) if !r.input_id.is_empty() => self.accept(
                id,
                Acceptance::Message {
                    input_id: r.input_id,
                },
            ),
            Err(e) if server_code(&e) == Some("submission_conflict") => self.advance(
                id,
                Step::Resolve(Outcome::Refused(Refusal::SubmissionConflict)),
            ),
            // The model rejected this attempt before admission. Poo does not
            // retain this outcome; only an explicit send may spend the ID again.
            Err(e) if server_code(&e) == Some("unsupported_attachment") => {
                let entry = self.journal.get_mut(id)?;
                if !matches!(entry.lifecycle, Lifecycle::InFlight { connection, request, .. } if (connection,request)==call)
                {
                    return None;
                }
                self.advance(
                    id,
                    Step::Resolve(Outcome::Refused(Refusal::UnsupportedAttachment)),
                )
            }
            // A steer refused because its run ended never entered the retained
            // window. Re-save the input as a prompt under the same submission
            // ID: a transient refusal does not reserve the ID, and the person's
            // draft should still start a run once the session is idle.
            Err(ReplyError::Server(error))
                if error
                    .data
                    .as_ref()
                    .is_some_and(|data| data.code == "not_running")
                    && self.journal.get(id).is_some_and(|entry| {
                        entry.record.method() == Method::RunMessage
                            && !entry.translated
                            && matches!(
                                entry.lifecycle,
                                Lifecycle::InFlight {
                                    connection,
                                    request,
                                    direct: true,
                                } if (connection, request) == call
                            )
                    }) =>
            {
                let entry = self.journal.get_mut(id)?;
                entry.translate_to_prompt(scope);
                Some(Command::SubmissionEffect(Effect::PersistSubmission(
                    entry.record.clone(),
                )))
            }
            // The translated prompt raced a settling run. Wait for the next
            // confirmed open admission instead of surfacing a refusal.
            Err(ReplyError::Server(error))
                if error.data.as_ref().is_some_and(|data| data.code == "busy")
                    && self.journal.get(id).is_some_and(|entry| {
                        entry.translated
                            && matches!(
                                entry.lifecycle,
                                Lifecycle::InFlight {
                                    connection,
                                    request,
                                    direct: true,
                                } if (connection, request) == call
                            )
                    }) =>
            {
                let entry = self.journal.get_mut(id)?;
                entry.lifecycle = Lifecycle::WaitingAdmission;
                None
            }
            // Poo exposes terminality through lookup, not the direct error.
            _ => self.advance(id, Step::Unconfirmed(call)),
        }
    }

    pub(crate) fn lookup_reply(
        &mut self,
        id: &str,
        outcome: Result<CallResult, ReplyError>,
    ) -> Option<Command> {
        let Some(method) = self.journal.get(id).map(|entry| entry.record.method()) else {
            if matches!(outcome, Ok(CallResult::SessionSubmission(result)) if result.status == "accepted")
            {
                log::debug!("ignoring lookup acceptance for untracked submission {id}");
            }
            return None;
        };
        let result = match outcome {
            Ok(CallResult::SessionSubmission(result)) => result,
            Err(error) if server_code(&error) == Some("session_not_found") => {
                return self.advance(id, Step::Missing);
            }
            _ => return None,
        };
        match (
            result.status.as_str(),
            method,
            result.run_id,
            result.input_id,
            result.error_code,
        ) {
            ("accepted", Method::RunPrompt, Some(run_id), None, None) if !run_id.is_empty() => {
                self.accept(id, Acceptance::Prompt { run_id })
            }
            ("accepted", Method::RunMessage, None, Some(input_id), None)
                if !input_id.is_empty() =>
            {
                self.accept(id, Acceptance::Message { input_id })
            }
            ("refused", _, None, None, Some(code)) if code == "session_not_found" => {
                self.advance(id, Step::Missing)
            }
            ("refused", _, None, None, Some(code)) if !code.is_empty() => self.advance(
                id,
                Step::Resolve(Outcome::Refused(Refusal::from_code(Some(&code)))),
            ),
            ("unknown", _, None, None, None) => self.advance(id, Step::Unknown),
            _ => None,
        }
    }
}

fn lookup(session_id: &str, id: &str, (connection, attachment): Scope) -> Command {
    Command::Submission(SubmissionRequest {
        connection,
        attachment,
        permit: Permit::Lookup,
        _retry: None,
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

impl Session {
    pub(crate) fn submission_attachment(
        &mut self,
        id: &str,
        attach: bool,
        live: bool,
    ) -> Option<Command> {
        if self.uncertain_load.is_some() {
            // A load may already have opened the session. Check the hub first.
            return attach.then(|| reconcile_attach(id));
        }
        match self.phase {
            // A journal entry proves durability, even without a list row.
            Phase::Closed => Some(load_session(id)),
            Phase::Idle if attach && self.opening.is_some() && live => self.attach(id, live),
            Phase::Idle | Phase::Blocked if attach => Some(reconcile_attach(id)),
            _ => None,
        }
    }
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
        if s.submission.journal.values().any(|e| {
            matches!(
                e.lifecycle,
                Lifecycle::Persisting { .. }
                    | Lifecycle::Ready { .. }
                    | Lifecycle::InFlight { .. }
                    | Lifecycle::Uncertain { .. }
            ) && e.record.kind == kind
                && e.record.params == params
        }) {
            return Err(Unavailable::Uncertain);
        }
        if params["attachments"]
            .as_array()
            .is_some_and(|items| !items.is_empty())
        {
            return Err(Unavailable::AttachmentsNotReady);
        }
        let record = Record {
            submission_id: upload::random_id()?,
            kind,
            params,
            uploads: vec![],
            revision: 0,
            draft: false,
            refusal: None,
        };
        s.submission
            .insert(record.clone(), Some((connection, s.confirmed_by)));
        Ok(Command::SubmissionEffect(Effect::PersistSubmission(record)))
    }

    /// Acknowledge a durable write once. An acknowledgment for a retired
    /// attachment keeps the input uncertain; it does not send on another socket.
    pub fn submission_persisted(&mut self, id: &str) -> Option<Command> {
        let enabled = self.submissions_enabled();
        let (session_id, s) = self.sessions.iter_mut().find(|(_, s)| {
            s.submission
                .journal
                .values()
                .any(|e| e.record.persistence_id() == id)
        })?;
        let scope = self
            .connection
            .filter(|_| enabled && s.subscribed())
            .map(|connection| (connection, s.confirmed_by));
        let entry = s
            .submission
            .journal
            .values_mut()
            .find(|e| e.record.persistence_id() == id)?;
        if let Lifecycle::Draft { persisting } = &mut entry.lifecycle {
            *persisting = false;
            return None;
        }
        if !entry.step(Step::Persisted(scope)) {
            return None;
        }
        if matches!(entry.lifecycle, Lifecycle::Ready { .. }) {
            return Some(entry.send(scope.expect("live persistence scope"), Permit::Ready, None));
        }
        let session_id = session_id.clone();
        let id = entry.record.submission_id.clone();
        self.resolve_submissions(Some(&session_id), Some(&id)).pop()
    }

    /// Forget an unbound record without clearing its draft or replaying its input.
    pub fn discard_submission(
        &mut self,
        session_id: &str,
        id: &str,
    ) -> Result<Command, Unavailable> {
        let s = self
            .sessions
            .get_mut(session_id)
            .ok_or(Unavailable::NotUnknown)?;
        if matches!(
            s.submission.journal.get(id).map(|entry| &entry.lifecycle),
            Some(Lifecycle::InFlight { .. })
        ) {
            return Err(Unavailable::Sending);
        }
        s.submission
            .advance(id, Step::Discard)
            .ok_or(Unavailable::NotUnknown)
    }

    /// Establishments are shared by the session; once attached each record owns its lookup.
    pub(crate) fn resolve_submissions(
        &mut self,
        only: Option<&str>,
        record: Option<&str>,
    ) -> Commands {
        let Some(connection) = self.connection.filter(|_| self.submissions_enabled()) else {
            return vec![];
        };
        let attach = self
            .capabilities
            .as_ref()
            .is_some_and(|c| c.attach == Some(true));
        let live = self.live_enabled();
        let mut commands = vec![];
        for (id, s) in &mut self.sessions {
            if only.is_some_and(|only| only != id)
                || !s.submission.needs_attachment()
                || self.operations.values().any(|op| op.establishes(id))
            {
                continue;
            }
            if s.subscribed() {
                let confirmation = s.confirmation();
                let scope = (connection, s.confirmed_by);
                let admission_open = !live || s.live_admission() == Some("open");
                for (submission_id, entry) in &mut s.submission.journal {
                    if record.is_some_and(|only| only != submission_id) {
                        continue;
                    }
                    if matches!(entry.lifecycle, Lifecycle::WaitingAdmission)
                        && (!admission_open || !entry.step(Step::Admit))
                    {
                        continue;
                    }
                    if matches!(entry.lifecycle, Lifecycle::Ready { .. }) {
                        if entry
                            .record
                            .check_uploads(self.capabilities.as_ref())
                            .is_err()
                        {
                            continue;
                        }
                        // A dropped retry cannot spend another send allowance on this socket.
                        if !entry.step(Step::RetireOffer(scope)) {
                            let retry = Arc::new(());
                            if entry.step(Step::Prepare(scope, Arc::downgrade(&retry))) {
                                commands.push(entry.send(scope, Permit::Ready, Some(retry)));
                            }
                            continue;
                        }
                    }
                    if entry.needs_lookup()
                        && !self
                            .operations
                            .values()
                            .any(|op| op.looks_up(id, confirmation, submission_id))
                    {
                        commands.push(lookup(id, submission_id, scope));
                    }
                }
            } else if let Some(command) = s.submission_attachment(id, attach, live) {
                commands.push(SubmissionRequest::establish(connection, command));
            }
        }
        commands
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
                || !record.valid_uploads()
                || !input(record.method(), record.params.clone())
                    .is_ok_and(|(_, normalized)| normalized == record.params)
            {
                return Err(Unavailable::InvalidInput);
            }
        }
        for mut record in records {
            record.reconcile_uploads();
            let s = self.sessions.entry(record.session_id().into()).or_default();
            s.reconnect = true;
            s.submission.insert(record, None);
        }
        Ok(())
    }

    /// Explicit owner consent for this exact persisted submission and no other.
    pub fn resend_input(&mut self, session_id: &str, id: &str) -> Result<Command, Unavailable> {
        let connection = self.connection.ok_or(Unavailable::NotAttached)?;
        if let Some(entry) = self
            .sessions
            .get(session_id)
            .and_then(|s| s.submission.journal.get(id))
        {
            entry.record.check_uploads(self.capabilities.as_ref())?;
        }
        let s = self.attached_submission(session_id)?;
        let entry = s
            .submission
            .journal
            .get_mut(id)
            .ok_or(Unavailable::NotUnknown)?;
        s.submission.last_consent = s
            .submission
            .last_consent
            .checked_add(1)
            .expect("submission consent IDs exhausted");
        let consent = s.submission.last_consent;
        if !entry.step(Step::Consent(consent)) {
            return Err(Unavailable::NotUnknown);
        }
        Ok(entry.send((connection, s.confirmed_by), Permit::Resend(consent), None))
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
