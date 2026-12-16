use super::*;
use std::time::Duration;

fn attached_run() -> Client {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    c.store.select_session(Some("s"));
    c.event(
        1,
        "run.started",
        json!({"trigger":"prompt","prompt_hash":"hash"}),
    );
    c
}

fn tail(c: &mut Client) -> RequestId {
    let request = c.store.refresh_history(Duration::ZERO).unwrap();
    c.dispatch(&request)
}

fn texts(c: &Client) -> Vec<&str> {
    c.session()
        .rows()
        .iter()
        .flatten()
        .filter_map(|entry| match entry {
            Entry::History(h) => h.text.as_deref(),
            Entry::Event(e) => match e.as_ref() {
                Event::MessageDelta(d) => Some(d.text.as_str()),
                Event::ToolCall(t) => Some(t.tool.as_str()),
                _ => None,
            },
            _ => None,
        })
        .collect()
}

fn page(text: &str) -> Value {
    json!({"items":[{"seq":90,"type":"message","role":"user","run_id":"r","text":text}],"has_more":false})
}

#[test]
fn tail_merges_only_missing_users_at_their_event_positions() {
    let mut c = attached_run();
    let first = tail(&mut c);
    c.event(
        2,
        "message.delta",
        json!({"message_id":"m","kind":"text","attempt":1,"text":"live"}),
    );
    c.event(
        3,
        "tool.call",
        json!({"handle":"h","tool":"tool","arguments":"{}"}),
    );
    c.event(4, "input.delivered", json!({"input_id":"i","mode":"steer"}));
    assert!(c.store.refresh_history(Duration::MAX).is_none());
    c.result(first, page("first"));
    let second = tail(&mut c);
    c.event(
        5,
        "message.delta",
        json!({"message_id":"n","kind":"text","attempt":1,"text":"newer"}),
    );
    c.result(
        second,
        json!({"has_more":false,"items":[
        {"seq":90,"type":"message","role":"user","run_id":"r","text":"stale"},
        {"seq":92,"type":"message","role":"assistant","run_id":"r","text":"stale"},
        {"seq":93,"type":"tool_call","run_id":"r","handle":"h","tool":"stale"},
        {"seq":94,"type":"input","run_id":"r","text":"steer"}]}),
    );
    assert_eq!(texts(&c), ["first", "live", "tool", "steer", "newer"]);
    assert!(c.store.refresh_history(Duration::MAX).is_none());
}

#[test]
fn tail_pages_back_exclusively_and_backs_off_on_refusal_or_early_read() {
    let mut c = attached_run();
    let first = tail(&mut c);
    assert!(c.error(first, "unavailable").is_empty());
    c.event(
        2,
        "message.delta",
        json!({"message_id":"m","kind":"text","attempt":1,"text":"live"}),
    );
    assert_eq!(texts(&c), ["live"]);
    assert!(c.store.refresh_history(Duration::ZERO).is_none());
    let retry = c
        .store
        .refresh_history(c.store.history_deadline().unwrap())
        .unwrap();
    let id = c.dispatch(&retry);
    assert!(
        c.result(id, json!({"items":[],"has_more":false}))
            .is_empty()
    );
    let retry = c
        .store
        .refresh_history(c.store.history_deadline().unwrap())
        .unwrap();
    let id = c.dispatch(&retry);
    let commands = c.result(id,json!({"items":[{"seq":100,"type":"message","role":"assistant","text":"old"}],"has_more":true}));
    let (method, params) = commands[0].request_parts().unwrap();
    assert_eq!(method, Method::SessionHistory);
    assert_eq!(params["before_seq"], 100);
    assert_eq!(params["include_thinking"], true);
    let id = c.dispatch(&commands[0]);
    c.result(id, page("prompt"));
    assert_eq!(texts(&c), ["prompt", "live"]);
    assert!(c.store.history_deadline().is_none());
}

#[test]
fn tail_falls_back_without_thinking_on_older_servers() {
    let mut c = attached_run();
    let request = c.store.refresh_history(Duration::ZERO).unwrap();
    assert_eq!(
        request
            .request_parts()
            .map(|(method, params)| (method, params.clone())),
        Some((
            Method::SessionHistory,
            json!({"session_id":"s","limit":64,"include_thinking":true})
        ))
    );
    let id = c.dispatch(&request);
    let commands = c.error_data(
        id,
        json!({"code":"unknown_field","detail":"json: unknown field \"include_thinking\""}),
    );
    let retry = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","limit":64}),
    );
    assert!(c.result(retry, page("prompt")).is_empty());
    assert_eq!(texts(&c), ["prompt"]);
}

#[test]
fn tail_is_scoped_to_the_selected_attachment_and_host() {
    let mut c = attached_run();
    let mut other = attached_run();
    let first = tail(&mut c);
    let second = tail(&mut other);
    c.store.select_session(Some("other"));
    c.store.select_session(Some("s"));
    c.result(first, page("stale"));
    other.result(second, page("other host"));
    assert!(texts(&c).is_empty());
    assert_eq!(texts(&other), ["other host"]);
    let pending = tail(&mut c);
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    c.result(close, json!({}));
    c.create();
    c.result(pending, page("retired"));
    assert!(texts(&c).is_empty());
}

#[test]
fn reconnect_mid_run_retries_only_unresolved_prompts_and_ignores_old_replies() {
    let mut c = attached_run();
    let old = c.connection;
    let pending = tail(&mut c);
    let stale = c.resolve(json!({"jsonrpc":"2.0","id":pending,"result":page("obsolete")}));
    c.event(
        2,
        "message.delta",
        json!({"message_id":"m","kind":"text","attempt":1,"text":"answer"}),
    );
    c.event(
        3,
        "tool.call",
        json!({"handle":"h","tool":"live","arguments":"{}"}),
    );
    for pass in 0..2 {
        c.reconnect();
        let commands = c.initialize(true);
        let attach = c.expect(
            commands,
            Method::SessionAttach,
            json!({"session_id":"s","after_seq":3}),
        );
        c.result(attach, attached(2, 0));
        if pass == 0 {
            let pending = tail(&mut c);
            c.result(pending, page("actual"));
        }
        assert!(c.store.refresh_history(Duration::MAX).is_none());
        assert_eq!(texts(&c), ["actual", "answer", "live"]);
    }
    assert!(c.store.reply(old, stale).is_empty());
    assert_eq!(texts(&c), ["actual", "answer", "live"]);
}
