use derby_wire::{Incoming, Method, Notification, PendingCalls, ReplyError, Request};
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
            Incoming::ServerRequest(request) => {
                assert!(
                    matches!(request.request, Request::Derby(_)),
                    "valid:{number}"
                );
                let method = Method::from_name(frame["method"].as_str().unwrap()).unwrap();
                assert!(
                    pending
                        .insert(request.id().to_string(), (calls.register(method), method))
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
            Incoming::Notification(Notification::ApprovalsChanged(_)) => {}
            notification => panic!("valid:{number}: unrouted {notification:?}"),
        }
    }
    assert!(pending.is_empty());
}

#[test]
fn rejects_every_invalid_derby_fixture_line() {
    let mut calls = PendingCalls::default();
    let mut pending = HashMap::new();
    for (index, line) in INVALID.lines().enumerate() {
        let number = index + 1;
        let mut frame: Value = serde_json::from_str(line).unwrap();
        if let Some(name) = frame["method"].as_str() {
            if let Some(method) = Method::from_name(name) {
                assert!(
                    pending
                        .insert(frame["id"].to_string(), calls.register(method))
                        .is_none()
                );
            }
            assert!(
                Incoming::decode(line).is_err(),
                "invalid:{number}: accepted {line}"
            );
        } else {
            let id = pending.remove(&frame["id"].to_string()).unwrap();
            // Non-numeric capture IDs need translation to client-issued IDs.
            // Keep invalid numeric IDs as-is to exercise the correlation check.
            if frame["id"].is_string() {
                frame["id"] = json!(id);
            }
            match Incoming::decode(&frame.to_string()) {
                Err(_) => {}
                Ok(Incoming::Response(response)) => {
                    if frame["id"] == json!(id) {
                        let reply = calls.resolve(response).unwrap();
                        assert!(
                            matches!(reply.outcome, Err(ReplyError::Decode(_))),
                            "invalid:{number}: accepted {reply:?}"
                        );
                    } else {
                        assert!(
                            calls.resolve(response).is_err(),
                            "invalid:{number}: matched invalid ID"
                        );
                    }
                }
                other => panic!("invalid:{number}: {other:?}"),
            }
        }
    }
    assert!(pending.is_empty());
}

#[test]
fn required_derby_capability_fails_closed() {
    let native_reply = include_str!("../../../../contracts/poo/conformance.ndjson")
        .lines()
        .nth(1)
        .unwrap();
    let resolve = |mut calls: PendingCalls, capability: Option<Value>| {
        let mut frame: Value = serde_json::from_str(native_reply).unwrap();
        if let Some(capability) = capability {
            frame["result"]["capabilities"]["derby"] = capability;
        }
        frame["id"] = json!(calls.register(Method::Initialize));
        let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
            unreachable!()
        };
        calls.resolve(response).unwrap().outcome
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
            Err(ReplyError::Decode(_))
        ));
    }
    assert!(resolve(PendingCalls::default(), Some(json!({"version": 2}))).is_ok());
}
