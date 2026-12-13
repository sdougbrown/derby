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
        let now = Rc::new(Cell::new(Duration::ZERO));
        let rng = Rc::new(Cell::new(u64::MAX));
        let clock = now.clone();
        let random = rng.clone();
        let socket = Fake::default();
        let driver = Driver::new(
            socket.clone(),
            Store::default(),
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
            matches!(self.driver.state(), State::Attached(_)),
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
        Refusal::PolicyClose(1008),
    ] {
        let mut t = Test::new(4);
        t.pump();
        if matches!(reason, Refusal::PolicyClose(_)) {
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
        t.driver.request(Method::RunPrompt, json!({})).unwrap_err(),
        SubmitError::Busy
    );
    assert_eq!(
        t.driver
            .dispatch(|_, _| -> ((), Vec<_>) { panic!("busy must not execute store action") }),
        Err(SubmitError::Busy)
    );
    assert_eq!(t.socket.frames().len(), 1);
    t.socket.writer(true);
    let ticket = t.driver.request(Method::RunPrompt, json!({})).unwrap();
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
        State::Attached(Keepalive::Idle(_))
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
        .request(Method::RunPrompt, json!({"text":"write once"}))
        .unwrap();
    assert_eq!(t.socket.frames()[1]["method"], "run/prompt");
    t.fail(Failure::Transport("dropped".into()));
    assert!(matches!(
        ticket.result.try_recv().unwrap(),
        Err(CallError::Disconnected(_))
    ));
    assert_eq!(
        ticket.result.try_recv().unwrap_err(),
        std::sync::mpsc::TryRecvError::Disconnected
    );
    t.advance();
    t.attach();
    assert_ne!(t.driver.connection(), Some(ticket.connection));
    assert_eq!(t.socket.frames().len(), 1);
    assert_eq!(t.socket.frames()[0]["method"], "poo/initialize");
}
