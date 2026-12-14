use super::*;
use derby_state::Store;
use derby_wire::Method;
use serde_json::{Value, json};
use std::{
    cell::{Cell, RefCell},
    rc::Rc,
};

#[derive(Default)]
struct Socket {
    inboxes: Vec<Inbox>,
    sent: Vec<Vec<Outbound>>,
    writer: bool,
    closes: usize,
}

#[derive(Clone, Default)]
struct Fake(Rc<RefCell<Socket>>);

impl Fake {
    fn inbox(&self) -> Inbox {
        self.0.borrow().inboxes.last().unwrap().clone()
    }
    fn put(&self, value: Value) {
        assert!(self.inbox().push(Inbound::Text(value.to_string())));
    }
    fn init(&self, result: Value) {
        self.put(json!({"jsonrpc":"2.0", "id":1,"result":result}));
    }
    fn opened(&self) {
        assert!(self.inbox().push(Inbound::Opened));
    }
    fn attempts(&self) -> usize {
        self.0.borrow().inboxes.len()
    }
    fn writer(&self, enabled: bool) {
        self.0.borrow_mut().writer = enabled;
    }
    fn frames(&self) -> Vec<Value> {
        self.0
            .borrow()
            .sent
            .last()
            .unwrap()
            .iter()
            .filter_map(|frame| match frame {
                Outbound::Text(text) => Some(serde_json::from_str(text).unwrap()),
                Outbound::Ping(_) => None,
            })
            .collect()
    }
}

impl Link for Fake {
    fn open(&mut self, inbox: Inbox) -> Result<(), Failure> {
        assert!(inbox.push(Inbound::Upgrading));
        let mut s = self.0.borrow_mut();
        s.inboxes.push(inbox);
        s.sent.push(vec![]);
        s.writer = true;
        Ok(())
    }
    fn writable(&self) -> bool {
        self.0.borrow().writer
    }
    fn send(&mut self, frame: Outbound) -> Result<(), Failure> {
        self.0.borrow_mut().sent.last_mut().unwrap().push(frame);
        Ok(())
    }
    fn close(&mut self) {
        self.0.borrow_mut().closes += 1;
    }
    fn supports_ping(&self) -> bool {
        true
    }
}

type TestDriver = Driver<Fake, Box<dyn Fn() -> Duration>, Box<dyn FnMut() -> u64>>;

struct Test {
    socket: Fake,
    driver: TestDriver,
    now: Rc<Cell<Duration>>,
    rng: Rc<Cell<u64>>,
}

fn ms(n: u64) -> Duration {
    Duration::from_millis(n)
}

impl Test {
    fn new(capacity: usize) -> Self {
        Self::with_store(capacity, Store::default())
    }

    fn with_store(capacity: usize, store: Store) -> Self {
        let now = Rc::new(Cell::new(Duration::ZERO));
        let rng = Rc::new(Cell::new(u64::MAX));
        let clock = now.clone();
        let random = rng.clone();
        let socket = Fake::default();
        let driver = Driver::new(
            socket.clone(),
            store,
            Timing {
                handshake: ms(500),
                backoff_base: ms(10),
                backoff_cap: ms(30),
                idle: ms(1000),
                pong: ms(40),
            },
            NonZeroUsize::new(capacity).unwrap(),
            Box::new(move || clock.get()) as Box<dyn Fn() -> Duration>,
            Box::new(move || random.get()) as Box<dyn FnMut() -> u64>,
        );
        Self {
            socket,
            driver,
            now,
            rng,
        }
    }
    fn pump(&mut self) {
        self.driver.pump();
    }
    fn attach(&mut self) {
        self.socket.opened();
        self.pump();
        self.socket.init(json!({"protocol_version":1,
            "build":{"name":"fake","version":"1","poo_version":"v0.27.0"},
            "capabilities":{"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
            "models":{}}));
        self.pump();
        assert!(
            matches!(self.driver.state(), State::Attached { .. }),
            "{:?}",
            self.driver.state()
        );
    }
    fn fail(&mut self, cause: Failure) {
        self.socket.inbox().fail(cause);
        self.pump();
    }
    fn advance(&mut self) {
        let timer = self.driver.state().timer().unwrap();
        self.now.set(timer.due);
        self.pump();
    }
}

#[test]
fn backoff_jitters_within_an_exponential_cap_and_old_timer_cannot_dial() {
    let mut t = Test::new(8);
    t.pump();
    let stale = t.driver.state().timer().unwrap();
    for (sample, delay) in [
        (u64::MAX, ms(10)),
        (1 << 63, ms(10)),
        (u64::MAX, ms(30)),
        (0, ms(0)),
    ] {
        t.rng.set(sample);
        t.fail(Failure::Transport("test".into()));
        let now = t.now.get();
        assert_eq!(t.driver.state().timer().unwrap().due - now, delay);
        t.advance();
        let attempts = t.socket.attempts();
        t.now.set(stale.due.max(t.now.get()));
        t.driver.wake(stale);
        assert_eq!(t.socket.attempts(), attempts);
        assert!(matches!(t.driver.state(), State::Connecting(_)));
    }
    assert_eq!(t.socket.attempts(), 5);
}

#[test]
fn upgrade_and_identity_refusals_are_terminal() {
    for reason in [
        Refusal::Http(401),
        Refusal::Http(403),
        Refusal::Http(404),
        Refusal::PolicyClose {
            code: 1008,
            reason: "test owner".into(),
        },
    ] {
        let mut t = Test::new(4);
        t.pump();
        if matches!(reason, Refusal::PolicyClose { .. }) {
            t.socket.opened();
            t.pump();
        }
        let stale = t.driver.state().timer().unwrap();
        t.fail(Failure::Refused(reason.clone()));
        t.now.set(ms(90_000));
        t.driver.wake(stale);
        t.pump();
        assert_eq!(*t.driver.state(), State::Refused { reason });
        assert_eq!(t.socket.attempts(), 1);
    }
}

#[test]
fn unsupported_initialize_result_or_error_is_terminal() {
    for version in [Some(2), None] {
        let mut t = Test::new(4);
        t.pump();
        t.socket.opened();
        t.pump();
        if let Some(version) = version {
            t.socket.init(json!({"protocol_version":version}));
        } else {
            t.socket.put(json!({"jsonrpc":"2.0", "id":1, "error":{"code":-32001,"message":"no match", "data":{"code":"protocol_version_unsupported"}}}));
        }
        t.fail(Failure::Transport(
            "peer closed after the initialize reply".into(),
        ));
        assert_eq!(*t.driver.state(), State::Unsupported { received: version });
        t.now.set(ms(90_000));
        t.pump();
        assert_eq!(t.socket.attempts(), 1);
    }
}

#[test]
fn full_outbound_returns_busy_without_registering_or_mutating() {
    let mut t = Test::new(1);
    t.pump();
    t.attach();
    t.socket.writer(false);
    assert_eq!(
        t.driver.request(Method::RunCancel, json!({})).unwrap_err(),
        SubmitError::Busy
    );
    assert_eq!(
        t.driver
            .dispatch(|_, _| -> ((), Vec<_>) { panic!("busy must not execute store action") }),
        Err(SubmitError::Busy)
    );
    assert_eq!(t.socket.frames().len(), 1);
    t.socket.writer(true);
    let ticket = t.driver.request(Method::RunCancel, json!({})).unwrap();
    assert_eq!(serde_json::to_value(ticket.id).unwrap(), 2);
    assert_eq!(t.socket.frames().len(), 2);
}

#[test]
fn inbound_overflow_drains_confirmed_replies_and_reconnects() {
    let mut t = Test::new(1);
    t.pump();
    t.attach();
    let ticket = t.driver.request(Method::RunCancel, json!({})).unwrap();
    t.socket
        .put(json!({"jsonrpc":"2.0","id":ticket.id,"result":{}}));
    let old = t.socket.inbox();
    assert!(!old.push(Inbound::Activity));
    t.pump();
    assert!(matches!(
        ticket.result.try_recv().unwrap(),
        Ok(derby_wire::CallResult::RunCancel(_))
    ));
    assert!(matches!(
        t.driver.state(),
        State::BackingOff {
            cause: Failure::Overflow,
            ..
        }
    ));
    t.advance();
    assert!(!old.push(Inbound::Opened));
    t.attach();
    assert_eq!(t.socket.attempts(), 2);
}

#[test]
fn only_the_matching_pong_extends_an_idle_connection() {
    let mut t = Test::new(4);
    t.pump();
    t.attach();
    t.advance();
    t.pump();
    let token = match t.socket.0.borrow().sent.last().unwrap().last().unwrap() {
        Outbound::Ping(token) => *token,
        frame => panic!("expected ping, got {frame:?}"),
    };
    assert!(t.socket.inbox().push(Inbound::Pong(token)));
    t.pump();
    assert!(matches!(
        t.driver.state(),
        State::Attached {
            keepalive: Keepalive::Idle(_),
            ..
        }
    ));
    t.advance();
    t.pump();
    assert!(t.socket.inbox().push(Inbound::Pong(token)));
    assert!(t.socket.inbox().push(Inbound::Activity));
    t.advance();
    assert!(matches!(
        t.driver.state(),
        State::BackingOff {
            cause: Failure::MissedPong,
            ..
        }
    ));
}

#[test]
fn uncertain_write_completes_once_and_is_not_resent_after_reconnect() {
    let mut t = Test::new(4);
    t.pump();
    t.attach();
    let ticket = t
        .driver
        .request(Method::RunCancel, json!({"session_id":"s","run_id":"r"}))
        .unwrap();
    assert_eq!(t.socket.frames()[1]["method"], "run/cancel");
    t.fail(Failure::Transport("dropped".into()));
    assert!(matches!(
        ticket.result.try_recv().unwrap(),
        Err(CallError::Disconnected(_))
    ));
    assert_eq!(
        ticket.result.try_recv().unwrap_err(),
        std::sync::mpsc::TryRecvError::Disconnected
    );
    let sent_before_loss = t.socket.frames();
    assert_eq!(
        t.driver.request(Method::RunCancel, json!({})).unwrap_err(),
        SubmitError::NotAttached
    );
    t.pump();
    assert_eq!(t.socket.frames(), sent_before_loss);
    t.advance();
    t.attach();
    assert_ne!(t.driver.connection(), Some(ticket.connection));
    assert_eq!(t.socket.frames().len(), 1);
    assert_eq!(t.socket.frames()[0]["method"], "poo/initialize");
}
#[test]
fn already_queued_pong_survives_an_expired_wake() {
    let mut t = Test::new(128);
    t.pump();
    t.attach();
    t.advance();
    t.pump();
    let token = match t.socket.0.borrow().sent.last().unwrap().last().unwrap() {
        Outbound::Ping(token) => *token,
        _ => panic!("expected ping"),
    };
    for _ in 0..64 {
        assert!(t.socket.inbox().push(Inbound::Activity));
    }
    let ticket = t.driver.request(Method::RunCancel, json!({})).unwrap();
    t.socket
        .put(json!({"jsonrpc":"2.0","id":ticket.id,"result":{}}));
    assert!(t.socket.inbox().push(Inbound::Pong(token)));
    let timer = t.driver.state().timer().unwrap();
    t.now.set(timer.due);
    t.driver.wake(timer);
    assert!(
        matches!(
            t.driver.state(),
            State::Attached {
                keepalive: Keepalive::Idle(_),
                ..
            }
        ),
        "{:?}",
        t.driver.state()
    );
    assert!(matches!(
        ticket.result.try_recv().unwrap(),
        Ok(derby_wire::CallResult::RunCancel(_))
    ));
}

#[test]
fn overflow_triggering_reply_is_preserved() {
    let mut t = Test::new(1);
    t.pump();
    t.attach();
    let ticket = t.driver.request(Method::RunCancel, json!({})).unwrap();
    assert!(t.socket.inbox().push(Inbound::Activity));
    assert!(!t.socket.inbox().push(Inbound::Text(
        json!({"jsonrpc":"2.0","id":ticket.id,"result":{}}).to_string()
    )));
    assert!(!t.socket.inbox().push(Inbound::Text("too late".into())));
    t.pump();
    assert!(matches!(
        ticket.result.try_recv().unwrap(),
        Ok(derby_wire::CallResult::RunCancel(_))
    ));
    assert!(matches!(
        t.driver.state(),
        State::BackingOff {
            cause: Failure::Overflow,
            ..
        }
    ));
}

#[test]
fn attach_error_does_not_reset_backoff() {
    let mut t = Test::new(8);
    let initialize = || {
        json!({"protocol_version":1,
        "build":{"name":"fake","version":"1","poo_version":"v0.27.0"},
        "capabilities":{"attach":true,"live_state":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
        "models":{}})
    };
    t.pump();
    t.socket.opened();
    t.pump();
    t.socket.init(initialize());
    t.pump();
    let create = t.driver.request(Method::SessionCreate, json!({})).unwrap();
    t.socket
        .put(json!({"jsonrpc":"2.0","id":create.id,"result":{
            "session_id":"s","opening":1,"mode":"durable","models":{"chat":"fixture"}
        }}));
    t.pump();
    assert!(t.driver.store().session("s").unwrap().subscribed());
    t.fail(Failure::Transport("first loss".into()));
    t.advance();
    t.socket.opened();
    t.pump();
    t.socket.init(initialize());
    t.pump();
    let outbound = t.socket.frames();
    let attach = outbound
        .iter()
        .find(|f| f["method"] == "session/attach")
        .unwrap();
    t.socket.put(
        json!({"jsonrpc":"2.0","id":attach["id"],"error":{"code":-32603,"message":"transient"}}),
    );
    t.pump();
    assert!(!t.driver.store().session("s").unwrap().subscribed());
    t.fail(Failure::Transport("second loss".into()));
    assert_eq!(t.driver.state().timer().unwrap().due - t.now.get(), ms(20));
}

#[test]
fn failure_drain_forgets_reconciled_submissions() {
    drain_reconcile(|t| t.fail(Failure::Transport("lost during reconcile".into())));
}

#[test]
fn stop_drain_forgets_reconciled_submissions() {
    drain_reconcile(|t| {
        t.driver.stop();
        assert_eq!(*t.driver.state(), State::Stopped);
    });
}

fn drain_reconcile(retire: impl Fn(&mut Test)) {
    use derby_state::submission::{Acceptance, Effect, Status};

    for replay in [true, false] {
        let mut store = Store::default();
        let record = serde_json::from_value(json!({
            "submission_id":"lost-prompt","kind":"prompt","params":{"session_id":"s","text":"one"}
        }))
        .unwrap();
        store.restore_submissions([record]).unwrap();
        let mut t = Test::with_store(8, store);
        t.socket.opened();
        t.pump();
        t.socket.init(json!({"protocol_version":1,
            "build":{"name":"fake","version":"1","poo_version":"v0.27.3"},
            "capabilities":{"attach":true,"live_state":true,"input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
            "models":{}}));
        t.pump();
        let frames = t.socket.frames();
        let attach = frames
            .iter()
            .find(|f| f["method"] == "session/attach")
            .unwrap();
        if replay {
            t.socket.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"run.started","session_id":"s","run_id":"r","seq":1,"prompt_hash":"h","trigger":"prompt","submission_id":"lost-prompt"}}));
        }
        t.socket.put(json!({"jsonrpc":"2.0","id":attach["id"],"result":{"session_id":"s","opening":1,"replayed":i64::from(replay)}}));
        if !replay {
            t.pump();
            let frames = t.socket.frames();
            let lookup = frames
                .iter()
                .find(|f| f["method"] == "session/submission")
                .unwrap();
            t.socket.put(json!({"jsonrpc":"2.0","id":lookup["id"],"result":{"status":"accepted","run_id":"r"}}));
        }
        let sent = t.socket.frames();
        retire(&mut t);
        assert_eq!(t.socket.frames(), sent, "sealed reconcile issued a request");
        assert_eq!(
            t.driver.store().session("s").unwrap().submission().status(),
            Some(Status::Accepted {
                submission_id: "lost-prompt".into(),
                acceptance: Acceptance::Prompt { run_id: "r".into() },
            })
        );
        assert_eq!(
            t.driver.take_submission_effects(),
            [Effect::ForgetSubmission("lost-prompt".into())],
            "replay={replay}"
        );
        if matches!(t.driver.state(), State::BackingOff { .. }) {
            t.advance();
            t.socket.opened();
            t.pump();
            let frames = t.socket.frames();
            assert_eq!(frames.len(), 1, "old commands escaped onto the next socket");
            assert_eq!(frames[0]["method"], "poo/initialize");
        }
    }
}

#[test]
fn generic_request_rejects_input_methods_without_sending() {
    let mut t = Test::new(4);
    t.attach();
    let sent = t.socket.frames();
    for method in [Method::RunPrompt, Method::RunMessage] {
        for params in [
            json!({"session_id":"s","text":"one"}),
            json!({"session_id":"s","text":"one","submission_id":"unchecked"}),
        ] {
            assert_eq!(
                t.driver.request(method, params).unwrap_err(),
                SubmitError::ManagedMethod
            );
        }
    }
    assert_eq!(t.socket.frames(), sent);
    assert!(t.driver.take_submission_effects().is_empty());
}

#[test]
fn dispatch_rejects_unjournaled_input_without_sending() {
    use derby_state::Command;
    let mut t = Test::new(4);
    t.attach();
    let sent = t.socket.frames();
    for method in [Method::RunPrompt, Method::RunMessage] {
        for params in [
            json!({"session_id":"s","text":"one"}),
            json!({"session_id":"s","text":"one","submission_id":"unchecked"}),
        ] {
            assert_eq!(
                t.driver
                    .dispatch(|_, _| ((), vec![Command::Request { method, params }])),
                Err(SubmitError::ManagedMethod)
            );
        }
    }
    assert_eq!(t.socket.frames(), sent);
    assert!(t.driver.take_submission_effects().is_empty());
}

#[test]
fn input_intents_persist_before_sending_exactly_one_frame() {
    use derby_state::{actions::Actions, submission::Effect};
    let actions = Actions::new().unwrap();
    for (intent, method, admission, run, args) in [
        (
            "prompt.submit",
            Method::RunPrompt,
            "open",
            json!(null),
            json!({"text":"one"}),
        ),
        (
            "run.steer",
            Method::RunMessage,
            "busy",
            json!({"id":"r","phase":"active"}),
            json!({"text":"one","mode":"interrupt"}),
        ),
    ] {
        let mut t = Test::new(8);
        t.socket.opened();
        t.pump();
        t.socket.init(json!({"protocol_version":1,
            "build":{"name":"fake","version":"1","poo_version":"v0.27.3"},
            "capabilities":{"attach":true,"live_state":true,"input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
            "models":{}}));
        t.pump();
        let create = t.driver.request(Method::SessionCreate, json!({})).unwrap();
        t.socket.put(json!({"jsonrpc":"2.0","id":create.id,"result":{"session_id":"s","opening":1,"mode":"durable","models":{"chat":"fixture"}}}));
        t.pump();
        let frames = t.socket.frames();
        let pull = frames.last().unwrap();
        assert_eq!(pull["method"], "session/live_state");
        let mut state =
            json!({"rev":1,"truncated":true,"admission":admission,"session":{"id":"s"}});
        if !run.is_null() {
            state["run"] = run;
        }
        t.socket
            .put(json!({"jsonrpc":"2.0","id":pull["id"],"result":{"opening":1,"state":state}}));
        t.pump();
        let prior = t.socket.frames();
        t.driver
            .dispatch(|s, _| {
                (
                    (),
                    vec![actions.route(s, "s", None, intent, &args).unwrap()],
                )
            })
            .unwrap();
        assert_eq!(
            t.socket.frames(),
            prior,
            "{intent} sent before the journal acknowledgment"
        );
        let [effect]: [_; 1] = t.driver.take_submission_effects().try_into().unwrap();
        let Effect::PersistSubmission(record) = effect else {
            panic!("{intent} did not persist the input");
        };
        let id = record.submission_id();
        assert!(!id.is_empty());
        if intent == "prompt.submit" {
            t.driver
                .dispatch(|store, _| {
                    assert!(store.submission_persisted(id).is_some());
                    ((), vec![])
                })
                .unwrap();
            assert_eq!(t.socket.frames(), prior, "host dropped the Ready command");
        } else {
            t.driver.submission_persisted(id);
        }
        t.driver.submission_persisted(id);
        t.pump();
        t.pump();
        let frames = t.socket.frames();
        let [frame] = &frames[prior.len()..] else {
            panic!("{intent} did not send exactly one frame: {frames:?}");
        };
        assert_eq!(frame["method"], method.name());
        assert_eq!(frame["params"]["session_id"], "s");
        assert_eq!(frame["params"]["text"], args["text"]);
        assert_eq!(frame["params"]["mode"], args["mode"]);
        assert_eq!(frame["params"]["submission_id"], id);
    }
}

#[test]
fn stale_submission_command_does_not_cross_reconnect() {
    use derby_state::{
        Command,
        submission::{Effect, Resolution, Status},
    };
    for replay in [true, false] {
        let mut t = Test::new(8);
        let initialize = || {
            json!({"protocol_version":1,
            "build":{"name":"fake","version":"1","poo_version":"v0.27.3"},
            "capabilities":{"attach":true,"live_state":true,"input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
            "models":{}})
        };
        t.pump();
        t.socket.opened();
        t.pump();
        t.socket.init(initialize());
        t.pump();
        let create = t.driver.request(Method::SessionCreate, json!({})).unwrap();
        t.socket.put(json!({"jsonrpc":"2.0","id":create.id,"result":{"session_id":"s","opening":1,"mode":"durable","models":{"chat":"fixture"}}}));
        t.pump();
        t.driver
            .dispatch(|s, _| {
                (
                    (),
                    vec![
                        s.send_input(Command::Request {
                            method: Method::RunPrompt,
                            params: json!({"session_id":"s","text":"one"}),
                        })
                        .unwrap(),
                    ],
                )
            })
            .unwrap();
        assert!(
            !t.socket
                .frames()
                .iter()
                .any(|f| f["method"] == "run/prompt"),
            "sent before persistence"
        );
        let [effect]: [_; 1] = t.driver.take_submission_effects().try_into().unwrap();
        let Effect::PersistSubmission(record) = effect else {
            panic!("expected persistence");
        };
        let id = record.submission_id();
        let stale = t
            .driver
            .dispatch(|s, _| {
                let command = s.submission_persisted(id).unwrap();
                let Command::Submission(request) = &command else {
                    unreachable!()
                };
                (Command::Submission(request.clone()), vec![command])
            })
            .unwrap();
        assert_eq!(
            t.socket
                .frames()
                .iter()
                .filter(|f| f["method"] == "run/prompt")
                .count(),
            1
        );
        t.fail(Failure::Transport("lost ack".into()));
        t.advance();
        t.socket.opened();
        t.pump();
        t.socket.init(initialize());
        t.pump();
        let frames = t.socket.frames();
        let attach = frames
            .iter()
            .find(|f| f["method"] == "session/attach")
            .unwrap();
        if replay {
            t.socket.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"run.started","session_id":"s","run_id":"r","seq":1,"prompt_hash":"h","trigger":"prompt","submission_id":id}}));
        }
        t.socket.put(json!({"jsonrpc":"2.0","id":attach["id"],"result":{"session_id":"s","opening":1,"replayed":i64::from(replay)}}));
        t.pump();
        if replay {
            assert_eq!(
                t.driver.take_submission_effects(),
                [Effect::ForgetSubmission(id.into())]
            );
        } else {
            let frames = t.socket.frames();
            let lookup = frames
                .iter()
                .find(|f| f["method"] == "session/submission")
                .unwrap();
            t.socket
                .put(json!({"jsonrpc":"2.0","id":lookup["id"],"result":{"status":"unknown"}}));
            t.pump();
        }
        let state = t.driver.store().session("s").unwrap().submission().status();
        assert!(if replay {
            matches!(state, Some(Status::Accepted { .. }))
        } else {
            matches!(state, Some(Status::Uncertain(u)) if u.resolution == Resolution::Unknown)
        });
        t.driver.dispatch(|_, _| ((), vec![stale])).unwrap();
        assert!(
            !t.socket
                .frames()
                .iter()
                .any(|f| f["method"] == "run/prompt"),
            "saved prompt escaped the reducer fence"
        );
    }
}

#[test]
fn native_writer_progresses_while_one_text_frame_is_still_arriving() {
    use std::{io::Write, net::TcpListener, sync::mpsc, thread};
    // Ordering, not timing: the server holds an inbound text frame unfinished
    // until the client's ping reaches it. The deadline only guards a hang.
    const HANG: Duration = Duration::from_secs(10);
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    let endpoint = format!("ws://{}", listener.local_addr().unwrap());
    let (started, ready) = mpsc::channel();
    let server = thread::spawn(move || {
        let (tcp, _) = listener.accept().unwrap();
        tcp.set_nodelay(true).unwrap();
        let mut ws = tungstenite::accept(tcp).unwrap();
        // The first 8 bytes of a valid 100-byte text frame.
        ws.get_mut().write_all(&[0x81, 100, b' ']).unwrap();
        ws.get_mut().write_all(&[b' '; 5]).unwrap();
        started.send(()).unwrap();
        ws.get_mut().set_read_timeout(Some(HANG)).unwrap();
        let during_frame = ws.read();
        // Finish the frame so the client's reader sees a valid stream.
        ws.get_mut().write_all(&[b' '; 92]).unwrap();
        during_frame
    });
    let capacity = NonZeroUsize::new(1).unwrap();
    let inbox = Inbox::new(capacity);
    let mut link = NativeLink::for_loopback_test(&endpoint, capacity, None).unwrap();
    link.open(inbox).unwrap();
    ready.recv_timeout(HANG).unwrap();
    link.send(Outbound::Ping([1, 2, 3, 4])).unwrap();
    let during_frame = server.join().unwrap();
    assert!(
        matches!(during_frame, Ok(tungstenite::Message::Ping(_))),
        "the ping did not arrive while the inbound frame was incomplete: {during_frame:?}"
    );
}

#[test]
fn tcp_accept_then_upgrade_loss_keeps_retry_progress() {
    let mut t = Test::new(4);
    for delay in [ms(10), ms(20), ms(30)] {
        t.pump();
        assert!(matches!(t.driver.state(), State::Authenticating(_)));
        t.fail(Failure::Transport("peer closed before upgrade".into()));
        assert_eq!(t.driver.state().timer().unwrap().due - t.now.get(), delay);
        t.advance();
    }
}

#[test]
fn non_pong_traffic_does_not_postpone_expired_pong_deadline() {
    let mut t = Test::new(8);
    t.pump();
    t.attach();
    t.advance();
    t.pump();
    let timer = t.driver.state().timer().unwrap();
    t.now.set(timer.due);
    let inbox = t.socket.inbox();
    let notification =
        json!({"jsonrpc":"2.0","method":"fixture/keepalive","params":{}}).to_string();
    assert!(inbox.push(Inbound::Text(notification.clone())));
    let mut delivered = 0;
    for _ in 0..5 {
        t.driver.pump_observed(|_, _| {
            delivered += 1;
            inbox.push(Inbound::Text(notification.clone()));
        });
        if matches!(t.driver.state(), State::BackingOff { .. }) {
            break;
        }
    }
    assert!(
        matches!(
            t.driver.state(),
            State::BackingOff {
                cause: Failure::MissedPong,
                ..
            }
        ),
        "state {:?} after {delivered} non-pongs",
        t.driver.state()
    );
    assert_eq!(
        delivered, 1,
        "read traffic admitted after the deadline fence"
    );
}

#[test]
fn queued_unsupported_init_is_not_discarded_at_handshake_deadline() {
    let mut t = Test::new(128);
    t.pump();
    t.socket.opened();
    t.pump();
    for _ in 0..64 {
        assert!(t.socket.inbox().push(Inbound::Activity));
    }
    t.socket.init(json!({"protocol_version":2}));
    t.advance();
    assert_eq!(t.driver.state(), &State::Unsupported { received: Some(2) });
}

#[test]
fn failed_recovery_does_not_block_unrelated_requests_or_discard() {
    let mut store = Store::default();
    let record = serde_json::from_value(json!({
        "submission_id":"restored","kind":"prompt","params":{"session_id":"s","text":"one"}
    }))
    .unwrap();
    store.restore_submissions([record]).unwrap();
    let mut t = Test::with_store(8, store);
    t.socket.opened();
    t.pump();
    t.socket.init(json!({"protocol_version":1,
        "build":{"name":"fake","version":"1","poo_version":"v0.27.3"},
        "capabilities":{"attach":true,"live_state":true,"input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
        "models":{}}));
    t.pump();
    let frames = t.socket.frames();
    let attach = frames.last().unwrap();
    assert_eq!(attach["method"], "session/attach");
    t.socket.put(json!({"jsonrpc":"2.0","id":attach["id"],"error":{"code":-32000,"message":"not in hub","data":{"code":"session_not_found"}}}));
    t.pump();
    for _ in 0..3 {
        let frames = t.socket.frames();
        let load = frames.last().unwrap();
        assert_eq!(load["method"], "session/load");
        t.socket.put(json!({"jsonrpc":"2.0","id":load["id"],"error":{"code":-32000,"message":"temporarily locked","data":{"code":"session_locked"}}}));
        t.pump();
    }
    let request = t.driver.request(Method::SessionList, json!({}));
    let discard = t
        .driver
        .dispatch(|s, _| ((), vec![s.discard_submission("s", "restored").unwrap()]));
    assert!(
        request.is_ok() && discard.is_ok(),
        "resolver held driver in {:?}: request={:?}, discard={discard:?}",
        t.driver.state(),
        request.err()
    );
}

#[test]
fn unanswered_recovery_load_does_not_renegotiate_forever() {
    use derby_state::submission::{Effect, Status};

    let mut store = Store::default();
    store
        .restore_submissions(["keep", "discard"].map(|id| {
            serde_json::from_value(json!({
                "submission_id":id,"kind":"prompt","params":{"session_id":"s","text":id}
            }))
            .unwrap()
        }))
        .unwrap();
    let mut t = Test::with_store(8, store);

    for attempt in 1..=3 {
        assert_eq!(t.socket.attempts(), attempt);
        open_for_recovery(&mut t);
        let attach = last_request(&t, "session/attach");
        t.socket
            .put(json!({"jsonrpc":"2.0","id":attach["id"],"error":{
                "code":-32000,"message":"not in hub","data":{"code":"session_not_found"}
            }}));
        t.pump();
        let load = last_request(&t, "session/load");
        list_during_recovery(&mut t);
        assert!(t.socket.inbox().push(Inbound::Activity));
        t.now.set(t.now.get() + ms(500));
        t.pump();
        list_during_recovery(&mut t);

        if attempt == 1 {
            t.driver
                .dispatch(|s, _| ((), vec![s.discard_submission("s", "discard").unwrap()]))
                .unwrap();
            assert_eq!(
                t.driver.take_submission_effects(),
                [Effect::ForgetSubmission("discard".into())]
            );
        }
        assert!(matches!(
            t.driver
                .store()
                .session("s")
                .unwrap()
                .submission()
                .unresolved("keep"),
            Some(Status::Uncertain(_))
        ));
        assert!(t.driver.take_submission_effects().is_empty());

        if attempt < 3 {
            t.fail(Failure::Transport("peer dropped the connection".into()));
            t.advance();
        } else {
            t.socket
                .put(json!({"jsonrpc":"2.0","id":load["id"],"result":{
                    "session_id":"s","opening":1,"mode":"durable","models":{}
                }}));
            t.pump();
            let lookup = last_request(&t, "session/submission");
            assert_eq!(lookup["params"]["submission_id"], "keep");
            list_during_recovery(&mut t);
            t.socket
                .put(json!({"jsonrpc":"2.0","id":lookup["id"],"result":{
                    "status":"accepted","run_id":"r"
                }}));
            t.pump();
        }
        assert!(
            !t.socket
                .frames()
                .iter()
                .any(|f| f["method"] == "run/prompt")
        );
    }
    assert_eq!(
        t.driver.take_submission_effects(),
        [Effect::ForgetSubmission("keep".into())]
    );
    assert!(
        t.driver
            .store()
            .session("s")
            .unwrap()
            .submission()
            .unresolved("keep")
            .is_none()
    );
}

#[test]
fn subscription_handshake_does_not_wait_for_recovery_attach() {
    use derby_state::submission::{Effect, Status};

    let mut store = Store::default();
    store
        .restore_submissions([serde_json::from_value(json!({
            "submission_id":"restored","kind":"prompt","params":{"session_id":"s","text":"one"}
        }))
        .unwrap()])
        .unwrap();
    let mut t = Test::with_store(8, store);
    open_for_recovery(&mut t);
    let create = t.driver.request(Method::SessionCreate, json!({})).unwrap();
    t.socket
        .put(json!({"jsonrpc":"2.0","id":create.id,"result":{
            "session_id":"subscription","opening":1,"mode":"durable","models":{}
        }}));
    t.pump();
    t.fail(Failure::Transport("reconnect with a subscription".into()));
    t.advance();
    open_for_recovery(&mut t);

    let subscription = last_request(&t, "session/attach");
    assert_eq!(subscription["params"]["session_id"], "subscription");
    assert_eq!(
        t.socket.frames().len(),
        2,
        "recovery ran before the handshake"
    );
    assert_eq!(
        t.driver
            .request(Method::SessionList, json!({}))
            .unwrap_err(),
        SubmitError::NotAttached
    );
    t.socket
        .put(json!({"jsonrpc":"2.0","id":subscription["id"],"result":{
            "session_id":"subscription","opening":1,"replayed":0
        }}));
    t.pump();
    let recovery = last_request(&t, "session/attach");
    assert_eq!(recovery["params"]["session_id"], "s");
    list_during_recovery(&mut t);

    assert!(t.socket.inbox().push(Inbound::Activity));
    t.now.set(t.now.get() + Duration::from_secs(30));
    t.pump();
    let retry = last_request(&t, "session/attach");
    assert_eq!(retry["params"]["session_id"], "s");
    assert_ne!(retry["id"], recovery["id"]);
    assert_eq!(t.socket.attempts(), 2);
    assert!(matches!(
        t.driver
            .store()
            .session("s")
            .unwrap()
            .submission()
            .unresolved("restored"),
        Some(Status::Uncertain(_))
    ));
    t.driver
        .dispatch(|s, _| ((), vec![s.discard_submission("s", "restored").unwrap()]))
        .unwrap();
    assert_eq!(
        t.driver.take_submission_effects(),
        [Effect::ForgetSubmission("restored".into())]
    );
}

fn open_for_recovery(t: &mut Test) {
    t.socket.opened();
    t.pump();
    t.socket.init(json!({"protocol_version":1,
        "build":{"name":"fake","version":"1","poo_version":"v0.27.3"},
        "capabilities":{"attach":true,"live_state":true,"input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
        "models":{}}));
    t.pump();
}

fn last_request(t: &Test, method: &str) -> Value {
    let request = t.socket.frames().pop().unwrap();
    assert_eq!(request["method"], method);
    request
}

fn list_during_recovery(t: &mut Test) {
    let list = t.driver.request(Method::SessionList, json!({})).unwrap();
    t.socket
        .put(json!({"jsonrpc":"2.0","id":list.id,"result":{"has_more":false,"sessions":[]}}));
    t.pump();
    assert!(matches!(
        list.result.try_recv().unwrap().unwrap(),
        derby_wire::CallResult::SessionList(_)
    ));
}

#[test]
fn reply_deadline_drains_buffered_receipts_and_ignores_late_replies() {
    use derby_state::{Command, submission::Effect};
    for buffered in [false, true] {
        let mut t = Test::new(8);
        t.socket.opened();
        t.pump();
        t.socket.init(json!({"protocol_version":1,
            "build":{"name":"fake","version":"1","poo_version":"v0.27.3"},
            "capabilities":{"attach":true,"input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
            "models":{}}));
        t.pump();
        let create = t.driver.request(Method::SessionCreate, json!({})).unwrap();
        t.socket.put(json!({"jsonrpc":"2.0","id":create.id,"result":{"session_id":"s","mode":"durable","opening":1,"models":{"chat":"fixture"}}}));
        t.pump();
        t.driver
            .dispatch(|s, _| {
                (
                    (),
                    vec![
                        s.send_input(Command::Request {
                            method: Method::RunPrompt,
                            params: json!({"session_id":"s","text":"one"}),
                        })
                        .unwrap(),
                    ],
                )
            })
            .unwrap();
        let [effect]: [_; 1] = t.driver.take_submission_effects().try_into().unwrap();
        let Effect::PersistSubmission(record) = effect else {
            panic!("missing persist")
        };
        let submission = record.submission_id();
        t.driver.submission_persisted(submission);
        let frames = t.socket.frames();
        let send = frames.last().unwrap();
        assert_eq!(send["method"], Method::RunPrompt.name());
        let reply = json!({"jsonrpc":"2.0","id":send["id"],"result":{"run_id":"r"}});
        if buffered {
            t.socket.put(reply.clone());
        }
        assert!(t.socket.inbox().push(Inbound::Activity));
        t.now.set(Duration::from_secs(60));
        t.pump();
        if buffered {
            assert_eq!(
                t.driver.take_submission_effects(),
                [Effect::ForgetSubmission(submission.into())]
            );
            assert_eq!(t.socket.frames(), frames);
        } else {
            let after_deadline = t.socket.frames();
            let [lookup] = &after_deadline[frames.len()..] else {
                panic!("lost reply did not release its owner: {after_deadline:?}")
            };
            assert_eq!(lookup["method"], Method::SessionSubmission.name());
            assert_eq!(lookup["params"]["submission_id"], submission);
            t.socket.put(reply);
            t.pump();
            assert!(t.driver.take_submission_effects().is_empty());
            assert!(matches!(t.driver.state(), State::Attached { .. }));
            t.socket.put(json!({"jsonrpc":"2.0","id":lookup["id"],"result":{"status":"accepted","run_id":"r"}}));
            t.pump();
            assert_eq!(
                t.driver.take_submission_effects(),
                [Effect::ForgetSubmission(submission.into())]
            );
        }
        assert_eq!(t.socket.attempts(), 1);
    }
}

fn start_persisting_prompt(t: &mut Test) -> Vec<Value> {
    use derby_state::Command;
    t.socket.opened();
    t.pump();
    t.socket.init(json!({"protocol_version":1,
        "build":{"name":"fake","version":"1","poo_version":"v0.27.3"},
        "capabilities":{"attach":true,"input_submissions":true,"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false},
        "models":{}}));
    t.pump();
    let create = t.driver.request(Method::SessionCreate, json!({})).unwrap();
    t.socket.put(json!({"jsonrpc":"2.0","id":create.id,"result":{"session_id":"s","mode":"durable","opening":1,"models":{"chat":"fixture"}}}));
    t.pump();
    t.driver
        .dispatch(|s, _| {
            (
                (),
                vec![
                    s.send_input(Command::Request {
                        method: Method::RunPrompt,
                        params: json!({"session_id":"s","text":"one"}),
                    })
                    .unwrap(),
                ],
            )
        })
        .unwrap();
    t.socket.frames()
}

#[test]
fn lost_persistence_ack_reissues_only_the_immutable_host_effect() {
    use derby_state::submission::Effect;
    for disconnect in [false, true] {
        let mut t = Test::new(8);
        let frames = start_persisting_prompt(&mut t);
        let [effect]: [_; 1] = t.driver.take_submission_effects().try_into().unwrap();
        let Effect::PersistSubmission(record) = effect else {
            panic!("missing persist")
        };
        if disconnect {
            t.fail(Failure::Transport("fixture disconnected".into()));
        } else {
            assert!(t.socket.inbox().push(Inbound::Activity));
        }
        t.now.set(Duration::from_secs(60));
        t.pump();
        assert_eq!(
            t.driver.take_submission_effects(),
            [Effect::PersistSubmission(record)]
        );
        assert!(
            !t.socket
                .frames()
                .iter()
                .any(|f| f["method"] == Method::RunPrompt.name())
        );
        if !disconnect {
            assert_eq!(t.socket.frames(), frames);
        }
        assert!(t.driver.take_submission_effects().is_empty());
    }
    println!("SubmissionJournal LostPersistenceAck: 2 orderings");
}

#[test]
fn discard_before_ack_cancels_queued_writes_and_cannot_restore() {
    use derby_state::submission::Effect;
    for write_first in [false, true] {
        let mut t = Test::new(8);
        let frames = start_persisting_prompt(&mut t);
        let mut journal = std::collections::HashMap::new();
        let id = t
            .driver
            .store()
            .session("s")
            .unwrap()
            .submission()
            .draft()
            .unwrap()
            .submission_id()
            .to_owned();
        if write_first {
            let [effect]: [_; 1] = t.driver.take_submission_effects().try_into().unwrap();
            let Effect::PersistSubmission(record) = effect else {
                panic!("missing persist")
            };
            journal.insert(id.clone(), record);
        }
        t.driver
            .dispatch(|s, _| ((), vec![s.discard_submission("s", &id).unwrap()]))
            .unwrap();
        t.driver.submission_persisted(&id);
        assert_eq!(t.socket.frames(), frames);
        let effects = t.driver.take_submission_effects();
        assert_eq!(effects, [Effect::ForgetSubmission(id.clone())]);
        for effect in effects {
            let Effect::ForgetSubmission(id) = effect else {
                unreachable!()
            };
            journal.remove(&id);
        }
        let mut store = Store::default();
        store.restore_submissions(journal.into_values()).unwrap();
        let mut restored = Test::with_store(8, store);
        restored.attach();
        assert!(restored.driver.store().session("s").is_none());
        assert_eq!(restored.socket.frames().len(), 1);
    }
    println!("SubmissionJournal DiscardBeforeAckRestore: 2 orderings");
}
