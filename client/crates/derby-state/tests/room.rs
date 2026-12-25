use derby_state::{Command, Connection, RoomCatalogState, Store};
use derby_wire::derby::RoomHeadSpec;
use derby_wire::{Incoming, Method, Notification, PendingCalls, RequestId};
use serde_json::{Value, json};

const ROOM_ID: &str = "rm-01ARZ3NDEKTSV4RRFFQ69G5FA0";
const OTHER_ROOM_ID: &str = "rm-01ARZ3NDEKTSV4RRFFQ69G5FA1";
const SESSION_ID: &str = "01M9NEXGEXKA2SC84PDD627SKZ";
const OTHER_SESSION_ID: &str = "av-01ARZ3NDEKTSV4RRFFQ69G5FA0";

fn initialize(
    store: &mut Store,
    connection: Connection,
    room_capability: Option<Value>,
) -> Vec<Command> {
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::Initialize);
    store.sent(connection, id, Method::Initialize, &json!({}));
    let mut capabilities = json!({
        "compaction": false,
        "decider": false,
        "feeds": false,
        "history_origin": false,
        "jobs": false,
        "derby": {"version": 1},
    });
    if let Some(capability) = room_capability {
        capabilities["derby.room"] = capability;
    }
    let frame = json!({
        "jsonrpc": "2.0",
        "id": id,
        "result": {
            "protocol_version": 1,
            "build": {"name": "derbyd", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": capabilities,
            "models": {},
        }
    });
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(reply.outcome.is_ok(), "{reply:?}");
    store.reply(connection, reply)
}

fn submit(
    store: &mut Store,
    pending: &mut PendingCalls,
    connection: Connection,
    command: &Command,
) -> RequestId {
    let (method, _) = command.request_parts().expect("request command");
    let id = pending.register(method);
    assert!(store.sent_command(connection, id, command), "{method:?}");
    id
}

fn resolve(
    pending: &mut PendingCalls,
    store: &mut Store,
    connection: Connection,
    id: RequestId,
    result: Value,
) {
    let frame = json!({"jsonrpc": "2.0", "id": id, "result": result});
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(reply.outcome.is_ok(), "{reply:?}");
    assert!(store.reply(connection, reply).is_empty());
}

fn reject(
    pending: &mut PendingCalls,
    store: &mut Store,
    connection: Connection,
    id: RequestId,
    code: &str,
    message: &str,
) {
    let frame = json!({
        "jsonrpc": "2.0",
        "id": id,
        "error": {"code": -32000, "message": message, "data": {"code": code}},
    });
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(reply.outcome.is_err(), "{reply:?}");
    assert!(store.reply(connection, reply).is_empty());
}

fn feed(store: &mut Store, connection: Connection, method: &str, params: Value) {
    let frame = json!({"jsonrpc": "2.0", "method": method, "params": params});
    let incoming = Incoming::decode(&frame.to_string()).unwrap();
    assert!(matches!(
        incoming,
        Incoming::Notification(
            Notification::RoomEvent(_) | Notification::RoomStream(_) | Notification::RoomState(_)
        )
    ));
    assert!(store.incoming(connection, incoming).is_empty());
}

fn head(name: &str, session_id: &str, harness: &str, status: &str) -> Value {
    json!({
        "name": name,
        "session_id": session_id,
        "harness": harness,
        "status": status,
    })
}

fn head_spec(name: &str, harness: &str) -> RoomHeadSpec {
    serde_json::from_value(json!({"name": name, "harness": harness})).unwrap()
}

fn ask() -> Value {
    json!({
        "head": "lead",
        "session_id": SESSION_ID,
        "ask_id": "ask-1",
        "tool": "bash",
        "summary": "Run command",
    })
}

fn summary(room_id: &str, name: &str, session_id: &str) -> Value {
    json!({
        "room_id": room_id,
        "name": name,
        "project_id": "derby",
        "working_dir": "/tmp/derby",
        "head_count": 1,
        "heads": [head("lead", session_id, "poo", "idle")],
        "turn_active": false,
        "pending_permissions": 0,
        "created_at": "2026-12-24T12:00:00Z",
        "updated_at": "2026-12-24T12:00:00Z",
    })
}

fn detail(room_id: &str, heads: Value, turn_active: bool, pending: Value) -> Value {
    json!({
        "room_id": room_id,
        "name": "Sprint room",
        "project_id": "derby",
        "working_dir": "/tmp/derby",
        "max_depth": 2,
        "max_auto": 6,
        "parallel_fanout": true,
        "heads": heads,
        "turn_active": turn_active,
        "active_heads": [],
        "pending_asks": pending,
        "created_at": "2026-12-24T12:00:00Z",
        "updated_at": "2026-12-24T12:00:00Z",
    })
}

fn event(seq: i64, kind: &str, author: &str, body: &str) -> Value {
    json!({
        "id": format!("ev_{seq}"),
        "seq": seq,
        "at": "2026-12-24T12:00:00Z",
        "author": author,
        "kind": kind,
        "body": body,
        "depth": 0,
    })
}

fn setup_watched() -> (Store, Connection, PendingCalls) {
    let mut store = Store::default();
    let connection = store.connected();
    assert!(initialize(&mut store, connection, Some(json!({"version": 1}))).is_empty());
    let mut pending = PendingCalls::default();
    let command = store.request_room_get(ROOM_ID, None, true);
    let id = submit(&mut store, &mut pending, connection, &command);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
            "events": [event(1, "human_input", "human", "Start")],
            "next_seq": 1,
            "has_more": false,
        }),
    );
    (store, connection, pending)
}

#[test]
fn room_capability_is_versioned_and_fails_closed() {
    let mut store = Store::default();
    let connection = store.connected();
    assert!(initialize(&mut store, connection, Some(json!({"version": 1}))).is_empty());
    assert!(store.supports_rooms());
    assert_eq!(store.room_capability().map(|c| c.version), Some(1));

    let mut unsupported = Store::default();
    let connection = unsupported.connected();
    assert!(initialize(&mut unsupported, connection, Some(json!({"version": 2}))).is_empty());
    assert!(!unsupported.supports_rooms());
    assert!(unsupported.room_capability().is_none());

    let mut legacy = Store::default();
    let connection = legacy.connected();
    assert!(initialize(&mut legacy, connection, None).is_empty());
    assert!(!legacy.supports_rooms());
    assert_eq!(legacy.room_catalog(), &RoomCatalogState::Idle);
    assert!(legacy.watched_room().is_none());
}

#[test]
fn room_list_create_and_add_head_update_catalog_and_watch() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(&mut store, connection, Some(json!({"version": 1})));
    let mut pending = PendingCalls::default();

    let list = store.request_room_list();
    assert_eq!(list.request_parts(), Some((Method::RoomList, &json!({}))));
    assert_eq!(store.room_catalog(), &RoomCatalogState::Loading);
    let id = submit(&mut store, &mut pending, connection, &list);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"rooms": [summary(ROOM_ID, "Sprint room", SESSION_ID)]}),
    );
    let RoomCatalogState::Ready(rooms) = store.room_catalog() else {
        panic!("catalog ready");
    };
    assert_eq!(rooms.len(), 1);
    assert_eq!(rooms[0].room_id.to_string(), ROOM_ID);

    let create = store.request_room_create(
        "Sprint room",
        "/tmp/derby",
        &[head_spec("lead", "poo")],
        Some(2),
        Some(6),
        true,
    );
    let (method, params) = create.request_parts().unwrap();
    assert_eq!(method, Method::RoomCreate);
    assert_eq!(params["name"], "Sprint room");
    assert_eq!(params["working_dir"], "/tmp/derby");
    assert_eq!(params["heads"][0]["name"], "lead");
    assert_eq!(params["heads"][0]["harness"], "poo");
    assert_eq!(params["max_depth"], 2);
    assert_eq!(params["max_auto"], 6);
    assert_eq!(params["parallel_fanout"], true);
    let id = submit(&mut store, &mut pending, connection, &create);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([]))
        }),
    );
    let watched = store.watched_room().expect("created room is watched");
    assert_eq!(watched.detail.room_id.to_string(), ROOM_ID);
    assert_eq!(watched.events.len(), 0);
    assert_eq!(watched.next_seq, 0);

    let add = store.request_room_add_head(ROOM_ID, &head_spec("reviewer", "agy"));
    let (method, params) = add.request_parts().unwrap();
    assert_eq!(method, Method::RoomAddHead);
    assert_eq!(params["room_id"], ROOM_ID);
    assert_eq!(params["head"]["name"], "reviewer");
    let id = submit(&mut store, &mut pending, connection, &add);
    let heads = json!([
        head("lead", SESSION_ID, "poo", "idle"),
        head("reviewer", OTHER_SESSION_ID, "agy", "idle"),
    ]);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, heads.clone(), false, json!([])),
            "head": head("reviewer", OTHER_SESSION_ID, "agy", "idle"),
        }),
    );
    let watched = store.watched_room().unwrap();
    assert_eq!(watched.detail.heads.len(), 2);
    let RoomCatalogState::Ready(rooms) = store.room_catalog() else {
        panic!("catalog ready");
    };
    let summary = rooms
        .iter()
        .find(|room| room.room_id.to_string() == ROOM_ID)
        .unwrap();
    assert_eq!(summary.head_count, 2);
    assert_eq!(summary.heads.len(), 2);

    let remove = store.request_room_remove_head(ROOM_ID, "reviewer");
    assert_eq!(
        remove.request_parts(),
        Some((
            Method::RoomRemoveHead,
            &json!({"room_id": ROOM_ID, "head": "reviewer"})
        ))
    );
    let id = submit(&mut store, &mut pending, connection, &remove);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
        }),
    );
    let watched = store.watched_room().unwrap();
    assert_eq!(watched.detail.heads.len(), 1);
    let RoomCatalogState::Ready(rooms) = store.room_catalog() else {
        panic!("catalog ready");
    };
    let summary = rooms
        .iter()
        .find(|room| room.room_id.to_string() == ROOM_ID)
        .unwrap();
    assert_eq!(summary.head_count, 1);
}

#[test]
fn room_get_merges_pages_by_seq_and_replaces_on_zero_after_seq() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(&mut store, connection, Some(json!({"version": 1})));
    let mut pending = PendingCalls::default();

    let get = store.request_room_get(ROOM_ID, None, true);
    let (method, params) = get.request_parts().unwrap();
    assert_eq!(method, Method::RoomGet);
    assert_eq!(params, &json!({"room_id": ROOM_ID, "watch": true}));
    let id = submit(&mut store, &mut pending, connection, &get);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
            "events": [event(1, "human_input", "human", "One"), event(2, "system", "system", "Two")],
            "next_seq": 2,
            "has_more": true,
        }),
    );
    let watched = store.watched_room().unwrap();
    let seqs: Vec<u64> = watched.events.iter().map(|e| e.seq.get()).collect();
    assert_eq!(seqs, vec![1, 2]);
    assert_eq!(watched.next_seq, 2);
    assert!(watched.has_more);

    feed(
        &mut store,
        connection,
        "derby/room.event",
        json!({"room_id": ROOM_ID, "event": event(3, "head_output", "lead", "Three")}),
    );
    feed(
        &mut store,
        connection,
        "derby/room.event",
        json!({"room_id": ROOM_ID, "event": event(3, "head_output", "lead", "Three")}),
    );
    let watched = store.watched_room().unwrap();
    let seqs: Vec<u64> = watched.events.iter().map(|e| e.seq.get()).collect();
    assert_eq!(seqs, vec![1, 2, 3]);
    assert_eq!(watched.next_seq, 3);

    let next = store.request_room_get(ROOM_ID, Some(2), true);
    let (_, params) = next.request_parts().unwrap();
    assert_eq!(
        params,
        &json!({"room_id": ROOM_ID, "after_seq": 2, "watch": true})
    );
    let id = submit(&mut store, &mut pending, connection, &next);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
            "events": [event(2, "system", "system", "Two"), event(3, "head_output", "lead", "Three"), event(4, "governor", "room", "Four")],
            "next_seq": 4,
            "has_more": false,
        }),
    );
    let watched = store.watched_room().unwrap();
    let seqs: Vec<u64> = watched.events.iter().map(|e| e.seq.get()).collect();
    assert_eq!(seqs, vec![1, 2, 3, 4]);
    assert_eq!(watched.next_seq, 4);
    assert!(!watched.has_more);

    let reset = store.request_room_get(ROOM_ID, Some(0), false);
    let id = submit(&mut store, &mut pending, connection, &reset);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
            "events": [event(5, "human_input", "human", "Five")],
            "next_seq": 5,
            "has_more": false,
        }),
    );
    let watched = store.watched_room().unwrap();
    let seqs: Vec<u64> = watched.events.iter().map(|e| e.seq.get()).collect();
    assert_eq!(seqs, vec![5]);
    assert_eq!(watched.next_seq, 5);
    let RoomCatalogState::Ready(rooms) = store.room_catalog() else {
        panic!("catalog ready");
    };
    assert_eq!(rooms.len(), 1);
    assert_eq!(rooms[0].room_id.to_string(), ROOM_ID);
}

#[test]
fn room_stream_buffers_text_and_tools_until_the_durable_event() {
    let (mut store, connection, mut pending) = setup_watched();

    feed(
        &mut store,
        connection,
        "derby/room.stream",
        json!({"room_id": ROOM_ID, "head": "lead", "phase": "start"}),
    );
    let stream = store.watched_room().unwrap().stream("lead").unwrap();
    assert!(stream.streaming);
    assert_eq!(stream.text, "");
    assert_eq!(stream.active_tool, None);

    feed(
        &mut store,
        connection,
        "derby/room.stream",
        json!({"room_id": ROOM_ID, "head": "lead", "phase": "delta", "text": "Hello "}),
    );
    feed(
        &mut store,
        connection,
        "derby/room.stream",
        json!({"room_id": ROOM_ID, "head": "lead", "phase": "delta", "text": "world"}),
    );
    feed(
        &mut store,
        connection,
        "derby/room.stream",
        json!({"room_id": ROOM_ID, "head": "lead", "phase": "tool", "tool": "bash", "tool_status": "running"}),
    );
    let stream = store.watched_room().unwrap().stream("lead").unwrap();
    assert_eq!(stream.text, "Hello world");
    assert_eq!(stream.active_tool.as_deref(), Some("bash"));
    assert_eq!(stream.tool_status.as_deref(), Some("running"));

    feed(
        &mut store,
        connection,
        "derby/room.stream",
        json!({"room_id": ROOM_ID, "head": "lead", "phase": "end"}),
    );
    let stream = store.watched_room().unwrap().stream("lead").unwrap();
    assert!(!stream.streaming);
    assert_eq!(stream.text, "Hello world");
    assert_eq!(stream.active_tool, None);
    assert_eq!(stream.tool_status, None);

    feed(
        &mut store,
        connection,
        "derby/room.event",
        json!({"room_id": ROOM_ID, "event": event(2, "head_output", "lead", "Hello world")}),
    );
    let watched = store.watched_room().unwrap();
    let stream = watched.stream("lead").unwrap();
    assert_eq!(stream.text, "");
    assert!(!stream.streaming);
    assert_eq!(watched.events.last().unwrap().seq.get(), 2);

    let send = store.request_room_send(ROOM_ID, "Follow up", &["lead".to_string()]);
    let (method, params) = send.request_parts().unwrap();
    assert_eq!(method, Method::RoomSend);
    assert_eq!(
        params,
        &json!({"room_id": ROOM_ID, "text": "Follow up", "targets": ["lead"]})
    );
    assert!(store.room_send_outcomes().get(ROOM_ID).is_none());
    let id = submit(&mut store, &mut pending, connection, &send);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"event": event(3, "human_input", "human", "Follow up")}),
    );
    let outcome = store.room_send_outcomes().get(ROOM_ID).unwrap();
    assert_eq!(outcome.seq, 1);
    assert_eq!(outcome.error, None);
    let watched = store.watched_room().unwrap();
    assert_eq!(watched.next_seq, 3);
    assert_eq!(
        watched
            .events
            .iter()
            .map(|e| e.seq.get())
            .collect::<Vec<_>>(),
        vec![1, 2, 3]
    );

    let again = store.request_room_send(ROOM_ID, "Again", &[]);
    let id = submit(&mut store, &mut pending, connection, &again);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"event": event(3, "human_input", "human", "Follow up")}),
    );
    assert_eq!(store.watched_room().unwrap().events.len(), 3);

    let abort = store.request_room_abort(ROOM_ID, None);
    assert_eq!(
        abort.request_parts(),
        Some((Method::RoomAbort, &json!({"room_id": ROOM_ID})))
    );
    let id = submit(&mut store, &mut pending, connection, &abort);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"aborted": true}),
    );

    let head_abort = store.request_room_abort(ROOM_ID, Some("lead"));
    assert_eq!(
        head_abort.request_parts(),
        Some((
            Method::RoomAbort,
            &json!({"room_id": ROOM_ID, "head": "lead"})
        ))
    );
    let id = submit(&mut store, &mut pending, connection, &head_abort);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"aborted": true}),
    );

    let answer = store.request_room_answer_permission(ROOM_ID, "lead", "ask-1", "allow");
    assert_eq!(
        answer.request_parts(),
        Some((
            Method::RoomAnswerPermission,
            &json!({"room_id": ROOM_ID, "head": "lead", "ask_id": "ask-1", "decision": "allow"})
        ))
    );
    let id = submit(&mut store, &mut pending, connection, &answer);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"resolved": true}),
    );
}

#[test]
fn room_state_updates_watched_detail_and_catalog_summary() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(&mut store, connection, Some(json!({"version": 1})));
    let mut pending = PendingCalls::default();
    let list = store.request_room_list();
    let id = submit(&mut store, &mut pending, connection, &list);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"rooms": [summary(ROOM_ID, "Sprint room", SESSION_ID)]}),
    );
    let get = store.request_room_get(ROOM_ID, None, true);
    let id = submit(&mut store, &mut pending, connection, &get);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
            "events": [],
            "next_seq": 0,
            "has_more": false,
        }),
    );

    feed(
        &mut store,
        connection,
        "derby/room.state",
        json!({
            "room_id": ROOM_ID,
            "heads": [head("lead", SESSION_ID, "poo", "working")],
            "turn_active": true,
            "active_heads": ["lead"],
            "pending_asks": [ask()],
        }),
    );
    let watched = store.watched_room().unwrap();
    assert!(watched.detail.turn_active);
    assert_eq!(watched.detail.active_heads, vec!["lead"]);
    assert_eq!(watched.detail.pending_asks.len(), 1);
    assert_eq!(
        watched.detail.heads[0].status,
        derby_wire::derby::RoomHeadStatus::Working
    );
    let RoomCatalogState::Ready(rooms) = store.room_catalog() else {
        panic!("catalog ready");
    };
    assert!(rooms[0].turn_active);
    assert_eq!(rooms[0].pending_permissions, 1);
    assert_eq!(
        rooms[0].heads[0].status,
        derby_wire::derby::RoomHeadStatus::Working
    );

    feed(
        &mut store,
        connection,
        "derby/room.state",
        json!({
            "room_id": ROOM_ID,
            "heads": [head("lead", SESSION_ID, "poo", "idle")],
            "turn_active": false,
            "active_heads": [],
            "pending_asks": [],
        }),
    );
    let watched = store.watched_room().unwrap();
    assert!(!watched.detail.turn_active);
    assert!(watched.detail.pending_asks.is_empty());
    let RoomCatalogState::Ready(rooms) = store.room_catalog() else {
        panic!("catalog ready");
    };
    assert!(!rooms[0].turn_active);
    assert_eq!(rooms[0].pending_permissions, 0);
    assert_eq!(
        rooms[0].heads[0].status,
        derby_wire::derby::RoomHeadStatus::Idle
    );
}

#[test]
fn reconnect_clears_streams_and_catches_up_after_seq() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(&mut store, connection, Some(json!({"version": 1})));
    let mut pending = PendingCalls::default();
    let get = store.request_room_get(ROOM_ID, None, true);
    let id = submit(&mut store, &mut pending, connection, &get);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), true, json!([])),
            "events": [event(1, "human_input", "human", "One"), event(2, "head_output", "lead", "Two")],
            "next_seq": 2,
            "has_more": false,
        }),
    );
    feed(
        &mut store,
        connection,
        "derby/room.stream",
        json!({"room_id": ROOM_ID, "head": "lead", "phase": "start"}),
    );
    feed(
        &mut store,
        connection,
        "derby/room.stream",
        json!({"room_id": ROOM_ID, "head": "lead", "phase": "delta", "text": "stale"}),
    );
    assert!(store.watched_room().unwrap().streams.contains_key("lead"));

    store.disconnected(connection);
    let connection = store.connected();
    let commands = initialize(&mut store, connection, Some(json!({"version": 1})));
    assert_eq!(commands.len(), 2, "{commands:?}");
    let (list_method, list_params) = commands[0].request_parts().unwrap();
    assert_eq!(list_method, Method::RoomList);
    assert_eq!(list_params, &json!({}));
    let (get_method, get_params) = commands[1].request_parts().unwrap();
    assert_eq!(get_method, Method::RoomGet);
    assert_eq!(
        get_params,
        &json!({"room_id": ROOM_ID, "after_seq": 2, "watch": true})
    );
    let watched = store.watched_room().unwrap();
    assert!(watched.streams.is_empty(), "stale streams cleared");

    let mut pending = PendingCalls::default();
    let id = submit(&mut store, &mut pending, connection, &commands[0]);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"rooms": [summary(ROOM_ID, "Sprint room", SESSION_ID)]}),
    );
    let id = submit(&mut store, &mut pending, connection, &commands[1]);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
            "events": [event(2, "head_output", "lead", "Two"), event(3, "human_input", "human", "Three")],
            "next_seq": 3,
            "has_more": false,
        }),
    );
    let watched = store.watched_room().unwrap();
    assert_eq!(
        watched
            .events
            .iter()
            .map(|e| e.seq.get())
            .collect::<Vec<_>>(),
        vec![1, 2, 3]
    );
    assert_eq!(watched.next_seq, 3);
}

#[test]
fn room_delete_prunes_catalog_and_watched_room() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(&mut store, connection, Some(json!({"version": 1})));
    let mut pending = PendingCalls::default();
    let list = store.request_room_list();
    let id = submit(&mut store, &mut pending, connection, &list);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"rooms": [
            summary(ROOM_ID, "Sprint room", SESSION_ID),
            summary(OTHER_ROOM_ID, "Other room", OTHER_SESSION_ID),
        ]}),
    );
    let get = store.request_room_get(ROOM_ID, None, true);
    let id = submit(&mut store, &mut pending, connection, &get);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "room": detail(ROOM_ID, json!([head("lead", SESSION_ID, "poo", "idle")]), false, json!([])),
            "events": [],
            "next_seq": 0,
            "has_more": false,
        }),
    );
    let delete = store.request_room_delete(ROOM_ID);
    assert_eq!(
        delete.request_parts(),
        Some((Method::RoomDelete, &json!({"room_id": ROOM_ID})))
    );
    let id = submit(&mut store, &mut pending, connection, &delete);
    resolve(&mut pending, &mut store, connection, id, json!({}));
    assert!(store.watched_room().is_none());
    let RoomCatalogState::Ready(rooms) = store.room_catalog() else {
        panic!("catalog ready");
    };
    assert_eq!(rooms.len(), 1);
    assert_eq!(rooms[0].room_id.to_string(), OTHER_ROOM_ID);
}

#[test]
fn room_refusals_surface_on_catalog_and_watched_room() {
    let (mut store, connection, mut pending) = setup_watched();

    let send = store.request_room_send(ROOM_ID, "Again", &[]);
    let id = submit(&mut store, &mut pending, connection, &send);
    reject(
        &mut pending,
        &mut store,
        connection,
        id,
        "busy",
        "room has an active turn",
    );
    let watched = store.watched_room().unwrap();
    assert_eq!(watched.error, None);
    let outcome = store.room_send_outcomes().get(ROOM_ID).unwrap();
    assert_eq!(outcome.seq, 1);
    assert_eq!(outcome.error.as_deref(), Some("room has an active turn"));

    let add = store.request_room_add_head(ROOM_ID, &head_spec("reviewer", "agy"));
    let id = submit(&mut store, &mut pending, connection, &add);
    reject(
        &mut pending,
        &mut store,
        connection,
        id,
        "placement_stale",
        "placement stale",
    );
    assert_eq!(
        store.watched_room().unwrap().error.as_deref(),
        Some("placement stale")
    );

    let remove = store.request_room_remove_head(ROOM_ID, "lead");
    let id = submit(&mut store, &mut pending, connection, &remove);
    reject(
        &mut pending,
        &mut store,
        connection,
        id,
        "busy",
        "cannot remove an active head",
    );
    let watched = store.watched_room().unwrap();
    assert_eq!(
        watched.error.as_deref(),
        Some("cannot remove an active head")
    );
    assert_eq!(watched.detail.heads.len(), 1);

    // A subsequent successful send clears the stale room-management error.
    let retry = store.request_room_send(ROOM_ID, "Continue", &[]);
    let id = submit(&mut store, &mut pending, connection, &retry);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({"event": event(1, "human_input", "human", "Continue")}),
    );
    assert_eq!(store.watched_room().unwrap().error, None);

    let delete = store.request_room_delete(ROOM_ID);
    let id = submit(&mut store, &mut pending, connection, &delete);
    reject(
        &mut pending,
        &mut store,
        connection,
        id,
        "not_found",
        "room not found",
    );
    assert_eq!(
        store.watched_room().unwrap().error.as_deref(),
        Some("room not found")
    );

    let list = store.request_room_list();
    let id = submit(&mut store, &mut pending, connection, &list);
    reject(
        &mut pending,
        &mut store,
        connection,
        id,
        "unavailable",
        "rooms are unavailable",
    );
    assert_eq!(
        store.room_catalog(),
        &RoomCatalogState::Failed("rooms are unavailable".into())
    );
}

#[test]
fn disconnect_fails_pending_room_send_and_records_outcome() {
    let (mut store, connection, mut pending) = setup_watched();

    let send = store.request_room_send(ROOM_ID, "Hold on", &[]);
    let _id = submit(&mut store, &mut pending, connection, &send);
    assert!(store.room_send_outcomes().get(ROOM_ID).is_none());

    store.disconnected(connection);

    let watched = store.watched_room().unwrap();
    assert_eq!(watched.error, None);
    let outcome = store.room_send_outcomes().get(ROOM_ID).unwrap();
    assert_eq!(outcome.seq, 1);
    assert_eq!(
        outcome.error.as_deref(),
        Some("Connection lost before the message was confirmed.")
    );
}

#[test]
fn fail_room_send_shares_monotonic_seq_with_store_sends() {
    let (mut store, connection, mut pending) = setup_watched();

    store.fail_room_send(ROOM_ID, "Not connected.".into());
    store.fail_room_send(ROOM_ID, "Not connected.".into());
    let outcome = store.room_send_outcomes().get(ROOM_ID).unwrap();
    assert_eq!(outcome.seq, 2);
    assert_eq!(outcome.error.as_deref(), Some("Not connected."));

    let send = store.request_room_send(ROOM_ID, "Retry after reconnect", &[]);
    let id = submit(&mut store, &mut pending, connection, &send);
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "event": event(1, "human_input", "human", "Retry after reconnect"),
        }),
    );

    let watched = store.watched_room().unwrap();
    assert_eq!(watched.error, None);
    let outcome = store.room_send_outcomes().get(ROOM_ID).unwrap();
    assert_eq!(outcome.seq, 3);
    assert_eq!(outcome.error, None);
}
