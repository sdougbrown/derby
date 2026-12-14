//! Drafts and session-scoped submission outcomes. The store retains these
//! across connection retirement; only the operation table owns pending calls.

use crate::{Command, Connection, Store, request, server_code};
use derby_wire::{CallResult, Event, Method, Reply, ReplyError, RequestId, poo};
use serde_json::Value;

#[derive(Debug, PartialEq, Eq)]
pub struct Draft {
    pub submission_id: String,
    method: Method,
    params: Value,
}

impl Draft {
    pub fn method(&self) -> Method {
        self.method
    }

    pub fn params(&self) -> &Value {
        &self.params
    }

    fn command(&self) -> Command {
        let mut params = self.params.clone();
        params["submission_id"] = Value::String(self.submission_id.clone());
        Command::Request {
            method: self.method,
            params,
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Acceptance {
    Prompt { run_id: String },
    Message { input_id: String },
}

#[derive(Debug, PartialEq, Eq)]
pub enum Refusal {
    SubmissionConflict,
    Server { code: Option<String> },
}

impl Refusal {
    fn from_code(code: Option<&str>) -> Self {
        match code {
            Some("submission_conflict") => Self::SubmissionConflict,
            code => Self::Server {
                code: code.map(str::to_owned),
            },
        }
    }
}

#[derive(Debug, PartialEq, Eq)]
pub enum Status {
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
    pub connection: Connection,
    pub request: RequestId,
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

#[derive(Debug, Default)]
pub struct Submission {
    draft: Option<Draft>,
    status: Option<Status>,
}

impl Submission {
    pub fn draft(&self) -> Option<&Draft> {
        self.draft.as_ref()
    }

    pub fn status(&self) -> Option<&Status> {
        self.status.as_ref()
    }

    pub(crate) fn matches(&self, id: &str, method: Method) -> bool {
        self.draft
            .as_ref()
            .is_some_and(|d| d.submission_id == id && d.method == method)
    }

    pub(crate) fn sending(&mut self) -> bool {
        let resending = matches!(self.status, Some(Status::Uncertain(_)));
        self.status = Some(Status::Sending);
        resending
    }

    pub(crate) fn lose(&mut self, connection: Connection, request: RequestId, id: &str) {
        if matches!(self.status, Some(Status::Sending))
            && self.draft.as_ref().is_some_and(|d| d.submission_id == id)
        {
            self.status = Some(Status::Uncertain(Uncertainty {
                connection,
                request,
                submission_id: id.into(),
                resolution: Resolution::Unconfirmed,
            }));
        }
    }

    fn accept(&mut self, acceptance: Acceptance) {
        let draft = self.draft.take().expect("accepting an owned submission");
        self.status = Some(Status::Accepted {
            submission_id: draft.submission_id,
            acceptance,
        });
    }

    pub(crate) fn observe(&mut self, event: &Event) {
        if !matches!(self.status, Some(Status::Sending | Status::Uncertain(_))) {
            return;
        }
        let (id, method, acceptance) = match event {
            Event::RunStarted(e) if !e.run_id.is_empty() => (
                &e.submission_id,
                Method::RunPrompt,
                Acceptance::Prompt {
                    run_id: e.run_id.clone(),
                },
            ),
            Event::InputQueued(e) if !e.input_id.is_empty() => (
                &e.submission_id,
                Method::RunMessage,
                Acceptance::Message {
                    input_id: e.input_id.clone(),
                },
            ),
            Event::InputDelivered(e) if !e.input_id.is_empty() => (
                &e.submission_id,
                Method::RunMessage,
                Acceptance::Message {
                    input_id: e.input_id.clone(),
                },
            ),
            _ => return,
        };
        if id.as_deref().is_some_and(|id| self.matches(id, method)) {
            self.accept(acceptance);
        }
    }

    pub(crate) fn lookup(&self, session_id: &str) -> Option<Command> {
        let Some(Status::Uncertain(uncertainty)) = &self.status else {
            return None;
        };
        Some(request(
            Method::SessionSubmission,
            poo::SubmissionParams {
                session_id: session_id.into(),
                submission_id: uncertainty.submission_id.clone(),
            },
        ))
    }

    pub(crate) fn send_reply(
        &mut self,
        connection: Connection,
        id: &str,
        resending: bool,
        reply: Reply,
    ) {
        let Reply {
            id: request,
            method,
            outcome,
        } = reply;
        if !matches!(self.status, Some(Status::Sending)) || !self.matches(id, method) {
            return;
        }
        match outcome {
            Ok(CallResult::RunPrompt(r)) if !r.run_id.is_empty() => {
                self.accept(Acceptance::Prompt { run_id: r.run_id })
            }
            Ok(CallResult::RunMessage(r)) if !r.input_id.is_empty() => {
                self.accept(Acceptance::Message {
                    input_id: r.input_id,
                })
            }
            Err(e @ ReplyError::Server(_)) => {
                let code = server_code(&e);
                if resending && code == Some("busy") {
                    // An overlapping retry can be busy while the earlier send is accepted.
                    self.lose(connection, request, id);
                } else {
                    self.status = Some(Status::Refused(Refusal::from_code(code)));
                }
            }
            _ => self.lose(connection, request, id),
        }
    }

    pub(crate) fn lookup_reply(&mut self, id: &str, outcome: Result<CallResult, ReplyError>) {
        let Some(Status::Uncertain(uncertainty)) = &mut self.status else {
            return;
        };
        if uncertainty.submission_id != id {
            return;
        }
        let Some(draft) = &self.draft else {
            return;
        };
        let Ok(CallResult::SessionSubmission(result)) = outcome else {
            return;
        };
        match (
            result.status.as_str(),
            draft.method,
            result.run_id,
            result.input_id,
            result.error_code,
        ) {
            ("accepted", Method::RunPrompt, Some(run_id), None, None) if !run_id.is_empty() => {
                self.accept(Acceptance::Prompt { run_id });
            }
            ("accepted", Method::RunMessage, None, Some(input_id), None)
                if !input_id.is_empty() =>
            {
                self.accept(Acceptance::Message { input_id });
            }
            ("refused", _, None, None, Some(code)) if !code.is_empty() => {
                self.status = Some(Status::Refused(Refusal::from_code(Some(&code))));
            }
            ("unknown", _, None, None, None) => uncertainty.resolution = Resolution::Unknown,
            _ => {}
        }
    }
}

impl Store {
    pub(crate) fn submissions_enabled(&self) -> bool {
        self.capabilities.as_ref().and_then(|c| c.input_submissions) == Some(true)
    }

    /// Send a prepared `run/prompt` or `run/message` command, for example from
    /// the intent router. The store, not the caller, assigns the submission ID.
    /// Dispatch the returned command before the next input, as for attach/load.
    pub fn send_input(&mut self, command: Command) -> Result<Command, Unavailable> {
        let Command::Request { method, params } = command else {
            return Err(Unavailable::InvalidInput);
        };
        let params = match method {
            Method::RunPrompt => {
                let p: poo::PromptParams =
                    serde_json::from_value(params).map_err(|_| Unavailable::InvalidInput)?;
                if p.submission_id.is_some() {
                    return Err(Unavailable::InvalidInput);
                }
                serde_json::to_value(p)
            }
            Method::RunMessage => {
                let mut p: poo::MessageParams =
                    serde_json::from_value(params).map_err(|_| Unavailable::InvalidInput)?;
                if p.submission_id.is_some() {
                    return Err(Unavailable::InvalidInput);
                }
                if p.mode.as_deref() == Some("steer") {
                    p.mode = None;
                }
                serde_json::to_value(p)
            }
            _ => return Err(Unavailable::InvalidInput),
        }
        .map_err(|_| Unavailable::InvalidInput)?;
        let id = params["session_id"]
            .as_str()
            .ok_or(Unavailable::InvalidInput)?;
        let s = self.attached_submission(id)?;
        let unchanged = s
            .draft
            .as_ref()
            .is_some_and(|d| (d.method, &d.params) == (method, &params));
        match &s.status {
            Some(Status::Sending) => return Err(Unavailable::Sending),
            Some(Status::Uncertain(u)) if unchanged || u.resolution != Resolution::Unknown => {
                return Err(Unavailable::Uncertain);
            }
            _ => {}
        }
        if !unchanged {
            let mut entropy = [0; 16];
            getrandom::fill(&mut entropy).map_err(|_| Unavailable::Entropy)?;
            let submission_id = format!("{:032x}", u128::from_be_bytes(entropy));
            s.draft = Some(Draft {
                submission_id,
                method,
                params,
            });
            s.status = Some(Status::Ready);
        }
        Ok(s.draft.as_ref().unwrap().command())
    }

    /// Explicit user consent to resend an unknown outcome. Reuse exactly the
    /// original input and ID; deduplication is limited to Poo's live window.
    pub fn resend_input(&mut self, session_id: &str) -> Result<Command, Unavailable> {
        let s = self.attached_submission(session_id)?;
        if !matches!(&s.status, Some(Status::Uncertain(u)) if u.resolution == Resolution::Unknown) {
            return Err(Unavailable::NotUnknown);
        }
        Ok(s.draft.as_ref().unwrap().command())
    }

    fn attached_submission(&mut self, session_id: &str) -> Result<&mut Submission, Unavailable> {
        if !self.submissions_enabled() {
            return Err(Unavailable::Unsupported);
        }
        self.sessions
            .get_mut(session_id)
            .filter(|s| s.subscribed())
            .map(|s| &mut s.submission)
            .ok_or(Unavailable::NotAttached)
    }
}
