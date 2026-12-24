use derby_wire::{
    CallResult, ClientRequest, Incoming, Method, Notification, PendingCalls, ReplyError,
};
use serde_json::{Value, json};
use std::collections::HashMap;

const VALID: &str = include_str!("../../../../contracts/derby/fixtures/valid.ndjson");
const INVALID: &str = include_str!("../../../../contracts/derby/fixtures/invalid.ndjson");

#[test]
fn routes_every_valid_derby_fixture_line() {
    let mut calls = PendingCalls::default();
    let mut pending = HashMap::new();
    for (index, line) in VALID.lines().enumerate() {
        let number = index + 1;
        let mut frame: Value = serde_json::from_str(line).unwrap();
        match Incoming::decode(line).unwrap_or_else(|error| panic!("valid:{number}: {error}")) {
            Incoming::ClientRequest(ClientRequest::Derby { id, .. }) => {
                let method = Method::from_name(frame["method"].as_str().unwrap()).unwrap();
                assert!(
                    pending
                        .insert(id.to_string(), (calls.register(method), method))
                        .is_none()
                );
            }
            Incoming::Response(_) => {
                let (id, method) = pending.remove(&frame["id"].to_string()).unwrap();
                frame["id"] = json!(id);
                let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap()
                else {
                    unreachable!()
                };
                let reply = calls.resolve(response).unwrap();
                assert_eq!(reply.method, method);
                if let Some(error) = frame.get("error") {
                    let Err(ReplyError::Server(decoded)) = reply.outcome else {
                        panic!(
                            "valid:{number}: expected typed server error, got {:?}",
                            reply.outcome
                        );
                    };
                    assert_eq!(json!(decoded), *error, "valid:{number}");
                } else {
                    assert!(reply.outcome.is_ok(), "valid:{number}: {:?}", reply.outcome);
                }
            }
            // derby/avenor.changed is a hint with no result schema, so it decodes as an
            // unknown notification whose params the client reads by name.
            Incoming::Notification(Notification::Unknown { method, params }) => {
                assert_eq!(method, "derby/avenor.changed", "valid:{number}");
                assert!(
                    params.unwrap_or_default()["session_id"].is_string(),
                    "valid:{number}"
                );
            }
            Incoming::Notification(Notification::RoomEvent(event)) => {
                assert!(
                    event.room_id.to_string().starts_with("rm-"),
                    "valid:{number}"
                );
            }
            Incoming::Notification(Notification::RoomStream(stream)) => {
                assert!(
                    stream.room_id.to_string().starts_with("rm-"),
                    "valid:{number}"
                );
            }
            Incoming::Notification(Notification::RoomState(state)) => {
                assert!(
                    state.room_id.to_string().starts_with("rm-"),
                    "valid:{number}"
                );
            }
            other => panic!("valid:{number}: unrouted {other:?}"),
        }
    }
    assert!(pending.is_empty());
}

#[test]
fn rejects_only_the_labelled_derby_frame() {
    let mut calls = PendingCalls::default();
    let mut lines = INVALID.lines();
    while let Some(line) = lines.next() {
        let frame: Value = serde_json::from_str(line).unwrap();
        let Some(id) = frame["id"].as_str() else {
            // An unknown notification's params stay raw in the client; typed room
            // notifications validate their closed notification schema.
            let method = frame["method"].as_str().unwrap();
            let decoded = Incoming::decode(line);
            if method == "derby/avenor.changed" {
                assert!(decoded.is_ok(), "{line}");
            } else {
                assert!(decoded.is_err(), "{line}: accepted invalid notification");
            }
            continue;
        };
        let expected = id.rsplit('/').next().unwrap();
        let method = Method::from_name(frame["method"].as_str().unwrap()).unwrap();
        let request = Incoming::decode(line);
        if expected == "invalid_reply" {
            assert!(
                matches!(
                    request,
                    Ok(Incoming::ClientRequest(ClientRequest::Derby { .. }))
                ),
                "{id}: {request:?}"
            );
        } else {
            assert!(request.is_err(), "{id}: accepted request");
        }
        let response = lines.next().expect("paired response");
        let mut frame: Value = serde_json::from_str(response).unwrap();
        assert_eq!(frame["id"], id);
        frame["id"] = json!(calls.register(method));
        let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
            panic!("{id}: expected response envelope");
        };
        let reply = calls.resolve(response).unwrap();
        if expected == "invalid_reply" {
            assert!(
                matches!(reply.outcome, Err(ReplyError::Decode(_))),
                "{id}: accepted {reply:?}"
            );
        } else {
            let Err(ReplyError::Server(error)) = reply.outcome else {
                panic!("{id}: expected server refusal, got {reply:?}");
            };
            assert_eq!(error.code, -32602, "{id}");
            assert_eq!(error.data.unwrap().code, expected, "{id}");
        }
    }
}

#[test]
fn required_derby_capability_fails_closed() {
    let native_reply = include_str!("../../../../contracts/poo/conformance.ndjson")
        .lines()
        .nth(1)
        .unwrap();
    let resolve = |mut calls: PendingCalls,
                   capability: Option<Value>|
     -> Result<CallResult, Box<ReplyError>> {
        let mut frame: Value = serde_json::from_str(native_reply).unwrap();
        if let Some(capability) = capability {
            frame["result"]["capabilities"]["derby"] = capability;
        }
        frame["id"] = json!(calls.register(Method::Initialize));
        let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
            unreachable!()
        };
        calls.resolve(response).unwrap().outcome.map_err(Box::new)
    };
    assert!(resolve(PendingCalls::requiring_derby(), Some(json!({"version": 1}))).is_ok());
    for unsupported in [
        None,
        Some(Value::Null),
        Some(json!({"version": 2})),
        Some(json!({"version": 1, "extra": true})),
    ] {
        assert!(matches!(
            resolve(PendingCalls::requiring_derby(), unsupported),
            Err(error) if matches!(*error, ReplyError::Decode(_))
        ));
    }
    assert!(resolve(PendingCalls::default(), Some(json!({"version": 2}))).is_ok());
}
