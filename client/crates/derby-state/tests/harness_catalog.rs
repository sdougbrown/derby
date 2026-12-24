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

fn models_result(harness: &str, id: &str) -> Value {
    json!({
        "harness": harness,
        "models": [{"id": id, "label": "Some Model"}],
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
        store.harness_models_state("agy"),
        Some(&HarnessModelsState::Idle)
    );
    assert_eq!(
        store.harness_models_map().keys().collect::<Vec<_>>(),
        vec!["agy"]
    );
    assert_eq!(store.harness_usage_state(), Some(&HarnessUsageState::Idle));

    let mut legacy = Store::default();
    let connection = legacy.connected();
    initialize(
        &mut legacy,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"]})),
    );
    assert!(legacy.harness_models_state("agy").is_none());
    assert!(legacy.harness_models_map().is_empty());
    assert!(legacy.harness_usage_state().is_none());

    let mut unsupported = Store::default();
    let connection = unsupported.connected();
    initialize(&mut unsupported, connection, None);
    assert!(unsupported.harness().is_none());
    assert!(unsupported.harness_models_state("agy").is_none());
    assert!(unsupported.harness_usage_state().is_none());
}

#[test]
fn harness_catalog_tracks_each_advertised_harness_and_usage_needs_agy() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(
        &mut store,
        connection,
        Some(json!({
            "version": 1,
            "harnesses": ["claude", "codex"],
            "models": true,
            "usage": true
        })),
    );
    assert_eq!(
        store.harness_models_map().keys().collect::<Vec<_>>(),
        vec!["claude", "codex"]
    );
    assert_eq!(
        store.harness_models_state("claude"),
        Some(&HarnessModelsState::Idle)
    );
    assert_eq!(
        store.harness_models_state("codex"),
        Some(&HarnessModelsState::Idle)
    );
    assert!(store.harness_usage_state().is_none());

    let mut agy = Store::default();
    let connection = agy.connected();
    initialize(
        &mut agy,
        connection,
        Some(json!({"version": 1, "harnesses": ["agy"], "models": false, "usage": true})),
    );
    assert!(agy.harness_models_map().is_empty());
    assert!(agy.harness_models_state("agy").is_none());
    assert_eq!(agy.harness_usage_state(), Some(&HarnessUsageState::Idle));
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
    let command = store
        .request_harness_models("agy", false)
        .expect("first request");
    let (method, params) = command.request_parts().unwrap();
    assert_eq!(method, Method::HarnessModels);
    assert_eq!(params, &json!({"harness": "agy"}));
    assert_eq!(
        store.harness_models_state("agy"),
        Some(&HarnessModelsState::Loading)
    );
    assert!(store.request_harness_models("agy", false).is_none());

    let mut pending = PendingCalls::default();
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &command));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        models_result("agy", "first"),
    );
    assert_eq!(
        store.harness_models("agy").unwrap().models[0].id.as_str(),
        "first"
    );
    assert!(matches!(
        store.harness_models_state("agy"),
        Some(HarnessModelsState::Ready(_))
    ));
    assert!(store.request_harness_models("agy", false).is_none());

    let refresh = store
        .request_harness_models("agy", true)
        .expect("refresh request");
    let (method, params) = refresh.request_parts().unwrap();
    assert_eq!(method, Method::HarnessModels);
    assert_eq!(params, &json!({"harness": "agy", "refresh": true}));
    assert_eq!(
        store.harness_models_state("agy"),
        Some(&HarnessModelsState::Loading)
    );
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &refresh));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        models_result("agy", "second"),
    );
    assert_eq!(
        store.harness_models("agy").unwrap().models[0].id.as_str(),
        "second"
    );
}

#[test]
fn harness_models_caches_and_refreshes_each_harness_independently() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(
        &mut store,
        connection,
        Some(json!({
            "version": 1,
            "harnesses": ["agy", "claude", "codex"],
            "models": true
        })),
    );
    let claude = store
        .request_harness_models("claude", false)
        .expect("claude request");
    assert_eq!(
        claude.request_parts().unwrap().1,
        &json!({"harness": "claude"})
    );
    let codex = store
        .request_harness_models("codex", false)
        .expect("codex request");
    assert_eq!(
        codex.request_parts().unwrap().1,
        &json!({"harness": "codex"})
    );
    assert_eq!(
        store.harness_models_state("agy"),
        Some(&HarnessModelsState::Idle)
    );

    let mut pending = PendingCalls::default();
    let claude_id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, claude_id, &claude));
    resolve(
        &mut pending,
        &mut store,
        connection,
        claude_id,
        models_result("claude", "sonnet"),
    );
    let codex_id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, codex_id, &codex));
    resolve(
        &mut pending,
        &mut store,
        connection,
        codex_id,
        models_result("codex", "gpt-5.4"),
    );
    assert_eq!(
        store.harness_models("claude").unwrap().models[0]
            .id
            .as_str(),
        "sonnet"
    );
    assert_eq!(
        store.harness_models("codex").unwrap().models[0].id.as_str(),
        "gpt-5.4"
    );
    assert_eq!(
        store.harness_models_state("agy"),
        Some(&HarnessModelsState::Idle)
    );
    assert!(store.request_harness_models("claude", false).is_none());
    assert!(store.request_harness_models("codex", false).is_none());
    let agy = store
        .request_harness_models("agy", false)
        .expect("agy request");
    assert_eq!(agy.request_parts().unwrap().1, &json!({"harness": "agy"}));

    let refresh = store
        .request_harness_models("codex", true)
        .expect("codex refresh");
    assert_eq!(
        refresh.request_parts().unwrap().1,
        &json!({"harness": "codex", "refresh": true})
    );
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &refresh));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        models_result("codex", "gpt-5.5"),
    );
    assert_eq!(
        store.harness_models("codex").unwrap().models[0].id.as_str(),
        "gpt-5.5"
    );
    assert_eq!(
        store.harness_models("claude").unwrap().models[0]
            .id
            .as_str(),
        "sonnet"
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
    assert!(store.harness_models_state("agy").is_none());
    assert_eq!(store.harness_usage_state(), Some(&HarnessUsageState::Idle));
    assert!(store.harness_usage().is_none());
}

#[test]
fn harness_models_reset_to_idle_on_disconnect() {
    let mut store = Store::default();
    let connection = store.connected();
    initialize(
        &mut store,
        connection,
        Some(json!({
            "version": 1,
            "harnesses": ["agy", "claude"],
            "models": true
        })),
    );
    let command = store
        .request_harness_models("claude", false)
        .expect("claude request");
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::HarnessModels);
    assert!(store.sent_command(connection, id, &command));
    resolve(
        &mut pending,
        &mut store,
        connection,
        id,
        models_result("claude", "sonnet"),
    );
    assert!(matches!(
        store.harness_models_state("claude"),
        Some(HarnessModelsState::Ready(_))
    ));

    store.disconnected(connection);
    assert_eq!(
        store.harness_models_state("agy"),
        Some(&HarnessModelsState::Idle)
    );
    assert_eq!(
        store.harness_models_state("claude"),
        Some(&HarnessModelsState::Idle)
    );
    assert!(store.harness_models("claude").is_none());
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
    let command = store
        .request_harness_models("agy", false)
        .expect("first request");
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
        store.harness_models_state("agy"),
        Some(&HarnessModelsState::Failed(
            "harness catalog unavailable".into()
        ))
    );
    assert!(store.request_harness_models("agy", false).is_some());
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
    let command = store.request_harness_models("agy", false).unwrap();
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
    let result = store
        .harness_models("agy")
        .expect("ready result with error");
    assert!(result.models.is_empty());
    assert_eq!(
        result.error.as_ref().map(|error| error.as_str()),
        Some("agy models timed out")
    );
}
