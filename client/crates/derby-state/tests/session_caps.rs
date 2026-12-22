use derby_state::{Command, Connection, Store, native_caps};
use derby_wire::{Incoming, Method, PendingCalls, RequestId, derby::SessionCapsResult};
use serde_json::{Value, json};

const AGY_ID: &str = "av-01arz3ndektsv4rrffq69g5fav";

struct Client {
    store: Store,
    connection: Connection,
    pending: PendingCalls,
}

impl Client {
    fn new() -> Self {
        let mut store = Store::default();
        let connection = store.connected();
        Self {
            store,
            connection,
            pending: PendingCalls::default(),
        }
    }

    fn initialize(&mut self) -> Vec<Command> {
        self.initialize_live(false)
    }

    fn initialize_live(&mut self, live: bool) -> Vec<Command> {
        let id = self.pending.register(Method::Initialize);
        self.store
            .sent(self.connection, id, Method::Initialize, &json!({}));
        let mut caps = json!({
            "compaction": false,
            "decider": false,
            "feeds": false,
            "history_origin": false,
            "jobs": false,
            "attach": true,
            "derby": {"version": 1},
            "derby.harness": {"version": 1, "harnesses": ["agy"]}
        });
        if live {
            caps["live_state"] = json!(true);
        }
        let frame = json!({
            "jsonrpc": "2.0",
            "id": id,
            "result": {
                "protocol_version": 1,
                "build": {"name": "derbyd", "version": "1", "poo_version": "v0.34.1"},
                "capabilities": caps,
                "models": {}
            }
        });
        let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
            panic!("expected response");
        };
        let reply = self.pending.resolve(response).unwrap();
        assert!(reply.outcome.is_ok(), "{reply:?}");
        self.store.reply(self.connection, reply)
    }

    fn send(&mut self, method: Method, params: Value) -> RequestId {
        let id = self.pending.register(method);
        self.store.sent(self.connection, id, method, &params);
        id
    }

    fn dispatch(&mut self, command: &Command) -> RequestId {
        let (method, _) = command.request_parts().expect("request");
        let id = self.pending.register(method);
        assert!(self.store.sent_command(self.connection, id, command));
        id
    }

    fn reply(&mut self, id: RequestId, result: Value) -> Vec<Command> {
        let frame = json!({"jsonrpc": "2.0", "id": id, "result": result});
        let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
            panic!("expected response");
        };
        let reply = self.pending.resolve(response).unwrap();
        assert!(reply.outcome.is_ok(), "{reply:?}");
        self.store.reply(self.connection, reply)
    }

    fn fail(&mut self, id: RequestId) -> Vec<Command> {
        let frame = json!({
            "jsonrpc": "2.0",
            "id": id,
            "error": {
                "code": -32000,
                "message": "caps unavailable",
                "data": {"code": "service_unavailable"}
            }
        });
        let Incoming::Response(response) = Incoming::decode(&frame.to_string()).unwrap() else {
            panic!("expected response");
        };
        let reply = self.pending.resolve(response).unwrap();
        assert!(reply.outcome.is_err(), "{reply:?}");
        self.store.reply(self.connection, reply)
    }
}

fn create_with(c: &mut Client, session_id: &str) -> Vec<Command> {
    let id = c.send(Method::SessionCreate, json!({"working_dir": "-"}));
    c.reply(
        id,
        json!({"session_id": session_id, "opening": 2, "mode": "logged", "models": {}}),
    )
}

fn create(c: &mut Client) -> Vec<Command> {
    create_with(c, "s")
}

fn caps_command<'a>(commands: &'a [Command], session_id: &str) -> &'a Command {
    let caps = commands
        .iter()
        .find(|command| matches!(command.request_parts(), Some((Method::SessionCaps, _))))
        .expect("session caps request");
    let (_, params) = caps.request_parts().unwrap();
    assert_eq!(params, &json!({"session_id": session_id}));
    caps
}

fn restrictive_caps() -> SessionCapsResult {
    SessionCapsResult {
        attachments: false,
        configure_model: false,
        fork: false,
        interrupt: true,
        steer: false,
        subthreads: false,
    }
}

fn reconnect_and_attach(c: &mut Client) -> Vec<Command> {
    c.store.disconnected(c.connection);
    c.connection = c.store.connected();
    c.pending = PendingCalls::default();
    let commands = c.initialize_live(true);
    let attach = commands
        .iter()
        .find(|command| matches!(command.request_parts(), Some((Method::SessionAttach, _))))
        .expect("reconnect attach");
    let id = c.dispatch(attach);
    c.reply(id, json!({"session_id": "s", "opening": 2, "replayed": 0}))
}

#[test]
fn caps_failure_keeps_defaults() {
    let mut c = Client::new();
    assert!(c.initialize().is_empty());
    let commands = create(&mut c);
    let id = c.dispatch(caps_command(&commands, "s"));
    assert!(c.fail(id).is_empty());
    assert_eq!(c.store.session_caps("s"), Some(native_caps()));
    assert_eq!(c.store.session("s").unwrap().caps(), native_caps());
}

#[test]
fn caps_pending_uses_restrictive_defaults() {
    let mut c = Client::new();
    assert!(c.initialize().is_empty());
    let commands = create_with(&mut c, AGY_ID);
    assert_eq!(c.store.session_caps(AGY_ID), Some(restrictive_caps()));
    let id = c.dispatch(caps_command(&commands, AGY_ID));
    assert_eq!(c.store.session(AGY_ID).unwrap().caps(), restrictive_caps());
    assert!(c.fail(id).is_empty());
    assert_eq!(c.store.session_caps(AGY_ID), Some(restrictive_caps()));
    assert_ne!(restrictive_caps(), native_caps());
}

#[test]
fn caps_retry_after_failure() {
    let mut c = Client::new();
    assert!(c.initialize().is_empty());
    let commands = create(&mut c);
    let id = c.dispatch(caps_command(&commands, "s"));
    assert!(c.fail(id).is_empty());
    let close = c.send(Method::SessionClose, json!({"session_id": "s"}));
    assert!(c.reply(close, json!({})).is_empty());
    let load = c.store.load("s").expect("load after close");
    let load_id = c.dispatch(&load);
    let commands = c.reply(
        load_id,
        json!({"session_id": "s", "opening": 2, "mode": "logged", "models": {}}),
    );
    let caps = caps_command(&commands, "s");
    let id = c.dispatch(caps);
    c.reply(
        id,
        json!({
            "steer": false,
            "interrupt": true,
            "fork": false,
            "attachments": false,
            "configure_model": false,
            "subthreads": false
        }),
    );
    assert_eq!(c.store.session_caps("s"), Some(restrictive_caps()));

    let mut lost = Client::new();
    assert!(lost.initialize().is_empty());
    let commands = create(&mut lost);
    let _in_flight = lost.dispatch(caps_command(&commands, "s"));
    let commands = reconnect_and_attach(&mut lost);
    caps_command(&commands, "s");
}

#[test]
fn caps_are_fetched_once_and_applied() {
    let mut c = Client::new();
    assert!(c.initialize().is_empty());
    let commands = create(&mut c);
    let id = c.dispatch(caps_command(&commands, "s"));
    c.reply(
        id,
        json!({
            "steer": false,
            "interrupt": true,
            "fork": false,
            "attachments": false,
            "configure_model": false,
            "subthreads": false
        }),
    );
    let caps = c.store.session("s").unwrap().caps();
    assert!(!caps.steer && !caps.fork && !caps.attachments && !caps.configure_model);
    assert!(caps.interrupt);
    // A reconnect reattaches without asking for caps a second time.
    c.store.disconnected(c.connection);
    c.connection = c.store.connected();
    c.pending = PendingCalls::default();
    let commands = c.initialize();
    assert!(
        !commands
            .iter()
            .any(|command| matches!(command.request_parts(), Some((Method::SessionCaps, _)))),
        "{commands:?}"
    );
}
