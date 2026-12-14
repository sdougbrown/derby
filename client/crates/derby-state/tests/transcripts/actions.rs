use super::*;
use derby_state::actions::{Actions, Refusal};

fn open(c: &mut Client) -> RequestId {
    c.initialize(true);
    let commands = c.create();
    pull(c, commands)
}

fn pull(c: &mut Client, commands: Vec<Command>) -> RequestId {
    c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    )
}

#[test]
fn ask_availability_tracks_held_requests_not_live_state_rows() {
    let mut c = Client::new();
    let id = open(&mut c);
    let mut snapshot = full(1, json!(null));
    snapshot["state"]["asks"] = json!({"a":{"class":"external","tool":"t",
        "summary":"example","deadline":"2026-12-13T10:01:04Z"}});
    assert!(c.result(id, snapshot).is_empty());
    let actions = Actions::new().unwrap();
    let enabled = |c: &Client| {
        actions
            .availability(&c.store, "s", None)
            .unwrap()
            .into_iter()
            .filter(|entry| entry.intent.starts_with("ask."))
            .map(|entry| entry.enabled)
            .collect::<Vec<_>>()
    };
    assert_eq!(enabled(&c), [false, false]);
    c.ask(json!("opaque"));
    assert_eq!(enabled(&c), [true, true]);
    assert!(
        actions
            .availability(&c.store, "another-session", None)
            .unwrap()
            .iter()
            .filter(|entry| entry.intent.starts_with("ask."))
            .all(|entry| !entry.enabled)
    );
    for intent in ["ask.allow", "ask.deny"] {
        assert_eq!(
            actions
                .route(&mut c.store, "s", None, intent, &json!({"id":"opaque"}))
                .unwrap_err(),
            Refusal::Protected
        );
    }
    c.notify(
        "permission/resolved",
        json!({"session_id":"s","ask_id":"a","decision":"deny","answered_by":"wire"}),
    );
    assert_eq!(enabled(&c), [false, false]);
    c.ask(json!(42));
    assert!(matches!(c.answer(json!(42)), Some(Command::Answer(frame)) if frame["id"] == 42));
    assert_eq!(enabled(&c), [false, false]);
}

#[test]
fn run_cancel_refuses_an_unconfirmed_run_and_retargets_on_refresh() {
    let mut c = Client::new();
    let id = open(&mut c);
    let actions = Actions::new().unwrap();
    let cancel = |c: &mut Client| actions.route(&mut c.store, "s", None, "run.cancel", &json!({}));
    assert!(matches!(cancel(&mut c), Err(Refusal::Disabled { .. })));
    let snap = |rev, id| {
        let mut result = minimal(2, rev);
        result["state"]["run"] = json!({"id":id,"phase":"active"});
        result
    };
    assert!(c.result(id, snap(1, "")).is_empty());
    assert_eq!(cancel(&mut c).unwrap_err(), Refusal::NoCurrentRun);
    for (rev, expected) in [(2, "run-old"), (3, "run-new")] {
        let commands = c.hint(2, rev);
        let id = pull(&mut c, commands);
        assert_eq!(cancel(&mut c).unwrap_err(), Refusal::NoCurrentRun);
        assert!(c.result(id, snap(rev, expected)).is_empty());
        assert!(
            matches!(cancel(&mut c), Ok(Command::Request { method: Method::RunCancel, params })
            if params == json!({"session_id":"s","run_id":expected}))
        );
    }
    c.reconnect();
    assert_eq!(cancel(&mut c).unwrap_err(), Refusal::NoCurrentRun);
}

#[test]
fn message_modes_share_one_gate_and_disabled_intents_do_not_decode_args() {
    let mut c = Client::new();
    c.initialize_features(true, None, true);
    let commands = c.create();
    let id = pull(&mut c, commands);
    let actions = Actions::new().unwrap();
    let route =
        |c: &mut Client, intent, args: Value| actions.route(&mut c.store, "s", None, intent, &args);
    for mode in ["steer", "interrupt", "follow_up", "invalid"] {
        assert_eq!(
            route(&mut c, "run.steer", json!({"mode":mode})).unwrap_err(),
            Refusal::Disabled {
                reason: "no run is under way: a steer is a message into one that is".into(),
            }
        );
    }
    let mut snapshot = full(1, json!(null));
    snapshot["state"]["run"] = json!({"id":"r","phase":"active"});
    snapshot["state"]["admission"] = json!("busy");
    assert!(c.result(id, snapshot).is_empty());
    for mode in ["steer", "interrupt", "follow_up"] {
        let record = super::submission::persistence(
            route(
                &mut c,
                "run.steer",
                json!({"text":" keep spaces ","mode":mode}),
            )
            .unwrap(),
        );
        let command = c
            .store
            .submission_persisted(record.submission_id())
            .unwrap();
        let (method, params) = command.request_parts().unwrap();
        assert_eq!(method, Method::RunMessage);
        assert_eq!(params["session_id"], "s");
        assert_eq!(params["text"], " keep spaces ");
        assert_eq!(params["mode"].as_str().unwrap_or("steer"), mode);
        let send = c.dispatch(&command);
        super::submission::assert_forget(
            &c.result(send, json!({"input_id":"i"})),
            record.submission_id(),
        );
    }
    for args in [
        json!({"text":"hello","mode":"invalid"}),
        json!({"text":"hello","run_id":"forged"}),
        json!({"text":"  "}),
    ] {
        assert!(matches!(
            route(&mut c, "run.steer", args),
            Err(Refusal::InvalidArguments(_))
        ));
    }
    assert_eq!(
        route(
            &mut c,
            "prompt.submit",
            json!({"text":"would be valid if open"})
        )
        .unwrap_err(),
        Refusal::Disabled {
            reason: "the session is not taking prompts: a prompt goes in between runs".into(),
        }
    );
}
