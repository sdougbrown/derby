use super::*;
use derby_state::RoomCatalogState;
use derby_wire::derby::RoomHeadStatus;

const ROOM_ID: &str = "rm-01ARZ3NDEKTSV4RRFFQ69G5FA0";
const SESSION_ID: &str = "01M9NEXGEXKA2SC84PDD627SKZ";

fn head(status: &str) -> Value {
    json!({
        "name": "lead",
        "session_id": SESSION_ID,
        "harness": "poo",
        "status": status,
    })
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

fn summary() -> Value {
    json!({
        "room_id": ROOM_ID,
        "name": "Sprint room",
        "project_id": "derby",
        "working_dir": "/tmp/derby",
        "head_count": 1,
        "heads": [head("idle")],
        "turn_active": false,
        "pending_permissions": 0,
        "created_at": "2026-12-24T12:00:00Z",
        "updated_at": "2026-12-24T12:00:00Z",
    })
}

fn detail(turn_active: bool, pending: Value) -> Value {
    json!({
        "room_id": ROOM_ID,
        "name": "Sprint room",
        "project_id": "derby",
        "working_dir": "/tmp/derby",
        "max_depth": 2,
        "max_auto": 6,
        "parallel_fanout": false,
        "heads": [head(if turn_active { "working" } else { "idle" })],
        "turn_active": turn_active,
        "active_heads": if turn_active { json!(["lead"]) } else { json!([]) },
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

fn initialize_rooms(p: &Peer, ui: &mut Ui, rooms: Value) {
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.room": {"version": 1}
            },
            "models": {}
        }),
    );
    let list = p.wait_for("derby/room.list");
    assert_eq!(list["params"], json!({}));
    p.answer(&list, json!({"rooms": rooms}));
    let projects = p.wait_for("derby/projects.list");
    p.answer(&projects, json!({"items": [], "page": {"page_size": 50}}));
    let sessions = p.wait_for("session/list");
    p.answer(&sessions, json!({"sessions": [], "has_more": false}));
    p.until(ui, |m| {
        matches!(m.room_catalog(), RoomCatalogState::Ready(_))
    });
}

#[test]
fn binding_room_id_propagates_and_connect_lists_rooms() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.room": {"version": 1}
            },
            "models": {}
        }),
    );
    let list = p.wait_for("derby/room.list");
    assert_eq!(list["params"], json!({}));
    p.answer(&list, json!({"rooms": [summary()]}));
    let projects = p.wait_for("derby/projects.list");
    p.answer(&projects, json!({"items": [], "page": {"page_size": 50}}));
    let sessions = p.wait_for("session/list");
    p.answer(
        &sessions,
        json!({
            "sessions": [session_row("s", "Selected", "-")],
            "has_more": false
        }),
    );
    let bindings = p.wait_for("derby/conversations.bindings");
    p.answer(
        &bindings,
        json!({"bindings": [{"session_id": "s", "project_id": "derby", "room_id": ROOM_ID}]}),
    );
    p.until(&mut ui, |m| {
        m.room_capability().is_some_and(|c| c.version == 1)
            && matches!(m.room_catalog(), RoomCatalogState::Ready(rooms) if rooms.len() == 1)
            && m.session("s")
                .is_some_and(|s| s.room_id.as_deref() == Some(ROOM_ID))
    });
    assert_eq!(ui.state.model.room_capability().unwrap().version, 1);
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn open_room_ingests_events_streams_and_state() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_rooms(&p, &mut ui, json!([summary()]));

    ui.update(|s, _| s.model.open_room(ROOM_ID, None));
    let get = p.wait_for("derby/room.get");
    assert_eq!(get["params"], json!({"room_id": ROOM_ID, "watch": true}));
    p.answer(
        &get,
        json!({
            "room": detail(false, json!([])),
            "events": [event(1, "human_input", "human", "Start")],
            "next_seq": 1,
            "has_more": false,
        }),
    );
    p.until(&mut ui, |m| {
        m.watched_room()
            .is_some_and(|w| w.events.len() == 1 && w.next_seq == 1)
    });

    p.put(json!({
        "jsonrpc": "2.0",
        "method": "derby/room.stream",
        "params": {"room_id": ROOM_ID, "head": "lead", "phase": "start"}
    }));
    p.put(json!({
        "jsonrpc": "2.0",
        "method": "derby/room.stream",
        "params": {"room_id": ROOM_ID, "head": "lead", "phase": "delta", "text": "Hello "}
    }));
    p.put(json!({
        "jsonrpc": "2.0",
        "method": "derby/room.stream",
        "params": {"room_id": ROOM_ID, "head": "lead", "phase": "tool", "tool": "bash", "tool_status": "running"}
    }));
    p.until(&mut ui, |m| {
        m.watched_room().is_some_and(|w| {
            w.stream("lead").is_some_and(|s| {
                s.streaming
                    && s.text == "Hello "
                    && s.active_tool.as_deref() == Some("bash")
                    && s.tool_status.as_deref() == Some("running")
            })
        })
    });

    p.put(json!({
        "jsonrpc": "2.0",
        "method": "derby/room.stream",
        "params": {"room_id": ROOM_ID, "head": "lead", "phase": "end"}
    }));
    p.put(json!({
        "jsonrpc": "2.0",
        "method": "derby/room.event",
        "params": {"room_id": ROOM_ID, "event": event(2, "head_output", "lead", "Hello ")}
    }));
    p.until(&mut ui, |m| {
        m.watched_room().is_some_and(|w| {
            w.events.len() == 2
                && w.next_seq == 2
                && w.stream("lead")
                    .is_some_and(|s| !s.streaming && s.text.is_empty())
        })
    });

    p.put(json!({
        "jsonrpc": "2.0",
        "method": "derby/room.state",
        "params": {
            "room_id": ROOM_ID,
            "heads": [head("working")],
            "turn_active": true,
            "active_heads": ["lead"],
            "pending_asks": [ask()]
        }
    }));
    p.until(&mut ui, |m| {
        let watched = m.watched_room().unwrap();
        let RoomCatalogState::Ready(rooms) = m.room_catalog() else {
            return false;
        };
        watched.detail.turn_active
            && watched.detail.pending_asks.len() == 1
            && watched.detail.heads[0].status == RoomHeadStatus::Working
            && rooms[0].turn_active
            && rooms[0].pending_permissions == 1
            && rooms[0].heads[0].status == RoomHeadStatus::Working
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn reconnect_catches_up_watched_room_after_seq() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, mut p) = Peer::start(&dir);
    initialize_rooms(&p, &mut ui, json!([summary()]));

    ui.update(|s, _| s.model.open_room(ROOM_ID, None));
    let get = p.wait_for("derby/room.get");
    p.answer(
        &get,
        json!({
            "room": detail(true, json!([])),
            "events": [event(1, "human_input", "human", "One"), event(2, "head_output", "lead", "Two")],
            "next_seq": 2,
            "has_more": false,
        }),
    );
    p.until(&mut ui, |m| {
        m.watched_room()
            .is_some_and(|w| w.events.len() == 2 && w.next_seq == 2)
    });
    p.put(json!({
        "jsonrpc": "2.0",
        "method": "derby/room.stream",
        "params": {"room_id": ROOM_ID, "head": "lead", "phase": "delta", "text": "stale"}
    }));
    p.until(&mut ui, |m| {
        m.watched_room()
            .is_some_and(|w| w.stream("lead").is_some_and(|s| s.text == "stale"))
    });

    p.inbox.fail(Failure::Transport("EOF".into()));
    p.inbox = p.reconnections.recv_timeout(WAIT).unwrap();
    p.until(&mut ui, |m| m.status.as_deref() == Some("Reconnecting"));
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.room": {"version": 1}
            },
            "models": {}
        }),
    );

    let list = p.wait_for("derby/room.list");
    assert_eq!(list["params"], json!({}));
    p.answer(&list, json!({"rooms": [summary()]}));
    let get = p.wait_for("derby/room.get");
    assert_eq!(
        get["params"],
        json!({"room_id": ROOM_ID, "after_seq": 2, "watch": true})
    );
    p.answer(
        &get,
        json!({
            "room": detail(false, json!([])),
            "events": [event(2, "head_output", "lead", "Two"), event(3, "human_input", "human", "Three")],
            "next_seq": 3,
            "has_more": false,
        }),
    );
    let projects = p.wait_for("derby/projects.list");
    p.answer(&projects, json!({"items": [], "page": {"page_size": 50}}));
    let sessions = p.wait_for("session/list");
    p.answer(&sessions, json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.watched_room().is_some_and(|w| {
            w.streams.is_empty()
                && w.events.iter().map(|e| e.seq.get()).collect::<Vec<_>>() == vec![1, 2, 3]
                && w.next_seq == 3
        })
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn create_room_and_send_creates_watches_and_sends_the_first_prompt() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_rooms(&p, &mut ui, json!([]));
    ui.update(|s, _| {
        s.model.dispatch(crate::model::Action::ShowNewSession);
        s.model.dispatch(crate::model::Action::AddRoomHeadDraft);
        s.model.new_draft.prompt = rune::TextEdit::new("Plan the rollout");
        s.model.send_new_session();
    });
    let create = p.wait_pump(&mut ui, "derby/room.create");
    assert_eq!(create["params"]["name"], "Plan the rollout");
    assert_eq!(create["params"]["working_dir"], "-");
    assert_eq!(create["params"]["parallel_fanout"], false);
    let heads = create["params"]["heads"].as_array().unwrap();
    assert_eq!(heads.len(), 2);
    assert_eq!(heads[0]["name"], "poo");
    assert_eq!(heads[0]["harness"], "poo");
    assert_eq!(heads[1]["name"], "poo-2");
    assert_eq!(heads[1]["harness"], "poo");
    p.answer(&create, json!({"room": detail(false, json!([]))}));

    let get = p.wait_pump(&mut ui, "derby/room.get");
    assert_eq!(get["params"], json!({"room_id": ROOM_ID, "watch": true}));
    let send = p.wait_pump(&mut ui, "derby/room.send");
    assert_eq!(
        send["params"],
        json!({"room_id": ROOM_ID, "text": "Plan the rollout", "targets": ["poo", "poo-2"]})
    );
    p.answer(
        &get,
        json!({
            "room": detail(false, json!([])),
            "events": [],
            "next_seq": 0,
            "has_more": false,
        }),
    );
    p.answer(
        &send,
        json!({"event": event(1, "human_input", "human", "Plan the rollout")}),
    );
    p.until(&mut ui, |m| {
        m.view() == ActiveView::Room
            && m.selected_room_id() == Some(ROOM_ID)
            && m.watched_room().is_some_and(|watched| {
                watched
                    .events
                    .iter()
                    .any(|event| event.body == "Plan the rollout")
            })
            && !m.new_draft.creating
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn create_room_refusal_clears_pending_and_surfaces_the_error() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_rooms(&p, &mut ui, json!([]));
    ui.update(|s, _| {
        s.model.dispatch(crate::model::Action::ShowNewSession);
        s.model.dispatch(crate::model::Action::AddRoomHeadDraft);
        s.model.new_draft.prompt = rune::TextEdit::new("Plan the rollout");
        s.model.send_new_session();
    });
    let create = p.wait_pump(&mut ui, "derby/room.create");
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "error": {
            "code": -32000,
            "message": "heads must be unique",
            "data": {"code": "unavailable"}
        }
    }));
    p.until(&mut ui, |m| {
        !m.new_draft.creating
            && m.new_draft
                .error
                .as_deref()
                .is_some_and(|error| error.contains("heads must be unique"))
            && m.view() == ActiveView::NewSession
    });
    let extra = p.drain();
    assert!(
        extra.iter().all(
            |frame| frame["method"] != "derby/room.get" && frame["method"] != "derby/room.send"
        ),
        "{extra:?}"
    );
    assert!(ui.state.model.watched_room().is_none());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn create_and_send_locks_composer_until_initial_send_settles_and_preserves_draft_on_refusal() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_rooms(&p, &mut ui, json!([]));
    ui.update(|s, _| {
        s.model.dispatch(crate::model::Action::ShowNewSession);
        s.model.dispatch(crate::model::Action::AddRoomHeadDraft);
        s.model.new_draft.prompt = rune::TextEdit::new("Initial rollout prompt");
        s.model.send_new_session();
    });
    let create = p.wait_pump(&mut ui, "derby/room.create");
    p.answer(&create, json!({"room": detail(false, json!([]))}));
    let get = p.wait_pump(&mut ui, "derby/room.get");
    let send = p.wait_pump(&mut ui, "derby/room.send");
    p.answer(
        &get,
        json!({
            "room": detail(false, json!([])),
            "events": [],
            "next_seq": 0,
            "has_more": false,
        }),
    );

    // While the initial RoomSend is still in flight, the room composer stays locked.
    p.until(&mut ui, |m| {
        m.view() == ActiveView::Room
            && m.selected_room_id() == Some(ROOM_ID)
            && m.room_draft(ROOM_ID).is_some_and(|d| d.sending)
    });

    // Reject the initial send: sending unlocks, refusal surfaces in the composer,
    // and the initial prompt is preserved instead of silently lost.
    p.put(json!({
        "jsonrpc": "2.0",
        "id": send["id"],
        "error": {
            "code": -32000,
            "message": "head unavailable",
            "data": {"code": "unavailable"}
        }
    }));
    p.until(&mut ui, |m| {
        m.room_draft(ROOM_ID).is_some_and(|d| {
            !d.sending
                && d.refusal.as_deref() == Some("head unavailable")
                && d.draft.edit.text == "Initial rollout prompt"
        })
    });
    assert_eq!(ui.state.model.watched_room().unwrap().error, None);
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn promote_session_refusal_clears_promoting_and_surfaces_error() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.room": {"version": 1}
            },
            "models": {}
        }),
    );
    let list = p.wait_for("derby/room.list");
    p.answer(&list, json!({"rooms": []}));
    let projects = p.wait_for("derby/projects.list");
    p.answer(&projects, json!({"items": [], "page": {"page_size": 50}}));
    let sessions = p.wait_for("session/list");
    p.answer(
        &sessions,
        json!({
            "sessions": [session_row("s1", "Route check", "-")],
            "has_more": false
        }),
    );
    let bindings = p.wait_for("derby/conversations.bindings");
    p.answer(&bindings, json!({"bindings": []}));
    p.until(&mut ui, |m| m.session("s1").is_some());

    ui.update(|s, _| {
        s.model.dispatch(crate::model::Action::Select("s1".into()));
        s.model
            .dispatch(crate::model::Action::ToggleSessionAddAgent);
        s.model.dispatch(crate::model::Action::PromoteSessionToRoom);
    });
    assert!(ui.state.model.session_promote.promoting);
    let create = p.wait_pump(&mut ui, "derby/room.create");
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "error": {
            "code": -32000,
            "message": "session already attached",
            "data": {"code": "unavailable"}
        }
    }));

    p.until(&mut ui, |m| {
        !m.session_promote.promoting
            && m.session_promote.seen_error_seq == 1
            && m.session_promote
                .error
                .as_deref()
                .is_some_and(|error| error.contains("session already attached"))
            && m.view() == ActiveView::Session
    });
    assert!(ui.state.model.watched_room().is_none());
    drop(ui);
    p.thread.join().unwrap();
}
