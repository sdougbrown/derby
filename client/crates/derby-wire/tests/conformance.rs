use derby_wire::{Event, Incoming, Notification, poo};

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
