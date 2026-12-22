use derby_state::{Command, Connection, Store};
use derby_wire::{Incoming, Method, PendingCalls};
use serde_json::{Value, json};

fn initialize(
    store: &mut Store,
    connection: Connection,
    node_capability: Option<Value>,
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
    if let Some(capability) = node_capability {
        capabilities["derby.node"] = capability;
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

fn node_info(hostname: &str, refresh: bool) -> Value {
    let mut info = json!({
        "node": {
            "hostname": hostname,
            "os": "linux",
            "arch": "amd64",
            "derbyd_version": "1.2.3"
        },
        "harnesses": [
            {"id": "poo", "via": "poo-server", "detected": true, "supported": true, "version": "v0.34.1"},
            {"id": "agy", "via": "avenor", "detected": true, "supported": true, "version": "1.6.1"},
            {"id": "claude", "via": "avenor", "detected": true, "supported": false, "reason": "not yet supported"}
        ],
        "avenor": {"detected": true, "version": "v0.59.0"},
        "paddock": {"detected": false},
        "placements": [{"id": "sandbox", "description": "Paddock sandbox", "paddock": true}],
        "probed_at": "2026-12-22T12:00:00Z"
    });
    if refresh {
        info["placements_error"] = json!("launch wrapper policy not found");
    }
    info
}

#[test]
fn node_info_fetched_after_initialize() {
    let mut store = Store::default();
    let connection = store.connected();
    let commands = initialize(&mut store, connection, Some(json!({"version": 1})));
    assert_eq!(commands.len(), 1, "{commands:?}");
    let Command::Request { method, params } = &commands[0] else {
        panic!("expected node info request");
    };
    assert_eq!(*method, Method::NodeInfo);
    assert_eq!(params, &json!({}));
    assert_eq!(store.node_capability().map(|c| c.version), Some(1));
    assert_eq!(
        store.node_info_state(),
        Some(&derby_state::NodeInfoState::Loading)
    );
    assert!(store.node_info().is_none());

    let mut pending = PendingCalls::default();
    let id = pending.register(Method::NodeInfo);
    assert!(store.sent_command(connection, id, &commands[0]));
    let frame = json!({
        "jsonrpc": "2.0",
        "id": id,
        "result": node_info("rocky", false),
    });
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(reply.outcome.is_ok(), "{reply:?}");
    assert!(store.reply(connection, reply).is_empty());
    let info = store.node_info().expect("node info stored");
    assert_eq!(info.node.hostname, "rocky");
    assert_eq!(info.harnesses.len(), 3);
    assert_eq!(
        info.harnesses[2].reason.as_ref().map(|r| r.as_str()),
        Some("not yet supported")
    );
    assert_eq!(info.placements[0].id.as_str(), "sandbox");
    assert!(info.placements[0].paddock);

    // A later refresh reply replaces the snapshot, including placements_error.
    let refresh_id = pending.register(Method::NodeInfo);
    store.sent(
        connection,
        refresh_id,
        Method::NodeInfo,
        &json!({"refresh": true}),
    );
    let frame = json!({
        "jsonrpc": "2.0",
        "id": refresh_id,
        "result": node_info("rocky-2", true),
    });
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(store.reply(connection, reply).is_empty());
    let info = store.node_info().expect("node info refreshed");
    assert_eq!(info.node.hostname, "rocky-2");
    assert_eq!(
        info.placements_error.as_ref().map(|e| e.as_str()),
        Some("launch wrapper policy not found")
    );
}

#[test]
fn node_info_is_not_requested_without_the_capability() {
    let mut store = Store::default();
    let connection = store.connected();
    assert!(initialize(&mut store, connection, None).is_empty());
    assert!(store.node_capability().is_none());
    assert!(store.node_info().is_none());

    let mut other = Store::default();
    let connection = other.connected();
    assert!(initialize(&mut other, connection, Some(json!({"version": 2}))).is_empty());
    assert!(other.node_capability().is_none());
}

#[test]
fn node_info_failure_is_stored_until_refresh_succeeds() {
    let mut store = Store::default();
    let connection = store.connected();
    let commands = initialize(&mut store, connection, Some(json!({"version": 1})));
    assert_eq!(commands.len(), 1, "{commands:?}");
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::NodeInfo);
    assert!(store.sent_command(connection, id, &commands[0]));
    let frame = json!({
        "jsonrpc": "2.0",
        "id": id,
        "error": {
            "code": -32000,
            "message": "node probe unavailable",
            "data": {"code": "service_unavailable"}
        }
    });
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(reply.outcome.is_err(), "{reply:?}");
    assert!(store.reply(connection, reply).is_empty());
    assert!(store.node_info().is_none());
    assert_eq!(
        store.node_info_state(),
        Some(&derby_state::NodeInfoState::Failed(
            "node probe unavailable".into()
        ))
    );

    let refresh_id = pending.register(Method::NodeInfo);
    store.sent(
        connection,
        refresh_id,
        Method::NodeInfo,
        &json!({"refresh": true}),
    );
    let frame = json!({
        "jsonrpc": "2.0",
        "id": refresh_id,
        "result": node_info("rocky", false),
    });
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(store.reply(connection, reply).is_empty());
    let info = store.node_info().expect("node info ready after refresh");
    assert_eq!(info.node.hostname, "rocky");
    assert!(matches!(
        store.node_info_state(),
        Some(derby_state::NodeInfoState::Ready(_))
    ));
}
