//! Typed Poo JSON-RPC messages. Transport and per-connection policy live in the caller.

mod calls;
mod event;
#[path = "generated/poo.rs"]
pub mod poo;

pub use calls::{CallResult, Method, PROTOCOL_VERSION, PendingCalls, Reply};
pub use event::Event;
use serde::Deserialize;
use serde_json::Value;
use std::fmt;

const JSON_RPC: &str = "2.0";

#[derive(Debug)]
pub enum WireError {
    Json(serde_json::Error),
    InvalidMessage(&'static str),
    DuplicateRequestId(Value),
    UnknownResponseId(Value),
    UnsupportedProtocolVersion { received: i64 },
}

impl fmt::Display for WireError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Json(error) => write!(f, "invalid wire JSON: {error}"),
            Self::InvalidMessage(reason) => write!(f, "invalid JSON-RPC message: {reason}"),
            Self::DuplicateRequestId(id) => write!(f, "request ID already pending: {id}"),
            Self::UnknownResponseId(id) => write!(f, "response ID is not pending: {id}"),
            Self::UnsupportedProtocolVersion { received } => {
                write!(
                    f,
                    "unsupported Poo protocol version {received}; expected {PROTOCOL_VERSION}"
                )
            }
        }
    }
}

impl std::error::Error for WireError {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        match self {
            Self::Json(error) => Some(error),
            _ => None,
        }
    }
}

impl From<serde_json::Error> for WireError {
    fn from(error: serde_json::Error) -> Self {
        Self::Json(error)
    }
}

#[derive(Debug)]
pub struct Response {
    pub id: Value,
    pub outcome: Result<Value, poo::Error>,
}

#[derive(Debug)]
pub enum Request {
    PermissionAsk(poo::AskParams),
    Other {
        method: String,
        params: Option<Value>,
    },
}

#[derive(Debug)]
pub struct ServerRequest {
    id: Value,
    pub request: Request,
}

impl ServerRequest {
    pub fn id(&self) -> &Value {
        &self.id
    }

    /// Form a reply using the ID of this request, not an ID in its params.
    pub fn reply(&self, outcome: Result<Value, poo::Error>) -> serde_json::Result<Value> {
        Ok(match outcome {
            Ok(result) => serde_json::json!({"jsonrpc": JSON_RPC, "id": self.id, "result": result}),
            Err(error) => {
                let error = serde_json::to_value(error)?;
                serde_json::json!({"jsonrpc": JSON_RPC, "id": self.id, "error": error})
            }
        })
    }
}

#[derive(Debug)]
pub enum Notification {
    Event(Box<Event>),
    PermissionResolved(poo::ResolvedParams),
    LiveStateChanged(poo::LiveStateChangedParams),
    ViewUpdate(Box<poo::ViewUpdate>),
    Unknown {
        method: String,
        params: Option<Value>,
    },
}

#[derive(Debug)]
pub enum Incoming {
    Response(Response),
    ServerRequest(ServerRequest),
    Notification(Notification),
}

/// Preserve explicit null as present and let Serde reject duplicate envelope keys.
fn present<'de, D: serde::Deserializer<'de>>(d: D) -> Result<Option<Value>, D::Error> {
    Value::deserialize(d).map(Some)
}

#[derive(Deserialize)]
struct Envelope {
    jsonrpc: String,
    #[serde(default, deserialize_with = "present")]
    id: Option<Value>,
    #[serde(default, deserialize_with = "present")]
    method: Option<Value>,
    #[serde(default, deserialize_with = "present")]
    params: Option<Value>,
    #[serde(default, deserialize_with = "present")]
    result: Option<Value>,
    #[serde(default, deserialize_with = "present")]
    error: Option<Value>,
}

impl Incoming {
    /// Decode one JSON-RPC line. Direction is the caller's concern: a method
    /// with an ID is a request even when reading the client half of a capture.
    pub fn decode(line: &str) -> Result<Self, WireError> {
        // Deserialize as an object, not the positional struct representation.
        if !line.trim_start().starts_with('{') {
            return Err(WireError::InvalidMessage("expected an object"));
        }
        let msg: Envelope = serde_json::from_str(line)?;
        if msg.jsonrpc != JSON_RPC {
            return Err(WireError::InvalidMessage("jsonrpc must be 2.0"));
        }

        match (msg.method, msg.id) {
            (None, Some(id)) if msg.params.is_none() => {
                let outcome = match (msg.result, msg.error) {
                    (Some(result), None) => Ok(result),
                    (None, Some(error @ Value::Object(_))) => Err(serde_json::from_value(error)?),
                    (None, Some(_)) => {
                        return Err(WireError::InvalidMessage("error must be an object"));
                    }
                    _ => {
                        return Err(WireError::InvalidMessage(
                            "expected exactly one of result or error",
                        ));
                    }
                };
                Ok(Self::Response(Response { id, outcome }))
            }
            (Some(Value::String(method)), id) if !method.is_empty() => {
                if msg.result.is_some() || msg.error.is_some() {
                    return Err(WireError::InvalidMessage(
                        "method cannot carry result or error",
                    ));
                }
                match id {
                    Some(id) => {
                        let request = match method.as_str() {
                            "permission/ask" => Request::PermissionAsk(decode_params(msg.params)?),
                            _ => Request::Other {
                                method,
                                params: msg.params,
                            },
                        };
                        Ok(Self::ServerRequest(ServerRequest { id, request }))
                    }
                    None => {
                        let notification = match method.as_str() {
                            "event" => Notification::Event(Box::new(Event::decode(msg.params)?)),
                            "permission/resolved" => {
                                Notification::PermissionResolved(decode_params(msg.params)?)
                            }
                            "session/live_state_changed" => {
                                Notification::LiveStateChanged(decode_params(msg.params)?)
                            }
                            "view/update" => Notification::ViewUpdate(decode_params(msg.params)?),
                            _ => Notification::Unknown {
                                method,
                                params: msg.params,
                            },
                        };
                        Ok(Self::Notification(notification))
                    }
                }
            }
            _ => Err(WireError::InvalidMessage(
                "expected a method or a response ID",
            )),
        }
    }
}

fn decode_params<T: serde::de::DeserializeOwned>(params: Option<Value>) -> Result<T, WireError> {
    let Some(params @ Value::Object(_)) = params else {
        return Err(WireError::InvalidMessage("expected a params object"));
    };
    Ok(serde_json::from_value(params)?)
}
