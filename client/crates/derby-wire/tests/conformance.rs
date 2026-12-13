use derby_wire::{Event, Incoming, Method, Notification, PendingCalls, ReplyError, Request, poo};
use serde_json::Value;
use std::collections::HashMap;

const FIXTURE: &str = include_str!("../../../../contracts/poo/conformance.ndjson");

#[test]
fn decodes_conformance_lines() {
    // Track rejections independently: the generated root is a schema-shaped
    // cross-check, not the decoder used by the client.
    let incoming_rejections: &[(usize, &str)] = &[];
    let root_rejections = &[
        // The capture deliberately sends null params to session/create to
        // test the server's invalid_params reply. Incoming reads only the
        // envelope of client-originated requests; the root checks their params.
        (1183, "session/create params must be an object when present"),
    ];
    let mut problems = Vec::new();
    let (mut incoming_count, mut root_count) = (0, 0);
    for (index, line) in FIXTURE.lines().enumerate() {
        let number = index + 1;
        let incoming = Incoming::decode(line);
        if let Ok(Incoming::Notification(Notification::Event(event))) = &incoming {
            assert!(
                !matches!(**event, Event::Unknown(_)),
                "unmapped fixture event at line {number}"
            );
        }
        let root = serde_json::from_str::<poo::PooWireProtocolV1>(line);
        incoming_count += usize::from(incoming.is_ok());
        root_count += usize::from(root.is_ok());
        for (decoder, rejected, error) in [
            (
                "Incoming",
                incoming_rejections,
                incoming.err().map(|error| error.to_string()),
            ),
            (
                "generated root",
                root_rejections,
                root.err().map(|error| error.to_string()),
            ),
        ] {
            let reason = rejected
                .iter()
                .find_map(|(n, reason)| (*n == number).then_some(reason));
            match (reason, error) {
                (None, Some(error)) => {
                    problems.push(format!("{decoder} rejected line {number}: {error}"))
                }
                (Some(reason), None) => {
                    problems.push(format!("{decoder} now accepts line {number}: {reason}"))
                }
                _ => {}
            }
        }
    }
    assert_eq!(
        incoming_count + incoming_rejections.len(),
        FIXTURE.lines().count(),
        "{}",
        problems.join("\n")
    );
    assert_eq!(
        root_count + root_rejections.len(),
        FIXTURE.lines().count(),
        "{}",
        problems.join("\n")
    );
    assert!(problems.is_empty(), "{}", problems.join("\n"));
    println!("Incoming: {incoming_count}; generated root: {root_count}");
}

#[test]
fn routes_recorded_replies_to_their_requests() {
    let mut pending = PendingCalls::default();
    let mut capture = HashMap::new();
    let mut paired = 0;
    for (index, line) in FIXTURE.lines().enumerate() {
        let number = index + 1;
        match Incoming::decode(line).unwrap_or_else(|error| panic!("line {number}: {error}")) {
            Incoming::ServerRequest(request) => {
                let method = match &request.request {
                    Request::PermissionAsk(_) => Method::PermissionAsk,
                    Request::Derby(_) => panic!("Derby request in native fixture on line {number}"),
                    Request::Other { method, .. } => Method::from_name(method).unwrap(),
                };
                if method == Method::Initialize {
                    assert!(
                        capture.is_empty(),
                        "unmatched requests before exchange at line {number}: {capture:?}"
                    );
                    pending = PendingCalls::default();
                }
                // These asks settle by timeout (98) or cancellation (1240) without a wire reply.
                if [98, 1240].contains(&number) {
                    assert_eq!(method, Method::PermissionAsk);
                    continue;
                }
                // The capture's IDs aren't issued by PendingCalls. Translate
                // them only at the test boundary to exercise the live allocator.
                let id = pending.register(method);
                assert!(
                    capture
                        .insert(request.id().clone(), (id, method, number))
                        .is_none(),
                    "overlapping capture ID {} on line {number}",
                    request.id()
                );
            }
            Incoming::Response(mut response) => {
                let frame: Value = serde_json::from_str(line).unwrap();
                // The parse-error response has no request ID and its malformed input is not recorded.
                if number == 1172 {
                    assert_eq!(response.id, Value::Null);
                    assert_eq!(frame["error"]["code"], -32700);
                    continue;
                }
                let (id, method, request_line) =
                    capture.remove(&response.id).unwrap_or_else(|| {
                        panic!("line {number}: no request for response ID {}", response.id)
                    });
                response.id = serde_json::to_value(id).unwrap();
                let reply = pending.resolve(response).unwrap_or_else(|error| {
                    panic!("line {number}: reply to {method:?} at line {request_line}: {error}")
                });
                assert_eq!((reply.id, reply.method), (id, method));
                match reply.outcome {
                    Ok(_) => assert!(
                        frame.get("result").is_some(),
                        "expected error on line {number}"
                    ),
                    Err(ReplyError::Server(error)) => {
                        assert_eq!(frame["error"]["code"], error.code, "line {number}")
                    }
                    Err(ReplyError::Decode(error)) => panic!(
                        "line {number}: decoding reply to {method:?} at line {request_line}: {error}"
                    ),
                }
                paired += 1;
            }
            Incoming::Notification(_) => {}
        }
    }
    assert!(capture.is_empty(), "requests without replies: {capture:?}");
    assert_eq!(paired, 332);
}
