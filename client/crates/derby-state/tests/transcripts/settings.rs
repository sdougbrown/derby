use super::*;
use derby_state::settings::{Field, SettingsError, Unavailable, UncertainSubmit, Values};

pub(super) fn view_open(view: i64, rev: i64, level: &str) -> Value {
    json!({"view":view,"rev":rev,"theme":{},"state":view_state(rev, level)})
}

fn view_state(rev: i64, level: &str) -> Value {
    json!({"session":{"id":"s"},"rev":rev,"model":{"chat":"fixture","reasoning":level}})
}

pub(super) fn form(level: &str) -> Value {
    json!({"form":"session","values":{"models.chat":"fixture","reasoning":level},
        "fields":[{"name":"models.chat","kind":"select","label":"Chat model","options":["fixture"]},
                  {"name":"reasoning","kind":"select","label":"Reasoning","options":["low","high"]}]})
}

pub(super) fn start_view(c: &mut Client) -> RequestId {
    let commands = c.store.select_session(Some("s"));
    c.expect(
        commands,
        Method::ViewOpen,
        json!({"session_id":"s","width":80,"height":24}),
    )
}

pub(super) fn ready_form(c: &mut Client) {
    let open = start_view(c);
    let commands = c.result(open, view_open(1, 1, "low"));
    let form_id = c.expect(
        commands,
        Method::ViewForm,
        json!({"session_id":"s","form":"session"}),
    );
    assert!(c.result(form_id, form("low")).is_empty());
}

pub(super) fn draft() -> Values {
    Values {
        chat_model: Some("fixture".into()),
        reasoning: Some("HIGH".into()),
    }
}

fn initialized() -> Client {
    let mut c = Client::new();
    assert!(c.initialize_caps(true, Some(1)).is_empty());
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 0)).is_empty());
    c
}

fn update(c: &mut Client, view: i64, rev: i64, level: &str) {
    assert!(
        c.notify(
            "view/update",
            json!({"session_id":"s","view":view,"rev":rev,"full":false,
        "state":view_state(rev, level)})
        )
        .is_empty()
    );
}

#[test]
fn view_requires_negotiation_and_fork_stays_unverified() {
    let mut c = Client::new();
    let Command::Request { method, params } = Store::initialize("derby".into(), "test".into())
    else {
        panic!("expected initialize")
    };
    assert_eq!(method, Method::Initialize);
    assert_eq!(
        params["client"]["capabilities"],
        json!({"permission_answers":true,"live_state":true,"view":{"version":1}})
    );
    for version in [None, Some(2)] {
        assert!(c.initialize_caps(true, version).is_empty());
        assert!(c.store.select_session(Some("s")).is_empty());
        assert!(matches!(
            c.store.read_settings(),
            Err(Unavailable::ViewNotNegotiated)
        ));
        assert!(matches!(
            c.store.submit_settings(),
            Err(Unavailable::ViewNotNegotiated)
        ));
        c = Client::new();
    }
    let mut c = initialized();
    ready_form(&mut c);
    assert!(matches!(
        c.store.fork("s"),
        Err(Unavailable::ForkUnverified)
    ));
}

#[test]
fn view_orders_generation_and_revision_across_early_updates_and_reopen() {
    let mut c = initialized();
    let open = start_view(&mut c);
    update(&mut c, 1, 4, "early");
    let commands = c.result(open, view_open(1, 1, "low"));
    let read = c.expect(
        commands,
        Method::ViewForm,
        json!({"session_id":"s","form":"session"}),
    );
    c.result(read, form("early"));
    assert_eq!(c.store.view().unwrap().rev, 4);
    assert_eq!(
        c.session()
            .settings()
            .effective()
            .unwrap()
            .reasoning
            .as_deref(),
        Some("early")
    );

    let commands = c.store.select_session(None);
    let close = c.expect(commands, Method::ViewClose, json!({"session_id":"s"}));
    assert!(c.result(close, json!({})).is_empty());
    let open = start_view(&mut c);
    update(&mut c, 1, 100, "old-generation-before-reply");
    c.result(open, view_open(2, 5, "current"));
    update(&mut c, 2, 7, "newer");
    update(&mut c, 1, 101, "old-generation");
    update(&mut c, 2, 7, "duplicate-rev");
    update(&mut c, 2, 6, "old-rev");
    let view = c.store.view().unwrap();
    assert_eq!(
        (view.generation, view.rev, &view.state),
        (2, 7, &Some(view_state(7, "newer")))
    );
    assert_eq!(
        c.session()
            .settings()
            .effective()
            .unwrap()
            .reasoning
            .as_deref(),
        Some("newer")
    );
}

#[test]
fn switch_closes_the_old_view_before_opening_the_new_one() {
    let mut c = initialized();
    let create = c.send(Method::SessionCreate, json!({}));
    let mut other = info(3);
    other["session_id"] = json!("other");
    let commands = c.result(create, other);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"other"}),
    );
    let mut state = minimal(3, 0);
    state["state"]["session"]["id"] = json!("other");
    c.result(pull, state);
    ready_form(&mut c);
    let commands = c.store.select_session(Some("other"));
    let close = c.expect(commands, Method::ViewClose, json!({"session_id":"s"}));
    assert!(matches!(c.store.view(), Err(Unavailable::ViewPending)));
    let commands = c.result(close, json!({}));
    c.expect(
        commands,
        Method::ViewOpen,
        json!({"session_id":"other","width":80,"height":24}),
    );
}

#[test]
fn validation_and_incompatibility_preserve_the_draft_and_effective_settings() {
    let mut c = initialized();
    ready_form(&mut c);
    let before = c.session().settings().effective().unwrap().clone();
    c.store.edit_settings(draft()).unwrap();
    for (code, message, expected) in [
        (
            "form_invalid",
            "reasoning: the model has no such level",
            SettingsError::Field {
                field: Field::Reasoning,
                message: "reasoning: the model has no such level".into(),
            },
        ),
        (
            "form_invalid",
            "\"fixture\" is no chat model of the catalog's",
            SettingsError::Field {
                field: Field::ChatModel,
                message: "\"fixture\" is no chat model of the catalog's".into(),
            },
        ),
        (
            "session_incompatible",
            "the new model cannot read this session",
            SettingsError::RequiresFork {
                reason: Unavailable::ForkUnverified,
                message: "the new model cannot read this session".into(),
            },
        ),
    ] {
        let command = c.store.submit_settings().unwrap();
        let submit = c.expect(vec![command], Method::ViewFormSubmit, json!({"session_id":"s","form":"session","values":{"models.chat":"fixture","reasoning":"HIGH"}}));
        let reply = c.resolve(json!({"jsonrpc":"2.0","id":submit,"error":{"code":-32602,"message":message,"data":{"code":code}}}));
        assert!(c.store.reply(c.connection, reply).is_empty());
        let settings = c.session().settings();
        assert_eq!(settings.error(), Some(&expected));
        assert_eq!(settings.draft(), Some(&draft()));
        assert_eq!(settings.effective(), Some(&before));
    }

    let command = c.store.submit_settings().unwrap();
    let submit = c.dispatch(&command);
    let commands = c.result(
        submit,
        json!({"models":{"chat":"not-authoritative"},"reasoning":"HIGH"}),
    );
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert_eq!(c.session().settings().effective(), Some(&before));
    assert!(c.session().settings().draft().is_none());
    let mut result = full(2, Value::Null);
    result["state"]["model"]["reasoning"] = json!("high");
    assert!(c.result(pull, result).is_empty());
    assert_eq!(
        c.session()
            .settings()
            .effective()
            .unwrap()
            .reasoning
            .as_deref(),
        Some("high")
    );
}

#[test]
fn uncertain_submit_needs_a_successful_matching_form_read() {
    let mut c = initialized();
    ready_form(&mut c);
    c.store.edit_settings(draft()).unwrap();
    let command = c.store.submit_settings().unwrap();
    let request = c.dispatch(&command);
    let original = UncertainSubmit {
        connection: c.connection,
        request,
    };
    c.reconnect();
    let commands = c.initialize_caps(true, Some(1));
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":0}),
    );
    for command in c.result(attach, attached(2, 0)) {
        let Command::Request { method, .. } = command else {
            panic!("expected request")
        };
        let id = c.dispatch(&command);
        match method {
            Method::SessionLiveState => {
                assert!(c.result(id, minimal(2, 0)).is_empty());
            }
            Method::ViewOpen => {
                let commands = c.result(id, view_open(1, 1, "low"));
                let read = c.expect(
                    commands,
                    Method::ViewForm,
                    json!({"session_id":"s","form":"session"}),
                );
                assert!(c.error(read, "view_not_open").is_empty());
            }
            _ => panic!("unexpected {method:?}"),
        }
    }
    assert!(matches!(c.store.submit_settings(), Err(Unavailable::Uncertain(id)) if id == original));
    let read = c.store.read_settings().unwrap();
    let read = c.dispatch(&read);
    assert!(c.result(read, json!({"form":"settings"})).is_empty());
    assert_eq!(c.session().settings().uncertain(), Some(original));
    let read = c.store.read_settings().unwrap();
    let read = c.dispatch(&read);
    assert!(c.result(read, form("high")).is_empty());
    let settings = c.session().settings();
    assert!(settings.uncertain().is_none());
    assert_eq!(settings.draft(), Some(&draft()));
    assert_eq!(
        settings.effective().unwrap().reasoning.as_deref(),
        Some("high")
    );
    assert!(c.store.submit_settings().is_ok());
}
