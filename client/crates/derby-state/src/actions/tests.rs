use super::*;
use derby_wire::Incoming;
use std::{collections::BTreeSet, fs, path::Path};

const CONTRACT: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/../../../contracts/poo");

#[derive(Deserialize)]
struct Golden {
    order: Vec<String>,
    cases: Vec<Case>,
}

#[derive(Deserialize)]
struct Case {
    fixture: String,
    #[serde(default)]
    without_catalog: bool,
    ask_outstanding: bool,
    conditions: Map<String, Value>,
    availability: Map<String, Value>,
    routes: Vec<Route>,
}

#[derive(Deserialize)]
struct Route {
    intent: String,
    args: Value,
    method: Option<String>,
    params: Option<Value>,
    error: Option<Value>,
}

fn read_fixture(path: &Path) -> Value {
    serde_json::from_slice(&fs::read(path).unwrap()).unwrap()
}

fn decode_fixture(mut state: Value, name: &str) -> (poo::LiveState, Option<poo::ModelsResult>) {
    let catalog = state
        .as_object_mut()
        .unwrap()
        .remove("catalog")
        .map(|catalog| {
            let models = catalog
                .as_object()
                .unwrap()
                .iter()
                .map(|(name, entry)| {
                    let mut model = entry.clone();
                    model["name"] = json!(name);
                    model["model_id"] = json!(name);
                    model
                })
                .collect::<Vec<_>>();
            serde_json::from_value(json!({"models": models})).unwrap()
        });
    // Go's client fixtures can omit wire-required fields that the conditions
    // don't read. Supply their Go zero values only in these test inputs.
    if matches!(name, "broken-model.json" | "restarting-feed.json") {
        state["context"] = json!({"limit":0});
        state["usage"] = json!({"input":0,"output":0,"cache_read":0});
    }
    if name == "restarting-feed.json" {
        for job in state["jobs"].as_object_mut().unwrap().values_mut() {
            job["handle"] = json!("");
            job["started_at"] = json!("");
        }
    }
    (
        serde_json::from_value(state).unwrap_or_else(|err| panic!("{name}: {err}")),
        catalog,
    )
}

fn store_with(state: poo::LiveState, ask: bool) -> (Store, String) {
    let id = live::session_id(&state).to_owned();
    let mut session = Session {
        phase: crate::Phase::Subscribed,
        ..Default::default()
    };
    session.live.replace(state);
    if ask {
        let wire = json!({"jsonrpc":"2.0","method":"permission/ask","id":"opaque", "params":{
            "session_id":id,"run_id":"run","ask_id":"ask","class":"external","tool":"tool","reason":"test","summary":"example"}});
        let Incoming::ServerRequest(request) = Incoming::decode(&wire.to_string()).unwrap() else {
            panic!("expected permission request");
        };
        session.asks.insert("ask".into(), request);
    }
    let mut store = Store::default();
    let connection = store.connected();
    store.initialized(connection, serde_json::from_value(json!({
        "input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false
    })).unwrap());
    store.sessions.insert(id.clone(), session);
    (store, id)
}

#[test]
fn matches_go_intent_parity_for_every_fixture_and_ask_value() {
    let dir = Path::new(CONTRACT);
    let golden: Golden =
        serde_json::from_value(read_fixture(&dir.join("intent-parity.json"))).unwrap();
    let actions = Actions::new().unwrap();
    let mut seen = BTreeSet::new();
    for case in golden.cases {
        assert!(seen.insert((
            case.fixture.clone(),
            case.without_catalog,
            case.ask_outstanding
        )));
        let fixture = read_fixture(&dir.join("state").join(&case.fixture));
        let mut state = fixture["state"].clone();
        if case.without_catalog {
            state.as_object_mut().unwrap().remove("catalog");
        } else {
            state["catalog"]["parity-chat"] = json!({"ops":["chat"]});
            state["catalog"]["parity-decider"] = json!({"ops":["decisions"]});
        }
        let (state, catalog) = decode_fixture(state, &case.fixture);
        let (store, id) = store_with(state.clone(), case.ask_outstanding);
        let context = (&case.fixture, case.without_catalog, case.ask_outstanding);

        let mut actual = conditions(store.session(&id), catalog.as_ref());
        assert_eq!(
            actual.remove("ask_outstanding"),
            Some(json!(case.ask_outstanding)),
            "{context:?}"
        );
        if !case.without_catalog {
            assert_eq!(
                Value::Object(actual.clone()),
                fixture["conditions"],
                "{context:?}"
            );
        }
        assert_eq!(actual, case.conditions, "{context:?}");

        let availability = actions.availability(&store, &id, catalog.as_ref()).unwrap();
        assert!(
            availability
                .iter()
                .map(|entry| entry.intent)
                .eq(golden.order.iter().map(String::as_str)),
            "{context:?}"
        );
        assert_eq!(availability.len(), case.availability.len(), "{context:?}");
        for entry in availability {
            let expected = &case.availability[entry.intent];
            assert_eq!(
                json!(entry.enabled),
                expected["enabled"],
                "{context:?} {}",
                entry.intent
            );
            assert_eq!(
                entry.reason,
                expected["reason"].as_str().unwrap_or_default(),
                "{context:?} {}",
                entry.intent
            );
        }
        for route in case.routes {
            let (mut store, _) = store_with(state.clone(), case.ask_outstanding);
            let outcome = actions.route(
                &mut store,
                &id,
                catalog.as_ref(),
                &route.intent,
                &route.args,
            );
            let availability = &case.availability[&route.intent];
            let context = (context, &route.intent, &route.args);
            // Go's RouteIntent is ungated. The caller supplies the availability
            // refusal before Go's route result can be compared with Derby's.
            let settings = matches!(
                route.intent.as_str(),
                "model.select" | "reasoning.set" | "reasoning.cycle" | "form.open"
            );
            let outcome = if !availability["enabled"].as_bool().unwrap() {
                assert_eq!(
                    outcome.unwrap_err(),
                    Refusal::Disabled {
                        reason: availability["reason"].as_str().unwrap().into(),
                    },
                    "{context:?}"
                );
                if !settings {
                    continue;
                }
                Actions::route_intent(
                    store.session(&id),
                    &id,
                    catalog.as_ref(),
                    &route.intent,
                    &route.args,
                )
            } else {
                outcome
            };
            if let Some(error) = route.error {
                let (code, data_code, message) = match outcome.unwrap_err() {
                    Refusal::InvalidArguments(message) => (-32602, "view_args_invalid", message),
                    Refusal::IntentUnavailable { reason } => (-32000, "intent_unavailable", reason),
                    other => panic!("wrong refusal for {context:?}: {other:?}"),
                };
                assert_eq!(
                    json!({"code":code,"message":message,
                    "data":{"code":data_code,"detail":message}}),
                    error,
                    "{context:?}"
                );
            } else {
                let (method, mut params) = match outcome.unwrap() {
                    Command::Request { method, params } => (method, params),
                    Command::SubmissionEffect(crate::submission::Effect::PersistSubmission(
                        record,
                    )) => (record.method(), record.params().clone()),
                    other => panic!("unexpected command for {context:?}: {other:?}"),
                };
                if method == Method::RunMessage && params.get("mode").is_none() {
                    params["mode"] = json!("steer");
                }
                assert_eq!(Some(method.name()), route.method.as_deref(), "{context:?}");
                assert_eq!(Some(params), route.params, "{context:?}");
            }
        }
    }
    let fixtures = fs::read_dir(dir.join("state"))
        .unwrap()
        .map(Result::unwrap)
        .filter(|entry| entry.path().extension().is_some_and(|ext| ext == "json"))
        .flat_map(|entry| {
            let name = entry.file_name().into_string().unwrap();
            [
                (name.clone(), false, false),
                (name.clone(), false, true),
                (name.clone(), true, false),
                (name, true, true),
            ]
        })
        .collect();
    assert_eq!(seen, fixtures);
}

fn fixture_state(name: &str) -> Value {
    read_fixture(&Path::new(CONTRACT).join("state").join(name))["state"].clone()
}

#[test]
fn every_enabled_table_field_routes_or_has_an_explicit_refusal() {
    let mut state = fixture_state("full-usage.json");
    state["run"] = json!({"id":"current","phase":"active"});
    let (snapshot, catalog) = decode_fixture(state, "full-usage.json");
    let (store, id) = store_with(snapshot.clone(), true);
    let actions = Actions::new().unwrap();
    for entry in actions.availability(&store, &id, catalog.as_ref()).unwrap() {
        assert!(
            entry.enabled,
            "coverage input must enable {}: {}",
            entry.intent, entry.reason
        );
        let args = match entry.intent {
            "prompt.submit" | "run.steer" => json!({"text":"hello"}),
            "job.cancel" => json!({"job":"job-bash-1"}),
            "model.select" => json!({"model":"deepseek-v4.1-flash"}),
            "reasoning.set" => json!({"level":"high"}),
            "form.open" => json!({"form":"session"}),
            _ => json!({}),
        };
        let (mut store, _) = store_with(snapshot.clone(), true);
        let outcome = actions.route(&mut store, &id, catalog.as_ref(), entry.intent, &args);
        match entry.intent {
            "prompt.submit" | "run.steer" => assert!(matches!(
                outcome,
                Ok(Command::SubmissionEffect(
                    crate::submission::Effect::PersistSubmission(_)
                ))
            )),
            "run.cancel" | "run.background" | "job.cancel" | "model.select" | "reasoning.set"
            | "reasoning.cycle" | "form.open" => {
                assert!(
                    matches!(outcome, Ok(Command::Request { .. })),
                    "{}: {outcome:?}",
                    entry.intent
                );
            }
            "ask.allow" | "ask.deny" => assert_eq!(outcome.unwrap_err(), Refusal::Protected),
            _ => panic!("unclassified table intent {}: {outcome:?}", entry.intent),
        }
    }
}

#[test]
fn catalog_entry_overrides_snapshot_even_without_reasoning_fields() {
    let (snapshot, _) = decode_fixture(fixture_state("full-usage.json"), "full-usage.json");
    let (store, id) = store_with(snapshot, false);
    let entry = |name: &str| serde_json::from_value(json!({"name":name,"model_id":"id"})).unwrap();
    let mut catalog = poo::ModelsResult {
        models: Some(vec![entry("other")]),
    };
    let projected = conditions(store.session(&id), Some(&catalog));
    assert_eq!(
        projected["reasoning_levels"],
        json!(["low", "medium", "high"])
    );
    catalog
        .models
        .as_mut()
        .unwrap()
        .push(entry("deepseek-v4.1-flash"));
    let projected = conditions(store.session(&id), Some(&catalog));
    assert_eq!(projected["reasoning_levels"], json!([]));
    assert_eq!(projected["reasoning_settable"], json!(false));
    assert_eq!(projected["reasoning_cyclable"], json!(false));
}

#[test]
fn background_defaults_to_newest_eligible_handle_but_honors_explicit_handle() {
    let mut state = fixture_state("settling-run.json");
    let eligible = json!({"tool":"fixture","eligible":true,"live":false});
    state["calls"] = json!({"r2": eligible, "r10": eligible, "r12": eligible,
        "r120": {"tool":"fixture","eligible":false,"live":true}});
    let (snapshot, catalog) = decode_fixture(state, "settling-run.json");
    let (mut store, id) = store_with(snapshot, false);
    let actions = Actions::new().unwrap();
    for (args, expected) in [(json!({}), "r12"), (json!({"handle":"r2"}), "r2")] {
        let result = actions.route(&mut store, &id, catalog.as_ref(), "run.background", &args);
        assert!(
            matches!(result, Ok(Command::Request { method: Method::RunBackground, params }) if params["handle"] == expected)
        );
    }
    assert!(matches!(
        actions.route(
            &mut store,
            &id,
            None,
            "run.background",
            &json!({"handle":"r120"})
        ),
        Err(Refusal::InvalidArguments(_))
    ));
}
