use derby_wire::{
    CallResult, ClientRequest, Incoming, InitializeResult, Method, PendingCalls,
    derby::{self, HarnessName},
    poo,
};
use serde_json::{Value, json};

const FIXTURE: &str =
    include_str!("../../../../bridge/internal/harness/testdata/agy/translated.json");

fn harness_capability(capability: Value) -> Option<derby_wire::HarnessCapability> {
    let frame = json!({
        "protocol_version": 1,
        "build": {"name": "derbyd", "version": "1", "poo_version": "v0.34.1"},
        "capabilities": {
            "compaction": false,
            "decider": false,
            "feeds": false,
            "history_origin": false,
            "jobs": false,
            "derby": {"version": 1},
            "derby.harness": capability,
        },
        "models": {},
    });
    serde_json::from_value::<InitializeResult>(frame)
        .unwrap()
        .harness
}

fn decode_result(method: Method, result: Value) -> CallResult {
    let mut calls = PendingCalls::default();
    let id = calls.register(method);
    let frame = json!({"jsonrpc": "2.0", "id": id, "result": result});
    let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
        panic!("expected response");
    };
    let reply = calls.resolve(response).unwrap();
    reply.outcome.unwrap_or_else(|error| panic!("{error:?}"))
}

#[test]
fn harness_capability_decodes_catalog_flags() {
    let capability = harness_capability(json!({
        "version": 1,
        "harnesses": ["agy"],
        "models": true,
        "usage": true,
    }))
    .expect("capability present");
    assert_eq!(capability.version, 1);
    assert!(capability.models && capability.usage);

    let legacy = harness_capability(json!({"version": 1, "harnesses": ["agy"]}))
        .expect("legacy capability present");
    assert!(!legacy.models && !legacy.usage);
}

#[test]
fn harness_models_and_usage_results_decode() {
    let models = decode_result(
        Method::HarnessModels,
        json!({
            "harness": "agy",
            "models": [
                {"id": "gemini-4-neon-high", "label": "Gemini Neon (High)"},
                {"id": "claude-opus-5-5-high", "label": "Claude Opus 5.5 (High)"}
            ],
            "probed_at": "2026-12-22T12:00:00Z"
        }),
    );
    let CallResult::HarnessModels(models) = models else {
        panic!("expected harness models result");
    };
    assert_eq!(models.harness, HarnessName::Agy);
    assert_eq!(models.models.len(), 2);
    assert_eq!(models.models[0].id.as_str(), "gemini-4-neon-high");
    assert_eq!(models.models[0].label.as_str(), "Gemini Neon (High)");
    assert!(models.error.is_none());

    let failed = decode_result(
        Method::HarnessModels,
        json!({
            "harness": "agy",
            "models": [],
            "probed_at": "2026-12-22T12:01:00Z",
            "error": "agy models timed out"
        }),
    );
    let CallResult::HarnessModels(failed) = failed else {
        panic!("expected harness models result");
    };
    assert!(failed.models.is_empty());
    assert_eq!(
        failed.error.as_ref().map(|error| error.as_str()),
        Some("agy models timed out")
    );

    let usage = decode_result(
        Method::HarnessUsage,
        json!({
            "harness": "agy",
            "groups": [{
                "name": "Gemini Models",
                "description": "Models within this group",
                "buckets": [{
                    "id": "gemini-weekly",
                    "name": "Weekly Limit Remaining",
                    "window": "weekly",
                    "remaining_fraction": 0.3441203534603119,
                    "reset_time": "2026-12-25T05:18:40Z",
                    "description": "You have used some of your weekly limit."
                }]
            }],
            "probed_at": "2026-12-22T12:00:00Z"
        }),
    );
    let CallResult::HarnessUsage(usage) = usage else {
        panic!("expected harness usage result");
    };
    assert_eq!(usage.harness, HarnessName::Agy);
    assert_eq!(usage.groups.len(), 1);
    let bucket = &usage.groups[0].buckets[0];
    assert_eq!(usage.groups[0].name.as_str(), "Gemini Models");
    assert_eq!(bucket.id.as_str(), "gemini-weekly");
    assert_eq!(bucket.window.as_str(), "weekly");
    assert!((bucket.remaining_fraction - 0.3441203534603119).abs() < 1e-12);
    assert!(bucket.reset_time.is_some());
}

#[test]
fn claude_and_codex_harness_names_decode_across_wire_types() {
    let capability = harness_capability(json!({
        "version": 1,
        "harnesses": ["agy", "claude", "codex"],
        "models": true,
        "usage": false,
    }))
    .expect("capability present");
    assert_eq!(capability.harnesses, ["agy", "claude", "codex"]);

    for (name, expected, thinking, session_id) in [
        (
            "claude",
            derby::HarnessCreateParamsHarness::Claude,
            "high",
            "av-01ARZ3NDEKTSV4RRFFQ69G5FC1",
        ),
        (
            "codex",
            derby::HarnessCreateParamsHarness::Codex,
            "xhigh",
            "av-01ARZ3NDEKTSV4RRFFQ69G5FC2",
        ),
    ] {
        let frame = json!({
            "jsonrpc": "2.0",
            "id": "create",
            "method": "derby/harness.create",
            "params": {
                "harness": name,
                "working_dir": "-",
                "model": name,
                "thinking": thinking
            }
        });
        let Incoming::ClientRequest(ClientRequest::Derby { request, .. }) =
            Incoming::decode(&frame.to_string()).expect("client request decodes")
        else {
            panic!("expected derby client request");
        };
        let derby::DerbyRequest::HarnessCreateRequest(request) = *request else {
            panic!("expected harness.create request");
        };
        assert_eq!(request.params.harness, expected);
        assert_eq!(
            request.params.thinking.as_deref().map(|value| &**value),
            Some(thinking)
        );

        let result = decode_result(
            Method::HarnessCreate,
            json!({
                "session_id": session_id,
                "mode": "logged",
                "models": {"chat": name},
                "opening": 1
            }),
        );
        let CallResult::HarnessCreate(result) = result else {
            panic!("expected harness.create result");
        };
        assert_eq!(result.session_id.as_str(), session_id);
        assert_eq!(result.mode.as_str(), "logged");
        assert_eq!(
            result.models.chat.as_deref().map(String::as_str),
            Some(name)
        );

        let models = decode_result(
            Method::HarnessModels,
            json!({
                "harness": name,
                "models": [{"id": name, "label": name}],
                "probed_at": "2026-12-22T12:00:00Z"
            }),
        );
        let CallResult::HarnessModels(models) = models else {
            panic!("expected harness.models result");
        };
        assert_eq!(
            models.harness,
            match expected {
                derby::HarnessCreateParamsHarness::Claude => HarnessName::Claude,
                derby::HarnessCreateParamsHarness::Codex => HarnessName::Codex,
                derby::HarnessCreateParamsHarness::Agy => HarnessName::Agy,
            }
        );
        assert_eq!(models.models[0].id.as_str(), name);
    }

    let bindings = decode_result(
        Method::ConversationsBindings,
        json!({
            "bindings": [
                {"session_id": "av-01ARZ3NDEKTSV4RRFFQ69G5FC1", "harness": "claude"},
                {"session_id": "av-01ARZ3NDEKTSV4RRFFQ69G5FC2", "harness": "codex"}
            ]
        }),
    );
    let CallResult::ConversationsBindings(bindings) = bindings else {
        panic!("expected conversations.bindings result");
    };
    assert_eq!(bindings.bindings[0].harness, Some(HarnessName::Claude));
    assert_eq!(bindings.bindings[1].harness, Some(HarnessName::Codex));
}

#[test]
fn agy_translated_fixture_decodes() {
    let document: serde_json::Value =
        serde_json::from_str(FIXTURE).expect("translated fixture is valid JSON");
    let fixtures = document["fixtures"]
        .as_array()
        .expect("translated fixture has fixtures");
    assert_eq!(fixtures.len(), 2);
    let mut event_count = 0usize;
    let mut history_count = 0usize;
    for fixture in fixtures {
        let name = fixture["name"].as_str().expect("fixture has a name");
        let events = fixture["events"]
            .as_array()
            .unwrap_or_else(|| panic!("{name}: events is an array"));
        let history = fixture["history"]
            .as_array()
            .unwrap_or_else(|| panic!("{name}: history is an array"));
        assert!(!events.is_empty(), "{name}: events is not empty");
        assert!(!history.is_empty(), "{name}: history is not empty");
        for (index, event) in events.iter().enumerate() {
            let _: poo::Event = serde_json::from_value(event.clone())
                .unwrap_or_else(|error| panic!("{name} event {index}: {error}"));
            event_count += 1;
        }
        for (index, item) in history.iter().enumerate() {
            let decoded: poo::HistoryItem = serde_json::from_value(item.clone())
                .unwrap_or_else(|error| panic!("{name} history {index}: {error}"));
            assert!(decoded.seq > 0, "{name} history {index}: seq is positive");
            assert!(
                !decoded.type_.is_empty(),
                "{name} history {index}: type is present"
            );
            history_count += 1;
        }
    }
    assert!(event_count > 0);
    assert!(history_count > 0);
}
