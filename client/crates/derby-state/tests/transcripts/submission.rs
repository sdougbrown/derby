use super::*;
use derby_state::submission::{
    Acceptance, Effect, Record, Refusal, Resolution, Status, Unavailable,
};

pub(super) fn persistence(command: Command) -> Record {
    let Command::SubmissionEffect(Effect::PersistSubmission(record)) = command else {
        panic!("the first effect must persist the input, not send it: {command:?}");
    };
    record
}

#[test]
fn crash_before_persistence_ack_never_sends_and_restores_the_draft() {
    let mut c = open();
    let record = persistence(
        c.store
            .send_input(input(Method::RunPrompt, "unsent"))
            .unwrap(),
    );
    let id = record.submission_id().to_owned();
    assert_eq!(c.session().submission().status(), Some(Status::Persisting));
    let restarted = restart(record);
    assert_eq!(
        restarted
            .session()
            .submission()
            .draft()
            .unwrap()
            .submission_id(),
        id
    );
    assert!(matches!(
        restarted.session().submission().status(),
        Some(Status::Uncertain(_))
    ));
}

#[test]
fn late_persistence_ack_reconciles_on_the_new_attachment_without_sending() {
    let mut c = open();
    let record = persistence(
        c.store
            .send_input(input(Method::RunPrompt, "pending fsync"))
            .unwrap(),
    );
    c.reconnect();
    let attach = reattach(&mut c);
    let commands = c.result(attach, attached(2, 0));
    assert!(
        commands
            .iter()
            .all(|c| c.request_parts().unwrap().0 == Method::SessionLiveState)
    );
    let lookup = c
        .store
        .submission_persisted(record.submission_id())
        .expect("reconcile the acknowledged record");
    assert_eq!(lookup.request_parts().unwrap().0, Method::SessionSubmission);
    let request = c.dispatch(&lookup);
    assert!(c.result(request, json!({"status":"unknown"})).is_empty());
}

#[test]
fn crash_after_send_restores_and_reconciles_without_resending() {
    for outcome in ["accepted", "unknown"] {
        let mut c = open();
        let record = persistence(
            c.store
                .send_input(input(Method::RunPrompt, "lost reply"))
                .unwrap(),
        );
        let id = record.submission_id().to_owned();
        let command = c.store.submission_persisted(&id).unwrap();
        assert!(
            c.store.submission_persisted(&id).is_none(),
            "one acknowledgment can release at most one send"
        );
        let sent = c.dispatch(&command);
        assert!(c.store.is_pending(c.connection, sent));
        let mut c = restart(record);
        let commands = c.initialize_features(true, None, true);
        let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
        let commands = c.result(attach, attached(2, 0));
        let lookup = find_lookup(&commands, &id);
        let lookup = c.dispatch(lookup);
        let commands = c.result(
            lookup,
            if outcome == "accepted" {
                json!({"status":"accepted","run_id":"r"})
            } else {
                json!({"status":"unknown"})
            },
        );
        if outcome == "accepted" {
            assert_forget(&commands, &id);
            assert!(c.session().submission().draft().is_none());
        } else {
            assert!(commands.is_empty());
            assert!(
                matches!(c.session().submission().status(), Some(Status::Uncertain(u)) if u.resolution == Resolution::Unknown)
            );
            assert_eq!(
                c.session().submission().draft().unwrap().submission_id(),
                id
            );
        }
    }
}

pub(super) fn restart(record: Record) -> Client {
    let record = serde_json::from_slice(&serde_json::to_vec(&record).unwrap()).unwrap();
    let mut c = Client::new();
    c.store.restore_submissions([record]).unwrap();
    c
}

fn find_lookup<'a>(commands: &'a [Command], id: &str) -> &'a Command {
    commands.iter().find(|command| matches!(command.request_parts(), Some((Method::SessionSubmission, params)) if params["submission_id"] == id)).unwrap()
}

pub(super) fn assert_forget(commands: &[Command], id: &str) {
    assert!(
        matches!(commands, [Command::SubmissionEffect(Effect::ForgetSubmission(found))] if found == id),
        "expected one forget for {id}, got {commands:?}"
    );
}

pub(super) fn open() -> Client {
    let mut c = Client::new();
    assert!(c.initialize_features(true, None, true).is_empty());
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 1)).is_empty());
    c
}

pub(super) fn input(method: Method, text: &str) -> Command {
    Command::Request {
        method,
        params: json!({"session_id":"s", "text":text}),
    }
}

pub(super) fn reattach(c: &mut Client) -> RequestId {
    let commands = c.initialize_features(true, None, true);
    c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s", "after_seq":0}),
    )
}

pub(super) fn reattach_after_reconnect(c: &mut Client) -> RequestId {
    c.reconnect();
    reattach(c)
}

pub(super) fn prepare(c: &mut Client, command: Command) -> Command {
    let record = persistence(c.store.send_input(command).unwrap());
    c.store
        .submission_persisted(record.submission_id())
        .unwrap()
}

pub(super) fn submission_id(command: &Command) -> &str {
    command.request_parts().unwrap().1["submission_id"]
        .as_str()
        .unwrap()
}

#[test]
fn attachment_message_keeps_blob_id_on_uncertain_resend() {
    let mut c = open();
    let attachments = json!([{"blob_id":uploads::ID}]);
    let command = uploads::published(
        &mut c,
        Command::Request {
            method: Method::RunMessage,
            params: json!({"session_id":"s", "text":"image", "mode":"follow_up"}),
        },
    );
    let id = submission_id(&command);
    let sent = c.dispatch(&command);
    assert!(c.store.is_pending(c.connection, sent));
    c.reconnect();
    let attach = reattach(&mut c);
    let commands = c.result(attach, attached(2, 0));
    let lookup = c.dispatch(find_lookup(&commands, id));
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    assert!(
        matches!(c.session().submission().status(), Some(Status::Uncertain(u))
        if u.resolution == Resolution::Unknown && u.submission_id == id)
    );
    assert_eq!(
        c.session().submission().draft().unwrap().params()["attachments"],
        attachments
    );
    uploads::verify_after_unknown(&mut c, id);
    let resent = c.store.resend_input("s", id).unwrap();
    assert_eq!(resent.request_parts(), command.request_parts());
    let call = c.dispatch(&resent);
    assert_forget(&c.result(call, json!({"input_id":"image-input"})), id);
    assert!(
        matches!(c.session().submission().status(), Some(Status::Accepted { submission_id, acceptance: Acceptance::Message { input_id } })
        if submission_id == id && input_id == "image-input")
    );
    assert!(c.session().submission().draft().is_none());
}

#[test]
fn changed_draft_gets_new_id_and_conflict_keeps_it() {
    let mut c = open();
    let (old, lookup) = lost(&mut c, Method::RunPrompt, "original");
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    assert_eq!(
        c.store
            .send_input(input(Method::RunPrompt, "original"))
            .unwrap_err(),
        Unavailable::Uncertain
    );
    let edited = prepare(&mut c, input(Method::RunPrompt, "edited"));
    let id = submission_id(&edited);
    assert_ne!(old, id);
    let request = c.dispatch(&edited);
    assert_forget(&c.error(request, "submission_conflict"), id);
    assert_eq!(
        c.session().submission().status(),
        Some(Status::Refused(Refusal::SubmissionConflict))
    );
    let draft = c.session().submission().draft().unwrap();
    assert_eq!(draft.submission_id(), id);
    assert_eq!(draft.params()["text"], "edited");
}

fn lost(c: &mut Client, method: Method, text: &str) -> (String, RequestId) {
    let command = prepare(c, input(method, text));
    let id = submission_id(&command).to_owned();
    c.dispatch(&command);
    c.reconnect();
    let attach = reattach(c);
    let commands = c.result(attach, attached(2, 0));
    (id.clone(), c.dispatch(find_lookup(&commands, &id)))
}

fn receipt(c: &mut Client, id: &str) -> Vec<Command> {
    c.event(
        1,
        "run.started",
        json!({"prompt_hash":"hash","trigger":"prompt","submission_id":id}),
    )
}

#[test]
fn edited_draft_does_not_drop_late_receipt() {
    let mut c = open();
    let (old, lookup) = lost(&mut c, Method::RunPrompt, "old");
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    let edited = prepare(&mut c, input(Method::RunPrompt, "new"));
    c.dispatch(&edited);
    assert_forget(&receipt(&mut c, &old), &old);
    let submission = c.session().submission();
    assert!(submission.unresolved(&old).is_none());
    assert_eq!(submission.draft().unwrap().params()["text"], "new");
    assert_eq!(submission.status(), Some(Status::Sending));
}

#[test]
fn stale_consent_never_targets_the_newer_draft() {
    let mut c = open();
    let (old, lookup) = lost(&mut c, Method::RunPrompt, "old");
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    let (new, lookup) = lost(&mut c, Method::RunPrompt, "new");
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    assert_ne!(old, new);
    let resend = c.store.resend_input("s", &old).unwrap();
    assert_eq!(
        submission_id(&resend),
        old,
        "consent granted only to the old draft"
    );
    assert_eq!(resend.request_parts().unwrap().1["text"], "old");
    assert_forget(&receipt(&mut c, &old), &old);
    assert!(
        c.try_dispatch(&resend).is_none(),
        "the same-generation receipt revoked the send"
    );
    assert_eq!(
        c.store.resend_input("s", &old).unwrap_err(),
        Unavailable::NotUnknown
    );
    assert!(c.store.resend_input("s", &new).is_ok());
}

#[test]
fn steer_refused_after_its_run_ended_becomes_a_prompt_transparently() {
    let mut c = open();
    let steer = prepare(
        &mut c,
        Command::Request {
            method: Method::RunMessage,
            params: json!({"session_id":"s","text":"late steer","mode":"steer"}),
        },
    );
    let id = submission_id(&steer).to_owned();
    let sent = c.dispatch(&steer);
    let reply = c.resolve(json!({"jsonrpc":"2.0","id":sent,"error":{
        "code":-32000,"message":"poo: the session is not running","data":{"code":"not_running"}
    }}));
    let commands = c.store.reply(c.connection, reply);
    let [effect] = commands.try_into().expect("one persisted translation");
    let record = persistence(effect);
    assert_eq!(record.submission_id(), id);
    assert_eq!(record.method(), Method::RunPrompt);
    assert_eq!(record.params()["text"], "late steer");
    assert!(record.params().get("mode").is_none());

    let send = c
        .store
        .submission_persisted(&record.persistence_id())
        .expect("persisted translation sends");
    let (method, params) = send.request_parts().unwrap();
    assert_eq!(method, Method::RunPrompt);
    assert_eq!(params["submission_id"], id);
    assert!(params.get("mode").is_none());
    let sent = c.dispatch(&send);
    assert_forget(&c.result(sent, json!({"run_id":"r"})), &id);
    assert!(c.session().submission().draft().is_none());
}

#[test]
fn translated_steer_waits_for_admission_to_open_after_busy() {
    let mut c = Client::new();
    assert!(c.initialize_features(true, None, true).is_empty());
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(
        c.result(
            pull,
            json!({"opening":2,"state":{"rev":1,"truncated":true,"admission":"busy","session":{"id":"s"}}})
        )
        .is_empty()
    );
    let steer = prepare(
        &mut c,
        Command::Request {
            method: Method::RunMessage,
            params: json!({"session_id":"s","text":"late steer","mode":"follow_up"}),
        },
    );
    let id = submission_id(&steer).to_owned();
    let sent = c.dispatch(&steer);
    let reply = c.resolve(json!({"jsonrpc":"2.0","id":sent,"error":{
        "code":-32000,"message":"not running","data":{"code":"not_running"}
    }}));
    let commands = c.store.reply(c.connection, reply);
    let [effect] = commands.try_into().expect("one translation");
    let record = persistence(effect);
    let send = c
        .store
        .submission_persisted(&record.persistence_id())
        .expect("persisted translation sends");
    let prompt = c.dispatch(&send);
    assert!(c.error(prompt, "busy").is_empty());
    assert!(matches!(
        c.session().submission().status(),
        Some(Status::Sending)
    ));
    assert!(c.store.retry_due(c.connection).is_empty());

    let hint = c.hint(2, 2);
    let pull = c.expect(hint, Method::SessionLiveState, json!({"session_id":"s"}));
    assert!(
        c.result(
            pull,
            json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"open","session":{"id":"s"}}})
        )
        .is_empty()
    );
    let commands = c.store.retry_due(c.connection);
    let [resend] = commands.try_into().expect("prompt retried once open");
    let (method, params) = resend.request_parts().unwrap();
    assert_eq!(method, Method::RunPrompt);
    assert_eq!(params["submission_id"], id);
    assert_eq!(params["text"], "late steer");
    let sent = c.dispatch(&resend);
    assert_forget(&c.result(sent, json!({"run_id":"r"})), &id);
    assert!(c.session().submission().draft().is_none());
}

#[test]
fn transient_resend_refusal_does_not_prove_original_refused() {
    for code in ["not_running", "busy", "session_not_found", "internal_error"] {
        let mut c = open();
        let (old, lookup) = lost(&mut c, Method::RunMessage, "old");
        assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
        let resend = c.store.resend_input("s", &old).unwrap();
        let retry = c.dispatch(&resend);
        let commands = c.error(retry, code);
        let lookup = c.dispatch(find_lookup(&commands, &old));
        assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
        assert!(
            matches!(c.session().submission().unresolved(&old), Some(Status::Uncertain(u)) if u.submission_id == old)
        );
    }
}

fn invalid_params_send(params: Value, resend: bool) -> (Client, String, RequestId) {
    let mut c = open();
    let image = params["text"] == "with image";
    let prepare_input = if image { uploads::published } else { prepare };
    let command = prepare_input(
        &mut c,
        Command::Request {
            method: Method::RunPrompt,
            params,
        },
    );
    let id = submission_id(&command).to_owned();
    let request = c.dispatch(&command);
    if !resend {
        return (c, id, request);
    }
    c.reconnect();
    let attach = reattach(&mut c);
    let commands = c.result(attach, attached(2, 0));
    let lookup = c.dispatch(find_lookup(&commands, &id));
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    if image {
        uploads::verify_after_unknown(&mut c, &id);
    }
    let resend = c.store.resend_input("s", &id).unwrap();
    let retry = c.dispatch(&resend);
    (c, id, retry)
}

fn invalid_params_lookup(c: &mut Client, id: &str, request: RequestId) -> RequestId {
    let reply = c.resolve(json!({"jsonrpc":"2.0","id":request,"error":{
        "code":-32602,"message":"invalid input","data":{"code":"invalid_params"}
    }}));
    let commands = c.store.reply(c.connection, reply);
    assert!(matches!(c.session().submission().unresolved(id),
        Some(Status::Uncertain(u)) if u.resolution == Resolution::Unconfirmed));
    assert_eq!(
        c.store.resend_input("s", id).unwrap_err(),
        Unavailable::NotUnknown
    );
    assert_eq!(
        commands.len(),
        1,
        "invalid_params must reconcile before settling: {commands:?}"
    );
    c.dispatch(find_lookup(&commands, id))
}

fn attachment_params() -> Value {
    json!({"session_id":"s","text":"with image"})
}

#[test]
fn terminal_invalid_params_settles_as_refused_and_keeps_the_draft() {
    for resend in [false, true] {
        let (mut c, id, request) = invalid_params_send(json!({"session_id":"s","text":""}), resend);
        let lookup = invalid_params_lookup(&mut c, &id, request);
        assert_forget(
            &c.result(
                lookup,
                json!({"status":"refused","error_code":"invalid_params"}),
            ),
            &id,
        );
        let submission = c.session().submission();
        assert_eq!(
            submission.status(),
            Some(Status::Refused(Refusal::InvalidParams))
        );
        assert!(submission.unresolved(&id).is_none());
        assert_eq!(submission.draft().unwrap().submission_id(), id);
        assert_eq!(
            c.store.resend_input("s", &id).unwrap_err(),
            Unavailable::NotUnknown
        );
    }
}

#[test]
fn non_terminal_invalid_params_does_not_settle_an_attachment_resend() {
    let (mut c, id, retry) = invalid_params_send(attachment_params(), true);
    let lookup = invalid_params_lookup(&mut c, &id, retry);
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    assert!(matches!(
        c.session().submission().unresolved(&id),
        Some(Status::Uncertain(u)) if u.resolution == Resolution::Unknown
    ));
    uploads::verify_after_unknown(&mut c, &id);
    assert_eq!(submission_id(&c.store.resend_input("s", &id).unwrap()), id);
    assert_eq!(
        c.session().submission().draft().unwrap().submission_id(),
        id
    );
}

#[test]
fn acceptance_after_non_terminal_invalid_params_still_settles() {
    let (mut c, id, retry) = invalid_params_send(attachment_params(), true);
    let lookup = invalid_params_lookup(&mut c, &id, retry);
    assert_forget(&receipt(&mut c, &id), &id);
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    let submission = c.session().submission();
    assert!(
        matches!(submission.status(), Some(Status::Accepted { submission_id, .. }) if submission_id == id)
    );
    assert!(submission.draft().is_none());
}

#[test]
fn restored_record_survives_attach_miss_and_reconciles_after_load() {
    for replay in [false, true] {
        let (mut c, id, load) = restore_and_miss_attach();
        if replay {
            assert!(
                c.event(
                    1,
                    "run.started",
                    json!({
                        "prompt_hash":"hash","trigger":"prompt","submission_id":id
                    })
                )
                .is_empty()
            );
        }
        let commands = c.result(load, info(1));
        if replay {
            assert!(!commands.iter().any(|command| {
                command
                    .request_parts()
                    .is_some_and(|(method, _)| method == Method::SessionSubmission)
            }));
            let effects: Vec<_> = commands
                .into_iter()
                .filter(|command| matches!(command, Command::SubmissionEffect(_)))
                .collect();
            assert_forget(&effects, &id);
        } else {
            let lookup = c.dispatch(find_lookup(&commands, &id));
            assert_forget(
                &c.result(lookup, json!({"status":"accepted","run_id":"r"})),
                &id,
            );
        }
        let submission = c.session().submission();
        assert_eq!(
            submission.status(),
            Some(Status::Accepted {
                submission_id: id,
                acceptance: Acceptance::Prompt { run_id: "r".into() },
            })
        );
        assert!(submission.draft().is_none());
    }
}

fn restore_and_miss_attach() -> (Client, String, RequestId) {
    let mut c = open();
    let record = persistence(
        c.store
            .send_input(input(Method::RunPrompt, "keep this draft"))
            .unwrap(),
    );
    let id = record.submission_id().to_owned();
    let send = c.store.submission_persisted(&id).unwrap();
    c.dispatch(&send);
    let mut c = restart(record);
    let commands = c.initialize_features(true, None, true);
    let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
    let commands = c.error(attach, "session_not_found");
    assert!(
        matches!(
            c.session().submission().unresolved(&id),
            Some(Status::Uncertain(_))
        ),
        "attach miss settled {id} before load: {commands:?}"
    );
    let load = c.expect(commands, Method::SessionLoad, json!({"session_id":"s"}));
    (c, id, load)
}

#[test]
fn shutdown_load_miss_keeps_record_until_later_attach() {
    let (mut c, id, load) = restore_and_miss_attach();
    let reply = c.resolve(json!({"jsonrpc":"2.0","id":load,"error":{
        "code":-32000,"message":"hub is closing","data":{"code":"session_not_found"}}}));
    assert!(c.store.reply(c.connection, reply).is_empty());
    assert!(c.store.retry_due(c.connection).is_empty());
    let submission = c.session().submission();
    assert!(matches!(submission.unresolved(&id),
        Some(Status::Uncertain(u)) if u.resolution == Resolution::SessionMissing));
    assert_eq!(
        submission.draft().unwrap().params()["text"],
        "keep this draft"
    );
    let attach = c.store.attach("s").unwrap();
    let attach = c.dispatch(&attach);
    let commands = c.result(attach, attached(3, 0));
    let lookup = c.dispatch(find_lookup(&commands, &id));
    assert_forget(
        &c.result(lookup, json!({"status":"accepted","run_id":"r"})),
        &id,
    );
}

#[test]
fn locked_or_lost_load_does_not_settle_restored_record() {
    for lost in [false, true] {
        let (mut c, id, load) = restore_and_miss_attach();
        if lost {
            c.reconnect();
            assert!(c.session().uncertain_load().is_some());
            let commands = c.initialize_features(true, None, true);
            let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
            let commands = c.error(attach, "session_not_found");
            c.expect(commands, Method::SessionLoad, json!({"session_id":"s"}));
        } else {
            assert!(c.error(load, "session_locked").is_empty());
            c.reconnect();
            assert!(c.initialize_features(true, None, true).is_empty());
            assert!(c.store.retry_due(c.connection).is_empty());
            assert!(c.session().locked());
            let retry = c.store.load("s").unwrap();
            c.expect(vec![retry], Method::SessionLoad, json!({"session_id":"s"}));
        }
        assert!(matches!(
            c.session().submission().unresolved(&id),
            Some(Status::Uncertain(_))
        ));
        assert_eq!(
            c.session().submission().draft().unwrap().submission_id(),
            id
        );
        assert!(c.store.load("s").is_none(), "a load is already in flight");
    }
}

#[test]
fn live_reads_cannot_settle_a_restored_record_as_missing() {
    for method in [Method::SessionLiveState, Method::SessionSubmission] {
        let record = persistence(
            open()
                .store
                .send_input(input(Method::RunPrompt, "keep this draft"))
                .unwrap(),
        );
        let id = record.submission_id().to_owned();
        let mut c = restart(record);
        let commands = c.initialize_features(true, None, true);
        let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
        let reconcile = {
            let commands = c.result(attach, attached(2, 0));
            let command = commands
                .iter()
                .find(|c| c.request_parts().unwrap().0 == method)
                .unwrap();
            c.dispatch(command)
        };
        assert!(c.error(reconcile, "session_not_found").is_empty());
        assert!(matches!(
            c.session().submission().unresolved(&id),
            Some(Status::Uncertain(_))
        ));
    }
}

#[test]
fn lookup_reply_is_owned_by_its_submission_id_even_after_that_record_settles() {
    let mut c = open();
    let (old, old_lookup) = lost(&mut c, Method::RunPrompt, "old");
    let new = prepare(&mut c, input(Method::RunPrompt, "new"));
    let new_call = c.dispatch(&new);
    let new = submission_id(&new);
    let commands = c.error(new_call, "busy");
    let new_lookup = c.dispatch(find_lookup(&commands, new));
    assert_forget(&receipt(&mut c, &old), &old);
    assert!(
        c.result(old_lookup, json!({"status":"accepted","run_id":"r"}))
            .is_empty()
    );
    assert!(
        matches!(c.session().submission().unresolved(new), Some(Status::Uncertain(u)) if u.resolution == Resolution::Unconfirmed)
    );
    assert_forget(
        &c.result(
            new_lookup,
            json!({"status":"refused","error_code":"invalid_params"}),
        ),
        new,
    );
}
