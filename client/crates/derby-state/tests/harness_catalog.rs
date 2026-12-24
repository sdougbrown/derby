use derby_state::{Command, Connection, HarnessModelsState, HarnessUsageState, Store};
use derby_wire::{Incoming, Method, PendingCalls};
use serde_json::{Value, json};

fn initialize(store: &mut Store, connection: Connection, harness: Option<Value>) -> Vec<Command> {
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
    if let Some(harness) = harness {
        capabilities["derby.harness"] = harness;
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

fn models_result(id: &str) -> Value {
    json!({
        "harness": "agy",
        "models": [{"id": id, "label": "Gemini Neon (High)"}],
        "probed_at": "2026-12-22T12:00:00Z",
    })
}

fn usage_result(group: &str) -> Value {
    json!({
        "harness": "agy",
        "groups": [{
            "name": group,
            "buckets": [{
                "id": "gemini-weekly",
                "name": "Weekly Limit Remaining",
                "window": "weekly",
                "remaining_fraction": 0.3441203534603119,
                "reset_time": "2026-12-25T05:18:40Z"
            }]
        }],
        "probed_at": "2026-12-22T12:00:00Z",
    })
}

fn resolve(
    pending: &mut PendingCalls,
    store: &mut Store,
    connection: Connection,
    id: derby_wire::RequestId,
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

#[test]
fn harness_catalog_capability_sets_idle_state() {
    let mut store = Store::default();
    let connection = store.connected();
    let commands = initialize(
        &mut store,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"], "models": true, "usage": true})),
    );
    assert!(commands.is_empty(), "{commands:?}");
    let capability = store.harness().expect("harness capability");
    assert!(capability.models && capability.usage);
    assert_eq!(
        store.harness_models_state(),
        Some(&HarnessModelsState::Idle)
    );
    assert_eq!(store.harness_usage_state(), Some(&HarnessUsageState::Idle));

    let mut legacy = Store::default();
    let connection = legacy.connected();
    initialize(
        &mut legacy,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"]})),
    );
    assert!(legacy.harness_models_state().is_none());
    assert!(legacy.harness_usage_state().is_none());

    let mut unsupported = Store::default();
    let connection = unsupported.connected();
    initialize(&mut unsupported, connection, None);
    assert!(unsupported.harness().is_none());
    assert!(unsupported.harness_models_state().is_none());
}

#[test]
fn harness_models_requests_and_caches_until_refresh() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(
        &mut store,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"], "models": true})),
    );
    let command = store.request_harness_models(false).expect("first request");
    let (method, params) = command.request_parts().unwrap();
    assert_eq!(method, Method::HarnessModels);
    assert_eq!(params, &json!({"harness": "agy"}));
    assert_eq!(
        store.harness_models_state(),
        Some(&HarnessModelsState::Loading)
    );
    assert!(store.request_harness_models(false).is_none());

    let mut pending = PendingCalls::default();
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &command));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        models_result("first"),
    );
    assert_eq!(
        store.harness_models().unwrap().models[0].id.as_str(),
        "first"
    );
    assert!(matches!(
        store.harness_models_state(),
        Some(HarnessModelsState::Ready(_))
    ));
    assert!(store.request_harness_models(false).is_none());

    let refresh = store.request_harness_models(true).expect("refresh request");
    let (method, params) = refresh.request_parts().unwrap();
    assert_eq!(method, Method::HarnessModels);
    assert_eq!(params, &json!({"harness": "agy", "refresh": true}));
    assert_eq!(
        store.harness_models_state(),
        Some(&HarnessModelsState::Loading)
    );
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &refresh));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        models_result("second"),
    );
    assert_eq!(
        store.harness_models().unwrap().models[0].id.as_str(),
        "second"
    );
}

#[test]
fn harness_usage_requests_refresh_and_resets_on_disconnect() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(
        &mut store,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"], "usage": true})),
    );
    let command = store.request_harness_usage(false).expect("first request");
    let (method, params) = command.request_parts().unwrap();
    assert_eq!(method, Method::HarnessUsage);
    assert_eq!(params, &json!({"harness": "agy"}));
    assert_eq!(
        store.harness_usage_state(),
        Some(&HarnessUsageState::Loading)
    );
    assert!(store.request_harness_usage(false).is_none());

    let mut pending = PendingCalls::default();
    let id = pending.register(Method::HarnessUsage);
    assert!(store.sent_command(connection, id, &command));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        usage_result("Gemini Models"),
    );
    let usage = store.harness_usage().expect("usage ready");
    assert_eq!(usage.groups[0].name.as_str(), "Gemini Models");
    assert_eq!(usage.groups[0].buckets[0].id.as_str(), "gemini-weekly");
    assert!(store.request_harness_usage(false).is_none());

    let refresh = store.request_harness_usage(true).expect("refresh");
    let (_, params) = refresh.request_parts().unwrap();
    assert_eq!(params, &json!({"harness": "agy", "refresh": true}));
    let id = pending.register(Method::HarnessUsage);
    assert!(store.sent_command(connection, id, &refresh));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        usage_result("Claude Models"),
    );
    assert_eq!(
        store.harness_usage().unwrap().groups[0].name.as_str(),
        "Claude Models"
    );

    store.disconnected(connection);
    assert!(store.harness_models_state().is_none());
    assert_eq!(store.harness_usage_state(), Some(&HarnessUsageState::Idle));
    assert!(store.harness_usage().is_none());
}

#[test]
fn harness_models_failure_is_stored_and_retried() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(
        &mut store,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"], "models": true})),
    );
    let command = store.request_harness_models(false).expect("first request");
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &command));
    let frame = json!({
        "jsonrpc": "2.0",
        "id": id,
        "error": {
            "code": -32000,
            "message": "harness catalog unavailable",
            "data": {"code": "unavailable"}
        }
    });
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = pending.resolve(response).unwrap();
    assert!(reply.outcome.is_err(), "{reply:?}");
    assert!(store.reply(connection, reply).is_empty());
    assert_eq!(
        store.harness_models_state(),
        Some(&HarnessModelsState::Failed(
            "harness catalog unavailable".into()
        ))
    );
    assert!(store.request_harness_models(false).is_some());
}

#[test]
fn harness_models_result_error_is_kept_ready() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(
        &mut store,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"], "models": true})),
    );
    let command = store.request_harness_models(false).unwrap();
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &command));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        json!({
            "harness": "agy",
            "models": [],
            "probed_at": "2026-12-22T12:00:00Z",
            "error": "agy models timed out"
        }),
    );
    let result = store.harness_models().expect("ready result with error");
    assert!(result.models.is_empty());
    assert_eq!(
        result.error.as_ref().map(|error| error.as_str()),
        Some("agy models timed out")
    );
}
