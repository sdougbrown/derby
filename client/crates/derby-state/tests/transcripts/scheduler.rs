use super::*;
use derby_state::settings::{Unavailable, UncertainSubmit};
use derby_state::submission::{Acceptance, Refusal, Resolution, Status};
use std::collections::HashSet;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Scenario {
    AttachClose,
    AttachDetach,
    LoadList,
    PullHint,
    ForkClose,
    AttachResetHistory { detach: bool, history: ResetHistory },
    LoadEofOpen,
    LoadEofClosed,
    DetachClose,
    RecoveryHistory,
    ViewSwitchEof,
    SubmitEofReconnect,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum ResetHistory {
    Resume,
    Missing,
    ReusedJobHandle,
    ClosesDuringPull,
}

impl Scenario {
    fn view(self) -> Option<i64> {
        matches!(self, Self::ViewSwitchEof | Self::SubmitEofReconnect).then_some(1)
    }
}

#[derive(Clone, Debug)]
enum Step {
    Eof,
    Reconnect,
    Switch,
    Hint,
    Resolved,
    Reply {
        connection: Connection,
        id: RequestId,
        method: Method,
        session: String,
        opening: Option<i64>,
        outcome: Result<Value, &'static str>,
    },
}

struct Schedule {
    client: Client,
    scenario: Scenario,
    root: Connection,
    retired: Option<PendingCalls>,
    steps: Vec<Option<Step>>,
    subscribed: HashSet<String>,
    retired_sessions: HashSet<String>,
    /// Sessions whose close succeeded on the connection that sent it.
    closed: HashSet<String>,
    original_load: Option<RequestId>,
    original_submit: Option<UncertainSubmit>,
    original_view_open: bool,
    original_view_close_sent: bool,
    switched: bool,
    reconciled_submit: bool,
    refused: Option<i64>,
    resolved: usize,
    abandoned: usize,
    issued: usize,
    reset_seen: bool,
    reset_detach_sent: bool,
}

impl Schedule {
    fn new(scenario: Scenario) -> Self {
        use Scenario::*;
        let mut client = Client::new();
        client.initialize_caps(true, scenario.view());
        let commands = client.create();
        let pull = client.expect(
            commands,
            Method::SessionLiveState,
            json!({"session_id":"s"}),
        );
        assert!(client.result(pull, minimal(2, 0)).is_empty());
        let mut subscribed = HashSet::from(["s".into()]);
        let mut commands = Vec::new();
        match scenario {
            AttachClose | AttachDetach | AttachResetHistory { .. } => {
                client.reconnect();
                commands = client.initialize(true);
                subscribed.clear();
            }
            LoadList | LoadEofOpen | LoadEofClosed => {
                let close = client.send(Method::SessionClose, json!({"session_id":"s"}));
                assert!(client.result(close, json!({})).is_empty());
                commands.push(client.store.load("s").unwrap());
                subscribed.clear();
            }
            PullHint => {
                client.ask(json!(11));
                commands = client.hint(2, 1);
            }
            ForkClose => client.ask(json!(11)),
            RecoveryHistory => {
                client.event(1, "extension.one", json!({}));
                commands = client.event(3, "extension.gap", json!({}));
                subscribed.clear();
            }
            DetachClose => {}
            ViewSwitchEof => commands = client.store.select_session(Some("s")),
            SubmitEofReconnect => {
                settings::ready_form(&mut client);
                client.store.edit_settings(settings::draft()).unwrap();
                commands.push(client.store.submit_settings().unwrap());
            }
        }
        let mut s = Self {
            root: client.connection,
            client,
            scenario,
            retired: None,
            steps: vec![Some(Step::Eof)],
            subscribed,
            retired_sessions: HashSet::new(),
            closed: HashSet::new(),
            original_load: None,
            original_submit: None,
            original_view_open: false,
            original_view_close_sent: false,
            switched: false,
            reconciled_submit: false,
            refused: None,
            resolved: 0,
            abandoned: 0,
            issued: 0,
            reset_seen: false,
            reset_detach_sent: false,
        };
        s.dispatch(commands);
        match scenario {
            AttachClose => {
                s.send(Method::SessionClose);
                s.steps.push(Some(Step::Hint));
            }
            AttachDetach => {
                s.send(Method::SessionDetach);
                s.steps.push(Some(Step::Hint));
            }
            LoadList => {
                s.send(Method::SessionList);
                s.steps.push(Some(Step::Hint));
            }
            PullHint => s.steps.extend([Some(Step::Hint), Some(Step::Resolved)]),
            ForkClose => {
                s.send(Method::SessionFork);
                s.send(Method::SessionClose);
                s.steps.push(Some(Step::Resolved));
            }
            AttachResetHistory { .. } | RecoveryHistory => s.send(Method::SessionHistory),
            DetachClose => {
                s.send(Method::SessionDetach);
                s.send(Method::SessionClose);
            }
            LoadEofOpen | LoadEofClosed | SubmitEofReconnect => {}
            ViewSwitchEof => s.steps.push(Some(Step::Switch)),
        }
        s.check();
        s
    }

    fn send(&mut self, method: Method) {
        let body = match method {
            Method::SessionList => json!({}),
            Method::SessionHistory => json!({"session_id":"s","limit":-1}),
            _ => json!({"session_id":"s"}),
        };
        let id = self.client.send(method, body.clone());
        self.queue(id, method, &body, false);
    }

    fn dispatch(&mut self, commands: Vec<Command>) {
        for command in commands {
            let Command::Request { method, params } = &command else {
                panic!("unexpected automatic answer");
            };
            let id = self.client.dispatch(&command);
            self.queue(id, *method, params, true);
            if *method == Method::SessionLiveState
                && matches!(
                    self.scenario,
                    Scenario::AttachResetHistory {
                        history: ResetHistory::ClosesDuringPull,
                        ..
                    }
                )
            {
                self.send(Method::SessionList);
            }
            if *method == Method::SessionHistory
                && matches!(
                    self.scenario,
                    Scenario::AttachResetHistory { detach: true, .. }
                )
                && !self.reset_detach_sent
            {
                self.reset_detach_sent = true;
                self.send(Method::SessionDetach);
            }
        }
    }

    fn queue(&mut self, id: RequestId, method: Method, params: &Value, emitted: bool) {
        use Scenario::*;
        let connection = self.client.connection;
        let session = params["session_id"].as_str().unwrap_or_default().to_owned();
        let state = self.client.store.session(&session);
        let opening = state.and_then(Session::opening);
        let same_connection = connection == self.root;
        let outcome = match method {
            Method::SessionAttach => match (self.scenario, same_connection) {
                (AttachResetHistory { .. }, _) if !self.reset_seen => Err("attach_reset"),
                (
                    AttachResetHistory {
                        history: ResetHistory::ClosesDuringPull,
                        ..
                    },
                    _,
                ) => {
                    panic!("confirmed close must not reattach")
                }
                (
                    AttachResetHistory {
                        history: ResetHistory::ReusedJobHandle,
                        ..
                    },
                    _,
                ) => {
                    let resumed = state.unwrap().seq() == 52;
                    assert_eq!(params["after_seq"], if resumed { 52 } else { 50 });
                    Ok(attached(2, if resumed { 0 } else { 2 }))
                }
                (AttachResetHistory { .. }, _) => {
                    assert_eq!(
                        params["after_seq"], 50,
                        "reattach must use the reset's wire cursor"
                    );
                    Ok(attached(2, 0))
                }
                (AttachClose | ForkClose | DetachClose | LoadEofClosed, false) => {
                    Err("session_not_found")
                }
                (LoadList | LoadEofOpen, false) => Ok(attached(3, 0)),
                _ => Ok(attached(opening.unwrap_or(2), 0)),
            },
            Method::SessionList => Ok(closed_list()),
            Method::SessionDetach if matches!(self.scenario, AttachResetHistory { .. }) => {
                Err("not_attached")
            }
            Method::SessionClose | Method::SessionDetach => Ok(json!({})),
            Method::SessionLoad => {
                assert!(
                    self.original_load.replace(id).is_none(),
                    "load was replayed"
                );
                assert!(state.unwrap().uncertain_load().is_none());
                if self.scenario == LoadEofClosed {
                    Err("session_locked")
                } else {
                    Ok(info(3))
                }
            }
            Method::SessionFork => {
                let mut child = info(3);
                child["session_id"] = json!("child");
                Ok(child)
            }
            Method::SessionHistory if emitted => {
                if matches!(self.scenario, AttachResetHistory { .. }) {
                    assert_eq!(params["before_seq"], 13);
                }
                match self.scenario {
                    AttachResetHistory {
                        history: ResetHistory::Missing,
                        ..
                    } => Err("session_not_found"),
                    AttachResetHistory {
                        history: ResetHistory::ReusedJobHandle,
                        ..
                    } => Ok(json!({"has_more":false,"items":crash_job_history()})),
                    _ => Ok(
                        json!({"has_more":false,"items":[{"seq":12,"type":"message","text":"recovery"}]}),
                    ),
                }
            }
            Method::SessionHistory => Err("invalid_params"),
            Method::SessionLiveState => {
                assert!(!self.steps.iter().flatten().any(|step| matches!(step,
                    Step::Reply { connection: old, method: Method::SessionLiveState, session: sid, opening: generation, .. }
                    if *old == connection && sid == &session && *generation == opening)), "second pull for {session}/{opening:?}");
                if self.scenario == PullHint
                    && same_connection
                    && state.unwrap().live().hinted_rev() == Some(1)
                {
                    Err("live_state_too_large")
                } else if matches!(
                    self.scenario,
                    AttachResetHistory {
                        history: ResetHistory::ClosesDuringPull,
                        ..
                    }
                ) {
                    Err("session_closed")
                } else {
                    let mut result = minimal(opening.unwrap_or(2), 2);
                    result["state"]["session"]["id"] = json!(session);
                    Ok(result)
                }
            }
            Method::ViewOpen => {
                assert_eq!(
                    Some(session.as_str()),
                    (!self.switched).then_some("s"),
                    "opened unselected session"
                );
                assert!(!self.steps.iter().flatten().any(|step| matches!(step,
                    Step::Reply { connection: owner, method: Method::ViewOpen | Method::ViewClose, .. }
                    if *owner == connection)), "overlapping view lifetimes");
                Ok(settings::view_open(1, 1, "low"))
            }
            Method::ViewClose => {
                if same_connection {
                    assert!(!self.original_view_close_sent, "duplicate view close");
                    self.original_view_close_sent = true;
                }
                Ok(json!({}))
            }
            Method::ViewForm => Ok(settings::form(if self.scenario == SubmitEofReconnect {
                "high"
            } else {
                "low"
            })),
            Method::ViewFormSubmit => {
                assert!(
                    self.original_submit
                        .replace(UncertainSubmit {
                            connection,
                            request: id
                        })
                        .is_none(),
                    "submit was replayed"
                );
                Ok(json!({"reasoning":"high"}))
            }
            method => panic!("no response scripted for {method:?}"),
        };
        self.steps.push(Some(Step::Reply {
            connection,
            id,
            method,
            session,
            opening,
            outcome,
        }));
        self.issued += 1;
    }

    fn apply(&mut self, index: usize) {
        let commands = match self.steps[index].take().unwrap() {
            Step::Eof => {
                self.abandoned += self.steps.iter().flatten().filter(|step| matches!(step, Step::Reply { connection, .. } if *connection == self.root)).count();
                self.retired = Some(std::mem::take(&mut self.client.pending));
                self.client.reconnect();
                self.subscribed.clear();
                self.retired_sessions.clear();
                self.refused = None;
                assert!(!self.client.session().subscribed());
                if let Some(request) = self.original_load.filter(|id| self.steps.iter().flatten().any(|step|
                    matches!(step, Step::Reply { id: pending, method: Method::SessionLoad, .. } if pending == id))) {
                    assert_eq!(self.client.session().uncertain_load(), Some(derby_state::UncertainLoad { connection: self.root, request }));
                }
                if self.scenario.view().is_some() {
                    assert!(matches!(
                        self.client.store.view(),
                        Err(Unavailable::Disconnected)
                    ));
                    if self.scenario == Scenario::SubmitEofReconnect {
                        assert_eq!(
                            self.client.session().settings().uncertain(),
                            self.original_submit
                        );
                    }
                    self.steps.push(Some(Step::Reconnect));
                    vec![]
                } else {
                    self.client.initialize(true)
                }
            }
            Step::Reconnect => self.client.initialize_caps(true, self.scenario.view()),
            Step::Switch => {
                self.switched = true;
                self.client.store.select_session(None)
            }
            Step::Hint => {
                let opening = if self.scenario == Scenario::LoadList {
                    3
                } else {
                    2
                };
                self.client.hint(opening, 2)
            }
            Step::Resolved => {
                let commands = self.client.notify(
                    "permission/resolved",
                    json!({"session_id":"s","ask_id":"a","decision":"allow"}),
                );
                assert!(self.client.answer(json!(11)).is_none());
                commands
            }
            Step::Reply {
                connection,
                id,
                method,
                session,
                outcome,
                ..
            } => {
                let current = connection == self.client.connection;
                assert_eq!(self.client.store.is_pending(connection, id), current);
                let confirms_reset_close = current
                    && matches!(
                        self.scenario,
                        Scenario::AttachResetHistory {
                            history: ResetHistory::ClosesDuringPull,
                            ..
                        }
                    )
                    && (method == Method::SessionList || outcome == Err("session_closed"));
                if current {
                    self.resolved += 1;
                    if outcome == Err("attach_reset") {
                        self.reset_seen = true;
                    }
                    self.observe(method, &session, &outcome);
                    // Replay precedes the attach reply on the wire.
                    if method == Method::SessionAttach
                        && matches!(
                            self.scenario,
                            Scenario::AttachResetHistory {
                                history: ResetHistory::ReusedJobHandle,
                                ..
                            }
                        )
                        && outcome.as_ref().is_ok_and(|result| result["replayed"] == 2)
                    {
                        for (seq, (tag, fields)) in (51..).zip(crash_job_replay()) {
                            assert!(self.client.event(seq, tag, fields).is_empty());
                        }
                    }
                    if method == Method::ViewOpen && connection == self.root && outcome.is_ok() {
                        self.original_view_open = true;
                    }
                    if method == Method::ViewForm
                        && self.scenario == Scenario::SubmitEofReconnect
                        && outcome.is_ok()
                    {
                        self.reconciled_submit = true;
                    }
                }
                let mut frame = json!({"jsonrpc":"2.0","id":id});
                match outcome {
                    Ok(result) => frame["result"] = result,
                    Err("attach_reset") => {
                        frame["error"] = json!({"code":-32000,"message":"scripted","data":reset_data(2, 13, 50)});
                    }
                    Err(code) => {
                        frame["error"] =
                            json!({"code":-32000,"message":"scripted","data":{"code":code}})
                    }
                }
                let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap()
                else {
                    unreachable!();
                };
                let pending = if current {
                    &mut self.client.pending
                } else {
                    self.retired.as_mut().unwrap()
                };
                let reply = pending.resolve(response).unwrap();
                let commands = self.client.store.reply(connection, reply);
                assert!(!self.client.store.is_pending(connection, id));
                if !current {
                    assert!(commands.is_empty());
                }
                if confirms_reset_close {
                    assert!(commands.is_empty(), "confirmed close queued work");
                    assert!(
                        self.client.store.load("s").is_some(),
                        "{method:?} did not admit an explicit load"
                    );
                }
                commands
            }
        };
        self.dispatch(commands);
        self.check();
    }

    fn observe(&mut self, method: Method, session: &str, outcome: &Result<Value, &str>) {
        match (method, outcome) {
            (Method::SessionClose | Method::SessionDetach, Ok(_)) => {
                self.subscribed.remove(session);
                self.retired_sessions.insert(session.into());
                if method == Method::SessionClose {
                    self.closed.insert(session.into());
                }
            }
            (Method::SessionAttach | Method::SessionLoad, Ok(_))
                if !self.retired_sessions.contains(session) =>
            {
                self.subscribed.insert(session.into());
            }
            (Method::SessionFork, Ok(child)) => {
                self.subscribed
                    .insert(child["session_id"].as_str().unwrap().into());
            }
            (Method::SessionLiveState, Err("live_state_too_large")) => self.refused = Some(1),
            _ => {}
        }
    }

    fn check(&mut self) {
        for step in self.steps.iter().flatten() {
            if let Step::Reply { connection, id, .. } = step {
                assert_eq!(
                    self.client.store.is_pending(*connection, *id),
                    *connection == self.client.connection,
                    "unrelated operation consumed {step:?}"
                );
            }
        }
        for id in ["s", "child"] {
            assert_eq!(
                self.client
                    .store
                    .session(id)
                    .is_some_and(Session::subscribed),
                self.subscribed.contains(id),
                "{id}: missing or premature subscription"
            );
        }
        if self.scenario == Scenario::ViewSwitchEof && self.switched {
            assert_eq!(
                self.client.store.selected_session(),
                None,
                "switch did not retire selection"
            );
            assert!(
                self.client.store.view().is_err(),
                "retired view is still visible"
            );
            if self.client.connection == self.root && self.original_view_open {
                assert!(
                    self.original_view_close_sent,
                    "switch failed to close an open view"
                );
            }
        }
        if self.scenario == Scenario::SubmitEofReconnect && self.client.connection != self.root {
            let settings = self.client.session().settings();
            assert_eq!(
                settings.draft(),
                Some(&settings::draft()),
                "lost reply discarded the draft"
            );
            assert_eq!(
                settings.uncertain(),
                self.original_submit.filter(|_| !self.reconciled_submit)
            );
            if self.reconciled_submit {
                assert_eq!(
                    settings.effective().unwrap().reasoning.as_deref(),
                    Some("high")
                );
                assert!(
                    self.client.store.submit_settings().is_ok(),
                    "form reread did not unblock explicit submit"
                );
            } else if self.client.store.view().is_ok() {
                assert!(
                    matches!(self.client.store.submit_settings(), Err(Unavailable::Uncertain(id)) if Some(id) == self.original_submit)
                );
            }
        }
        if self.client.session().uncertain_load().is_some() {
            assert!(
                self.client.store.load("s").is_none(),
                "unreconciled load can be retried"
            );
        }
    }

    fn finish(&mut self) {
        if self.scenario == Scenario::SubmitEofReconnect {
            assert!(
                self.reconciled_submit,
                "reconnect never reconciled the lost submit"
            );
        }
        assert_eq!(self.issued, self.resolved + self.abandoned);
        let s = self.client.session();
        if s.subscribed() && s.live().hinted_rev() > s.live().applied_rev() {
            assert_eq!(s.live().hinted_rev(), self.refused, "unserviced hint");
        }
        if matches!(
            self.scenario,
            Scenario::AttachResetHistory {
                history: ResetHistory::Missing | ResetHistory::ClosesDuringPull,
                ..
            }
        ) {
            assert!(!s.subscribed());
            assert!(s.rows().is_empty());
            assert!(
                self.original_load.is_none(),
                "recovery auto-loaded a session"
            );
            assert!(
                self.client.store.load("s").is_some(),
                "closed session did not admit an explicit load"
            );
        } else if matches!(
            self.scenario,
            Scenario::AttachResetHistory {
                history: ResetHistory::ReusedJobHandle,
                ..
            }
        ) {
            assert_eq!((s.subscribed(), s.seq(), s.fault()), (true, 52, None));
            assert_crash_job_rows(s.rows());
        } else if matches!(
            self.scenario,
            Scenario::AttachResetHistory { .. } | Scenario::RecoveryHistory
        ) {
            if matches!(self.scenario, Scenario::AttachResetHistory { .. }) {
                assert_eq!(
                    (s.subscribed(), s.seq(), s.fault()),
                    (true, 50, None),
                    "reset did not complete"
                );
            } else {
                assert_eq!(s.fault(), Some(&Fault::ReplayGap));
            }
            assert!(
                matches!(s.rows().first().and_then(|row| row.first()), Some(Entry::History(item)) if item.text.as_deref() == Some("recovery")),
                "recovery history was not published"
            );
        }
        if self.scenario == Scenario::LoadEofClosed {
            assert!(self.client.store.load("s").is_some());
        }
        // A close whose success arrived leaves the session closed, so an
        // explicit load is admitted, even when a detach of the same opening
        // was confirmed first.
        if self.scenario == Scenario::DetachClose && self.closed.contains("s") {
            assert!(
                self.client.store.load("s").is_some(),
                "a confirmed close did not admit a load"
            );
        }
        assert!(
            self.client.session().uncertain_load().is_none(),
            "reconciliation did not settle"
        );
    }
}

fn explore(scenario: Scenario, order: &mut Vec<usize>) -> usize {
    let mut run = Schedule::new(scenario);
    for &step in order.iter() {
        run.apply(step);
    }
    let choices: Vec<_> = run
        .steps
        .iter()
        .enumerate()
        .filter_map(|(i, step)| match step.as_ref()? {
            // The submit reply is lost to the current connection. Deliver its
            // stale frame only after EOF to test old-connection retirement.
            Step::Reply {
                method: Method::ViewFormSubmit,
                connection,
                ..
            } if *connection == run.client.connection => None,
            _ => Some(i),
        })
        .collect();
    if choices.is_empty() {
        run.finish();
        return 1;
    }
    let limit = if matches!(
        scenario,
        Scenario::ViewSwitchEof | Scenario::AttachResetHistory { detach: true, .. }
    ) {
        10
    } else {
        9
    };
    assert!(
        order.len() < limit,
        "scenario exceeded {limit} steps: {scenario:?} {order:?}"
    );
    choices
        .into_iter()
        .map(|step| {
            order.push(step);
            let n = explore(scenario, order);
            order.pop();
            n
        })
        .sum()
}

#[test]
fn all_reply_and_notification_interleavings_preserve_operation_ownership() {
    use Scenario::*;
    for scenario in [
        AttachClose,
        AttachDetach,
        LoadList,
        PullHint,
        ForkClose,
        AttachResetHistory {
            detach: false,
            history: ResetHistory::Resume,
        },
        AttachResetHistory {
            detach: true,
            history: ResetHistory::Resume,
        },
        AttachResetHistory {
            detach: false,
            history: ResetHistory::Missing,
        },
        AttachResetHistory {
            detach: true,
            history: ResetHistory::Missing,
        },
        AttachResetHistory {
            detach: false,
            history: ResetHistory::ReusedJobHandle,
        },
        AttachResetHistory {
            detach: false,
            history: ResetHistory::ClosesDuringPull,
        },
        LoadEofOpen,
        LoadEofClosed,
        DetachClose,
        RecoveryHistory,
        ViewSwitchEof,
        SubmitEofReconnect,
    ] {
        let count = explore(scenario, &mut Vec::new());
        println!("{scenario:?}: {count} orderings");
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SubmitStep {
    Submit,
    Switch,
    Reopen,
    Reply,
    Update,
}

fn submit_switch_orderings(order: &mut Vec<SubmitStep>, ambiguous: bool, reopen: bool) -> usize {
    use SubmitStep::*;
    if order.len() == 4 + usize::from(reopen) {
        let mut client = settings::initialized();
        settings::create_other(&mut client);
        settings::ready_form(&mut client);
        let mut submit = None;
        let mut switched = false;
        let mut reopened = false;
        let mut succeeded = false;
        for step in order.iter() {
            match step {
                Submit => submit = Some(settings::start_submit(&mut client)),
                Switch => {
                    settings::switch_to_other_with_validation(&mut client);
                    switched = true;
                }
                Reopen => {
                    let level = if succeeded { "high" } else { "low" };
                    let read = settings::reopen_session(&mut client, level);
                    assert!(client.result(read, settings::form(level)).is_empty());
                    reopened = true;
                }
                Reply => {
                    let id = submit.unwrap();
                    let commands = if ambiguous {
                        settings::malformed_submit(&mut client, id)
                    } else {
                        client.result(id, json!({"reasoning":"high"}))
                    };
                    succeeded = !ambiguous;
                    if switched && !reopened {
                        assert!(
                            commands.is_empty(),
                            "late submit started work after switch: {order:?}: {commands:?}"
                        );
                    }
                    for command in commands {
                        let Command::Request { method, params } = &command else {
                            panic!("{command:?}")
                        };
                        assert_eq!(params["session_id"], "s");
                        let id = client.dispatch(&command);
                        match method {
                            Method::ViewForm => {
                                assert!(client.result(id, settings::form("high")).is_empty())
                            }
                            Method::SessionLiveState => {
                                assert!(client.result(id, minimal(2, 2)).is_empty())
                            }
                            _ => panic!("{command:?}"),
                        }
                    }
                }
                Update => {
                    let commands = client.notify("view/update", json!({"session_id":"s","view":1,"full":false,"rev":2,
                        "state":{"session":{"id":"s"},"rev":2,"model":{"chat":"fixture","reasoning":"high"}}}));
                    assert!(commands.is_empty());
                    assert_eq!(
                        client.store.view().unwrap().rev,
                        if switched { 1 } else { 2 }
                    );
                }
            }
            if succeeded {
                if client.store.selected_session() == Some("s") {
                    assert!(
                        matches!(client.store.submit_settings(), Err(Unavailable::NoDraft)),
                        "successful draft is offered again: {order:?} after {step:?}"
                    );
                }
                assert!(
                    client.session().settings().draft().is_none(),
                    "success left a live draft: {order:?} after {step:?}"
                );
            }
        }
        assert!(
            client
                .store
                .session("other")
                .unwrap()
                .settings()
                .error()
                .is_some()
        );
        return 1;
    }
    let mut count = 0;
    for step in [Submit, Switch, Reopen, Reply, Update] {
        if order.contains(&step)
            || (matches!(step, Switch | Reply) && !order.contains(&Submit))
            || (step == Reopen && (!reopen || !order.contains(&Switch)))
        {
            continue;
        }
        order.push(step);
        count += submit_switch_orderings(order, ambiguous, reopen);
        order.pop();
    }
    count
}

#[test]
fn submit_reply_and_view_update_cannot_cross_the_session_switch() {
    for reopen in [true, false] {
        for ambiguous in [false, true] {
            let count = submit_switch_orderings(&mut Vec::new(), ambiguous, reopen);
            assert_eq!(count, if reopen { 15 } else { 8 });
            println!("SubmitSwitch (reopen={reopen}, ambiguous={ambiguous}): {count} orderings");
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SubmissionOutcome {
    Replay,
    Accepted,
    RestartReopen,
    Refused,
    Unknown,
    UnknownThenEvent,
    Evicted,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum SubmissionStep {
    Eof,
    Reconnect,
    Attach,
    Load,
    Stale,
    SavedSend,
    Pull,
    Lookup,
    Consent,
    ResendReply,
    Event,
}

fn schedule_submission(outcome: SubmissionOutcome, order: &[SubmissionStep]) {
    use SubmissionOutcome::*;
    use SubmissionStep::*;
    let mut c = submission::open();
    let old = c.connection;
    let record = submission::persistence(
        c.store
            .send_input(submission::input(Method::RunPrompt, "prompt"))
            .unwrap(),
    );
    let input = c
        .store
        .submission_persisted(record.submission_id())
        .unwrap();
    let id = submission::submission_id(&input);
    let sent = c.dispatch(&input);
    let mut stale = Some(c.resolve(json!({"jsonrpc":"2.0","id":sent,"result":{"run_id":"r"}})));
    let mut attach = None;
    let mut load = None;
    let mut pull = None;
    let mut lookup = None;
    let mut resent = None;
    let mut transmitted = 1;
    // An evicted admission still happened, but no longer fences a duplicate.
    let mut admissions = usize::from(outcome == Evicted);
    let mut retained = HashMap::new();
    let mut forgotten = 0;
    let mut online = true;
    let mut admit = |command: &Command| {
        let (method, params) = command.request_parts().unwrap();
        let id = submission::submission_id(command);
        if let Some(body) = retained.insert(id.to_owned(), (method, params.clone())) {
            assert_eq!(
                body,
                (method, params.clone()),
                "ID reused with changed input"
            );
        } else {
            admissions += 1;
        }
    };
    if matches!(outcome, Replay | Accepted | RestartReopen) {
        admit(&input);
    }
    let event = |c: &mut Client| {
        c.event(
            1,
            "run.started",
            json!({"prompt_hash":"hash","trigger":"prompt","submission_id":id}),
        )
    };
    for step in order {
        let commands = match step {
            Eof => {
                c.store.disconnected(old);
                online = false;
                assert!(
                    matches!(c.session().submission().status(), Some(Status::Uncertain(u))
                    if (u.original_request, u.submission_id.as_str(), u.resolution) == (Some((old, sent)), id, Resolution::Unconfirmed))
                );
                vec![]
            }
            Reconnect => {
                if outcome == RestartReopen {
                    c = submission::restart(record.clone());
                }
                c.reconnect();
                let call = if outcome == RestartReopen {
                    let commands = c.initialize_features(true, None, true);
                    c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}))
                } else {
                    submission::reattach(&mut c)
                };
                attach = Some(call);
                online = true;
                if outcome == Replay {
                    assert!(event(&mut c).is_empty());
                }
                vec![]
            }
            Attach if outcome == RestartReopen => {
                let commands = c.error(attach.take().unwrap(), "session_not_found");
                assert!(
                    matches!(
                        c.session().submission().unresolved(id),
                        Some(Status::Uncertain(_))
                    ),
                    "attach miss settled a restored record before load: {order:?}"
                );
                commands
            }
            Attach => c.result(
                attach.take().unwrap(),
                attached(2, i64::from(outcome == Replay)),
            ),
            Load => c.result(load.take().unwrap(), info(1)),
            Stale => c.store.reply(old, stale.take().unwrap()),
            SavedSend => {
                if c.try_dispatch(&input).is_some() {
                    admit(&input);
                    panic!("stale prompt crossed reconnect: {outcome:?} {order:?}");
                }
                vec![]
            }
            Pull => c.result(
                pull.unwrap(),
                minimal(if outcome == RestartReopen { 1 } else { 2 }, 2),
            ),
            Lookup => {
                assert!(c.store.is_pending(c.connection, lookup.unwrap()));
                let result = match outcome {
                    Accepted | RestartReopen => json!({"status":"accepted","run_id":"r"}),
                    Refused => json!({"status":"refused","error_code":"invalid_params"}),
                    Unknown | UnknownThenEvent | Evicted => json!({"status":"unknown"}),
                    Replay => unreachable!(),
                };
                c.result(lookup.take().unwrap(), result)
            }
            Consent => {
                let retry = c.store.resend_input("s", id);
                if matches!(
                    c.session().submission().status(),
                    Some(Status::Accepted { .. })
                ) {
                    assert!(retry.is_err());
                } else {
                    let retry = retry.unwrap();
                    assert_eq!(submission::submission_id(&retry), id);
                    transmitted += 1;
                    admit(&retry);
                    resent = Some(c.dispatch(&retry));
                }
                vec![]
            }
            ResendReply => resent
                .take()
                .map(|call| c.result(call, json!({"run_id":"r"})))
                .unwrap_or_default(),
            Event => {
                admit(&input);
                event(&mut c)
            }
        };
        for command in &commands {
            if let Command::SubmissionEffect(derby_state::submission::Effect::ForgetSubmission(
                found,
            )) = command
            {
                assert_eq!(found, id);
                forgotten += 1;
                continue;
            }
            let (method, params) = command
                .request_parts()
                .unwrap_or_else(|| panic!("unexpected {command:?}"));
            match method {
                Method::SessionLoad => {
                    assert_eq!((outcome, *step), (RestartReopen, Attach));
                    assert!(load.is_none());
                    load = Some(c.dispatch(command));
                }
                Method::SessionLiveState => {
                    assert!(pull.is_none());
                    pull = Some(c.dispatch(command));
                }
                Method::SessionSubmission => {
                    assert_eq!(
                        *step,
                        if outcome == RestartReopen {
                            Load
                        } else {
                            Attach
                        }
                    );
                    assert_ne!(outcome, Replay, "replay had the receipt");
                    assert_eq!(params, &json!({"session_id":"s","submission_id":id}));
                    assert!(lookup.is_none());
                    lookup = Some(c.dispatch(command));
                }
                Method::RunPrompt | Method::RunMessage => {
                    panic!("automatic resend without consent: {outcome:?} {order:?} after {step:?}")
                }
                _ => panic!("unexpected {command:?}"),
            }
        }
        if let Some(Status::Uncertain(u)) = c.session().submission().status() {
            assert_eq!(u.submission_id, id);
            assert_eq!(
                c.session().submission().draft().unwrap().submission_id(),
                id
            );
        }
        assert_submission_progress(
            &c,
            id,
            online,
            [attach, load, lookup, resent],
            (*step, order),
        );
        assert!(forgotten <= 1, "multiple settlement effects: {order:?}");
    }
    assert_eq!(
        admissions,
        usize::from(outcome != Refused),
        "duplicate admission: {outcome:?} {order:?}"
    );
    assert!((1..=2).contains(&transmitted));
    assert_eq!(forgotten, usize::from(outcome != Evicted));
    if outcome == Evicted {
        assert_eq!(transmitted, 1);
        assert!(
            matches!(c.session().submission().unresolved(id), Some(Status::Uncertain(u)) if u.resolution == Resolution::Unknown)
        );
    } else if outcome == Refused {
        assert_eq!(
            c.session().submission().status(),
            Some(Status::Refused(Refusal::InvalidParams))
        );
        assert_eq!(
            c.session().submission().draft().unwrap().submission_id(),
            id
        );
    } else {
        assert_eq!(
            c.session().submission().status(),
            Some(Status::Accepted {
                submission_id: id.into(),
                acceptance: Acceptance::Prompt { run_id: "r".into() },
            })
        );
        assert!(c.session().submission().draft().is_none());
    }
}

fn submission_orderings(outcome: SubmissionOutcome, order: &mut Vec<SubmissionStep>) -> usize {
    use SubmissionOutcome::*;
    use SubmissionStep::*;
    let opened = if outcome == RestartReopen {
        Load
    } else {
        Attach
    };
    let mut choices = vec![
        (Eof, None),
        (Reconnect, Some(Eof)),
        (Stale, Some(Eof)),
        (Attach, Some(Reconnect)),
        (Pull, Some(opened)),
    ];
    if outcome == RestartReopen {
        choices.push((Load, Some(Attach)));
    }
    if outcome != Replay {
        choices.push((Lookup, Some(opened)));
    }
    if matches!(outcome, Unknown | UnknownThenEvent) {
        choices.extend([(Consent, Some(Lookup)), (ResendReply, Some(Consent))]);
    }
    if outcome == UnknownThenEvent {
        choices.push((Event, Some(Attach)));
    }
    if outcome == Evicted {
        choices.push((SavedSend, Some(Attach)));
    }
    if order.len() == choices.len() {
        schedule_submission(outcome, order);
        return 1;
    }
    choices
        .into_iter()
        .filter(|(step, after)| {
            !order.contains(step) && after.is_none_or(|after| order.contains(&after))
        })
        .map(|(step, _)| step)
        .collect::<Vec<_>>()
        .into_iter()
        .map(|step| {
            order.push(step);
            let count = submission_orderings(outcome, order);
            order.pop();
            count
        })
        .sum()
}

#[test]
fn lost_prompt_orderings_never_admit_twice_or_resend_without_consent() {
    use SubmissionOutcome::*;
    for (outcome, expected) in [
        (Replay, 4),
        (Accepted, 10),
        (RestartReopen, 12),
        (Refused, 10),
        (Unknown, 28),
        (UnknownThenEvent, 160),
        (Evicted, 36),
    ] {
        let count = submission_orderings(outcome, &mut Vec::new());
        println!("InputSubmission {outcome:?}: {count} orderings");
        assert_eq!(count, expected);
    }
}

fn assert_submission_progress(
    c: &Client,
    id: &str,
    online: bool,
    calls: impl IntoIterator<Item = Option<RequestId>>,
    at: impl std::fmt::Debug,
) {
    let active = calls
        .into_iter()
        .flatten()
        .filter(|&call| c.store.is_pending(c.connection, call))
        .count();
    match c.session().submission().unresolved(id) {
        Some(Status::Sending) => assert_eq!(active, 1, "unowned send: {at:?}"),
        Some(Status::Uncertain(u)) if u.resolution == Resolution::Unconfirmed && online => {
            assert_eq!(active, 1, "stranded or multiply owned submission: {at:?}");
        }
        Some(Status::Uncertain(u))
            if matches!(
                u.resolution,
                Resolution::Unknown | Resolution::SessionMissing
            ) =>
        {
            assert_eq!(active, 0, "record should wait for the user: {at:?}");
        }
        // Offline recovery waits for initialization. Persisting and Ready wait at the
        // host boundary; neither authorizes an already-bound send.
        _ => assert!(active <= 1, "multiple active operations: {at:?}"),
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum RecoveryStep {
    Disconnect,
    Reconnect,
    Miss,
    LoseLoad,
    Reconcile,
    ReconcileMiss,
    Load,
    ShutdownLoad,
    Refusal,
    Open,
    Lookup,
    SendResult,
    Tick,
    NewDraft,
}

fn schedule_recovery(refusal: Option<&str>, dropped: bool, order: &[RecoveryStep]) {
    use RecoveryStep::*;
    use derby_state::{
        actions::{Actions, Refusal as RouteRefusal},
        submission::{Effect, Unavailable},
    };
    let mut c = super::submission_recovery::open_live();
    let actions = Actions::new().unwrap();
    let record = submission::persistence(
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
    let original = c.store.submission_persisted(id).unwrap();
    let start = c.connection;
    let mut online = true;
    let mut send = (!dropped).then(|| c.dispatch(&original));
    let mut transmissions = usize::from(!dropped);
    let mut accepted = 0;
    let mut attach = None;
    let mut load = None;
    let mut lookup = None;
    let mut forgotten = 0;

    for &step in order {
        let commands = match step {
            Disconnect | LoseLoad => {
                c.reconnect();
                online = false;
                (send, attach, load, lookup) = (None, None, None, None);
                vec![]
            }
            Reconnect | Reconcile => {
                online = true;
                c.initialize_features(true, None, true)
            }
            Miss | ReconcileMiss => c.error(attach.take().unwrap(), "session_not_found"),
            Load => c.result(load.take().unwrap(), info(2)),
            ShutdownLoad => {
                let call = load.take().unwrap();
                let reply = c.resolve(json!({"jsonrpc":"2.0","id":call,"error":{
                    "code":-32000,"message":"hub is closing","data":{"code":"session_not_found"}}}));
                c.store.reply(c.connection, reply)
            }
            Open => c.result(attach.take().unwrap(), attached(2, 0)),
            Refusal => c.error(send.take().unwrap(), refusal.unwrap()),
            SendResult => {
                accepted += 1;
                c.result(send.take().unwrap(), json!({"run_id":"r"}))
            }
            Lookup => c.result(lookup.take().unwrap(), json!({"status":"unknown"})),
            Tick if dropped && c.connection == start => {
                let offer = c.store.retry_due(c.connection);
                assert_eq!(offer.len(), 1);
                assert_eq!(submission::submission_id(&offer[0]), id);
                vec![]
            }
            Tick => c.store.retry_due(c.connection),
            NewDraft => {
                match actions.route(
                    &mut c.store,
                    "s",
                    None,
                    "prompt.submit",
                    &json!({"text":"two"}),
                ) {
                    Ok(command) => {
                        let draft = submission::persistence(command);
                        assert_ne!(draft.submission_id(), id);
                        assert!(matches!(
                            c.store.discard_submission("s", draft.submission_id()),
                            Ok(Command::SubmissionEffect(Effect::ForgetSubmission(_)))
                        ));
                    }
                    Err(RouteRefusal::Submission(Unavailable::Sending)) => assert!(
                        matches!(
                            c.session().submission().unresolved(id),
                            Some(Status::Sending | Status::Persisting)
                        ),
                        "prompt.submit refused without a live send or persistence ack: {order:?}"
                    ),
                    Err(
                        RouteRefusal::Disabled { .. }
                        | RouteRefusal::Submission(
                            Unavailable::NotAttached | Unavailable::Unsupported,
                        ),
                    ) if !c.session().subscribed() => {}
                    other => panic!("a changed draft was wedged: {other:?} ({order:?})"),
                }
                vec![]
            }
        };
        for command in commands {
            if let Command::SubmissionEffect(Effect::ForgetSubmission(found)) = command {
                assert_eq!(found, id);
                forgotten += 1;
                continue;
            }
            match command.request_parts().unwrap().0 {
                Method::SessionAttach => assert!(attach.replace(c.dispatch(&command)).is_none()),
                Method::SessionLoad => assert!(load.replace(c.dispatch(&command)).is_none()),
                Method::SessionSubmission => {
                    assert_eq!(submission::submission_id(&command), id);
                    assert!(lookup.replace(c.dispatch(&command)).is_none());
                }
                Method::SessionLiveState => {
                    let call = c.dispatch(&command);
                    let state = json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"open","session":{"id":"s"}}});
                    assert!(c.result(call, state).is_empty());
                }
                Method::RunPrompt => {
                    assert!(
                        dropped && step == Open,
                        "automatic retry: {step:?} {order:?}"
                    );
                    assert_eq!(submission::submission_id(&command), id);
                    transmissions += 1;
                    assert!(send.replace(c.dispatch(&command)).is_none());
                    assert!(c.try_dispatch(&original).is_none());
                }
                _ => panic!("unexpected {command:?}"),
            }
        }
        assert_submission_progress(&c, id, online, [attach, load, lookup, send], (step, order));
        assert_eq!(
            c.session().submission().unresolved(id).is_none(),
            forgotten == 1
        );
        assert!(transmissions <= 1 && accepted <= 1 && forgotten <= accepted);
    }
    assert_eq!(
        (transmissions, accepted, forgotten),
        (1, usize::from(dropped), usize::from(dropped))
    );
}

#[test]
fn submission_resolver_orderings_never_strand_or_wedge() {
    use RecoveryStep::*;
    let misses = &[Disconnect, Reconnect, Miss, Load, Lookup][..];
    let lost_load = &[
        Disconnect,
        Reconnect,
        Miss,
        LoseLoad,
        Reconcile,
        ReconcileMiss,
        Load,
        Lookup,
    ][..];
    let dropped_send = &[Disconnect, Reconnect, Open, SendResult][..];
    let refusal = &[Refusal, Lookup][..];
    for (name, main, code, expected) in [
        ("NonRestoredMiss", misses, None, 42),
        (
            "ShutdownLoad",
            &[Disconnect, Reconnect, Miss, ShutdownLoad][..],
            None,
            30,
        ),
        ("LostLoad", lost_load, None, 90),
        ("DroppedRouteReconnect", dropped_send, None, 30),
        ("Busy", refusal, Some("busy"), 12),
        ("SessionNotFound", refusal, Some("session_not_found"), 12),
        ("NotRunning", refusal, Some("not_running"), 12),
        ("InvalidParams", refusal, Some("invalid_params"), 12),
    ] {
        let mut count = 0;
        for i in 0..=main.len() {
            let mut prefix = main.to_vec();
            prefix.insert(i, Tick);
            for j in 0..=prefix.len() {
                let mut order = prefix.clone();
                order.insert(j, NewDraft);
                schedule_recovery(code, main == dropped_send, &order);
                count += 1;
            }
        }
        println!("SubmissionResolver {name}: {count} orderings");
        assert_eq!(count, expected);
    }
}

#[test]
fn identical_input_is_fenced_before_and_after_persistence_ack() {
    use derby_state::submission::Unavailable;
    let input = || Command::Request {
        method: Method::RunPrompt,
        params: json!({"session_id":"s","text":"one"}),
    };
    for ack_first in [false, true] {
        let mut c = super::submission_recovery::open_live();
        let record = submission::persistence(c.store.send_input(input()).unwrap());
        let id = record.submission_id();
        if ack_first {
            assert!(c.store.submission_persisted(id).is_some());
        }
        assert_eq!(
            c.store.send_input(input()).unwrap_err(),
            Unavailable::Uncertain,
            "ack_first={ack_first}"
        );
        assert_eq!(c.session().submission().unresolved_records().count(), 1);
    }
    println!("SubmissionJournal IdenticalInput: 2 orderings");
}
