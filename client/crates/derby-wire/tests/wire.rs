use derby_wire::{
    CallResult, Event, Incoming, Method, Notification, PendingCalls, Request, Response, WireError,
    poo,
};
use serde_json::{Value, json};

fn response(line: &str) -> Response {
    let Incoming::Response(response) = Incoming::decode(line).unwrap() else {
        panic!("expected a response");
    };
    response
}

fn event(params: Value) -> Box<Event> {
    let line = json!({"jsonrpc": "2.0", "method": "event", "params": params, "future_envelope": 1});
    let Incoming::Notification(Notification::Event(event)) =
        Incoming::decode(&line.to_string()).unwrap()
    else {
        panic!("expected an event");
    };
    event
}

#[test]
fn known_event_tolerates_extra_fields() {
    let decoded = event(json!({
        "type": "run.started", "run_id": "run-1", "seq": 42, "session_id": "session-1",
        "prompt_hash": "hash", "trigger": "prompt",
        "future_param": {"detail": "not in v1"}
    }));
    let Event::RunStarted(started) = *decoded else {
        panic!("expected run.started");
    };
    assert_eq!(started.seq, 42);
    assert_eq!(started.run_id, "run-1");
}

#[test]
fn unknown_event_preserves_params() {
    let params = json!({"type": "future.event", "seq": 123, "nested": {"x": null}});
    let Event::Unknown(actual) = *event(params.clone()) else {
        panic!("expected unknown event");
    };
    assert_eq!(actual, params);
}

#[test]
fn resolves_out_of_order_responses_by_id_and_method() {
    let mut pending = PendingCalls::default();
    pending.register(json!(7), Method::RunCancel).unwrap();
    pending.register(json!("7"), Method::RunPrompt).unwrap();

    let reply = pending
        .resolve(response(
            r#"{"jsonrpc":"2.0","id":"7","result":{"run_id":"run-1","future_param":true}}"#,
        ))
        .unwrap();
    assert_eq!(reply.id, json!("7"));
    assert_eq!(reply.method, Method::RunPrompt);
    let Ok(CallResult::RunPrompt(prompt)) = reply.outcome else {
        panic!("expected a run/prompt result");
    };
    assert_eq!(prompt.run_id, "run-1");

    let reply = pending
        .resolve(response(r#"{"jsonrpc":"2.0","id":7,"result":{}}"#))
        .unwrap();
    assert_eq!(reply.id, json!(7));
    assert!(matches!(reply.outcome, Ok(CallResult::RunCancel(_))));
}

#[test]
fn rejects_unknown_response_id_and_keeps_real_call_pending() {
    let mut pending = PendingCalls::default();
    pending.register(json!("call"), Method::RunCancel).unwrap();
    assert!(matches!(
        pending.resolve(response(r#"{"jsonrpc":"2.0","id":"alien","result":{}}"#)),
        Err(WireError::UnknownResponseId(id)) if id == json!("alien")
    ));
    for expected in [true, false] {
        let reply = pending.resolve(response(r#"{"jsonrpc":"2.0","id":"call","result":{}}"#));
        if expected {
            assert!(matches!(
                reply.unwrap().outcome,
                Ok(CallResult::RunCancel(_))
            ));
        } else {
            assert!(matches!(reply, Err(WireError::UnknownResponseId(id)) if id == json!("call")));
        }
    }
}

#[test]
fn rejects_duplicate_registration_without_replacing_method() {
    let mut pending = PendingCalls::default();
    pending.register(json!("call"), Method::RunCancel).unwrap();
    assert!(matches!(pending.register(json!("call"), Method::RunPrompt),
        Err(WireError::DuplicateRequestId(id)) if id == json!("call")
    ));
    let reply = pending
        .resolve(response(r#"{"jsonrpc":"2.0","id":"call","result":{}}"#))
        .unwrap();
    assert!(matches!(reply.outcome, Ok(CallResult::RunCancel(_))));
}

#[test]
fn server_request_reply_echoes_envelope_id_not_ask_id() {
    let line = r#"{"jsonrpc":"2.0","id":"srv-29","method":"permission/ask","params":{
        "ask_id":"ask-4","class":"side_effecting","reason":"review","run_id":"run-1",
        "session_id":"session-1","summary":"review this","tool":"write"}}"#;
    let Incoming::ServerRequest(request) = Incoming::decode(line).unwrap() else {
        panic!("expected a server request");
    };
    let Request::PermissionAsk(ref ask) = request.request else {
        panic!("expected a permission ask");
    };
    assert_eq!(ask.ask_id, "ask-4");
    assert_eq!(request.id(), "srv-29");
    let result = serde_json::to_value(poo::AskResult {
        decision: "allow".into(),
        message: None,
    })
    .unwrap();
    assert_eq!(
        request.reply(Ok(result)).unwrap(),
        json!({"jsonrpc": "2.0", "id": "srv-29", "result": {"decision": "allow"}})
    );
    let error = poo::Error {
        code: -32603,
        message: "failed".into(),
        data: None,
    };
    assert_eq!(
        request.reply(Err(error)).unwrap(),
        json!({"jsonrpc": "2.0", "id": "srv-29", "error": {"code": -32603, "message": "failed"}})
    );
}

#[test]
fn rejects_unsupported_initialize_version_before_decoding_old_shape() {
    let mut pending = PendingCalls::default();
    pending.register(json!(1), Method::Initialize).unwrap();
    let reply = pending.resolve(response(
        r#"{"jsonrpc":"2.0","id":1,"result":{"protocol_version":2}}"#,
    ));
    assert!(matches!(
        reply,
        Err(WireError::UnsupportedProtocolVersion { received: 2 })
    ));
}

#[test]
fn distinguishes_null_result_from_missing_and_rejects_ambiguous_envelopes() {
    let mut pending = PendingCalls::default();
    pending.register(json!(1), Method::ViewIntent).unwrap();
    let reply = pending
        .resolve(response(r#"{"jsonrpc":"2.0","id":1,"result":null}"#))
        .unwrap();
    assert!(matches!(
        reply.outcome,
        Ok(CallResult::ViewIntent(Value::Null))
    ));

    for line in [
        r#"{"jsonrpc":"2.0","id":1}"#,
        r#"{"jsonrpc":"2.0","id":1,"result":null,"error":null}"#,
        r#"{"jsonrpc":"2.0","id":1,"id":2,"result":null}"#,
        r#"{"jsonrpc":"2.0","id":1,"method":null,"result":null}"#,
        r#"{"jsonrpc":"2.0","id":1,"method":"permission/ask","result":null}"#,
        r#"{"jsonrpc":"1.0","id":1,"result":null}"#,
    ] {
        assert!(Incoming::decode(line).is_err(), "accepted {line}");
    }
}
