//! Typed Poo JSON-RPC messages and the Derby addendum.

mod addendum;
mod calls;
#[path = "generated/derby.rs"]
pub mod derby;
mod event;
#[path = "generated/poo.rs"]
pub mod poo;

pub use calls::{
    AvenorCapability, CallResult, HarnessCapability, InitializeResult, Method, NodeCapability,
    PROTOCOL_VERSION, PendingCalls, Reply, ReplyError, RequestId, RoomCapability,
    UnknownResponseId,
};
pub use event::Event;
use serde::Deserialize;
use serde_json::Value;
use std::fmt;

const JSON_RPC: &str = "2.0";

#[derive(Debug)]
pub enum WireError {
    Json(serde_json::Error),
    InvalidMessage(&'static str),
    UnsupportedProtocolVersion { received: i64 },
}

impl fmt::Display for WireError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::Json(error) => write!(f, "invalid wire JSON: {error}"),
            Self::InvalidMessage(reason) => write!(f, "invalid JSON-RPC message: {reason}"),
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
    payload: ResponsePayload,
    extra_fields: bool,
}

#[derive(Debug)]
enum ResponsePayload {
    Result(Value),
    Error(Value),
    Invalid(&'static str),
}

#[derive(Debug)]
pub enum ClientRequest {
    Derby {
        id: Value,
        request: Box<derby::DerbyRequest>,
    },
    Poo {
        id: Value,
        method: Method,
        params: Option<Value>,
    },
}

#[derive(Debug)]
pub struct ServerRequest {
    id: Value,
    pub params: poo::AskParams,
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
    SessionReadStateChanged(derby::SessionReadStateChangedParams),
    Event(Box<Event>),
    PermissionResolved(poo::ResolvedParams),
    LiveStateChanged(poo::LiveStateChangedParams),
    ViewUpdate(Box<poo::ViewUpdate>),
    RoomEvent(Box<derby::RoomEventParams>),
    RoomStream(derby::RoomStreamParams),
    RoomState(Box<derby::RoomStateParams>),
    Unknown {
        method: String,
        params: Option<Value>,
    },
}

#[derive(Debug)]
pub enum Incoming {
    Response(Response),
    ServerRequest(ServerRequest),
    ClientRequest(ClientRequest),
    UnknownRequest {
        id: Value,
        method: String,
        params: Option<Value>,
    },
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
    #[serde(flatten)]
    extra: serde_json::Map<String, Value>,
}

impl Incoming {
    /// Decode one JSON-RPC line, including either direction of a capture.
    /// Unknown request methods have no inferred direction.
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
            (None, Some(id)) => {
                let payload = match (msg.params, msg.result, msg.error) {
                    (Some(_), _, _) => ResponsePayload::Invalid("response cannot carry params"),
                    (None, Some(result), None) => ResponsePayload::Result(result),
                    (None, None, Some(error)) => ResponsePayload::Error(error),
                    _ => ResponsePayload::Invalid("expected exactly one of result or error"),
                };
                Ok(Self::Response(Response {
                    id,
                    payload,
                    extra_fields: !msg.extra.is_empty(),
                }))
            }
            (Some(Value::String(method)), id) if !method.is_empty() => {
                if msg.result.is_some() || msg.error.is_some() {
                    return Err(WireError::InvalidMessage(
                        "method cannot carry result or error",
                    ));
                }
                let known_method = Method::from_name(&method);
                if known_method.is_some_and(Method::is_derby) {
                    let id = id.ok_or(WireError::InvalidMessage("Derby request needs an ID"))?;
                    let value = serde_json::from_str(line)?;
                    addendum::validate("DerbyRequest", &value)?;
                    return Ok(Self::ClientRequest(ClientRequest::Derby {
                        id,
                        request: Box::new(serde_json::from_value(value)?),
                    }));
                }
                match id {
                    Some(id) => match known_method {
                        Some(Method::PermissionAsk) => Ok(Self::ServerRequest(ServerRequest {
                            id,
                            params: decode_params(msg.params)?,
                        })),
                        Some(method) => Ok(Self::ClientRequest(ClientRequest::Poo {
                            id,
                            method,
                            params: msg.params,
                        })),
                        None => Ok(Self::UnknownRequest {
                            id,
                            method,
                            params: msg.params,
                        }),
                    },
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
                            "derby/session.readStateChanged" => {
                                let value: Value = serde_json::from_str(line)?;
                                addendum::validate("SessionReadStateChangedNotification", &value)?;
                                Notification::SessionReadStateChanged(decode_params(msg.params)?)
                            }
                            "derby/room.event" => {
                                let value: Value = serde_json::from_str(line)?;
                                addendum::validate("RoomEventNotification", &value)?;
                                let params = msg
                                    .params
                                    .ok_or(WireError::InvalidMessage("expected a params object"))?;
                                Notification::RoomEvent(Box::new(serde_json::from_value(params)?))
                            }
                            "derby/room.stream" => {
                                let value: Value = serde_json::from_str(line)?;
                                addendum::validate("RoomStreamNotification", &value)?;
                                let params = msg
                                    .params
                                    .ok_or(WireError::InvalidMessage("expected a params object"))?;
                                Notification::RoomStream(serde_json::from_value(params)?)
                            }
                            "derby/room.state" => {
                                let value: Value = serde_json::from_str(line)?;
                                addendum::validate("RoomStateNotification", &value)?;
                                let params = msg
                                    .params
                                    .ok_or(WireError::InvalidMessage("expected a params object"))?;
                                Notification::RoomState(Box::new(serde_json::from_value(params)?))
                            }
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
