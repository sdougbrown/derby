use crate::{Response, ResponsePayload, WireError, addendum, derby, poo::*};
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

            fn decode(self, value: Value, require_derby: bool) -> Result<CallResult, WireError> {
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
                    if require_derby {
                        addendum::validate("DerbyCapability", &value["capabilities"]["derby"])?;
                    }
                }
                if self.is_derby() {
                    addendum::validate_method(self.name(), "result", &value)?;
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

/// The extension's optional `derby.avenor` capability. The server advertises it
/// beside `derby`, which the closed poo `Capabilities` type cannot carry.
#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq)]
pub struct AvenorCapability {
    pub version: i64,
    #[serde(default)]
    pub hub: bool,
    #[serde(default)]
    pub operator: bool,
    #[serde(default)]
    pub workflows: bool,
}

/// The extension's optional `derby.node` capability.
#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq)]
pub struct NodeCapability {
    pub version: i64,
}

/// The extension's optional `derby.room` capability.
#[derive(Clone, Copy, Debug, Deserialize, PartialEq, Eq)]
pub struct RoomCapability {
    pub version: i64,
}

/// The extension's optional `derby.harness` capability.
#[derive(Clone, Debug, Deserialize, PartialEq, Eq)]
pub struct HarnessCapability {
    pub version: i64,
    #[serde(default)]
    pub harnesses: Vec<String>,
    #[serde(default)]
    pub models: bool,
    #[serde(default)]
    pub usage: bool,
}

/// The initialize reply with the extension capabilities read from the raw frame.
/// A malformed or absent extension object leaves `avenor`, `node`, `harness` or `room` empty; it
/// never fails the handshake.
#[derive(Clone, Debug)]
pub struct InitializeResult {
    pub poo: crate::poo::InitializeResult,
    pub avenor: Option<AvenorCapability>,
    pub read_state: bool,
    pub node: Option<NodeCapability>,
    pub harness: Option<HarnessCapability>,
    pub room: Option<RoomCapability>,
}

impl std::ops::Deref for InitializeResult {
    type Target = crate::poo::InitializeResult;

    fn deref(&self) -> &Self::Target {
        &self.poo
    }
}

impl<'de> Deserialize<'de> for InitializeResult {
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        let value = Value::deserialize(deserializer)?;
        let read_state = value
            .pointer("/capabilities/derby.readState/version")
            .and_then(Value::as_u64)
            == Some(1);
        let avenor = value
            .pointer("/capabilities/derby.avenor")
            .and_then(|raw| serde_json::from_value(raw.clone()).ok());
        let node = value
            .pointer("/capabilities/derby.node")
            .and_then(|raw| serde_json::from_value(raw.clone()).ok());
        let harness = value
            .pointer("/capabilities/derby.harness")
            .and_then(|raw| serde_json::from_value(raw.clone()).ok());
        let room = value
            .pointer("/capabilities/derby.room")
            .and_then(|raw| serde_json::from_value(raw.clone()).ok());
        let poo = serde_json::from_value(value).map_err(serde::de::Error::custom)?;
        Ok(Self {
            poo,
            read_state,
            avenor,
            node,
            harness,
            room,
        })
    }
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
    "session/compact" => SessionCompact(CompactResult),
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
    "session/submission" => SessionSubmission(SubmissionResult),
    "session/tool_input" => SessionToolInput(ToolInputResult),
    "settings/get" => SettingsGet(OpenObject),
    "view/close" => ViewClose(EmptyObject),
    "view/form" => ViewForm(FormSnapshot),
    "view/form_submit" => ViewFormSubmit(Value),
    "view/intent" => ViewIntent(Value),
    "view/open" => ViewOpen(Box<ViewSnapshot>),
    "view/resize" => ViewResize(Box<ViewResizeResult>),
    "derby/conversations.bindings" => ConversationsBindings(derby::ConversationsBindingsResult),
    "derby/conversations.delete" => ConversationsDelete(derby::ConversationsDeleteResult),
    "derby/projects.list" => ProjectsList(derby::ProjectsListResult),
    "derby/projects.register" => ProjectsRegister(derby::ProjectSummary),
    "derby/projects.get" => ProjectsGet(derby::ProjectsGetResult),
    "derby/projects.status" => ProjectsStatus(derby::ProjectsStatusResult),
    "derby/projects.list_ledger" => ProjectsListLedger(derby::ProjectsListLedgerResult),
    "derby/projects.get_ledger" => ProjectsGetLedger(derby::ProjectsGetLedgerResult),
    "derby/projects.list_tasks" => ProjectsListTasks(derby::ProjectsListTasksResult),
    "derby/projects.list_automations" => ProjectsListAutomations(derby::ProjectsListAutomationsResult),
    "derby/source.list" => SourceList(derby::SourceListResult),
    "derby/source.read" => SourceRead(derby::SourceReadResult),
    "derby/source.patch" => SourcePatch(derby::SourcePatchResult),
    "derby/source.search" => SourceSearch(derby::SourceSearchResult),
    "derby/git.status" => GitStatus(derby::GitStatusResult),
    "derby/git.diff" => GitDiff(derby::GitDiffResult),
    "derby/git.branches" => GitBranches(derby::GitBranchesResult),
    "derby/git.log" => GitLog(derby::GitLogResult),
    "derby/git.worktrees" => GitWorktrees(derby::GitWorktreesResult),
    "derby/git.create_worktree" => GitCreateWorktree(derby::GitCreateWorktreeResult),
    "derby/git.remove_worktree" => GitRemoveWorktree(derby::GitRemoveWorktreeResult),
    "derby/avenor.status" => AvenorStatus(derby::AvenorStatusResult),
    "derby/avenor.runs" => AvenorRuns(derby::AvenorRunsResult),
    "derby/avenor.run_events" => AvenorRunEvents(derby::AvenorRunEventsResult),
    "derby/avenor.run_result" => AvenorRunResult(derby::AvenorRunResultResult),
    "derby/avenor.conversations" => AvenorConversations(derby::AvenorConversationsResult),
    "derby/avenor.groups" => AvenorGroups(derby::AvenorGroupsResult),
    "derby/avenor.group_read" => AvenorGroupRead(derby::AvenorGroupRead),
    "derby/avenor.group_post" => AvenorGroupPost(derby::AvenorGroupPostResult),
    "derby/avenor.group_update" => AvenorGroupUpdate(derby::AvenorGroupRead),
    "derby/avenor.group_close" => AvenorGroupClose(derby::AvenorGroupRead),
    "derby/avenor.workflows" => AvenorWorkflows(derby::AvenorWorkflowsResult),
    "derby/avenor.workflow_inspect" => AvenorWorkflowInspect(derby::AvenorWorkflowDetail),
    "derby/avenor.workflow_events" => AvenorWorkflowEvents(derby::AvenorWorkflowEventsResult),
    "derby/node.info" => NodeInfo(Box<derby::NodeInfo>),
    "derby/harness.create" => HarnessCreate(derby::HarnessCreateResult),
    "derby/harness.models" => HarnessModels(Box<derby::HarnessModelsResult>),
    "derby/harness.usage" => HarnessUsage(Box<derby::HarnessUsageResult>),
    "derby/session.caps" => SessionCaps(derby::SessionCapsResult),
    "derby/session.markRead" => SessionMarkRead(derby::SessionMarkReadResult),
    "derby/room.list" => RoomList(derby::RoomListResult),
    "derby/room.create" => RoomCreate(Box<derby::RoomCreateResult>),
    "derby/room.get" => RoomGet(Box<derby::RoomGetResult>),
    "derby/room.add_head" => RoomAddHead(Box<derby::RoomAddHeadResult>),
    "derby/room.remove_head" => RoomRemoveHead(Box<derby::RoomRemoveHeadResult>),
    "derby/room.send" => RoomSend(derby::RoomSendResult),
    "derby/room.abort" => RoomAbort(derby::RoomAbortResult),
    "derby/room.answer_permission" => RoomAnswerPermission(derby::RoomAnswerPermissionResult),
    "derby/room.delete" => RoomDelete(derby::RoomDeleteResult),
}

impl Method {
    pub(crate) fn is_derby(self) -> bool {
        self.name().starts_with("derby/")
    }

    fn decode_error(self, value: Value) -> Result<Error, WireError> {
        if self.is_derby() {
            addendum::validate("Error", &value)?;
            if value["code"] == -32000 {
                addendum::validate_method(self.name(), "error_code", &value["data"]["code"])?;
            }
        }
        Ok(serde_json::from_value(value)?)
    }
}

#[derive(Debug)]
pub struct Reply {
    pub id: RequestId,
    pub method: Method,
    pub outcome: Result<CallResult, ReplyError>,
}

#[derive(Debug)]
pub enum ReplyError {
    Server(Box<Error>),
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
    require_derby: bool,
}

impl PendingCalls {
    /// Require the Derby capability in this connection's initialize reply.
    pub fn requiring_derby() -> Self {
        Self {
            require_derby: true,
            ..Self::default()
        }
    }

    /// Allocate the ID to send with this request. Panics rather than reusing
    /// an ID if the connection exhausts all `u64::MAX` IDs.
    pub fn register(&mut self, method: Method) -> RequestId {
        self.last_id = self.last_id.checked_add(1).expect("request IDs exhausted");
        let id = RequestId(self.last_id);
        self.calls.insert(id, method);
        id
    }

    /// Discard an allocated ID that was never sent.
    pub fn discard(&mut self, id: RequestId) {
        self.calls.remove(&id);
    }

    /// Whether this connection ever allocated this response ID.
    pub fn issued(&self, id: &Value) -> bool {
        id.as_u64().is_some_and(|id| id != 0 && id <= self.last_id)
    }

    /// A matched response consumes the call once, including on malformed results.
    pub fn resolve(&mut self, response: Response) -> Result<Reply, UnknownResponseId> {
        let Response {
            id,
            payload,
            extra_fields,
        } = response;
        let Some((id, method)) = id
            .as_u64()
            .map(RequestId)
            .and_then(|id| self.calls.remove_entry(&id))
        else {
            return Err(UnknownResponseId(id));
        };
        let outcome = match payload {
            _ if method.is_derby() && extra_fields => Err(ReplyError::Decode(
                WireError::InvalidMessage("unexpected Derby response fields"),
            )),
            ResponsePayload::Result(result) => method
                .decode(result, self.require_derby)
                .map_err(ReplyError::Decode),
            ResponsePayload::Error(error) if error.is_object() => {
                Err(match method.decode_error(error) {
                    Ok(error) => ReplyError::Server(Box::new(error)),
                    Err(error) => ReplyError::Decode(error),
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
        let schemas = [
            include_str!("../../../../contracts/poo/poo-protocol-v1.schema.json"),
            include_str!("../../../../contracts/derby/derby-addendum-v1.schema.json"),
        ]
        .map(|schema| serde_json::from_str::<Value>(schema).unwrap());
        let expected: BTreeMap<_, _> = schemas
            .iter()
            .flat_map(|schema| {
                let defs = &schema["$defs"];
                defs["methods"]
                    .as_object()
                    .unwrap()
                    .iter()
                    .filter_map(move |(name, shape)| {
                        let result = shape.get("result")?;
                        let ty = if let Some(reference) = result["$ref"].as_str() {
                            reference.strip_prefix("#/$defs/").unwrap()
                        } else if *result
                            == json!({"type": "object", "additionalProperties": false})
                        {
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
                        let object = shape["type"] == "object"
                            || shape["oneOf"].as_array().is_some_and(|variants| {
                                variants.iter().all(|branch| branch["type"] == "object")
                            });
                        Some((name.as_str(), (ty, object)))
                    })
            })
            .collect();
        let actual: BTreeMap<_, _> = Method::RESULTS
            .iter()
            .map(|&(name, ty)| {
                (
                    name,
                    (
                        ty.trim_start_matches("Box<")
                            .trim_end_matches('>')
                            .trim_start_matches("derby::"),
                        Method::from_name(name).unwrap().requires_object(),
                    ),
                )
            })
            .collect();
        assert_eq!(Method::RESULTS.len(), actual.len(), "duplicate methods");
        assert_eq!(actual, expected);
    }

    #[test]
    fn worktree_params_omit_or_carry_a_worktree_id_and_decode_worktree_rows() {
        let params = crate::derby::GitStatusParams {
            project_id: "derby".into(),
            worktree_id: None,
        };
        assert_eq!(
            serde_json::to_value(&params).unwrap(),
            json!({"project_id": "derby"})
        );
        let params = crate::derby::GitStatusParams {
            project_id: "derby".into(),
            worktree_id: Some(
                crate::derby::GitStatusParamsWorktreeId::try_from("wt_0123456789ab").unwrap(),
            ),
        };
        assert_eq!(
            serde_json::to_value(&params).unwrap(),
            json!({"project_id": "derby", "worktree_id": "wt_0123456789ab"})
        );
        let result: crate::derby::GitWorktreesResult = serde_json::from_value(json!({
            "items": [{
                "id": "main",
                "name": "derby",
                "path_display": "~/Code/derby",
                "head_sha": "",
                "is_main": true,
                "dirty": false,
                "modified_count": 0,
                "untracked_count": 0,
                "merged": false,
                "prunable": false
            }]
        }))
        .unwrap();
        assert_eq!(result.items[0].id.to_string(), "main");
        assert!(result.items[0].branch.is_none());
        assert_eq!(result.items[0].head_sha.to_string(), "");
    }

    #[test]
    fn worktree_create_and_remove_round_trip_and_decode_refusal_codes() {
        let create = crate::derby::GitCreateWorktreeParams {
            project_id: crate::derby::GitCreateWorktreeParamsProjectId::try_from("derby").unwrap(),
            name: crate::derby::GitCreateWorktreeParamsName::try_from("linked").unwrap(),
            branch: Some(
                crate::derby::GitCreateWorktreeParamsBranch::try_from("feat/linked").unwrap(),
            ),
            base_ref: None,
            run_hook: true,
        };
        assert_eq!(
            serde_json::to_value(&create).unwrap(),
            json!({
                "project_id": "derby",
                "name": "linked",
                "branch": "feat/linked",
                "run_hook": true
            })
        );
        assert!(
            crate::derby::GitCreateWorktreeParamsName::try_from("../escape")
                .unwrap_err()
                .to_string()
                .contains("pattern")
        );
        let worktree = json!({
            "id": "wt_0123456789ab",
            "name": "derby-linked",
            "path_display": "~/Code/_wt/derby-linked",
            "branch": "feat/linked",
            "head_sha": "b".repeat(40),
            "is_main": false,
            "dirty": false,
            "modified_count": 0,
            "untracked_count": 0,
            "merged": false,
            "prunable": false
        });
        let result: crate::derby::GitCreateWorktreeResult =
            serde_json::from_value(json!({"worktree": worktree})).unwrap();
        assert_eq!(result.worktree.id.to_string(), "wt_0123456789ab");
        assert_eq!(result.worktree.branch.unwrap().to_string(), "feat/linked");

        let remove = crate::derby::GitRemoveWorktreeParams {
            project_id: crate::derby::GitRemoveWorktreeParamsProjectId::try_from("derby").unwrap(),
            worktree_id: crate::derby::GitRemoveWorktreeParamsWorktreeId::try_from(
                "wt_0123456789ab",
            )
            .unwrap(),
            force: true,
            delete_branch: true,
        };
        assert_eq!(
            serde_json::to_value(&remove).unwrap(),
            json!({
                "project_id": "derby",
                "worktree_id": "wt_0123456789ab",
                "force": true,
                "delete_branch": true
            })
        );
        let result: crate::derby::GitRemoveWorktreeResult =
            serde_json::from_value(json!({"removed": true, "branch_deleted": false})).unwrap();
        assert!(result.removed);
        assert!(!result.branch_deleted);

        for code in ["worktree_dirty", "worktree_busy"] {
            let error = Method::GitRemoveWorktree
                .decode_error(json!({
                    "code": -32000,
                    "message": "refused",
                    "data": {"code": code}
                }))
                .unwrap();
            assert_eq!(error.data.unwrap().code.to_string(), code);
        }
        assert!(
            Method::GitRemoveWorktree
                .decode_error(json!({
                    "code": -32000,
                    "message": "refused",
                    "data": {"code": "conflict"}
                }))
                .is_err()
        );
        assert!(
            Method::GitCreateWorktree
                .decode_error(json!({
                    "code": -32000,
                    "message": "refused",
                    "data": {"code": "worktree_busy"}
                }))
                .is_err()
        );
    }

    #[test]
    fn reads_the_avenor_capability_beside_derby() {
        let decode = |extra: Value| {
            let mut result = json!({
                "protocol_version": 1,
                "build": {"name": "derbyd", "version": "1", "poo_version": "v0.27.3"},
                "capabilities": {
                    "compaction": false, "decider": false, "feeds": false,
                    "history_origin": false, "jobs": false, "derby": {"version": 1},
                },
                "models": {},
            });
            result["capabilities"]["derby.avenor"] = extra;
            let value: InitializeResult = serde_json::from_value(result).unwrap();
            value.avenor
        };
        let capability = decode(json!({
            "version": 1, "hub": true, "operator": false, "workflows": true
        }))
        .expect("the capability is advertised");
        assert_eq!(capability.version, 1);
        assert!(capability.hub && capability.workflows && !capability.operator);
        assert!(decode(Value::Null).is_none());
        assert!(decode(json!({"version": "one"})).is_none());
    }

    #[test]
    fn reads_the_node_capability_beside_derby() {
        let decode = |node: Option<Value>| {
            let mut result = json!({
                "protocol_version": 1,
                "build": {"name": "derbyd", "version": "1", "poo_version": "v0.27.3"},
                "capabilities": {
                    "compaction": false, "decider": false, "feeds": false,
                    "history_origin": false, "jobs": false, "derby": {"version": 1},
                },
                "models": {},
            });
            if let Some(node) = node {
                result["capabilities"]["derby.node"] = node;
            }
            let value: InitializeResult = serde_json::from_value(result).unwrap();
            value.node
        };
        assert_eq!(decode(Some(json!({"version": 1}))).unwrap().version, 1);
        assert!(decode(None).is_none());
        assert!(decode(Some(Value::Null)).is_none());
        assert!(decode(Some(json!({"version": "one"}))).is_none());
    }

    #[test]
    fn reads_the_room_capability_beside_derby() {
        let decode = |room: Option<Value>| {
            let mut result = json!({
                "protocol_version": 1,
                "build": {"name": "derbyd", "version": "1", "poo_version": "v0.27.3"},
                "capabilities": {
                    "compaction": false, "decider": false, "feeds": false,
                    "history_origin": false, "jobs": false, "derby": {"version": 1},
                },
                "models": {},
            });
            if let Some(room) = room {
                result["capabilities"]["derby.room"] = room;
            }
            let value: InitializeResult = serde_json::from_value(result).unwrap();
            value.room
        };
        assert_eq!(decode(Some(json!({"version": 1}))).unwrap().version, 1);
        assert!(decode(None).is_none());
        assert!(decode(Some(Value::Null)).is_none());
        assert!(decode(Some(json!({"version": "one"}))).is_none());
    }
}
