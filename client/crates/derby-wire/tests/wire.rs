use derby_wire::{
    CallResult, Event, Incoming, Method, Notification, PendingCalls, ReplyError, RequestId,
    Response, UnknownResponseId, WireError, poo,
};
use serde_json::{Value, json};

fn response(line: &str) -> Response {
    let Incoming::Response(response) = Incoming::decode(line).unwrap() else {
        panic!("expected a response");
    };
    response
}

fn result(id: RequestId, value: Value) -> Response {
    response(&json!({"jsonrpc": "2.0", "id": id, "result": value}).to_string())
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
    let cancel = pending.register(Method::RunCancel);
    let prompt = pending.register(Method::RunPrompt);

    let reply = pending
        .resolve(result(
            prompt,
            json!({"run_id":"run-1","future_param":true}),
        ))
        .unwrap();
    assert_eq!(reply.id, prompt);
    assert_eq!(reply.method, Method::RunPrompt);
    let Ok(CallResult::RunPrompt(prompt)) = reply.outcome else {
        panic!("expected a run/prompt result");
    };
    assert_eq!(prompt.run_id, "run-1");

    let reply = pending.resolve(result(cancel, json!({}))).unwrap();
    assert_eq!(reply.id, cancel);
    assert!(matches!(reply.outcome, Ok(CallResult::RunCancel(_))));
}

#[test]
fn routes_submission_lookup_request_and_reply() {
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::SessionSubmission);
    let params = json!({"session_id":"session-1","submission_id":"submission-1"});
    let frame = json!({"jsonrpc":"2.0","method":"session/submission","id":id,"params":params});
    assert!(matches!(
        Incoming::decode(&frame.to_string()).unwrap(),
        Incoming::ClientRequest(derby_wire::ClientRequest::Poo {
            method: Method::SessionSubmission, params: Some(body), ..
        }) if body == params
    ));
    let reply = pending
        .resolve(result(id, json!({"status":"accepted","run_id":"run-1"})))
        .unwrap();
    assert!(
        matches!(reply.outcome, Ok(CallResult::SessionSubmission(body))
        if body.run_id.as_deref() == Some("run-1"))
    );
}

#[test]
fn rejects_unknown_response_id_and_keeps_real_call_pending() {
    let mut pending = PendingCalls::default();
    let call = pending.register(Method::RunCancel);
    let wrong_type = serde_json::to_value(call).unwrap().to_string();
    assert!(matches!(
        pending.resolve(response(&json!({"jsonrpc": "2.0", "id": wrong_type, "result": {}}).to_string())),
        Err(UnknownResponseId(id)) if id == json!(wrong_type)
    ));
    let reply = pending.resolve(result(call, json!({}))).unwrap();
    assert!(matches!(reply.outcome, Ok(CallResult::RunCancel(_))));
}

#[test]
fn completed_id_cannot_consume_a_later_call() {
    let mut pending = PendingCalls::default();
    let first = pending.register(Method::RunCancel);
    pending.resolve(result(first, json!({}))).unwrap();
    let later = pending.register(Method::JobCancel);
    assert!(
        matches!(pending.resolve(result(first, json!({}))), Err(UnknownResponseId(id))
        if id == serde_json::to_value(first).unwrap())
    );
    let next = pending.resolve(result(later, json!({}))).unwrap();
    assert!(matches!(next.outcome, Ok(CallResult::JobCancel(_))));
}

#[test]
fn malformed_result_is_a_routable_terminal_reply() {
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::RunPrompt);
    let reply = pending
        .resolve(result(id, json!({})))
        .expect("matched reply must carry its routing data");
    assert_eq!(reply.id, id);
    assert_eq!(reply.method, Method::RunPrompt);
    assert!(matches!(
        reply.outcome,
        Err(ReplyError::Decode(WireError::Json(_)))
    ));
    assert!(matches!(
        pending.resolve(result(id, json!({}))),
        Err(UnknownResponseId(_))
    ));
}

#[test]
fn malformed_error_is_a_routable_terminal_reply() {
    let mut pending = PendingCalls::default();
    for (error, malformed) in [
        (json!({"message":"failure without a code"}), true),
        (json!([-32603, "not an object"]), true),
        (json!({"code": -32603, "message":"failed"}), false),
    ] {
        let id = pending.register(Method::RunPrompt);
        let line = json!({"jsonrpc":"2.0", "id": id, "error": error}).to_string();
        let reply = pending.resolve(response(&line)).unwrap();
        assert_eq!((reply.id, reply.method), (id, Method::RunPrompt));
        if malformed {
            assert!(matches!(reply.outcome, Err(ReplyError::Decode(_))));
        } else {
            assert!(
                matches!(reply.outcome, Err(ReplyError::Server(error)) if error.code == -32603)
            );
        }
        assert!(matches!(
            pending.resolve(response(&line)),
            Err(UnknownResponseId(_))
        ));
    }
}

#[test]
fn rejects_positional_arrays_as_object_results() {
    let mut pending = PendingCalls::default();
    let prompt = pending.register(Method::RunPrompt);
    let intent = pending.register(Method::ViewIntent);
    let array = json!(["run-1"]);
    let reply = pending.resolve(result(prompt, array.clone())).unwrap();
    assert!(matches!(
        reply.outcome,
        Err(ReplyError::Decode(WireError::InvalidMessage(_)))
    ));
    let reply = pending.resolve(result(intent, array.clone())).unwrap();
    assert!(matches!(reply.outcome, Ok(CallResult::ViewIntent(value)) if value == array));
}

#[test]
fn server_request_reply_echoes_envelope_id_not_ask_id() {
    let line = r#"{"jsonrpc":"2.0","id":"srv-29","method":"permission/ask","params":{
        "ask_id":"ask-4","class":"side_effecting","reason":"review","run_id":"run-1",
        "session_id":"session-1","summary":"review this","tool":"write"}}"#;
    let Incoming::ServerRequest(request) = Incoming::decode(line).unwrap() else {
        panic!("expected a server request");
    };
    assert_eq!(request.params.ask_id, "ask-4");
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
    let id = pending.register(Method::Initialize);
    let reply = pending
        .resolve(result(id, json!({"protocol_version":2})))
        .unwrap();
    assert_eq!((reply.id, reply.method), (id, Method::Initialize));
    assert!(matches!(
        reply.outcome,
        Err(ReplyError::Decode(WireError::UnsupportedProtocolVersion {
            received: 2
        }))
    ));
}

#[test]
fn distinguishes_null_result_from_missing_and_rejects_ambiguous_envelopes() {
    let mut pending = PendingCalls::default();
    let id = pending.register(Method::ViewIntent);
    let reply = pending.resolve(result(id, Value::Null)).unwrap();
    assert!(matches!(
        reply.outcome,
        Ok(CallResult::ViewIntent(Value::Null))
    ));

    for fields in [
        json!({}),
        json!({"result":null,"error":null}),
        json!({"params":null,"result":null}),
    ] {
        let id = pending.register(Method::ViewIntent);
        let mut frame = json!({"jsonrpc":"2.0", "id": id});
        frame
            .as_object_mut()
            .unwrap()
            .extend(fields.as_object().unwrap().clone());
        let reply = pending.resolve(response(&frame.to_string())).unwrap();
        assert_eq!((reply.id, reply.method), (id, Method::ViewIntent));
        assert!(matches!(reply.outcome, Err(ReplyError::Decode(_))));
    }

    for line in [
        r#"{"jsonrpc":"2.0","id":1,"id":2,"result":null}"#,
        r#"{"jsonrpc":"2.0","id":1,"method":null,"result":null}"#,
        r#"{"jsonrpc":"2.0","id":1,"method":"permission/ask","result":null}"#,
        r#"{"jsonrpc":"1.0","id":1,"result":null}"#,
    ] {
        assert!(Incoming::decode(line).is_err(), "accepted {line}");
    }
}
