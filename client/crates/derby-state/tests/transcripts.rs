use derby_state::{Command, Connection, Entry, Fault, Session, Store};
use derby_wire::{Event, Incoming, Method, PendingCalls, Reply, RequestId, poo};
use serde_json::{Value, json};
use std::collections::HashMap;

#[path = "transcripts/actions.rs"]
mod actions;
#[path = "transcripts/attachments.rs"]
mod attachments;
#[path = "transcripts/scheduler.rs"]
mod interleavings;
#[path = "transcripts/settings.rs"]
mod settings;
#[path = "transcripts/submission.rs"]
mod submission;
#[path = "transcripts/submission_recovery.rs"]
mod submission_recovery;
#[path = "transcripts/tail.rs"]
mod tail;
#[path = "transcripts/uploads.rs"]
mod uploads;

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

    fn initialize(&mut self, live: bool) -> Vec<Command> {
        self.initialize_caps(live, None)
    }

    fn initialize_caps(&mut self, live: bool, view: Option<i64>) -> Vec<Command> {
        self.initialize_features(live, view, false)
    }

    fn initialize_features(
        &mut self,
        live: bool,
        view: Option<i64>,
        submissions: bool,
    ) -> Vec<Command> {
        let mut caps = json!({"attach":true,"live_state":live,"input_submissions":submissions,"attachment_refs":true,
            "decider":false,"compaction":false,"feeds":true,"history_origin":true,"jobs":true});
        if let Some(version) = view {
            caps["view"] = json!({"version":version});
            caps["fork"] = json!(true);
        }
        let caps = serde_json::from_value(caps).unwrap();
        self.store.initialized(self.connection, caps)
    }

    fn reconnect(&mut self) {
        self.store.disconnected(self.connection);
        self.connection = self.store.connected();
        self.pending = PendingCalls::default();
    }

    fn send(&mut self, method: Method, params: Value) -> RequestId {
        let id = self.pending.register(method);
        self.store.sent(self.connection, id, method, &params);
        id
    }

    fn expect(&mut self, commands: Vec<Command>, method: Method, params: Value) -> RequestId {
        let [command]: [_; 1] = commands.try_into().ok().unwrap();
        assert_eq!(command.request_parts(), Some((method, &params)));
        self.dispatch(&command)
    }

    fn dispatch(&mut self, command: &Command) -> RequestId {
        self.try_dispatch(command)
            .expect("request registration was refused")
    }

    fn try_dispatch(&mut self, command: &Command) -> Option<RequestId> {
        let (method, _) = command.request_parts().expect("not a request");
        let id = self.pending.register(method);
        if self.store.sent_command(self.connection, id, command) {
            Some(id)
        } else {
            self.pending.discard(id);
            None
        }
    }

    fn resolve(&mut self, response: Value) -> Reply {
        let Incoming::Response(frame) = Incoming::decode(&response.to_string()).unwrap() else {
            panic!("not a response");
        };
        self.pending.resolve(frame).unwrap()
    }

    fn result(&mut self, id: RequestId, result: Value) -> Vec<Command> {
        let reply = self.resolve(json!({"jsonrpc":"2.0","id":id,"result":result}));
        assert!(reply.outcome.is_ok(), "{reply:?}");
        self.store.reply(self.connection, reply)
    }

    fn error(&mut self, id: RequestId, code: &str) -> Vec<Command> {
        self.error_data(id, json!({"code":code}))
    }

    fn error_data(&mut self, id: RequestId, data: Value) -> Vec<Command> {
        let reply = self.resolve(json!({"jsonrpc":"2.0","id":id,"error":{
            "code":-32000,"message":"non-authoritative prose 123","data":data}}));
        self.store.reply(self.connection, reply)
    }

    fn create(&mut self) -> Vec<Command> {
        let id = self.send(Method::SessionCreate, json!({}));
        self.result(id, info(2))
    }

    fn recv(&mut self, frame: Value) -> Vec<Command> {
        self.store.incoming(
            self.connection,
            Incoming::decode(&frame.to_string()).unwrap(),
        )
    }

    fn notify(&mut self, method: &str, params: Value) -> Vec<Command> {
        self.recv(json!({"jsonrpc":"2.0","method":method,"params":params}))
    }

    fn event(&mut self, seq: i64, tag: &str, fields: Value) -> Vec<Command> {
        let mut params = json!({"session_id":"s","run_id":"r","seq":seq,"type":tag});
        params
            .as_object_mut()
            .unwrap()
            .extend(fields.as_object().unwrap().clone());
        self.notify("event", params)
    }

    fn hint(&mut self, opening: i64, rev: i64) -> Vec<Command> {
        self.notify(
            "session/live_state_changed",
            json!({"session_id":"s","opening":opening,"rev":rev}),
        )
    }

    fn ask(&mut self, id: Value) {
        assert!(self.recv(json!({"jsonrpc":"2.0","method":"permission/ask","id":id,"params":{
            "session_id":"s","run_id":"r","ask_id":"a","class":"external","tool":"t","reason":"test","summary":"example"}})).is_empty());
    }

    fn answer(&mut self, id: Value) -> Option<Command> {
        self.store.answer(
            self.connection,
            "s",
            "a",
            &id,
            poo::AskResult {
                decision: "allow".into(),
                message: None,
            },
        )
    }

    fn session(&self) -> &Session {
        self.store.session("s").unwrap()
    }
}

fn info(opening: i64) -> Value {
    json!({"session_id":"s","opening":opening,"mode":"logged","models":{"chat":"fixture"}})
}
fn attached(opening: i64, replayed: i64) -> Value {
    json!({"session_id":"s","opening":opening,"replayed":replayed})
}

#[test]
fn attach_buffers_overlap_and_a_gap_rebuilds_without_advancing() {
    let mut c = Client::new();
    assert!(c.initialize(true).is_empty());
    c.create();
    assert!(c.event(1, "extension.test", json!({})).is_empty());
    c.reconnect();
    let commands = c.initialize(true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":1}),
    );
    for seq in [1, 2, 2, 3] {
        assert!(c.event(seq, "extension.test", json!({})).is_empty());
    }
    assert!(!c.session().subscribed());
    assert_eq!((c.session().seq(), c.session().rows().len()), (1, 1));
    let commands = c.result(attach, attached(2, 4));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.session().subscribed());
    assert_eq!((c.session().seq(), c.session().rows().len()), (3, 3));
    let commands = c.event(5, "extension.test", json!({}));
    let history = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","include_thinking":true}),
    );
    assert_eq!((c.session().seq(), c.session().rows().len()), (3, 3));
    assert!(!c.session().subscribed());
    assert!(
        c.result(history, json!({"items":[],"has_more":false}))
            .is_empty()
    );
    let commands = c.result(pull, minimal(2, 1));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 2)).is_empty());
    assert_eq!(c.session().fault(), Some(&Fault::ReplayGap));
}

#[test]
fn late_reply_cannot_consume_the_new_connections_same_id() {
    let mut c = Client::new();
    c.initialize(false);
    let command = c.store.attach("s").unwrap();
    let id = c.expect(
        vec![command],
        Method::SessionAttach,
        json!({"session_id":"s"}),
    );
    let old = c.connection;
    let stale = c.resolve(json!({"jsonrpc":"2.0","id":id,"result":attached(7, 0)}));
    c.reconnect();
    assert!(c.initialize(false).is_empty());
    let command = c.store.attach("s").unwrap();
    let new = c.expect(
        vec![command],
        Method::SessionAttach,
        json!({"session_id":"s"}),
    );
    assert_eq!(new, id);
    assert!(c.store.reply(old, stale).is_empty());
    assert!(!c.session().subscribed());
    assert!(c.result(new, attached(8, 0)).is_empty());
    assert_eq!(c.session().opening(), Some(8));
    assert!(c.session().subscribed());
}

#[test]
fn load_pages_below_boundary_and_merges_resumed_calls_and_asks() {
    let mut c = Client::new();
    c.initialize(true);
    let _initial_pull = c.create();
    c.event(1, "extension.old", json!({}));
    assert!(c.store.load("s").is_none());
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    assert!(c.result(close, json!({})).is_empty());
    let command = c.store.load("s").unwrap();
    let load = c.expect(
        vec![command],
        Method::SessionLoad,
        json!({"session_id":"s"}),
    );
    c.event(
        1,
        "tool.call",
        json!({"handle":"h","tool":"t","arguments":"{}"}),
    );
    assert!(!c.session().subscribed());
    let mut result = info(2);
    result["history_before_seq"] = json!(30);
    let mut commands = c.result(load, result);
    assert_eq!(commands.len(), 2);
    assert!(matches!(
        commands.pop(),
        Some(Command::Request {
            method: Method::SessionLiveState,
            ..
        })
    ));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":30,"include_thinking":true}),
    );
    assert_eq!((c.session().opening(), c.session().seq()), (Some(2), 1));
    c.ask(json!(91));
    let commands = c.result(
        page,
        json!({"has_more":true,"items":[
        {"seq":22,"type":"tool_call","run_id":"r","handle":"h"},
        {"seq":23,"type":"permission","run_id":"r","ask_id":"a"}]}),
    );
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":22,"include_thinking":true}),
    );
    assert!(
        c.result(
            page,
            json!({"has_more":false,"items":[{"seq":7,"type":"message","text":"earlier"}]})
        )
        .is_empty()
    );
    assert_eq!(c.session().rows().len(), 3);
    assert!(
        matches!(&c.session().rows()[0][0], Entry::History(row) if row.text.as_deref() == Some("earlier"))
    );
    assert!(
        matches!(&c.session().rows()[1][0], Entry::Event(event) if matches!(event.as_ref(), Event::ToolCall(_)))
    );
    assert_eq!(c.session().rows()[2].len(), 2);
    assert!(matches!(c.answer(json!(91)), Some(Command::Answer(frame)) if frame["id"] == 91));
}

#[test]
fn attach_reset_with_recovery_omitted_stays_blocked() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    c.reconnect();
    let commands = c.initialize(true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":0}),
    );
    let commands = c.error(attach, "attach_reset");
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","include_thinking":true}),
    );
    let commands = c.result(
        page,
        json!({"has_more":false,"items":[{"seq":47,"type":"message","text":"saved"}]}),
    );
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 11)).is_empty());
    assert_eq!(
        c.session().fault(),
        Some(&Fault::RecoveryBlocked {
            session_id: "s".into(),
            reason: "recovery_omitted"
        })
    );
    assert_eq!(
        (
            c.session().seq(),
            c.session().rows().len(),
            c.session().live().applied_rev()
        ),
        (0, 1, Some(11))
    );
    assert!(!c.session().subscribed());
    c.reconnect();
    assert!(c.initialize(true).is_empty());
}

fn reset_data(opening: i64, before: i64, after: i64) -> Value {
    json!({"code":"attach_reset","recovery":{"opening":opening,"history_before_seq":before,
        "after_seq":after,"retained_after_seq":after - 1,"cause":"cursor_expired"}})
}

fn reconnect_attach(c: &mut Client) -> RequestId {
    c.reconnect();
    let commands = c.initialize(true);
    c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":0}),
    )
}

fn rebuild(c: &mut Client, attach: RequestId, opening: i64, before: i64, after: i64) -> RequestId {
    let commands = c.error_data(attach, reset_data(opening, before, after));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":before,"include_thinking":true}),
    );
    let commands = c.result(
        page,
        json!({"has_more":true,"items":[{"seq":before-1,"type":"message","text":"newer"}]}),
    );
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":before-1,"include_thinking":true}),
    );
    let commands = c.result(
        page,
        json!({"has_more":false,"items":[{"seq":before-2,"type":"message","text":"older"}]}),
    );
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    let commands = c.result(pull, minimal(opening, 3));
    assert!(!c.session().subscribed());
    c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":after}),
    )
}

#[test]
fn attach_reset_rebuilds_same_opening_before_reattach() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let attach = reconnect_attach(&mut c);
    let retry = rebuild(&mut c, attach, 2, 48, 100);
    assert!(c.session().rows().is_empty());
    c.event(101, "extension.replayed", json!({}));
    assert_eq!(c.session().seq(), 0);
    assert!(c.result(retry, attached(2, 1)).is_empty());
    assert_eq!(c.session().seq(), 101);
    assert!(c.session().subscribed());
    assert_eq!(c.session().live().applied_rev(), Some(3));
    assert!(
        matches!(&c.session().rows()[0][0], Entry::History(item) if item.text.as_deref() == Some("older"))
    );
    assert!(
        matches!(&c.session().rows()[2][0], Entry::Event(event) if event.position() == Some(("s", 101)))
    );
}

#[test]
fn attach_reset_replaces_changed_opening() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    c.event(1, "extension.old", json!({}));
    c.reconnect();
    let commands = c.initialize(true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":1}),
    );
    let retry = rebuild(&mut c, attach, 8, 48, 10);
    assert!(c.result(retry, attached(8, 0)).is_empty());
    assert_eq!(c.session().opening(), Some(8));
    assert_eq!(c.session().seq(), 10);
    assert!(c.session().subscribed());
    assert_eq!(c.session().rows().len(), 2);
    assert!(
        c.session()
            .rows()
            .iter()
            .flatten()
            .all(|entry| matches!(entry, Entry::History(_)))
    );
}

#[test]
fn late_reply_cannot_replace_recovery_history() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let attach = reconnect_attach(&mut c);
    let late = c.send(
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":48,"include_thinking":true}),
    );
    let retry = rebuild(&mut c, attach, 2, 48, 100);
    assert!(
        c.result(
            late,
            json!({"has_more":false,"items":[{"seq":1,"type":"message","text":"stale"}]})
        )
        .is_empty()
    );
    assert!(c.result(retry, attached(2, 0)).is_empty());
    assert_eq!(c.session().rows().len(), 2);
}

#[test]
fn second_attach_reset_discards_incomplete_rebuild() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let attach = reconnect_attach(&mut c);
    let retry = rebuild(&mut c, attach, 2, 48, 100);
    c.event(101, "extension.discarded", json!({}));
    let retry = rebuild(&mut c, retry, 2, 60, 110);
    assert!(c.result(retry, attached(2, 0)).is_empty());
    assert_eq!(c.session().seq(), 110);
    assert_eq!(c.session().rows().len(), 2);
    assert!(matches!(&c.session().rows()[0][0], Entry::History(item) if item.seq == 58));
}

#[test]
fn review_reset_unrelated_detach_refusal_does_not_cancel_rebuild() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let attach = reconnect_attach(&mut c);
    let commands = c.error_data(attach, reset_data(2, 48, 100));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":48,"include_thinking":true}),
    );
    let detach = c.send(Method::SessionDetach, json!({"session_id":"s"}));
    let commands = c.result(page, json!({"has_more":false,"items":[]}));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.error(detach, "not_attached").is_empty());
    let commands = c.result(pull, minimal(2, 3));
    assert_eq!(commands.len(), 1, "detach refusal stopped the retry");
    let retry = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":100}),
    );
    c.event(101, "extension.replayed", json!({}));
    assert!(c.result(retry, attached(2, 1)).is_empty());
    assert!(c.session().subscribed());
    assert_eq!(c.session().seq(), 101);
}

#[test]
fn review_reset_durable_session_gone_during_reconnect_can_be_loaded() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let attach = reconnect_attach(&mut c);
    let retry = rebuild(&mut c, attach, 2, 48, 100);
    let retired = c.connection;
    let late = c.resolve(json!({"jsonrpc":"2.0","id":retry,"result":attached(2, 0)}));
    c.reconnect();
    let commands = c.initialize(true);
    let history = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":48,"include_thinking":true}),
    );
    assert!(c.store.reply(retired, late).is_empty());
    assert!(c.error(history, "session_not_found").is_empty());
    assert!(!c.session().subscribed());
    assert!(c.session().rows().is_empty());
    assert!(
        c.store.load("s").is_some(),
        "durable load not offered: {:?}",
        c.session().fault()
    );
    assert!(c.session().fault().is_none());
    c.reconnect();
    assert!(
        c.initialize(true).is_empty(),
        "must not auto-load or reattach"
    );
    let load = c.store.load("s").unwrap();
    let load = c.expect(vec![load], Method::SessionLoad, json!({"session_id":"s"}));
    let commands = c.result(load, info(3));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(3, 1)).is_empty());
    assert_eq!(c.session().opening(), Some(3));
    assert!(c.session().subscribed());
}

fn replay_across_reset(items: Value, events: &[(&str, Value)]) -> Client {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let attach = reconnect_attach(&mut c);
    let commands = c.error_data(attach, reset_data(2, 48, 100));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":48,"include_thinking":true}),
    );
    let commands = c.result(page, json!({"has_more":false,"items":items}));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    let commands = c.result(pull, minimal(2, 3));
    let retry = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":100}),
    );
    for (i, (tag, fields)) in events.iter().enumerate() {
        assert!(c.event(101 + i as i64, tag, fields.clone()).is_empty());
    }
    let replayed = events.len() as i64;
    assert!(c.result(retry, attached(2, replayed)).is_empty());
    assert_eq!(c.session().seq(), 100 + replayed);
    c
}

#[test]
fn review_reset_reference_overlap_has_one_run_start() {
    let start = json!({"prompt_hash":"hash","trigger":"prompt"});
    let c = replay_across_reset(
        json!([{"seq":47,"type":"run_started","run_id":"r"}]),
        &[
            ("run.started", start.clone()),
            ("run.started", start),
            (
                "run.started",
                json!({"run_id":"other","prompt_hash":"other","trigger":"prompt"}),
            ),
        ],
    );
    let [same_run, other_run] = c.session().rows() else {
        panic!("duplicate run start: {:?}", c.session().rows())
    };
    assert!(
        matches!(same_run.as_slice(), [Entry::History(item), Entry::Event(event)]
        if item.run_id.as_deref() == Some("r") && matches!(event.as_ref(), Event::RunStarted(e) if e.run_id == "r" && e.seq == 102))
    );
    assert!(matches!(other_run.as_slice(), [Entry::Event(event)]
        if matches!(event.as_ref(), Event::RunStarted(e) if e.run_id == "other")));
}

#[test]
fn review_reset_run_settle_overlaps_without_merging_the_run_start() {
    let c = replay_across_reset(
        json!([{"seq":46,"type":"run_started","run_id":"r"},
               {"seq":47,"type":"run_settled","run_id":"r","reason":"end_turn"}]),
        &[(
            "run.settled",
            json!({"reason":"end_turn","detail":{"source":"end_turn"}}),
        )],
    );
    let [start, settle] = c.session().rows() else {
        panic!("run start and settle should have one row each")
    };
    assert!(matches!(start.as_slice(), [Entry::History(item)] if item.type_ == "run_started"));
    assert!(
        matches!(settle.as_slice(), [Entry::History(item), Entry::Event(event)]
        if item.type_ == "run_settled" && matches!(event.as_ref(), Event::RunSettled(e) if e.run_id == "r"))
    );
}

#[test]
fn recheck_crash_retry_keeps_distinct_jobs_on_the_same_handle() {
    let c = replay_across_reset(crash_job_history(), &crash_job_replay());
    assert_crash_job_rows(c.session().rows());
}

fn crash_job_history() -> Value {
    json!([
        {"seq":9,"type":"job_started","run_id":"r","handle":"r1","tool":"echo"},
        {"seq":10,"type":"job_ended","run_id":"r","handle":"r1","tool":"echo","text":"orphan interrupted"},
        {"seq":11,"type":"job_started","run_id":"r","handle":"r1","tool":"echo"},
        {"seq":12,"type":"job_ended","run_id":"r","handle":"r1","tool":"echo","text":"replayed result"}
    ])
}

fn crash_job_replay() -> [(&'static str, Value); 2] {
    [
        (
            "job.started",
            json!({"job":"j2","handle":"r1","tool":"echo"}),
        ),
        (
            "job.ended",
            json!({"run_id":null,"job":"j2","handle":"r1","tool":"echo","input_id":"i2","outcome":"ok"}),
        ),
    ]
}

fn assert_crash_job_rows(rows: &[Vec<Entry>]) {
    let [old_start, old_end, new_start, new_end, started, ended] = rows else {
        panic!("job history and replay must not merge on the reused handle: {rows:?}");
    };
    for (row, seq, kind) in [
        (old_start, 9, "job_started"),
        (old_end, 10, "job_ended"),
        (new_start, 11, "job_started"),
        (new_end, 12, "job_ended"),
    ] {
        assert!(
            matches!(row.as_slice(), [Entry::History(item)] if item.seq == seq && item.type_ == kind)
        );
    }
    assert!(
        matches!(old_end.as_slice(), [Entry::History(item)] if item.text.as_deref() == Some("orphan interrupted"))
    );
    assert!(
        matches!(new_end.as_slice(), [Entry::History(item)] if item.text.as_deref() == Some("replayed result"))
    );
    assert!(
        matches!(started.as_slice(), [Entry::Event(event)] if matches!(event.as_ref(), Event::JobStarted(e) if e.job == "j2"))
    );
    assert!(
        matches!(ended.as_slice(), [Entry::Event(event)] if matches!(event.as_ref(), Event::JobEnded(e) if e.job == "j2"))
    );
}

#[test]
fn recheck_closed_list_during_recovery_allows_explicit_load() {
    let (mut c, history) = reset_waiting_for_history();
    let list = c.send(Method::SessionList, json!({}));
    let pull = empty_recovery_history(&mut c, history);
    assert!(c.result(list, closed_list()).is_empty());
    assert!(
        c.store.load("s").is_some(),
        "in-scope closed list was ignored"
    );
    assert!(c.error(pull, "session_closed").is_empty());
    assert_closed_for_explicit_load(&mut c);
}

#[test]
fn recheck_closed_list_does_not_retire_a_pending_reattach() {
    let (mut c, history) = reset_waiting_for_history();
    let list = c.send(Method::SessionList, json!({}));
    let pull = empty_recovery_history(&mut c, history);
    let commands = c.result(pull, minimal(2, 3));
    let retry = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":100}),
    );
    assert!(c.result(list, closed_list()).is_empty());
    assert!(c.store.load("s").is_none());
    assert!(c.result(retry, attached(2, 0)).is_empty());
    assert!(c.session().subscribed());
    assert_eq!(c.session().seq(), 100);
}

#[test]
fn recheck_session_closed_during_recovery_allows_explicit_load() {
    for step in [
        Method::SessionHistory,
        Method::SessionLiveState,
        Method::SessionAttach,
    ] {
        let (mut c, history) = reset_waiting_for_history();
        let request = match step {
            Method::SessionHistory => history,
            Method::SessionLiveState => empty_recovery_history(&mut c, history),
            Method::SessionAttach => {
                let pull = empty_recovery_history(&mut c, history);
                let commands = c.result(pull, minimal(2, 3));
                c.expect(
                    commands,
                    Method::SessionAttach,
                    json!({"session_id":"s","after_seq":100}),
                )
            }
            _ => unreachable!(),
        };
        assert!(c.error(request, "session_closed").is_empty());
        assert!(
            c.store.load("s").is_some(),
            "closed at {step:?}: {:?}",
            c.session().fault()
        );
        assert_closed_for_explicit_load(&mut c);
    }
}

fn reset_waiting_for_history() -> (Client, RequestId) {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let attach = reconnect_attach(&mut c);
    let commands = c.error_data(attach, reset_data(2, 48, 100));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":48,"include_thinking":true}),
    );
    (c, page)
}

fn empty_recovery_history(c: &mut Client, history: RequestId) -> RequestId {
    let commands = c.result(history, json!({"has_more":false,"items":[]}));
    c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    )
}

fn assert_closed_for_explicit_load(c: &mut Client) {
    assert!(!c.session().subscribed());
    assert!(c.session().rows().is_empty());
    assert!(c.session().fault().is_none());
    c.reconnect();
    assert!(
        c.initialize(true).is_empty(),
        "must not auto-load or reattach"
    );
    let load = c.store.load("s").unwrap();
    let load = c.expect(vec![load], Method::SessionLoad, json!({"session_id":"s"}));
    let commands = c.result(load, info(3));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(3, 1)).is_empty());
    assert_eq!(c.session().opening(), Some(3));
    assert!(c.session().subscribed());
}

#[test]
fn review_reset_job_start_without_history_id_keeps_separate_rows() {
    let c = replay_across_reset(
        json!([{"seq":46,"type":"tool_call","run_id":"r","handle":"r2","tool":"bash"},
               {"seq":47,"type":"job_started","run_id":"r","handle":"r2","tool":"bash"}]),
        &[(
            "job.started",
            json!({"job":"j1","handle":"r2","tool":"bash"}),
        )],
    );
    let [tool, recorded, replayed] = c.session().rows() else {
        panic!("tool call and both job start entries must survive")
    };
    assert!(matches!(tool.as_slice(), [Entry::History(item)] if item.type_ == "tool_call"));
    assert!(matches!(recorded.as_slice(), [Entry::History(item)] if item.type_ == "job_started"));
    assert!(matches!(replayed.as_slice(), [Entry::Event(event)]
        if matches!(event.as_ref(), Event::JobStarted(e) if e.job == "j1")));
}

#[test]
fn review_reset_job_end_without_history_id_keeps_recorded_text() {
    let c = replay_across_reset(
        json!([{"seq":46,"type":"job_started","run_id":"r","handle":"r2","tool":"bash"},
               {"seq":47,"type":"job_ended","run_id":"r","handle":"r2","tool":"bash","text":"job result"}]),
        &[(
            "job.ended",
            json!({"job":"j1","handle":"r2","tool":"bash","input_id":"i1","outcome":"ok","run_id":null}),
        )],
    );
    let [start, recorded, replayed] = c.session().rows() else {
        panic!("job start and both job end entries must survive")
    };
    assert!(matches!(start.as_slice(), [Entry::History(item)] if item.type_ == "job_started"));
    assert!(
        matches!(recorded.as_slice(), [Entry::History(item)] if item.text.as_deref() == Some("job result"))
    );
    assert!(matches!(replayed.as_slice(), [Entry::Event(event)]
        if matches!(event.as_ref(), Event::JobEnded(e) if e.job == "j1")));
}

#[test]
fn review_reset_input_replay_does_not_replace_unkeyed_history_messages() {
    let c = replay_across_reset(
        json!([{"seq":47,"type":"message","run_id":"r","role":"user","text":"delivered text"}]),
        &[
            ("input.queued", json!({"input_id":"i1","mode":"steer"})),
            ("input.delivered", json!({"input_id":"i1","mode":"steer"})),
        ],
    );
    let [message, queued, delivered] = c.session().rows() else {
        panic!("message, queue, and delivery are distinct wire entries")
    };
    assert!(
        matches!(message.as_slice(), [Entry::History(item)] if item.text.as_deref() == Some("delivered text"))
    );
    assert!(
        matches!(queued.as_slice(), [Entry::Event(event)] if matches!(event.as_ref(), Event::InputQueued(e) if e.input_id == "i1"))
    );
    assert!(
        matches!(delivered.as_slice(), [Entry::Event(event)] if matches!(event.as_ref(), Event::InputDelivered(e) if e.input_id == "i1"))
    );
}

fn minimal(opening: i64, rev: i64) -> Value {
    json!({"opening":opening,"state":{"rev":rev,"truncated":true,"admission":"idle","session":{"id":"s"}}})
}

fn full(rev: i64, feed: Value) -> Value {
    json!({"opening":2,"state":{"rev":rev,"admission":"idle","session":live_session(),
        "model":{"chat":"fixture","context_limit":100}, "context":{"limit":100}, "usage":{"cache_read":0,"input":0,"output":0},
        "feeds":{"f":{"name":"avenor-status","kind":"state","status":"running","attempt":1,"value":feed}}}})
}

fn live_session() -> Value {
    json!({"id":"s","mode":"logged","records_dir":"logs","working_dir":"work"})
}

#[test]
fn live_refresh_waits_for_tick_discards_foreign_and_replaces_projection() {
    let mut c = Client::new();
    c.initialize(true);
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(
        c.result(
            pull,
            full(
                1,
                json!({"children":[{"runtime_id":"x","unknown":{"state":7}}]})
            )
        )
        .is_empty()
    );
    assert!(c.session().live().authoritative().is_some());
    let children = c
        .session()
        .live()
        .avenor()
        .unwrap()
        .children
        .as_ref()
        .unwrap();
    assert_eq!(children["x"]["unknown"]["state"], 7);
    assert!(c.hint(9, 99).is_empty());
    let commands = c.hint(2, 3);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.hint(2, 5).is_empty());
    assert!(c.error(pull, "busy").is_empty());
    assert!(c.hint(2, 6).is_empty());
    assert_eq!(
        (
            c.session().live().hinted_rev(),
            c.session().live().applied_rev()
        ),
        (Some(6), Some(1))
    );
    assert!(c.session().live().authoritative().is_none());
    let commands = c.store.retry_due(c.connection);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(9, 99)).is_empty());
    assert_eq!(c.session().live().applied_rev(), Some(1));
    let commands = c.hint(2, 7);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    let commands = c.result(pull, full(6, json!({"runs":{"running":3}})));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    let avenor = c.session().live().avenor().unwrap();
    assert!(avenor.children.is_none());
    assert_eq!(avenor.value["runs"]["running"], 3);
    let mut summary = minimal(2, 7);
    summary["state"]["context"] = json!({"limit":100});
    summary["state"]["model"] = json!({"chat":"fixture","context_limit":100});
    summary["state"]["session"] = live_session();
    summary["state"]["counts"] = json!({"feeds":1});
    assert!(c.result(pull, summary).is_empty());
    assert!(
        matches!(c.session().live().snapshot(), Some(poo::LiveState::Summary(s)) if s.counts.as_ref().unwrap()["feeds"] == 1)
    );
    assert!(c.session().live().avenor().is_none());
    assert!(c.session().live().authoritative().is_none());
    let commands = c.hint(2, 8);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.error(pull, "live_state_too_large").is_empty());
    assert!(c.store.retry_due(c.connection).is_empty());
    assert!(c.hint(2, 8).is_empty());
}

#[test]
fn competing_answer_retires_the_prompt_and_reask_uses_its_new_id() {
    let mut c = Client::new();
    c.initialize(false);
    c.create();
    c.ask(json!("opaque"));
    assert_eq!(c.session().asks()["a"].id(), "opaque");
    for id in ["other-session", "s"] {
        assert!(
            c.notify(
                "permission/resolved",
                json!({"session_id":id,"ask_id":"a","decision":"allow","answered_by":"wire"})
            )
            .is_empty()
        );
        assert_eq!(c.session().asks().contains_key("a"), id != "s");
    }
    assert!(c.answer(json!("opaque")).is_none());
    c.ask(json!(42));
    assert!(c.answer(json!("opaque")).is_none());
    assert!(
        matches!(c.answer(json!(42)), Some(Command::Answer(frame)) if frame["id"] == 42 && frame["result"]["decision"] == "allow")
    );
    assert!(c.answer(json!(42)).is_none());
    c.ask(json!(43));
    assert!(c.event(1, "permission.answered", json!({"ask_id":"a","decision":"allow","answered_by":"wire","reason":"policy","provenance":"wire"})).is_empty());
    assert!(c.answer(json!(43)).is_none());
    assert_eq!(c.session().rows().len(), 1);
}

#[test]
fn spike_s2_resumes_cursor_and_not_the_lost_prompt_write() {
    let mut c = Client::new();
    c.initialize(true);
    let _old_pull = c.create();
    c.send(
        Method::RunPrompt,
        json!({"session_id":"s","text":"do not replay"}),
    );
    c.event(
        1,
        "run.started",
        json!({"prompt_hash":"fixture","trigger":"prompt"}),
    );
    c.ask(json!("old ask"));
    c.reconnect();
    assert!(c.session().asks().is_empty());
    let commands = c.initialize(true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":1}),
    );
    for seq in 2..=7 {
        assert!(c.event(seq, "turn.started", json!({"turn":seq})).is_empty());
    }
    assert_eq!(c.session().seq(), 1);
    let commands = c.result(attach, attached(2, 6));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    let mut snap = minimal(2, 10);
    snap["state"]["run"] = json!({"id":"r","phase":"running"});
    assert!(c.result(pull, snap).is_empty());
    assert!(
        matches!(c.session().live().snapshot(), Some(poo::LiveState::Minimal(s)) if s.run.as_ref().unwrap().id == "r")
    );
    assert_eq!(c.session().seq(), 7);
    for seq in 8..=11 {
        assert!(c.event(seq, "turn.started", json!({"turn":seq})).is_empty());
    }
    assert!(
        c.event(
            12,
            "run.settled",
            json!({"reason":"end_turn","detail":{"source":"end_turn"}})
        )
        .is_empty()
    );
    let events: Vec<_> = c
        .session()
        .rows()
        .iter()
        .flatten()
        .filter_map(|entry| {
            let Entry::Event(e) = entry else {
                return None;
            };
            e.position().map(|(_, seq)| seq)
        })
        .collect();
    assert_eq!(events, (1..=12).collect::<Vec<_>>());
    assert!(c.session().subscribed());
}

#[test]
fn plays_recorded_session_exchanges() {
    let mut c = Client::new();
    let mut recorded = HashMap::new();
    let mut asks = HashMap::new();
    let mut owners = HashMap::new();
    let mut followups = Vec::new();
    let (mut events, mut answers, mut loaded) = (0, 0, 0);
    for (n, line) in include_str!("../../../../contracts/poo/conformance.ndjson")
        .lines()
        .enumerate()
    {
        let mut frame: Value = serde_json::from_str(line).unwrap();
        let id = frame["id"].clone();
        if let Some(method) = frame["method"].as_str() {
            match (method, id.is_null()) {
                ("permission/ask", _) => {
                    asks.insert(id, frame["params"].clone());
                    c.recv(frame);
                }
                ("event", _) => {
                    let (sid, seq) = (
                        frame["params"]["session_id"].as_str().unwrap().to_owned(),
                        frame["params"]["seq"].as_i64().unwrap(),
                    );
                    // The capture multiplexes delayed events from older streams.
                    let owner = owners[&sid];
                    let before = c.store.session(&sid).unwrap().seq();
                    let frame = Incoming::decode(line).unwrap();
                    assert!(c.store.incoming(owner, frame).is_empty());
                    let s = c.store.session(&sid).unwrap();
                    assert!(s.fault().is_none(), "line {}: {:?}", n + 1, s.fault());
                    let expected = if owner == c.connection { seq } else { before };
                    assert_eq!(s.seq(), expected, "line {}", n + 1);
                    events += 1;
                }
                (_, true) => {
                    c.recv(frame);
                }
                (_, false) => {
                    let method = Method::from_name(method).unwrap();
                    if method == Method::Initialize {
                        c.reconnect();
                        recorded.clear();
                        asks.clear();
                        followups.clear();
                    }
                    if method == Method::SessionLoad
                        && let Some(cmd) = c
                            .store
                            .load(frame["params"]["session_id"].as_str().unwrap())
                    {
                        assert!(matches!(
                            cmd,
                            Command::Request {
                                method: Method::SessionLoad,
                                ..
                            }
                        ));
                        loaded += 1;
                    }
                    let params = &frame["params"];
                    let emitted = followups.iter().position(|command| {
                        matches!(command,
                        Command::Request { method: sent, params: body } if *sent == method
                            && body["session_id"] == params["session_id"]
                            && body["before_seq"] == params["before_seq"])
                    });
                    let call = if let Some(index) = emitted {
                        c.dispatch(&followups.remove(index))
                    } else {
                        c.send(method, params.clone())
                    };
                    recorded.insert(id, call);
                }
            }
        } else if let Some(ask) = asks.remove(&id) {
            let reply = c.store.answer(
                c.connection,
                ask["session_id"].as_str().unwrap(),
                ask["ask_id"].as_str().unwrap(),
                &id,
                serde_json::from_value(frame["result"].clone()).unwrap(),
            );
            assert!(
                matches!(reply, Some(Command::Answer(answer)) if answer["id"] == id),
                "line {}",
                n + 1
            );
            answers += 1;
        } else if let Some(id) = recorded.remove(&id) {
            frame["id"] = json!(id);
            let reply = c.resolve(frame);
            assert!(
                !matches!(reply.outcome, Err(derby_wire::ReplyError::Decode(_))),
                "line {}: {reply:?}",
                n + 1
            );
            if let Ok(
                derby_wire::CallResult::SessionCreate(info)
                | derby_wire::CallResult::SessionLoad(info)
                | derby_wire::CallResult::SessionFork(info),
            ) = &reply.outcome
            {
                owners.insert(info.session_id.clone(), c.connection);
            }
            followups.extend(c.store.reply(c.connection, reply));
        }
    }
    assert!(
        events > 600 && answers > 5 && loaded > 5,
        "{events} events, {answers} answers, {loaded} loads"
    );
}

#[test]
fn changed_opening_detaches_then_replays_from_zero() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    c.event(1, "extension.old", json!({}));
    c.reconnect();
    let commands = c.initialize(true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":1}),
    );
    let mut changed = attached(3, 0);
    changed["history_before_seq"] = json!(30);
    let commands = c.result(attach, changed.clone());
    assert_eq!(c.session().seq(), 0);
    assert!(!c.session().subscribed());
    let detach = c.expect(commands, Method::SessionDetach, json!({"session_id":"s"}));
    assert!(c.event(1, "extension.discard", json!({})).is_empty());
    let commands = c.result(detach, json!({}));
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":0}),
    );
    assert!(c.event(1, "extension.replayed", json!({})).is_empty());
    assert!(!c.session().subscribed());
    changed["replayed"] = json!(1);
    let mut commands = c.result(attach, changed);
    assert!(matches!(
        commands.pop(),
        Some(Command::Request {
            method: Method::SessionLiveState,
            ..
        })
    ));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":30,"include_thinking":true}),
    );
    assert!(
        c.result(
            page,
            json!({"items":[{"seq":29,"type":"message"}],"has_more":false})
        )
        .is_empty()
    );
    assert!(c.session().subscribed());
    assert_eq!(
        (
            c.session().opening(),
            c.session().seq(),
            c.session().rows().len()
        ),
        (Some(3), 1, 2)
    );
    assert!(
        matches!(&c.session().rows()[1][0], Entry::Event(e) if matches!(e.as_ref(), Event::Unknown(v) if v["type"] == "extension.replayed"))
    );
}

#[test]
fn reconnect_without_live_state_refuses_to_guess_a_cursor() {
    let mut c = Client::new();
    c.initialize(false);
    let create = c.send(Method::SessionCreate, json!({}));
    let mut legacy = info(2);
    legacy.as_object_mut().unwrap().remove("opening");
    c.result(create, legacy);
    c.event(1, "extension.one", json!({}));
    c.reconnect();
    assert!(c.initialize(false).is_empty());
    assert!(c.store.attach("s").is_none());
    assert_eq!(c.session().fault(), Some(&Fault::ResumeUnsupported));
    assert!(!c.session().subscribed());
    assert_eq!((c.session().seq(), c.session().rows().len()), (1, 1));
}

#[test]
fn incomplete_replay_never_publishes_a_subscription() {
    for (malformed, count) in [(true, 2), (true, 1), (false, 2)] {
        let mut c = Client::new();
        c.initialize(true);
        let command = c.store.attach("s").unwrap();
        let attach = c.expect(
            vec![command],
            Method::SessionAttach,
            json!({"session_id":"s"}),
        );
        c.event(1, "extension.one", json!({}));
        if malformed {
            c.notify(
                "event",
                json!({"session_id":"s","type":"extension.bad","seq":null}),
            );
        }
        let commands = c.result(attach, attached(2, count));
        assert!(
            !c.session().subscribed(),
            "malformed={malformed}, count={count}"
        );
        assert_eq!((c.session().seq(), c.session().rows().len()), (0, 0));
        assert_eq!(c.session().fault(), Some(&Fault::ReplayGap));
        c.expect(
            commands,
            Method::SessionHistory,
            json!({"session_id":"s","include_thinking":true}),
        );
    }
}

#[test]
fn confirmed_remote_close_retires_the_attachment_and_admits_load() {
    let closed = json!({"sessions":[{"session_id":"s","mode":"logged","open":false,"working_dir":"/","created_at":"2026-12-13"}],"has_more":false});
    for missing_pull in [true, false] {
        let mut c = Client::new();
        c.initialize(true);
        let commands = c.create();
        let pull = c.expect(
            commands,
            Method::SessionLiveState,
            json!({"session_id":"s"}),
        );
        c.ask(json!(91));
        let old_list = c.send(Method::SessionList, json!({}));
        if missing_pull {
            assert!(c.error(pull, "session_not_found").is_empty());
        } else {
            let list = c.send(Method::SessionList, json!({}));
            assert!(c.result(list, closed.clone()).is_empty());
        }
        assert!(!c.session().subscribed());
        assert!(c.answer(json!(91)).is_none());
        let command = c.store.load("s").unwrap();
        let load = c.expect(
            vec![command],
            Method::SessionLoad,
            json!({"session_id":"s"}),
        );
        let commands = c.result(load, info(3));
        let new_pull = c.expect(
            commands,
            Method::SessionLiveState,
            json!({"session_id":"s"}),
        );
        assert!(c.result(old_list, closed.clone()).is_empty());
        if !missing_pull {
            assert!(c.error(pull, "session_not_found").is_empty());
        }
        assert!(c.session().subscribed());
        assert!(c.result(new_pull, minimal(3, 1)).is_empty());
        assert_eq!(c.session().live().applied_rev(), Some(1));
    }
}

#[test]
fn refused_load_leaves_an_explicit_load_available() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    c.result(close, json!({}));
    let command = c.store.load("s").unwrap();
    let load = c.expect(
        vec![command],
        Method::SessionLoad,
        json!({"session_id":"s"}),
    );
    assert!(c.error(load, "session_locked").is_empty());
    assert!(c.store.retry_due(c.connection).is_empty());
    let command = c.store.load("s").unwrap();
    let load = c.expect(
        vec![command],
        Method::SessionLoad,
        json!({"session_id":"s"}),
    );
    assert_eq!(c.result(load, info(3)).len(), 1);
    assert!(c.session().subscribed());
}

#[test]
fn oversized_snapshot_waits_for_a_newer_hint() {
    let mut c = Client::new();
    c.initialize(true);
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 0)).is_empty());
    let commands = c.hint(2, 1);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.error(pull, "live_state_too_large").is_empty());
    assert!(c.store.retry_due(c.connection).is_empty());
    assert!(c.hint(2, 1).is_empty());
    assert!(c.hint(7, 2).is_empty());
    let commands = c.hint(2, 2);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 2)).is_empty());
    assert_eq!(c.session().live().applied_rev(), Some(2));
}

#[test]
fn newer_hint_outruns_oversized_reply() {
    let mut c = Client::new();
    c.initialize(true);
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    c.result(pull, minimal(2, 0));
    let commands = c.hint(2, 1);
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.hint(2, 2).is_empty());
    let commands = c.error(pull, "live_state_too_large");
    let next = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(next, minimal(2, 2)).is_empty());
    assert_eq!(c.session().live().applied_rev(), Some(2));
}

#[test]
fn replay_gap_recovery_uses_the_confirmed_opening() {
    let mut c = Client::new();
    c.initialize(true);
    let command = c.store.attach("s").unwrap();
    let attach = c.expect(
        vec![command],
        Method::SessionAttach,
        json!({"session_id":"s"}),
    );
    c.event(1, "extension.one", json!({}));
    let commands = c.result(attach, attached(3, 2));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","include_thinking":true}),
    );
    let commands = c.result(
        page,
        json!({"items":[{"seq":12,"type":"message"}],"has_more":false}),
    );
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(3, 4)).is_empty());
    let s = c.session();
    assert_eq!(
        (s.opening(), s.subscribed(), s.seq(), s.live().applied_rev()),
        (Some(3), false, 0, Some(4))
    );
    assert_eq!(s.fault(), Some(&Fault::ReplayGap));
}

#[test]
fn close_marks_the_session_closed_and_drops_its_live_projection() {
    let mut c = Client::new();
    c.initialize(true);
    let commands = c.create();
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    c.result(pull, minimal(2, 1));
    assert!(c.session().live().snapshot().is_some());
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    assert!(c.result(close, json!({})).is_empty());
    assert!(c.session().closed());
    assert!(!c.session().subscribed());
    assert!(c.session().live().snapshot().is_none());
    assert!(c.session().live().avenor().is_none());
    assert!(c.store.load("s").is_some());
}

#[test]
fn older_history_server_falls_back_without_thinking_and_keeps_it_off() {
    let mut c = Client::new();
    c.initialize(true);
    let create = c.send(Method::SessionCreate, json!({}));
    let mut created = info(2);
    created["history_before_seq"] = json!(50);
    let commands = c.result(create, created);
    let history = c.dispatch(&commands[0]);
    assert!(
        c.session().rows().is_empty(),
        "history must not apply before its reply"
    );
    let commands = c.error_data(
        history,
        json!({"code":"unknown_field","detail":"json: unknown field \"include_thinking\""}),
    );
    let retry = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":50}),
    );
    let commands = c.result(
        retry,
        json!({"has_more":true,"items":[
            {"seq":49,"type":"message","role":"assistant","thinking":"weighing","text":"answer"}]}),
    );
    let next = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","before_seq":49}),
    );
    c.result(
        next,
        json!({"has_more":false,"items":[{"seq":48,"type":"message","role":"user","text":"question"}]}),
    );
    assert!(
        c.session().rows().iter().flatten().any(|entry| matches!(
            entry,
            Entry::History(item)
                if item.thinking.as_deref() == Some("weighing")
                    && item.text.as_deref() == Some("answer")
        )),
        "the fallback page lost recorded reasoning"
    );
}

#[test]
fn closed_list_does_not_consume_pending_load_success() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    c.result(close, json!({}));
    let command = c.store.load("s").unwrap();
    let load = c.expect(
        vec![command],
        Method::SessionLoad,
        json!({"session_id":"s"}),
    );
    let list = c.send(Method::SessionList, json!({}));
    c.result(list, closed_list());
    assert!(c.store.load("s").is_none());
    let commands = c.result(load, info(3));
    c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.session().subscribed());
    assert_eq!(c.session().opening(), Some(3));
}

#[test]
fn confirmed_attach_keeps_pending_close_for_the_same_opening() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    c.reconnect();
    let commands = c.initialize(true);
    let attach = c.expect(
        commands,
        Method::SessionAttach,
        json!({"session_id":"s","after_seq":0}),
    );
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    c.result(attach, attached(2, 0));
    c.result(close, json!({}));
    assert!(!c.session().subscribed());
    assert!(c.store.load("s").is_some());
}

fn closed_list() -> Value {
    json!({"sessions":[{"session_id":"s","mode":"logged","open":false,"working_dir":"/","created_at":"2026-12-13"}],"has_more":false})
}

#[test]
fn lost_load_ack_requires_read_reconciliation_before_another_load() {
    for landed in [false, true] {
        let mut c = Client::new();
        c.initialize(true);
        c.create();
        let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
        c.result(close, json!({}));
        let command = c.store.load("s").unwrap();
        let load = c.expect(
            vec![command],
            Method::SessionLoad,
            json!({"session_id":"s"}),
        );
        assert!(c.store.is_pending(c.connection, load));
        let original = derby_state::UncertainLoad {
            connection: c.connection,
            request: load,
        };
        c.reconnect();
        let commands = c.initialize(true);
        assert_eq!(c.session().uncertain_load(), Some(original));
        assert!(c.store.load("s").is_none());
        let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
        if landed {
            c.result(attach, attached(3, 0));
            assert!(c.session().subscribed());
            assert!(c.store.load("s").is_none());
        } else {
            assert!(c.error(attach, "session_not_found").is_empty());
            assert!(c.store.load("s").is_some());
        }
        assert_eq!(c.session().uncertain_load(), None);
    }
}

#[test]
fn load_success_naming_another_session_is_uncertain() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    c.result(close, json!({}));
    let command = c.store.load("s").unwrap();
    let load = c.expect(
        vec![command],
        Method::SessionLoad,
        json!({"session_id":"s"}),
    );
    let mut other = info(2);
    other["session_id"] = json!("other-session");
    other["history_before_seq"] = json!(30);
    c.result(load, other);
    assert!(c.session().uncertain_load().is_some());
    assert!(
        c.store.load("s").is_none(),
        "an untrusted load reply admitted a retry"
    );
}

#[test]
fn close_still_applies_after_detaching_the_same_opening() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    let detach = c.send(Method::SessionDetach, json!({"session_id":"s"}));
    let close = c.send(Method::SessionClose, json!({"session_id":"s"}));
    c.result(detach, json!({}));
    assert!(c.store.is_pending(c.connection, close));
    c.result(close, json!({}));
    assert!(!c.store.is_pending(c.connection, close));
    assert!(c.store.load("s").is_some());
}

#[test]
fn unrelated_history_failure_cannot_consume_recovery_page() {
    let mut c = Client::new();
    c.initialize(false);
    c.create();
    c.event(1, "extension.one", json!({}));
    let commands = c.event(3, "extension.three", json!({}));
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","include_thinking":true}),
    );
    // Match the generated wire parameters exactly: ownership is not inferred from them.
    let other = c.send(
        Method::SessionHistory,
        json!({"session_id":"s","include_thinking":true}),
    );
    assert!(c.error(other, "invalid_params").is_empty());
    assert!(c.store.is_pending(c.connection, page));
    c.result(
        page,
        json!({"items":[{"seq":3,"type":"message","text":"recovery page"}],"has_more":false}),
    );
    assert!(
        matches!(&c.session().rows()[0][0], Entry::History(item) if item.text.as_deref() == Some("recovery page"))
    );
}

#[test]
fn fork_reply_outlives_source_close_or_detach() {
    for method in [Method::SessionClose, Method::SessionDetach] {
        let mut c = Client::new();
        c.initialize(true);
        c.create();
        let fork = c.send(Method::SessionFork, json!({"session_id":"s"}));
        let retire = c.send(method, json!({"session_id":"s"}));
        c.result(retire, json!({}));
        let mut child = info(3);
        child["session_id"] = json!("child");
        let commands = c.result(fork, child);
        assert!(!c.session().subscribed());
        assert!(c.store.session("child").is_some_and(Session::subscribed));
        c.expect(
            commands,
            Method::SessionLiveState,
            json!({"session_id":"child"}),
        );
    }
}

#[test]
fn early_event_before_create_reply_is_replayed_without_replay_gap() {
    let mut c = Client::new();
    c.initialize(true);
    let create = c.send(Method::SessionCreate, json!({"working_dir":"-"}));
    // Older proxy builds can emit seq 1 (for example feed.started) before the
    // session/create reply reaches the client.
    assert!(
        c.event(
            1,
            "feed.started",
            json!({"feed":"avenor-status","origin":"feed","attempt":1})
        )
        .is_empty()
    );
    let commands = c.result(create, info(2));
    c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.session().subscribed());
    assert_eq!(c.session().seq(), 1);
    assert!(
        c.event(
            2,
            "run.started",
            json!({"run_id":"r1","trigger":"prompt","prompt_hash":"abc"})
        )
        .is_empty()
    );
    assert!(c.session().subscribed());
    assert_eq!(c.session().seq(), 2);
    assert!(c.session().fault().is_none());
}

#[test]
fn explicit_attach_retries_a_blocked_session() {
    let mut c = Client::new();
    c.initialize(true);
    c.create();
    // Skip seq 1 to force ReplayGap -> Phase::Blocked.
    let commands = c.event(
        2,
        "run.started",
        json!({"run_id":"r1","trigger":"prompt","prompt_hash":"abc"}),
    );
    let page = c.expect(
        commands,
        Method::SessionHistory,
        json!({"session_id":"s","include_thinking":true}),
    );
    let commands = c.result(page, json!({"items":[],"has_more":false}));
    let pull = c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.result(pull, minimal(2, 2)).is_empty());
    assert!(!c.session().subscribed());
    assert_eq!(c.session().fault(), Some(&Fault::ReplayGap));

    // Clicking Retry calls Store::attach("s"). Because the server still holds
    // this connection's subscription, Derby must detach first so live frames
    // cannot interleave with the fresh full re-attach replay.
    let retry = c
        .store
        .attach("s")
        .expect("blocked session must allow explicit retry attach");
    let detach = c.expect(
        vec![retry],
        Method::SessionDetach,
        json!({"session_id":"s"}),
    );
    let commands = c.result(detach, json!({}));
    let attach = c.expect(commands, Method::SessionAttach, json!({"session_id":"s"}));
    assert!(
        c.event(
            1,
            "run.started",
            json!({"run_id":"r1","trigger":"prompt","prompt_hash":"abc"})
        )
        .is_empty()
    );
    let commands = c.result(attach, json!({"session_id":"s","opening":2,"replayed":1}));
    c.expect(
        commands,
        Method::SessionLiveState,
        json!({"session_id":"s"}),
    );
    assert!(c.session().subscribed());
    assert_eq!(c.session().seq(), 1);
    assert!(c.session().fault().is_none());
}
