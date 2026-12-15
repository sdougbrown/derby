//! A receiver is a request generation. Leaving a view drops its receiver;
//! no completion can be picked up by the next visit, even to the same path.
use super::{Core, Input, LiveHost, mpsc};
use crate::work::ReadError;
use derby_link::{CallError, Link, SubmitError, Ticket};
use derby_wire::{CallResult, Method};
use mpsc::TryRecvError;

pub(super) struct Request {
    method: Method,
    params: Box<dyn FnOnce() -> serde_json::Value + Send>,
    reply: mpsc::Sender<Result<Ticket, SubmitError>>,
}

impl Request {
    pub(super) fn submit<L: Link>(self, driver: &mut Core<L>) {
        let _ = self
            .reply
            .send(driver.request(self.method, (self.params)()));
    }
}

enum Pending {
    Submitted(mpsc::Receiver<Result<Ticket, SubmitError>>),
    Sent(Ticket),
}

impl LiveHost {
    fn request(&self, method: Method, params: impl serde::Serialize + Send + 'static) -> Pending {
        let (reply, rx) = mpsc::channel();
        self.send(Input::Work(Request {
            method,
            params: Box::new(move || serde_json::to_value(params).expect("wire params")),
            reply,
        }));
        Pending::Submitted(rx)
    }
}

enum Failure {
    Server(String),
    Unavailable,
    Unconfirmed,
}

impl Pending {
    fn poll(&mut self) -> Option<Result<CallResult, Failure>> {
        if let Self::Submitted(rx) = self {
            match rx.try_recv() {
                Ok(Ok(ticket)) => *self = Self::Sent(ticket),
                Err(TryRecvError::Empty) => return None,
                Ok(Err(SubmitError::FrameTooLarge)) => {
                    return Some(Err(Failure::Server("request_too_large".into())));
                }
                _ => return Some(Err(Failure::Unavailable)),
            }
        }
        let Self::Sent(ticket) = self else {
            unreachable!()
        };
        Some(match ticket.result.try_recv() {
            Err(TryRecvError::Empty) => return None,
            Ok(Ok(result)) => Ok(result),
            Ok(Err(CallError::Server(error))) => Err(Failure::Server(
                error.data.map(|d| d.code).unwrap_or_default(),
            )),
            _ => Err(Failure::Unconfirmed),
        })
    }
}

impl Failure {
    fn read(self) -> ReadError {
        use ReadError::*;
        let Self::Server(code) = self else {
            return ServiceUnavailable("Check the connection and try again.".into());
        };
        match code.as_str() {
            "not_found" => NotFound("Check the project or path.".into()),
            "invalid_pagination" => InvalidPagination("Reload from the first page.".into()),
            "path_not_allowed" => PathNotAllowed("Choose another path.".into()),
            "capability_unavailable" => {
                CapabilityUnavailable("Check the host configuration.".into())
            }
            "invalid_search_pattern" => {
                InvalidSearchPattern("Check the query and file glob.".into())
            }
            "invalid_request" => InvalidRequest("Check the request and try again.".into()),
            "request_too_large" => RequestTooLarge("Shorten the request.".into()),
            "content_too_large" => ContentTooLarge("Choose a smaller file.".into()),
            _ => ServiceUnavailable("Try again in a moment.".into()),
        }
    }
}
