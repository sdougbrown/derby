use derby_state::{Command, Connection, Store, native_caps};
use derby_wire::{Incoming, Method, PendingCalls, RequestId};
use serde_json::{Value, json};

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
        let id = self.pending.register(Method::Initialize);
        self.store
            .sent(self.connection, id, Method::Initialize, &json!({}));
        let frame = json!({
            "jsonrpc": "2.0",
            "id": id,
            "result": {
                "protocol_version": 1,
                "build": {"name": "derbyd", "version": "1", "poo_version": "v0.34.1"},
                "capabilities": {
                    "compaction": false,
                    "decider": false,
                    "feeds": false,
                    "history_origin": false,
                    "jobs": false,
                    "attach": true,
                    "derby": {"version": 1},
                    "derby.harness": {"version": 1, "harnesses": ["agy"]}
                },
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

fn create(c: &mut Client) -> Vec<Command> {
    let id = c.send(Method::SessionCreate, json!({"working_dir": "-"}));
    c.reply(
        id,
        json!({"session_id": "s", "opening": 2, "mode": "logged", "models": {}}),
    )
}

fn caps_command(commands: &[Command]) -> &Command {
    let caps = commands
        .iter()
        .find(|command| matches!(command.request_parts(), Some((Method::SessionCaps, _))))
        .expect("session caps request");
    let (_, params) = caps.request_parts().unwrap();
    assert_eq!(params, &json!({"session_id": "s"}));
    caps
}

#[test]
fn caps_failure_keeps_defaults() {
    let mut c = Client::new();
    assert!(c.initialize().is_empty());
    let commands = create(&mut c);
    let id = c.dispatch(caps_command(&commands));
    assert!(c.fail(id).is_empty());
    assert_eq!(c.store.session_caps("s"), Some(native_caps()));
    assert_eq!(c.store.session("s").unwrap().caps(), native_caps());
}

#[test]
fn caps_are_fetched_once_and_applied() {
    let mut c = Client::new();
    assert!(c.initialize().is_empty());
    let commands = create(&mut c);
    let id = c.dispatch(caps_command(&commands));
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
