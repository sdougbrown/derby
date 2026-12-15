use super::submission::{assert_forget, persistence as persist, restart};
use super::*;
use derby_state::submission::{Effect, Status, Unavailable};

fn prompt(text: &str) -> Command {
    Command::Request {
        method: Method::RunPrompt,
        params: json!({"session_id":"s","text":text}),
    }
}

pub(super) fn open_live() -> Client {
    let mut c = Client::new();
    assert!(c.initialize_features(true, None, true).is_empty());
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, live_state(1)).is_empty());
    c
}

fn live_state(rev: i64) -> Value {
    json!({"opening":2,"state":{"rev":rev,"truncated":true,"admission":"open","session":{"id":"s"}}})
}

fn find_lookup<'a>(commands: &'a [Command], id: &str) -> &'a Command {
    commands
        .iter()
        .find(|command| {
            matches!(command.request_parts(), Some((Method::SessionSubmission, params)) if params["submission_id"] == id)
        })
        .unwrap_or_else(|| panic!("no lookup for {id} in {commands:?}"))
}

fn any(commands: &[Command], method: Method) -> bool {
    commands
        .iter()
        .any(|command| matches!(command.request_parts(), Some((m, _)) if m == method))
}

#[test]
fn restored_record_probes_storage_on_attach_miss() {
    let record = persist(
        open_live()
            .store
            .send_input(prompt("survives a daemon restart"))
            .unwrap(),
    );
    let id = record.submission_id().to_owned();
    let mut c = restart(record);
    let commands = c.initialize_features(true, None, true);
    let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
    let commands = c.error(attach, "session_not_found");
    assert!(
        any(&commands, Method::SessionLoad),
        "attach miss dropped {id} without probing storage: {commands:?}"
    );
    assert!(matches!(
        c.session().submission().unresolved(&id),
        Some(Status::Uncertain(_))
    ));
}

#[test]
fn non_restored_record_probes_storage_on_attach_miss() {
    let mut c = open_live();
    let record = persist(c.store.send_input(prompt("retry me")).unwrap());
    let id = record.submission_id().to_owned();
    let send = c.store.submission_persisted(&id).unwrap();
    c.dispatch(&send);

    c.reconnect();
    let commands = c.initialize_features(true, None, true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":0}),
    );
    let commands = c.error(attach, "session_not_found");
    let state = format!("{:?}", c.session().submission().unresolved(&id));
    assert!(
        any(&commands, Method::SessionLoad),
        "attach miss stranded {id} with no probe and no lookup ({state}): {commands:?}"
    );
    assert!(matches!(c.session().submission().unresolved(&id),
        Some(Status::Uncertain(u)) if u.resolution == derby_state::submission::Resolution::SessionMissing));
    assert!(c.store.retry_due(c.connection).is_empty());
    let retry = c
        .store
        .attach("s")
        .expect("retry the dropped storage probe");
    assert_eq!(retry.request_parts().unwrap().0, Method::SessionLoad);
}

#[test]
fn attached_only_session_with_record_probes_storage() {
    let mut c = Client::new();
    assert!(c.initialize_features(true, None, true).is_empty());
    let command = c.store.attach("s").unwrap();
    let attach = c.expect(
        vec![command],
        Method::SessionAttach,
        json!({"session_id":"s"}),
    );
    let commands = c.result(attach, attached(2, 0));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, live_state(1)).is_empty());

    let record = persist(c.store.send_input(prompt("sent, reply lost")).unwrap());
    let id = record.submission_id().to_owned();
    let send = c.store.submission_persisted(&id).unwrap();
    c.dispatch(&send);

    c.reconnect();
    let commands = c.initialize_features(true, None, true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":0}),
    );
    let commands = c.error(attach, "session_not_found");

    let state = format!("{:?}", c.session().submission().unresolved(&id));
    assert!(
        any(&commands, Method::SessionLoad),
        "attach miss left {id} with no storage probe (state {state}): {commands:?}"
    );
}

#[test]
fn lost_load_then_reconcile_miss_probes_storage_again() {
    let record = persist(open_live().store.send_input(prompt("lost load")).unwrap());
    let id = record.submission_id().to_owned();
    let mut c = restart(record);
    let commands = c.initialize_features(true, None, true);
    let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
    let commands = c.error(attach, "session_not_found");
    let load = c.expect(commands, Method::SessionLoad, json!({"session_id":"s"}));
    assert!(c.store.is_pending(c.connection, load));
    c.reconnect();
    let commands = c.initialize_features(true, None, true);
    let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
    let commands = c.error(attach, "session_not_found");
    assert!(
        any(&commands, Method::SessionLoad),
        "reconciled attach miss left {id} with no load and no lookup: {commands:?}"
    );
}

#[test]
fn attach_does_not_race_a_pending_load() {
    let mut c = open_live();
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    assert!(c.result(close, json!({})).is_empty());
    let load = c.store.load("s").unwrap();
    let _load = c.dispatch(&load);
    assert!(
        c.store.attach("s").is_none(),
        "an attach raced the load of the same session"
    );
}

#[test]
fn terminal_lookup_refusal_keeps_draft() {
    let mut c = open_live();
    let record = persist(c.store.send_input(prompt("")).unwrap());
    let id = record.submission_id().to_owned();
    let send = c.store.submission_persisted(&id).unwrap();
    let sent = c.dispatch(&send);
    let reply = c.resolve(json!({"jsonrpc":"2.0","id":sent,"error":{
        "code":-32602,"message":"the prompt text is required","data":{"code":"invalid_params"}
    }}));
    let commands = c.store.reply(c.connection, reply);
    let lookup = c.dispatch(find_lookup(&commands, &id));
    let forget = c.result(
        lookup,
        json!({"status":"refused","error_code":"invalid_params"}),
    );
    assert!(
        matches!(forget.as_slice(), [Command::SubmissionEffect(Effect::ForgetSubmission(found))] if found == &id),
        "a terminal refusal did not settle {id}: {forget:?}"
    );
    assert!(matches!(
        c.session().submission().status(),
        Some(Status::Refused(_))
    ));
    assert!(c.session().submission().draft().is_some());
}

#[test]
fn late_terminal_error_cannot_override_acceptance() {
    let mut c = open_live();
    let record = persist(c.store.send_input(prompt("one")).unwrap());
    let id = record.submission_id().to_owned();
    let send = c.store.submission_persisted(&id).unwrap();
    let sent = c.dispatch(&send);
    let commands = c.event(
        1,
        "run.started",
        json!({"prompt_hash":"h","trigger":"prompt","submission_id":id}),
    );
    assert!(matches!(
        commands.as_slice(),
        [Command::SubmissionEffect(Effect::ForgetSubmission(found))] if found == &id
    ));
    let reply = c.resolve(json!({"jsonrpc":"2.0","id":sent,"error":{
        "code":-32602,"message":"terminal","data":{"code":"invalid_params"}
    }}));
    let late = c.store.reply(c.connection, reply);
    assert!(late.is_empty(), "late terminal error did work: {late:?}");
    assert!(matches!(
        c.session().submission().status(),
        Some(Status::Accepted { .. })
    ));
}

#[test]
fn terminal_lookup_refusal_on_explicit_resend_keeps_draft() {
    let mut c = open_live();
    let record = persist(c.store.send_input(prompt("")).unwrap());
    let id = record.submission_id().to_owned();
    let send = c.store.submission_persisted(&id).unwrap();
    let sent = c.dispatch(&send);
    let first = c.resolve(json!({"jsonrpc":"2.0","id":sent,"error":{
        "code":-32602,"message":"terminal","data":{"code":"invalid_params"}
    }}));
    let commands = c.store.reply(c.connection, first);
    let lookup = c.dispatch(find_lookup(&commands, &id));
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    let resend = c.store.resend_input("s", &id).unwrap();
    let resent = c.dispatch(&resend);
    let second = c.resolve(json!({"jsonrpc":"2.0","id":resent,"error":{
        "code":-32602,"message":"terminal","data":{"code":"invalid_params"}
    }}));
    let commands = c.store.reply(c.connection, second);
    let lookup = c.dispatch(find_lookup(&commands, &id));
    let forget = c.result(
        lookup,
        json!({"status":"refused","error_code":"invalid_params"}),
    );
    assert!(
        matches!(forget.as_slice(), [Command::SubmissionEffect(Effect::ForgetSubmission(found))] if found == &id),
        "a terminal refusal on resend did not settle {id}: {forget:?}"
    );
    assert!(c.session().submission().draft().is_some());
}

#[test]
fn non_terminal_direct_refusals_all_reconcile() {
    for code in ["busy", "session_not_found", "not_running", "invalid_params"] {
        let mut c = open_live();
        let record = persist(c.store.send_input(prompt("retry me")).unwrap());
        let id = record.submission_id().to_owned();
        let send = c.store.submission_persisted(&id).unwrap();
        let sent = c.dispatch(&send);
        let reply = c.resolve(json!({"jsonrpc":"2.0","id":sent,"error":{
            "code":-32000,"message":code,"data":{"code":code}
        }}));
        let commands = c.store.reply(c.connection, reply);
        let lookup = c.dispatch(find_lookup(&commands, &id));
        assert_eq!(
            c.store.resend_input("s", &id).unwrap_err(),
            Unavailable::NotUnknown
        );
        assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
        assert_eq!(
            c.store.send_input(prompt("retry me")).unwrap_err(),
            Unavailable::Uncertain
        );
        assert_forget(&[c.store.discard_submission("s", &id).unwrap()], &id);
        assert_ne!(
            persist(c.store.send_input(prompt("retry me")).unwrap()).submission_id(),
            id
        );
    }
}

#[test]
fn dropped_intent_route_does_not_wedge_session() {
    use derby_state::actions::Actions;
    for reconnect in [false, true] {
        let mut c = open_live();
        let actions = Actions::new().unwrap();
        let record = persist(
            actions
                .route(
                    &mut c.store,
                    "s",
                    None,
                    "prompt.submit",
                    &json!({"text":"one"}),
                )
                .unwrap(),
        );
        if reconnect {
            let attach = super::submission::reattach_after_reconnect(&mut c);
            let commands = c.result(attach, attached(2, 0));
            let pull = c.expect(
                commands,
                Method::SessionLiveState,
                json!({"session_id":"s"}),
            );
            assert!(c.result(pull, live_state(1)).is_empty());
        }
        assert_eq!(c.session().submission().status(), Some(Status::Persisting));
        let next = persist(
            actions
                .route(
                    &mut c.store,
                    "s",
                    None,
                    "prompt.submit",
                    &json!({"text":"two"}),
                )
                .unwrap(),
        );
        assert_ne!(next.submission_id(), record.submission_id());
        assert_forget(
            &[c.store
                .discard_submission("s", record.submission_id())
                .unwrap()],
            record.submission_id(),
        );
        assert!(
            c.store
                .submission_persisted(record.submission_id())
                .is_none()
        );
    }
}

#[test]
fn dropped_ready_send_is_reissued_on_reconnect() {
    use derby_state::actions::Actions;
    for reconnect in [false, true] {
        let mut c = open_live();
        let actions = Actions::new().unwrap();
        let record = persist(
            actions
                .route(
                    &mut c.store,
                    "s",
                    None,
                    "prompt.submit",
                    &json!({"text":"one"}),
                )
                .unwrap(),
        );
        let id = record.submission_id();
        let dropped = c.store.submission_persisted(id).unwrap();
        assert_eq!(c.session().submission().status(), Some(Status::Ready));
        let commands = if reconnect {
            let attach = super::submission::reattach_after_reconnect(&mut c);
            c.result(attach, attached(2, 0))
        } else {
            c.store.retry_due(c.connection)
        };
        let mut sends = commands
            .iter()
            .filter(|c| c.request_parts().unwrap().0 == Method::RunPrompt);
        let send = sends.next().unwrap();
        assert!(sends.next().is_none());
        assert_eq!(super::submission::submission_id(send), id);
        assert!(
            c.store.retry_due(c.connection).is_empty(),
            "prepare repeated the offer"
        );
        let sent = c.dispatch(send);
        assert!(c.try_dispatch(&dropped).is_none());
        assert_eq!(
            c.store.discard_submission("s", id).unwrap_err(),
            Unavailable::Sending
        );
        assert_forget(&c.result(sent, json!({"run_id":"r"})), id);
    }
}

#[test]
fn second_dropped_ready_offer_reschedules_without_a_second_send() {
    let mut c = open_live();
    let first = super::submission::prepare(&mut c, prompt("keep trying"));
    let id = super::submission::submission_id(&first).to_owned();
    drop(first);
    let retry = c.store.retry_due(c.connection);
    assert_eq!(retry.len(), 1);
    assert_eq!(retry[0].request_parts().unwrap().0, Method::RunPrompt);
    assert!(
        c.store.retry_due(c.connection).is_empty(),
        "live retry already owns the offer"
    );
    drop(retry);
    let commands = c.store.retry_due(c.connection);
    assert!(!any(&commands, Method::RunPrompt));
    let lookup = c.dispatch(find_lookup(&commands, &id));
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    assert!(c.store.retry_due(c.connection).is_empty());
    assert_forget(&[c.store.discard_submission("s", &id).unwrap()], &id);
}

#[test]
fn locked_session_waits_for_explicit_load_before_lookup() {
    let mut c = open_live();
    let send = super::submission::prepare(&mut c, prompt("keep trying"));
    let id = super::submission::submission_id(&send);
    c.dispatch(&send);
    let attach = super::submission::reattach_after_reconnect(&mut c);
    let commands = c.error(attach, "session_not_found");
    let mut load = c.expect(commands, Method::SessionLoad, json!({"session_id":"s"}));
    for _ in 0..2 {
        let before = c.session().submission().status();
        assert!(c.error(load, "session_locked").is_empty());
        assert!(c.session().locked());
        assert!(c.store.retry_due(c.connection).is_empty());
        assert!(c.store.attach("s").is_none());
        assert_eq!(c.session().submission().status(), before);
        let retry = c.store.load("s").unwrap();
        load = c.expect(vec![retry], Method::SessionLoad, json!({"session_id":"s"}));
        assert!(c.store.load("s").is_none());
        assert!(c.store.retry_due(c.connection).is_empty());
    }
    let commands = c.result(load, info(1));
    let lookup = c.dispatch(find_lookup(&commands, id));
    assert_forget(
        &c.result(lookup, json!({"status":"accepted","run_id":"r"})),
        id,
    );
}

#[test]
fn discard_invalidates_a_ready_send_and_keeps_draft() {
    let mut c = open_live();
    let send = super::submission::prepare(&mut c, prompt("keep"));
    let id = super::submission::submission_id(&send);
    assert_forget(&[c.store.discard_submission("s", id).unwrap()], id);
    assert_eq!(
        c.session().submission().draft().unwrap().params()["text"],
        "keep"
    );
    assert!(c.try_dispatch(&send).is_none());
    assert!(c.store.retry_due(c.connection).is_empty());
}

#[test]
fn discard_ignores_late_lookup_and_replay_acceptance() {
    let mut c = open_live();
    let send = super::submission::prepare(&mut c, prompt("keep"));
    let id = super::submission::submission_id(&send);
    let sent = c.dispatch(&send);
    let commands = c.error(sent, "busy");
    let lookup = c.dispatch(find_lookup(&commands, id));
    assert_forget(&[c.store.discard_submission("s", id).unwrap()], id);
    assert!(
        c.result(lookup, json!({"status":"accepted","run_id":"r"}))
            .is_empty()
    );
    assert!(
        c.event(
            1,
            "run.started",
            json!({"prompt_hash":"h","trigger":"prompt","submission_id":id})
        )
        .is_empty()
    );
    assert!(c.session().submission().unresolved(id).is_none());
    assert_eq!(
        c.session().submission().draft().unwrap().params()["text"],
        "keep"
    );
}
