use super::*;

fn attachment(hash: &str) -> Value {
    json!({"hash":hash,"media_type":"image/png","modality":"image","size":123})
}

fn counted_input(c: &mut Client, seq: i64, event: &str, count: i64) {
    assert!(
        c.event(
            seq,
            event,
            json!({"mode":"steer","input_id":"i","attachment_count":count})
        )
        .is_empty()
    );
}

fn metadata(c: &Client, seq: i64) -> &derby_state::AttachmentMetadata {
    c.session().attachment_metadata(seq, "i").unwrap()
}

fn fetch_metadata(c: &mut Client, seq: i64, offset: i64) -> RequestId {
    let request = c.store.fetch_attachment_metadata("s", seq, "i").unwrap();
    c.expect(
        vec![request],
        Method::SessionEventAttachments,
        json!({"session_id":"s","seq":seq,"input_id":"i","offset":offset}),
    )
}

#[test]
fn inline_attachments_stay_on_the_event_without_a_fetch() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    assert!(
        c.event(
            1,
            "input.queued",
            json!({"mode":"steer","input_id":"i","attachments":[attachment("first")]})
        )
        .is_empty()
    );
    assert!(matches!(&c.session().rows()[0][0], Entry::Event(event)
        if matches!(event.as_ref(), Event::InputQueued(input) if input.attachments.as_ref().unwrap()[0].hash == "first")));
    assert!(c.store.fetch_attachment_metadata("s", 1, "i").is_none());
}

#[test]
fn count_only_input_records_pending_metadata_on_the_row() {
    use derby_state::MetadataStatus;
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    counted_input(&mut c, 1, "input.queued", 4);
    counted_input(&mut c, 2, "input.delivered", 4);
    for seq in [1, 2] {
        assert!(
            matches!(&c.session().rows()[(seq - 1) as usize][1], Entry::AttachmentMetadata(meta)
            if meta.count == 4 && meta.status == MetadataStatus::Pending && meta.items.is_empty())
        );
    }
    assert!(c.store.fetch_attachment_metadata("s", 2, "other").is_none());
}

#[test]
fn attachment_metadata_pages_fill_only_the_target_event_in_order() {
    use derby_state::MetadataStatus;
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    counted_input(&mut c, 1, "input.queued", 3);
    counted_input(&mut c, 2, "input.delivered", 3);
    let first = fetch_metadata(&mut c, 2, 0);
    assert!(c.store.fetch_attachment_metadata("s", 2, "i").is_none());
    let commands = c.result(
        first,
        json!({"attachments":[attachment("a"), attachment("b")],"next_offset":2}),
    );
    let last = c.expect(
        commands,
        Method::SessionEventAttachments,
        json!({"session_id":"s","seq":2,"input_id":"i","offset":2}),
    );
    assert!(
        matches!(metadata(&c, 2), derby_state::AttachmentMetadata { status: MetadataStatus::Pending, items, .. } if items.len() == 2)
    );
    assert!(
        c.result(last, json!({"attachments":[attachment("c")]}))
            .is_empty()
    );
    assert_eq!(metadata(&c, 2).status, MetadataStatus::Complete);
    assert_eq!(
        metadata(&c, 2)
            .items
            .iter()
            .map(|meta| meta.hash.as_str())
            .collect::<Vec<_>>(),
        ["a", "b", "c"]
    );
    assert!(metadata(&c, 1).items.is_empty());
    assert!(c.store.fetch_attachment_metadata("s", 2, "i").is_none());
}

#[test]
fn unretained_attachment_metadata_expires_on_the_row() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    counted_input(&mut c, 1, "input.queued", 2);
    let id = fetch_metadata(&mut c, 1, 0);
    assert!(c.error(id, "event_not_found").is_empty());
    assert_eq!(
        metadata(&c, 1).status,
        derby_state::MetadataStatus::MetadataExpired
    );
    assert_eq!(metadata(&c, 1).count, 2);
    assert!(c.store.fetch_attachment_metadata("s", 1, "i").is_none());
}

#[test]
fn disconnect_does_not_replay_attachment_metadata_requests() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    counted_input(&mut c, 1, "input.queued", 2);
    let first = fetch_metadata(&mut c, 1, 0);
    let commands = c.result(
        first,
        json!({"attachments":[attachment("a")],"next_offset":1}),
    );
    let last = c.expect(
        commands,
        Method::SessionEventAttachments,
        json!({"session_id":"s","seq":1,"input_id":"i","offset":1}),
    );
    let retired = c.connection;
    let late = c
        .resolve(json!({"jsonrpc":"2.0","id":last,"result":{"attachments":[attachment("stale")]}}));
    c.reconnect();
    let commands = c.initialize(true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":1}),
    );
    counted_input(&mut c, 2, "input.delivered", 2);
    let commands = c.result(attach, attached(2, 1));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 1)).is_empty());
    assert!(c.store.reply(retired, late).is_empty());
    assert_eq!(metadata(&c, 1).items.len(), 1);
    assert!(metadata(&c, 2).items.is_empty());
    let resumed = fetch_metadata(&mut c, 1, 1);
    assert!(
        c.result(resumed, json!({"attachments":[attachment("b")]}))
            .is_empty()
    );
    assert_eq!(metadata(&c, 1).items[1].hash, "b");
}
