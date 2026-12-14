use super::*;
use derby_state::submission::{Acceptance, Refusal, Resolution, Status, Unavailable};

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

pub(super) fn submission_id(command: &Command) -> &str {
    let Command::Request { params, .. } = command else {
        panic!("expected request")
    };
    params["submission_id"]
        .as_str()
        .filter(|id| !id.is_empty())
        .unwrap()
}

#[test]
fn inline_attachment_message_keeps_bytes_on_uncertain_resend() {
    let mut c = open();
    let attachments = json!([{"data":"iVBORw0KGgo=","media_type":"image/png"}]);
    let command = c.store.send_input(Command::Request {
        method: Method::RunMessage,
        params: json!({"session_id":"s", "text":"image", "mode":"follow_up", "attachments":attachments}),
    }).unwrap();
    let id = submission_id(&command);
    let sent = c.dispatch(&command);
    assert!(c.store.is_pending(c.connection, sent));
    c.reconnect();
    let attach = reattach(&mut c);
    let commands = c.result(attach, attached(2, 0));
    let lookup = c.dispatch(
        commands
            .iter()
            .find(|command| {
                matches!(
                    command,
                    Command::Request {
                        method: Method::SessionSubmission,
                        ..
                    }
                )
            })
            .unwrap(),
    );
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    assert!(
        matches!(c.session().submission().status(), Some(Status::Uncertain(u))
        if u.resolution == Resolution::Unknown && u.submission_id == id)
    );
    assert_eq!(
        c.session().submission().draft().unwrap().params()["attachments"],
        attachments
    );
    let resent = c.store.resend_input("s").unwrap();
    assert_eq!(submission_id(&resent), id);
    let (
        Command::Request {
            method: a,
            params: p,
        },
        Command::Request {
            method: b,
            params: q,
        },
    ) = (&command, &resent)
    else {
        unreachable!()
    };
    assert_eq!((a, p), (b, q));
    let call = c.dispatch(&resent);
    assert!(c.result(call, json!({"input_id":"image-input"})).is_empty());
    assert!(
        matches!(c.session().submission().status(), Some(Status::Accepted { submission_id, acceptance: Acceptance::Message { input_id } })
        if submission_id == id && input_id == "image-input")
    );
    assert!(c.session().submission().draft().is_none());
}

#[test]
fn changed_draft_gets_new_id_and_conflict_keeps_it() {
    let mut c = open();
    let original = c
        .store
        .send_input(input(Method::RunPrompt, "original"))
        .unwrap();
    c.dispatch(&original);
    c.reconnect();
    let attach = reattach(&mut c);
    let commands = c.result(attach, attached(2, 0));
    let lookup = c.dispatch(
        commands
            .iter()
            .find(|command| {
                matches!(
                    command,
                    Command::Request {
                        method: Method::SessionSubmission,
                        ..
                    }
                )
            })
            .unwrap(),
    );
    assert_eq!(
        c.store
            .send_input(input(Method::RunPrompt, "edited"))
            .unwrap_err(),
        Unavailable::Uncertain
    );
    assert!(c.result(lookup, json!({"status":"unknown"})).is_empty());
    assert_eq!(
        c.store
            .send_input(input(Method::RunPrompt, "original"))
            .unwrap_err(),
        Unavailable::Uncertain
    );
    let edited = c
        .store
        .send_input(input(Method::RunPrompt, "edited"))
        .unwrap();
    assert_ne!(submission_id(&original), submission_id(&edited));
    let request = c.dispatch(&edited);
    assert!(c.error(request, "submission_conflict").is_empty());
    assert_eq!(
        c.session().submission().status(),
        Some(&Status::Refused(Refusal::SubmissionConflict))
    );
    let draft = c.session().submission().draft().unwrap();
    assert_eq!(draft.submission_id, submission_id(&edited));
    assert_eq!(draft.params()["text"], "edited");
}
