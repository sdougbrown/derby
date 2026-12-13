use crate::{Response, ResponsePayload, WireError, poo::*};
use serde::{Deserialize, Serialize};
use serde_json::{Map, Value};
use std::{collections::HashMap, fmt};

pub const PROTOCOL_VERSION: i64 = 1;

// An inline result may be an empty object, an open object, or unconstrained.
// Keep extras even for empty objects so a v1 extension can add optional fields.
type EmptyObject = Map<String, Value>;
type OpenObject = Map<String, Value>;

macro_rules! methods {
    ($($name:literal => $variant:ident($ty:ty),)*) => {
        /// A request method with a result schema (notifications have no result).
        #[derive(Clone, Copy, Debug, PartialEq, Eq)]
        pub enum Method { $($variant,)* }

        #[derive(Clone, Debug)]
        pub enum CallResult { $($variant($ty),)* }

        impl Method {
            pub fn from_name(name: &str) -> Option<Self> {
                match name {
                    $($name => Some(Self::$variant),)*
                    _ => None,
                }
            }

            pub fn name(self) -> &'static str {
                match self { $(Self::$variant => $name,)* }
            }

            fn decode(self, value: Value) -> Result<CallResult, WireError> {
                if self.requires_object() && !value.is_object() {
                    return Err(WireError::InvalidMessage("result must be an object"));
                }
                if self == Self::Initialize {
                    // Inspect the version before interpreting the rest as a v1 payload.
                    #[derive(Deserialize)]
                    struct Version { protocol_version: i64 }
                    let received = Version::deserialize(&value)?.protocol_version;
                    if received != PROTOCOL_VERSION {
                        return Err(WireError::UnsupportedProtocolVersion { received });
                    }
                }
                Ok(match self {
                    $(Self::$variant => CallResult::$variant(serde_json::from_value(value)?),)*
                })
            }

            fn requires_object(self) -> bool {
                !matches!(self, Self::ViewFormSubmit | Self::ViewIntent)
            }

            #[cfg(test)]
            const RESULTS: &'static [(&'static str, &'static str)] = &[
                $(($name, stringify!($ty)),)*
            ];
        }
    };
}

methods! {
    "job/cancel" => JobCancel(EmptyObject),
    "models/list" => ModelsList(ModelsResult),
    "permission/ask" => PermissionAsk(AskResult),
    "poo/initialize" => Initialize(InitializeResult),
    "run/background" => RunBackground(BackgroundResult),
    "run/cancel" => RunCancel(EmptyObject),
    "run/inspect" => RunInspect(InspectResult),
    "run/message" => RunMessage(MessageResult),
    "run/prompt" => RunPrompt(PromptResult),
    "session/attach" => SessionAttach(AttachResult),
    "session/close" => SessionClose(EmptyObject),
    "session/configure" => SessionConfigure(ConfigureResult),
    "session/create" => SessionCreate(SessionInfo),
    "session/detach" => SessionDetach(EmptyObject),
    "session/event_attachments" => SessionEventAttachments(EventAttachmentsResult),
    "session/focus" => SessionFocus(FocusResult),
    "session/fork" => SessionFork(SessionInfo),
    "session/get" => SessionGet(GetResult),
    "session/history" => SessionHistory(HistoryResult),
    "session/list" => SessionList(ListResult),
    "session/live_state" => SessionLiveState(LiveStateResult),
    "session/load" => SessionLoad(SessionInfo),
    "session/rename" => SessionRename(EmptyObject),
    "session/resume_run" => SessionResumeRun(ResumeRunResult),
    "session/tool_input" => SessionToolInput(ToolInputResult),
    "settings/get" => SettingsGet(OpenObject),
    "view/close" => ViewClose(EmptyObject),
    "view/form" => ViewForm(FormSnapshot),
    "view/form_submit" => ViewFormSubmit(Value),
    "view/intent" => ViewIntent(Value),
    "view/open" => ViewOpen(Box<ViewSnapshot>),
    "view/resize" => ViewResize(Box<ViewResizeResult>),
}

#[derive(Debug)]
pub struct Reply {
    pub id: RequestId,
    pub method: Method,
    pub outcome: Result<CallResult, ReplyError>,
}

#[derive(Debug)]
pub enum ReplyError {
    Server(Error),
    Decode(WireError),
}

/// A client-issued ID, serialized as a JSON integer in the request envelope.
#[derive(Clone, Copy, Debug, Eq, Hash, PartialEq, Serialize)]
#[serde(transparent)]
pub struct RequestId(u64);

#[derive(Debug)]
pub struct UnknownResponseId(pub Value);

impl fmt::Display for UnknownResponseId {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "response ID is not pending: {}", self.0)
    }
}

impl std::error::Error for UnknownResponseId {}

/// One connection's in-flight requests. Drop it when that connection retires.
#[derive(Debug, Default)]
pub struct PendingCalls {
    last_id: u64,
    calls: HashMap<RequestId, Method>,
}

impl PendingCalls {
    /// Allocate the ID to send with this request. Panics rather than reusing
    /// an ID if the connection exhausts all `u64::MAX` IDs.
    pub fn register(&mut self, method: Method) -> RequestId {
        self.last_id = self.last_id.checked_add(1).expect("request IDs exhausted");
        let id = RequestId(self.last_id);
        self.calls.insert(id, method);
        id
    }

    /// A matched response consumes the call once, including on malformed results.
    pub fn resolve(&mut self, response: Response) -> Result<Reply, UnknownResponseId> {
        let Response { id, payload } = response;
        let Some((id, method)) = id
            .as_u64()
            .map(RequestId)
            .and_then(|id| self.calls.remove_entry(&id))
        else {
            return Err(UnknownResponseId(id));
        };
        let outcome = match payload {
            ResponsePayload::Result(result) => method.decode(result).map_err(ReplyError::Decode),
            ResponsePayload::Error(error) if error.is_object() => {
                Err(match serde_json::from_value(error) {
                    Ok(error) => ReplyError::Server(error),
                    Err(error) => ReplyError::Decode(error.into()),
                })
            }
            ResponsePayload::Error(_) => Err(ReplyError::Decode(WireError::InvalidMessage(
                "error must be an object",
            ))),
            ResponsePayload::Invalid(reason) => {
                Err(ReplyError::Decode(WireError::InvalidMessage(reason)))
            }
        };
        Ok(Reply {
            id,
            method,
            outcome,
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    use std::collections::BTreeMap;

    #[test]
    fn maps_every_schema_method_with_a_result() {
        let schema: Value = serde_json::from_str(include_str!(
            "../../../../contracts/poo/poo-protocol-v1.schema.json"
        ))
        .unwrap();
        let defs = &schema["$defs"];
        let methods = defs["methods"].as_object().unwrap();
        let expected: BTreeMap<_, _> = methods
            .iter()
            .filter_map(|(name, shape)| {
                let result = shape.get("result")?;
                let ty = if let Some(reference) = result["$ref"].as_str() {
                    reference.strip_prefix("#/$defs/").unwrap()
                } else if *result == json!({"type": "object", "additionalProperties": false}) {
                    "EmptyObject"
                } else if *result == json!({"type": "object", "additionalProperties": {}}) {
                    "OpenObject"
                } else if *result == json!({}) {
                    "Value"
                } else {
                    panic!("unmapped result schema for {name}: {result}");
                };
                let shape = if result.get("$ref").is_some() {
                    &defs[ty]
                } else {
                    result
                };
                Some((name.as_str(), (ty, shape["type"] == "object")))
            })
            .collect();
        let actual: BTreeMap<_, _> = Method::RESULTS
            .iter()
            .map(|&(name, ty)| {
                (
                    name,
                    (
                        ty.strip_prefix("Box<")
                            .and_then(|s| s.strip_suffix('>'))
                            .unwrap_or(ty),
                        Method::from_name(name).unwrap().requires_object(),
                    ),
                )
            })
            .collect();
        assert_eq!(Method::RESULTS.len(), actual.len(), "duplicate methods");
        assert_eq!(actual, expected);
    }
}
