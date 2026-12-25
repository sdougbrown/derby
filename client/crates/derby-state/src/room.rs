//! Room catalog, watched room, and live stream state for the host connection.
//! Notifications update this projection; views read it after each snapshot.

use crate::{Command, Store};
use derby_wire::{
    CallResult, Method, ReplyError, RoomCapability,
    derby::{
        RoomDetail, RoomEvent, RoomEventKind, RoomEventParams, RoomHeadSpec, RoomStreamParams,
        RoomStreamPhase, RoomSummary,
    },
};
use serde_json::{Map, Value, json};
use std::collections::BTreeMap;

/// The room list catalog state for one host connection.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum RoomCatalogState {
    #[default]
    Idle,
    Loading,
    Ready(Vec<RoomSummary>),
    Failed(String),
}

/// The live streaming buffer for one head while a turn is active.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct RoomHeadStream {
    pub streaming: bool,
    pub text: String,
    pub active_tool: Option<String>,
    pub tool_status: Option<String>,
}

/// Latest terminal send result for one room.
/// Clears the UI draft on acceptance or keeps it with an inline refusal on rejection.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct RoomSendOutcome {
    pub seq: u64,
    pub error: Option<String>,
}

/// One watched room: its full detail, ordered journal page, and live streams.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct WatchedRoom {
    pub detail: RoomDetail,
    pub events: Vec<RoomEvent>,
    pub next_seq: i64,
    pub has_more: bool,
    pub streams: BTreeMap<String, RoomHeadStream>,
    pub sending: bool,
    pub error: Option<String>,
}

impl WatchedRoom {
    fn new(detail: RoomDetail) -> Self {
        Self {
            detail,
            events: Vec::new(),
            next_seq: 0,
            has_more: false,
            streams: BTreeMap::new(),
            sending: false,
            error: None,
        }
    }

    /// The live stream buffer for one head.
    pub fn stream(&self, head: &str) -> Option<&RoomHeadStream> {
        self.streams.get(head)
    }
}

#[derive(Debug, Default)]
pub(crate) struct Rooms {
    pub(crate) catalog: RoomCatalogState,
    pub(crate) watched: Option<WatchedRoom>,
    pub(crate) create_error: Option<String>,
    pub(crate) created_seq: u64,
    pub(crate) last_created_room_id: Option<String>,
    pub(crate) send_outcomes: BTreeMap<String, RoomSendOutcome>,
}

/// Which room request a pending operation is awaiting.
#[derive(Debug)]
pub(crate) enum RoomOperation {
    List,
    Create,
    Get {
        room_id: String,
        after_seq: Option<i64>,
    },
    AddHead {
        room_id: String,
    },
    RemoveHead {
        room_id: String,
    },
    Send {
        room_id: String,
    },
    Abort {
        room_id: String,
    },
    AnswerPermission {
        room_id: String,
    },
    Delete {
        room_id: String,
    },
}

impl Rooms {
    pub(crate) fn fail_send(&mut self, room_id: &str, message: String) {
        let entry = self.send_outcomes.entry(room_id.to_owned()).or_default();
        entry.seq = entry.seq.saturating_add(1);
        entry.error = Some(message.clone());
        if let Some(watched) = self.watched_mut(room_id) {
            watched.sending = false;
            watched.error = Some(message);
        }
    }

    fn watched_mut(&mut self, room_id: &str) -> Option<&mut WatchedRoom> {
        self.watched
            .as_mut()
            .filter(|watched| watched.detail.room_id.to_string() == room_id)
    }

    fn upsert_summary(&mut self, summary: RoomSummary) {
        match &mut self.catalog {
            RoomCatalogState::Ready(rooms) => {
                if let Some(existing) = rooms
                    .iter_mut()
                    .find(|room| room.room_id == summary.room_id)
                {
                    *existing = summary;
                } else {
                    rooms.push(summary);
                }
            }
            _ => self.catalog = RoomCatalogState::Ready(vec![summary]),
        }
    }

    fn remove_room(&mut self, room_id: &str) {
        if let RoomCatalogState::Ready(rooms) = &mut self.catalog {
            rooms.retain(|room| room.room_id.to_string() != room_id);
        }
    }

    pub(crate) fn apply_event(&mut self, notification: &RoomEventParams) {
        let room_id = notification.room_id.to_string();
        let Some(watched) = self.watched_mut(&room_id) else {
            return;
        };
        merge_events(&mut watched.events, [notification.event.clone()], false);
        watched.next_seq = watched.next_seq.max(notification.event.seq.get() as i64);
        if notification.event.kind == RoomEventKind::HeadOutput
            && let Some(stream) = watched.streams.get_mut(&notification.event.author)
        {
            stream.text.clear();
            stream.streaming = false;
        }
    }

    pub(crate) fn apply_stream(&mut self, notification: &RoomStreamParams) {
        let room_id = notification.room_id.to_string();
        let Some(watched) = self.watched_mut(&room_id) else {
            return;
        };
        let stream = watched
            .streams
            .entry(notification.head.to_string())
            .or_default();
        match notification.phase {
            RoomStreamPhase::Start => {
                stream.streaming = true;
                stream.text.clear();
                stream.active_tool = None;
                stream.tool_status = None;
            }
            RoomStreamPhase::Delta => {
                if let Some(text) = &notification.text {
                    stream.text.push_str(text);
                }
            }
            RoomStreamPhase::Tool => {
                stream.active_tool = notification.tool.clone();
                stream.tool_status = notification.tool_status.clone();
            }
            RoomStreamPhase::End => {
                stream.streaming = false;
                stream.active_tool = None;
                stream.tool_status = None;
            }
        }
    }

    pub(crate) fn apply_state(&mut self, notification: &derby_wire::derby::RoomStateParams) {
        let room_id = notification.room_id.to_string();
        if let Some(watched) = self.watched_mut(&room_id) {
            watched.detail.heads = notification.heads.clone();
            watched.detail.turn_active = notification.turn_active;
            watched.detail.active_heads = notification.active_heads.clone();
            watched.detail.pending_asks = notification.pending_asks.clone();
            watched.streams.retain(|head, _| {
                watched
                    .detail
                    .heads
                    .iter()
                    .any(|item| item.name.as_str() == head.as_str())
            });
        }
        if let RoomCatalogState::Ready(rooms) = &mut self.catalog
            && let Some(summary) = rooms
                .iter_mut()
                .find(|room| room.room_id.to_string() == room_id)
        {
            summary.heads = notification.heads.clone();
            summary.head_count = notification.heads.len() as u64;
            summary.turn_active = notification.turn_active;
            summary.pending_permissions = notification.pending_asks.len() as u64;
        }
    }
}

fn summary_from_detail(detail: &RoomDetail) -> RoomSummary {
    RoomSummary {
        room_id: detail.room_id.clone(),
        name: detail.name.clone(),
        project_id: detail.project_id.clone(),
        working_dir: detail.working_dir.clone(),
        head_count: detail.heads.len() as u64,
        heads: detail.heads.clone(),
        turn_active: detail.turn_active,
        pending_permissions: detail.pending_asks.len() as u64,
        created_at: detail.created_at.clone(),
        updated_at: detail.updated_at.clone(),
    }
}

fn merge_events(
    events: &mut Vec<RoomEvent>,
    incoming: impl IntoIterator<Item = RoomEvent>,
    replace: bool,
) {
    if replace {
        events.clear();
    }
    for event in incoming {
        if !events.iter().any(|existing| existing.seq == event.seq) {
            events.push(event);
        }
    }
    events.sort_by_key(|event| event.seq);
}

fn error_message(error: &ReplyError) -> String {
    match error {
        ReplyError::Server(error) => error.message.clone(),
        ReplyError::Decode(error) => error.to_string(),
    }
}

fn request(method: Method, params: Value) -> Command {
    Command::Request { method, params }
}

fn room_params(room_id: &str) -> Map<String, Value> {
    let mut params = Map::new();
    params.insert("room_id".into(), json!(room_id));
    params
}

impl Store {
    /// The extension's `derby.room` capability, when this connection advertised one.
    pub fn room_capability(&self) -> Option<RoomCapability> {
        self.room
    }

    /// Whether this connection advertised a supported `derby.room` capability.
    pub fn supports_rooms(&self) -> bool {
        self.room.is_some_and(|capability| capability.version == 1)
    }

    /// The room list catalog for this host connection.
    pub fn room_catalog(&self) -> &RoomCatalogState {
        &self.rooms.catalog
    }

    /// The room currently watched on this connection.
    pub fn watched_room(&self) -> Option<&WatchedRoom> {
        self.rooms.watched.as_ref()
    }

    /// Why the last room creation failed, until the next create is requested.
    pub fn room_create_error(&self) -> Option<&str> {
        self.rooms.create_error.as_deref()
    }

    /// Monotonic sequence and ID of the most recently created room on this host.
    pub fn last_created_room(&self) -> (u64, Option<&str>) {
        (
            self.rooms.created_seq,
            self.rooms.last_created_room_id.as_deref(),
        )
    }

    /// Latest terminal send outcomes per room, keyed by room ID.
    pub fn room_send_outcomes(&self) -> &BTreeMap<String, RoomSendOutcome> {
        &self.rooms.send_outcomes
    }

    pub fn request_room_list(&mut self) -> Command {
        self.rooms.catalog = RoomCatalogState::Loading;
        request(Method::RoomList, json!({}))
    }

    pub fn request_room_get(
        &mut self,
        room_id: &str,
        after_seq: Option<i64>,
        watch: bool,
    ) -> Command {
        let mut params = room_params(room_id);
        if let Some(after_seq) = after_seq {
            params.insert("after_seq".into(), json!(after_seq));
        }
        params.insert("watch".into(), json!(watch));
        if let Some(watched) = self.rooms.watched_mut(room_id) {
            watched.error = None;
        }
        request(Method::RoomGet, Value::Object(params))
    }

    pub fn request_room_create(
        &mut self,
        name: &str,
        working_dir: &str,
        heads: &[RoomHeadSpec],
        max_depth: Option<i64>,
        max_auto: Option<i64>,
        parallel_fanout: bool,
    ) -> Command {
        let mut params = Map::new();
        params.insert("name".into(), json!(name));
        params.insert("working_dir".into(), json!(working_dir));
        params.insert(
            "heads".into(),
            serde_json::to_value(heads).expect("room head specs serialize"),
        );
        if let Some(max_depth) = max_depth {
            params.insert("max_depth".into(), json!(max_depth));
        }
        if let Some(max_auto) = max_auto {
            params.insert("max_auto".into(), json!(max_auto));
        }
        params.insert("parallel_fanout".into(), json!(parallel_fanout));
        self.rooms.create_error = None;
        request(Method::RoomCreate, Value::Object(params))
    }

    pub fn request_room_add_head(&mut self, room_id: &str, head: &RoomHeadSpec) -> Command {
        let mut params = room_params(room_id);
        params.insert("head".into(), json!(head));
        if let Some(watched) = self.rooms.watched_mut(room_id) {
            watched.error = None;
        }
        request(Method::RoomAddHead, Value::Object(params))
    }

    pub fn request_room_remove_head(&mut self, room_id: &str, head: &str) -> Command {
        let mut params = room_params(room_id);
        params.insert("head".into(), json!(head));
        if let Some(watched) = self.rooms.watched_mut(room_id) {
            watched.error = None;
        }
        request(Method::RoomRemoveHead, Value::Object(params))
    }

    pub fn request_room_send(&mut self, room_id: &str, text: &str, targets: &[String]) -> Command {
        let mut params = room_params(room_id);
        params.insert("text".into(), json!(text));
        if !targets.is_empty() {
            params.insert("targets".into(), json!(targets));
        }
        if let Some(watched) = self.rooms.watched_mut(room_id) {
            watched.sending = true;
            watched.error = None;
        }
        request(Method::RoomSend, Value::Object(params))
    }

    pub fn request_room_abort(&mut self, room_id: &str, head: Option<&str>) -> Command {
        let mut params = room_params(room_id);
        if let Some(head) = head {
            params.insert("head".into(), json!(head));
        }
        request(Method::RoomAbort, Value::Object(params))
    }

    pub fn request_room_answer_permission(
        &mut self,
        room_id: &str,
        head: &str,
        ask_id: &str,
        decision: &str,
    ) -> Command {
        let mut params = room_params(room_id);
        params.insert("head".into(), json!(head));
        params.insert("ask_id".into(), json!(ask_id));
        params.insert("decision".into(), json!(decision));
        request(Method::RoomAnswerPermission, Value::Object(params))
    }

    pub fn request_room_delete(&mut self, room_id: &str) -> Command {
        request(Method::RoomDelete, Value::Object(room_params(room_id)))
    }

    pub(crate) fn room_reply(
        &mut self,
        operation: RoomOperation,
        outcome: Result<CallResult, ReplyError>,
    ) -> Vec<Command> {
        match operation {
            RoomOperation::List => match outcome {
                Ok(CallResult::RoomList(result)) => {
                    self.rooms.catalog = RoomCatalogState::Ready(result.rooms);
                }
                Ok(_) => {
                    self.rooms.catalog =
                        RoomCatalogState::Failed("unexpected room list reply".into());
                }
                Err(error) => {
                    self.rooms.catalog = RoomCatalogState::Failed(error_message(&error));
                }
            },
            RoomOperation::Create => match outcome {
                Ok(CallResult::RoomCreate(result)) => {
                    let result = *result;
                    let detail = result.room;
                    let created_id = detail.room_id.to_string();
                    self.rooms.create_error = None;
                    self.rooms.created_seq = self.rooms.created_seq.saturating_add(1);
                    self.rooms.last_created_room_id = Some(created_id);
                    self.rooms.upsert_summary(summary_from_detail(&detail));
                    self.rooms.watched = Some(WatchedRoom::new(detail));
                }
                Ok(_) => {
                    self.rooms.create_error = Some("unexpected room create reply".into());
                }
                Err(error) => {
                    self.rooms.create_error = Some(error_message(&error));
                }
            },
            RoomOperation::Get { room_id, after_seq } => match outcome {
                Ok(CallResult::RoomGet(result)) => {
                    let result = *result;
                    let detail = result.room;
                    let replace = after_seq.unwrap_or(0) <= 0;
                    self.rooms.upsert_summary(summary_from_detail(&detail));
                    let same = self
                        .rooms
                        .watched
                        .as_ref()
                        .is_some_and(|watched| watched.detail.room_id == detail.room_id);
                    if same {
                        let watched = self.rooms.watched.as_mut().unwrap();
                        watched.detail = detail;
                        merge_events(&mut watched.events, result.events, replace);
                        watched.next_seq = result.next_seq as i64;
                        watched.has_more = result.has_more;
                        watched.error = None;
                    } else {
                        let mut watched = WatchedRoom::new(detail);
                        merge_events(&mut watched.events, result.events, true);
                        watched.next_seq = result.next_seq as i64;
                        watched.has_more = result.has_more;
                        self.rooms.watched = Some(watched);
                    }
                }
                Ok(_) => {}
                Err(error) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = Some(error_message(&error));
                    }
                }
            },
            RoomOperation::AddHead { room_id } => match outcome {
                Ok(CallResult::RoomAddHead(result)) => {
                    let result = *result;
                    let detail = result.room;
                    self.rooms.upsert_summary(summary_from_detail(&detail));
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.detail = detail;
                        watched.error = None;
                    }
                }
                Ok(_) => {}
                Err(error) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = Some(error_message(&error));
                    }
                }
            },
            RoomOperation::RemoveHead { room_id } => match outcome {
                Ok(CallResult::RoomRemoveHead(result)) => {
                    let result = *result;
                    let detail = result.room;
                    self.rooms.upsert_summary(summary_from_detail(&detail));
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.detail = detail;
                        watched.streams.retain(|head, _| {
                            watched
                                .detail
                                .heads
                                .iter()
                                .any(|item| item.name.as_str() == head.as_str())
                        });
                        watched.error = None;
                    }
                }
                Ok(_) => {}
                Err(error) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = Some(error_message(&error));
                    }
                }
            },
            RoomOperation::Send { room_id } => match outcome {
                Ok(CallResult::RoomSend(result)) => {
                    let entry = self.rooms.send_outcomes.entry(room_id.clone()).or_default();
                    entry.seq = entry.seq.saturating_add(1);
                    entry.error = None;
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.sending = false;
                        watched.error = None;
                        let seq = result.event.seq.get() as i64;
                        merge_events(&mut watched.events, [result.event], false);
                        watched.next_seq = watched.next_seq.max(seq);
                    }
                }
                Ok(_) => {
                    let entry = self.rooms.send_outcomes.entry(room_id.clone()).or_default();
                    entry.seq = entry.seq.saturating_add(1);
                    entry.error = Some("unexpected room send reply".into());
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.sending = false;
                    }
                }
                Err(error) => {
                    let message = error_message(&error);
                    let entry = self.rooms.send_outcomes.entry(room_id.clone()).or_default();
                    entry.seq = entry.seq.saturating_add(1);
                    entry.error = Some(message.clone());
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.sending = false;
                        watched.error = Some(message);
                    }
                }
            },
            RoomOperation::Abort { room_id } => match outcome {
                Ok(CallResult::RoomAbort(_)) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = None;
                    }
                }
                Ok(_) => {}
                Err(error) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = Some(error_message(&error));
                    }
                }
            },
            RoomOperation::AnswerPermission { room_id } => match outcome {
                Ok(CallResult::RoomAnswerPermission(_)) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = None;
                    }
                }
                Ok(_) => {}
                Err(error) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = Some(error_message(&error));
                    }
                }
            },
            RoomOperation::Delete { room_id } => match outcome {
                Ok(CallResult::RoomDelete(_)) => {
                    self.rooms.remove_room(&room_id);
                    self.rooms.send_outcomes.remove(&room_id);
                    let matched = self
                        .rooms
                        .watched
                        .as_ref()
                        .is_some_and(|watched| watched.detail.room_id.to_string() == room_id);
                    if matched {
                        self.rooms.watched = None;
                    }
                }
                Ok(_) => {}
                Err(error) => {
                    if let Some(watched) = self.rooms.watched_mut(&room_id) {
                        watched.error = Some(error_message(&error));
                    }
                }
            },
        }
        Vec::new()
    }
}
