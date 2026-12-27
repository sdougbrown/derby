mod overview;
mod room;
mod work;
use super::*;
use crate::{
    app, draft,
    model::{ActiveView, Model},
};
use derby_link::{Failure, Inbound, Inbox, Outbound, TransferTicket};
use derby_state::submission::upload::*;
use rune::{Env, Key, KeyEvent, Runtime};
use serde_json::{Value, json};

fn host(id: &str) -> HostDescriptor {
    HostDescriptor {
        id: HostId::new(id).unwrap(),
        kind: HostKind::Remote,
        name: "Derby".into(),
        endpoint: "wss://derby.test/ws".into(),
        identity: None,
    }
}
#[test]
fn endpoints_are_transport_specific() {
    let mut h = host("remote");
    assert!(native(&h).is_ok());
    h.endpoint = "ws://example.test/ws".into();
    assert!(native(&h).is_err());
    h.endpoint = "unix:/tmp/socket".into();
    assert!(native(&h).is_err());
    h.kind = HostKind::Local;
    assert_eq!(native(&h).is_ok(), cfg!(unix));
    h.endpoint = "unix:relative".into();
    assert!(native(&h).is_err());
}
struct Fake(mpsc::Sender<Inbox>, mpsc::Sender<Value>);
impl Link for Fake {
    fn open(&mut self, inbox: Inbox) -> Result<(), Failure> {
        inbox.push(Inbound::Upgrading);
        inbox.push(Inbound::Opened);
        self.0.send(inbox).unwrap();
        Ok(())
    }
    fn writable(&self) -> bool {
        true
    }
    fn send(&mut self, f: Outbound) -> Result<(), Failure> {
        if let Outbound::Text(t) = f {
            self.1.send(serde_json::from_str(&t).unwrap()).unwrap()
        }
        Ok(())
    }
    fn close(&mut self) {}
    fn supports_ping(&self) -> bool {
        false
    }
}
struct Transfers;
const BLOB: &str = "upl_1234567890abcdef";
impl Transfer for Transfers {
    fn upload(
        &self,
        r: Request,
        file: Option<std::fs::File>,
    ) -> mpsc::Receiver<(Request, derby_link::TransferResult<Metadata>)> {
        let (tx, rx) = mpsc::channel();
        let state = match r.operation() {
            Operation::Reserve => Remote::Reserved,
            Operation::Put(_) => {
                assert_eq!(file.unwrap().metadata().unwrap().len(), 3);
                Remote::Published
            }
            Operation::Status(_) => Remote::Published,
        };
        tx.send((
            r,
            Ok(Metadata {
                id: BLOB.into(),
                state,
                size_bytes: 3,
                media_type: "image/png".into(),
                media_id: None,
            }),
        ))
        .unwrap();
        rx
    }
    fn status(&self, _: &str) -> TransferTicket<Metadata> {
        unreachable!()
    }
    fn media(&self, _: &str) -> TransferTicket<Vec<u8>> {
        unreachable!()
    }
}
type Ui = Runtime<crate::State>;
const WAIT: Duration = Duration::from_secs(20);
struct Peer {
    inbox: Inbox,
    reconnections: mpsc::Receiver<Inbox>,
    frames: mpsc::Receiver<Value>,
    /// Requests read while looking for another one still need their replies.
    defer: std::cell::RefCell<std::collections::VecDeque<Value>>,
    models: std::cell::RefCell<Value>,
    worktrees: std::cell::RefCell<Value>,
    wake: mpsc::Receiver<()>,
    thread: std::thread::JoinHandle<()>,
}
impl Peer {
    fn start(dir: &tempfile::TempDir) -> (Ui, Self) {
        Self::at_width_with_refresh(dir, 1100., SIDEBAR_REFRESH_EVERY)
    }
    fn start_with_refresh(dir: &tempfile::TempDir, refresh: Duration) -> (Ui, Self) {
        Self::at_width_with_refresh(dir, 1100., refresh)
    }
    fn at_width(dir: &tempfile::TempDir, width: f32) -> (Ui, Self) {
        Self::at_width_with_refresh(dir, width, SIDEBAR_REFRESH_EVERY)
    }
    fn at_width_with_refresh(dir: &tempfile::TempDir, width: f32, refresh: Duration) -> (Ui, Self) {
        let (tx, rx) = mpsc::channel();
        let (send, frames) = mpsc::channel();
        let (notify, wake) = mpsc::channel();
        let (live, port) = LiveHost::channels(host("remote"));
        let root = dir.path().to_owned();
        let thread = std::thread::spawn(move || {
            run(
                Fake(tx, send),
                Transfers,
                &host("remote"),
                root,
                &port,
                refresh,
                &|| {
                    let _ = notify.send(());
                },
            )
            .unwrap()
        });
        let mut manager = HostManager::default();
        manager.0.insert(live.descriptor.id.clone(), live);
        let state = crate::State {
            model: Model::live(manager, HostId::new("remote").unwrap()),
            ..Default::default()
        };
        let mut ui = app()
            .with_state(state)
            .headless_runtime((width, 800.), Env::new(true, 1.));
        ui.frame(0.);
        (
            ui,
            Self {
                inbox: rx.recv_timeout(WAIT).unwrap(),
                reconnections: rx,
                frames,
                defer: Default::default(),
                models: std::cell::RefCell::new(json!({
                    "models": [
                        {"name": "deepseek-v4", "model_id": "deepseek-v4", "ops": ["chat"], "reasoning_levels": ["low", "medium", "high"]},
                        {"name": "deepseek-v4.1-flash", "model_id": "deepseek-v4.1-flash", "ops": ["chat"], "reasoning_levels": ["low", "medium", "high"]},
                        {"name": "gemini-flash", "model_id": "gemini-flash", "ops": ["chat"]}
                    ]
                })),
                worktrees: std::cell::RefCell::new(json!({"items": []})),
                wake,
                thread,
            },
        )
    }
    fn set_catalog(&self, models: Value) {
        *self.models.borrow_mut() = json!({"models": models});
    }
    fn set_worktrees(&self, items: Value) {
        *self.worktrees.borrow_mut() = json!({"items": items});
    }
    fn background(&self, msg: &Value) -> bool {
        msg["method"] == "models/list"
            && msg["params"].get("refresh").and_then(Value::as_bool) != Some(true)
    }
    fn answer_background(&self, msg: &Value) -> bool {
        if !self.background(msg) {
            return false;
        }
        let result = self.models.borrow().clone();
        self.put(json!({"jsonrpc": "2.0", "id": msg["id"], "result": result}));
        true
    }
    fn answer_worktrees(&self, msg: &Value) -> bool {
        if msg["method"] != "derby/git.worktrees" {
            return false;
        }
        let result = self.worktrees.borrow().clone();
        self.put(json!({"jsonrpc": "2.0", "id": msg["id"], "result": result}));
        true
    }
    fn put(&self, v: Value) {
        assert!(self.inbox.push(Inbound::Text(v.to_string())))
    }
    fn take(&self) -> Value {
        loop {
            let msg = if let Some(msg) = self.defer.borrow_mut().pop_front() {
                msg
            } else {
                self.frames.recv_timeout(WAIT).expect("no outgoing RPC")
            };
            if self.answer_background(&msg) || self.answer_worktrees(&msg) {
                continue;
            }
            return msg;
        }
    }
    /// Read frames until `method` appears, keeping the others for `reply`.
    fn wait_for(&self, method: &str) -> Value {
        loop {
            let found = {
                let mut known = self.defer.borrow_mut();
                if let Some(index) = known.iter().position(|msg| {
                    self.background(msg)
                        || (method != "derby/git.worktrees"
                            && msg["method"] == "derby/git.worktrees")
                }) {
                    let msg = known.remove(index).unwrap();
                    drop(known);
                    if !self.answer_background(&msg) {
                        self.answer_worktrees(&msg);
                    }
                    continue;
                }
                known
                    .iter()
                    .position(|msg| msg["method"] == method)
                    .and_then(|index| known.remove(index))
            };
            if let Some(msg) = found {
                return msg;
            }
            let msg = self.frames.recv_timeout(WAIT).expect("no outgoing RPC");
            if self.answer_background(&msg)
                || (method != "derby/git.worktrees" && self.answer_worktrees(&msg))
            {
                continue;
            }
            if msg["method"] == method {
                return msg;
            }
            self.defer.borrow_mut().push_back(msg);
        }
    }
    /// Every frame read so far and every frame already waiting.
    fn drain(&self) -> Vec<Value> {
        let mut out = vec![];
        let mut pending: Vec<Value> = self.defer.borrow_mut().drain(..).collect();
        while let Ok(msg) = self.frames.try_recv() {
            pending.push(msg);
        }
        for msg in pending {
            if !self.answer_background(&msg) && !self.answer_worktrees(&msg) {
                out.push(msg);
            }
        }
        out
    }
    /// Answer a request already read with `wait_for`.
    fn answer(&self, msg: &Value, result: Value) {
        self.put(json!({"jsonrpc":"2.0","id":msg["id"],"result":result}));
    }
    fn wait_reply(&self, method: &str, result: Value) -> Value {
        let msg = self.wait_for(method);
        self.answer(&msg, result);
        msg
    }
    /// Read frames while pumping the UI: a reply only frees its ticket after the
    /// pump thread processes it, and the model asks for the follow-up on a frame.
    fn wait_pump(&self, ui: &mut Ui, method: &str) -> Value {
        let start = Instant::now();
        loop {
            let known = {
                let mut known = self.defer.borrow_mut();
                if let Some(index) = known.iter().position(|msg| {
                    self.background(msg)
                        || (method != "derby/git.worktrees"
                            && msg["method"] == "derby/git.worktrees")
                }) {
                    let msg = known.remove(index).unwrap();
                    drop(known);
                    if !self.answer_background(&msg) {
                        self.answer_worktrees(&msg);
                    }
                    continue;
                }
                known
                    .iter()
                    .position(|msg| msg["method"] == method)
                    .and_then(|index| known.remove(index))
            };
            if let Some(msg) = known {
                return msg;
            }
            match self.frames.try_recv() {
                Ok(msg) if self.answer_background(&msg) => continue,
                Ok(msg) if method != "derby/git.worktrees" && self.answer_worktrees(&msg) => {
                    continue;
                }
                Ok(msg) if msg["method"] == method => return msg,
                Ok(msg) => self.defer.borrow_mut().push_back(msg),
                Err(_) => {
                    assert!(start.elapsed() < WAIT, "no {method} request");
                    ui.frame(start.elapsed().as_secs_f64() + 1.);
                    std::thread::sleep(Duration::from_millis(1));
                }
            }
        }
    }
    fn reply(&self, method: &str, result: Value) -> Value {
        let msg = self.take();
        assert_eq!(msg["method"], method, "{msg}");
        self.put(json!({"jsonrpc":"2.0","id":msg["id"],"result":result}));
        msg["params"].clone()
    }
    #[track_caller]
    fn until(&self, ui: &mut Ui, pred: impl Fn(&Model) -> bool) {
        let start = Instant::now();
        while !pred(&ui.state.model) {
            self.wake
                .recv_timeout(WAIT.saturating_sub(start.elapsed()))
                .expect("host projection did not settle");
            ui.frame(start.elapsed().as_secs_f64() + 1.);
        }
    }
    fn initialize_avenor_with(&self, operator: bool, workflows: bool) {
        self.reply("poo/initialize",json!({"protocol_version":1,"build":{"name":"fake","version":"1","poo_version":"v0.27.3"},"capabilities":{"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false,"attach":true,"input_submissions":true,"attachment_refs":true,"live_state":true,"view":{"version":1},"derby":{"version":1},"derby.avenor":{"version":1,"hub":false,"operator":operator,"workflows":workflows}},"models":{}}));
    }
    fn initialize(&self) {
        self.reply("poo/initialize",json!({"protocol_version":1,"build":{"name":"fake","version":"1","poo_version":"v0.27.3"},"capabilities":{"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false,"attach":true,"input_submissions":true,"attachment_refs":true,"live_state":true,"view":{"version":1}},"models":{}}));
    }
    fn select_live(&self, ui: &mut Ui) {
        self.initialize();
        self.reply(
            "derby/projects.list",
            json!({"items":[],"page":{"page_size":50}}),
        );
        self.reply("session/list",json!({"sessions":[{"session_id":"s","mode":"logged","name":"Selected","created_at":"today","open":true,"working_dir":"-"}],"has_more":false}));
        assert_eq!(
            self.reply(
                "derby/conversations.bindings",
                json!({"bindings":[{"session_id":"s"}]})
            ),
            json!({"session_ids":["s"]})
        );
        self.until(ui, |m| m.session("s").is_some());
        click(ui, "session-s");
    }
    fn open(&self, ui: &mut Ui) {
        self.select_live(ui);
        self.reply(
            "session/load",
            json!({"session_id":"s","mode":"logged","models":{},"opening":2}),
        );
        self.finish_open(ui);
    }
    fn finish_open(&self, ui: &mut Ui) {
        self.reply("session/live_state",json!({"opening":2,"state":{"rev":1,"truncated":true,"admission":"open","session":{"id":"s"}}}));
        self.reply("view/open",json!({"view":1,"rev":1,"theme":{},"state":{"session":{"id":"s"},"rev":1,"model":{"chat":"fixture","reasoning":"low"}}}));
        self.reply("view/form",json!({"form":"session","values":{"models.chat":"fixture","reasoning":"low"},"fields":[{"name":"models.chat","kind":"select","label":"Model","options":["fixture","second"]},{"name":"reasoning","kind":"select","label":"Reasoning","options":["low","high"]}]}));
        self.until(ui, |m| m.settings().is_some_and(|f| !f.fields.is_empty()));
    }
}
fn click(ui: &mut Ui, key: &str) {
    let (x, y) = ui.find(key).unwrap_or_else(|| panic!("missing {key}"));
    ui.pointer_down(x, y);
    ui.pointer_up(x, y);
    ui.frame(1.);
}

fn type_new_prompt(ui: &mut Ui, text: &str) {
    click(ui, "new-session-input");
    ui.key(KeyEvent::from(Key::Text(text.into())));
    ui.frame(0.3);
}

fn send_new_prompt(ui: &mut Ui, text: &str) {
    type_new_prompt(ui, text);
    click(ui, "new-session-send");
}

fn node<'a>(value: &'a Value, key: &str) -> Option<&'a Value> {
    if value["key"].as_str() == Some(key) {
        return Some(value);
    }
    value
        .get("children")?
        .as_array()?
        .iter()
        .find_map(|child| node(child, key))
}

fn marker_names(ui: &Ui, key: &str) -> Vec<String> {
    let tree = ui.accessibility_json();
    node(&tree, key)
        .and_then(|row| row["children"].as_array())
        .map(|children| {
            children
                .iter()
                .filter_map(|child| child["name"].as_str().map(String::from))
                .collect()
        })
        .unwrap_or_default()
}

fn project_item(id: &str, name: &str, path: &str) -> Value {
    json!({
        "id": id,
        "name": name,
        "source_path_display": path,
        "created_at": "2026-12-13T17:00:00Z",
        "updated_at": "2026-12-13T17:00:00Z",
    })
}

fn session_row(id: &str, name: &str, working_dir: &str) -> Value {
    json!({
        "session_id": id,
        "mode": "logged",
        "name": name,
        "created_at": "today",
        "open": false,
        "working_dir": working_dir,
    })
}
#[test]
fn new_session_location_defaults_to_the_first_project_and_can_be_changed() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[{"id":"atlas","name":"Atlas","source_path_display":"~/Code/atlas","created_at":"2026-12-13T17:00:00Z","updated_at":"2026-12-13T17:00:00Z"}],"page":{"page_size":50}}),
    );
    p.reply("session/list", json!({"sessions":[],"has_more":false}));
    p.until(&mut ui, |m| m.project(Some("atlas")).is_some());
    assert_eq!(ui.state.model.new_project.as_deref(), Some("atlas"));
    click(&mut ui, "nav-new");
    click(&mut ui, "new-location");
    assert!(ui.find("location-atlas").is_some());
    click(&mut ui, "location-isolated");
    assert_eq!(ui.state.model.new_project, None);
    send_new_prompt(&mut ui, "Start here");
    let create = p.take();
    assert_eq!(create["method"], "session/create");
    assert_eq!(create["params"], json!({"working_dir":"-"}));
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn selecting_unread_acknowledges_only_the_listed_completion() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply("poo/initialize",json!({"protocol_version":1,"build":{"name":"fake","version":"1","poo_version":"v0.39.0"},"capabilities":{"compaction":false,"decider":false,"feeds":false,"history_origin":false,"jobs":false,"attach":true,"input_submissions":true,"attachment_refs":true,"live_state":true,"view":{"version":1},"derby":{"version":1},"derby.readState":{"version":1}},"models":{}}));
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply("session/list", json!({"sessions":[{"session_id":"s","mode":"logged","created_at":"today","open":true,"working_dir":"/tmp/atlas","last_run_id":"run1"}],"has_more":false}));
    let params = p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s","completion_id":"run1","unread":true}]}),
    );
    assert_eq!(params["include_read_state"], true);
    p.until(&mut ui, |m| m.unread("s"));
    click(&mut ui, "session-s");
    let request = p.wait_for("derby/session.markRead");
    assert_eq!(
        request["params"],
        json!({"session_id":"s","completion_id":"run1"})
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn first_prompt_renames_an_untitled_session() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[{"id":"atlas","name":"Atlas","source_path_display":"~/Code/atlas","created_at":"2026-12-13T17:00:00Z","updated_at":"2026-12-13T17:00:00Z"}],"page":{"page_size":50}}),
    );
    p.reply("session/list", json!({"sessions":[{"session_id":"s","mode":"logged","created_at":"today","open":true,"working_dir":"/tmp/atlas"}],"has_more":false}));
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s","project_id":"atlas"}]}),
    );
    p.until(&mut ui, |m| m.session("s").is_some());
    assert_eq!(ui.state.model.session("s").unwrap().title, "Untitled");
    click(&mut ui, "session-s");
    p.reply(
        "session/load",
        json!({"session_id":"s","mode":"logged","models":{},"opening":2}),
    );
    p.reply("session/live_state",json!({"opening":2,"state":{"rev":1,"truncated":true,"admission":"open","session":{"id":"s"}}}));
    p.reply("view/open",json!({"view":1,"rev":1,"theme":{},"state":{"session":{"id":"s"},"rev":1,"model":{"chat":"fixture"}}}));
    p.reply("view/form",json!({"form":"session","values":{"models.chat":"fixture"},"fields":[{"name":"models.chat","kind":"select","label":"Model","options":["fixture"]}]}));
    p.until(&mut ui, |m| {
        m.settings().is_some_and(|f| !f.fields.is_empty())
    });
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text(
        "Fix the cache leak in PR #42".into(),
    )));
    ui.frame(2.);
    ui.key(KeyEvent::from(Key::Enter));
    ui.frame(2.);
    let a = p.take();
    let b = p.take();
    let methods = [a["method"].as_str(), b["method"].as_str()];
    assert!(methods.contains(&Some("run/prompt")), "{methods:?}");
    assert!(methods.contains(&Some("session/rename")), "{methods:?}");
    let rename = if a["method"] == "session/rename" {
        &a
    } else {
        &b
    };
    assert_eq!(rename["params"]["name"], "atlas-pr-42-fix-cache");
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn rename_hidden_for_agy_sessions() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[{"session_id":"s","mode":"logged","created_at":"today","open":true,"working_dir":"-"}],"has_more":false}),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s","harness":"agy"}]}),
    );
    p.until(&mut ui, |m| m.session("s").is_some());
    assert_eq!(
        ui.state.model.session("s").unwrap().harness,
        Some(derby_wire::derby::HarnessName::Agy)
    );
    click(&mut ui, "session-s");
    p.reply(
        "session/load",
        json!({"session_id":"s","mode":"logged","models":{},"opening":2}),
    );
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":1,"truncated":true,"admission":"open","session":{"id":"s"}}}),
    );
    p.reply(
        "view/open",
        json!({"view":1,"rev":1,"theme":{},"state":{"session":{"id":"s"},"rev":1,"model":{"chat":"fixture"}}}),
    );
    p.reply(
        "view/form",
        json!({"form":"session","values":{"models.chat":"fixture"},"fields":[{"name":"models.chat","kind":"select","label":"Model","options":["fixture"]}]}),
    );
    p.until(&mut ui, |m| {
        m.settings().is_some_and(|f| !f.fields.is_empty())
    });

    click(&mut ui, "session-actions");
    assert!(ui.find("actions-menu").is_some());
    assert!(ui.find("start-rename").is_none());
    assert!(ui.find("bind").is_some());
    ui.key(KeyEvent::from(Key::Escape));
    ui.frame(0.3);

    ui.key(KeyEvent::from(Key::Function(2)));
    ui.frame(0.3);
    assert_eq!(ui.state.model.mode(), crate::model::Mode::Browse);
    assert!(ui.find("rename").is_none());

    ui.update(|s, _| {
        s.model.dispatch(crate::model::Action::Begin(
            "s".into(),
            crate::model::Mode::Rename,
        ))
    });
    ui.frame(0.3);
    assert_eq!(ui.state.model.mode(), crate::model::Mode::Browse);
    assert!(ui.find("rename").is_none());

    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text(
        "Fix the cache leak in PR #42".into(),
    )));
    ui.frame(2.);
    ui.key(KeyEvent::from(Key::Enter));
    ui.frame(2.);
    let sent = p.take();
    assert_eq!(sent["method"], "run/prompt", "{sent}");
    assert!(
        p.drain()
            .iter()
            .all(|frame| frame["method"] != "session/rename")
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn sidebar_refreshes_periodically_and_after_settle() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start_with_refresh(&dir, Duration::from_millis(50));
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[session_row("s", "Selected", "-")],"has_more":false}),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s"}]}),
    );
    p.until(&mut ui, |m| m.session("s").is_some());

    let projects = p.wait_for("derby/projects.list");
    p.answer(&projects, json!({"items":[],"page":{"page_size":50}}));
    let list = p.wait_for("session/list");
    p.answer(
        &list,
        json!({
            "sessions": [{
                "session_id": "s",
                "mode": "logged",
                "name": "Selected",
                "created_at": "today",
                "open": true,
                "working_dir": "-",
                "running": true
            }],
            "has_more": false
        }),
    );
    let bindings = p.wait_for("derby/conversations.bindings");
    p.answer(&bindings, json!({"bindings":[{"session_id":"s"}]}));
    p.until(&mut ui, |m| m.session("s").is_some_and(|s| s.running));
    drop(ui);
    p.thread.join().unwrap();

    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start_with_refresh(&dir, Duration::from_secs(60));
    p.open(&mut ui);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":2}}));
    let live = p.wait_for("session/live_state");
    p.answer(
        &live,
        json!({
            "opening": 2,
            "state": {
                "rev": 2,
                "truncated": true,
                "admission": "closed",
                "run": {"id": "r", "phase": "active"},
                "session": {"id": "s"}
            }
        }),
    );
    p.until(&mut ui, Model::working);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":3}}));
    let live = p.wait_for("session/live_state");
    p.answer(
        &live,
        json!({
            "opening": 2,
            "state": {
                "rev": 3,
                "truncated": true,
                "admission": "open",
                "run": {"id": "r", "phase": "done"},
                "session": {"id": "s"}
            }
        }),
    );
    let projects = p.wait_for("derby/projects.list");
    p.answer(&projects, json!({"items":[],"page":{"page_size":50}}));
    let list = p.wait_for("session/list");
    p.answer(
        &list,
        json!({
            "sessions": [
                session_row("t", "Terminal", "-"),
                session_row("s", "Selected", "-")
            ],
            "has_more": false
        }),
    );
    let bindings = p.wait_for("derby/conversations.bindings");
    p.answer(
        &bindings,
        json!({"bindings":[{"session_id":"s"},{"session_id":"t"}]}),
    );
    p.until(&mut ui, |m| m.session("t").is_some());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn phone_pages_visible_bindings_and_retries_a_locked_load_only_on_press() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::at_width(&dir, 390.);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    let row = |id: &str| json!({"session_id":id,"mode":"logged","name":"CLI","created_at":"today","open":false,"working_dir":"-"});
    p.reply(
        "session/list",
        json!({"sessions":[row("z"),row("y")],"has_more":true}),
    );
    assert_eq!(
        p.reply("derby/conversations.bindings", json!({"bindings":[]}))["session_ids"],
        json!(["z", "y"])
    );
    assert_eq!(
        p.reply(
            "session/list",
            json!({"sessions":[row("s")],"has_more":false})
        )["before"],
        "y"
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s"}]}),
    );
    p.until(&mut ui, |m| m.session("s").is_some());
    assert!(ui.state.model.session("z").is_some());
    assert!(ui.state.model.session("z").unwrap().terminal);
    click(&mut ui, "open-sessions");
    ui.frame(2.);
    click(&mut ui, "session-s");
    let load = p.take();
    assert_eq!(load["method"], "session/load");
    p.put(json!({"jsonrpc":"2.0","id":load["id"],"error":{"code":-32000,"message":"locked","data":{"code":"session_locked"}}}));
    p.until(&mut ui, |m| m.blocked == Some("Session locked"));
    assert!(p.frames.try_recv().is_err());
    click(&mut ui, "retry-load");
    assert_eq!(p.take()["method"], "session/load");
    drop(ui);
    p.thread.join().unwrap();
}
#[test]
fn pasted_draft_pills_survive_in_the_host_journal() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    click(&mut ui, "message");
    ui.paste("first\r\nsecond\nthird");
    ui.frame(2.);
    let draft = ui.state.model.draft().unwrap();
    assert_eq!(draft.edit.text, "[Pasted 3 lines]");
    assert_eq!(draft.edit.pills().count(), 1);
    drop(ui);
    p.thread.join().unwrap();
    let mut restored = Store::default();
    let j = Journal::open(dir.path(), &host("remote"), &mut restored).unwrap();
    assert_eq!(j.saved().drafts["s"], "[Pasted 3 lines]");
    assert_eq!(j.saved().draft_pills["s"].len(), 1);
    assert_eq!(j.saved().draft_pills["s"][0].text, "first\nsecond\nthird");
}

#[test]
fn live_session_skills_mark_a_restored_draft_and_complete_after_reattach() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text("/release-checklist".into())));
    ui.frame(2.);
    drop(ui);
    p.thread.join().unwrap();

    let (mut ui, mut p) = Peer::start(&dir);
    p.select_live(&mut ui);
    p.until(&mut ui, |m| {
        m.draft()
            .is_some_and(|d| d.edit.text == "/release-checklist")
    });
    let load = p.take();
    assert_eq!(load["method"], "session/load");
    p.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"message.delta","session_id":"s","run_id":"r","seq":1,"message_id":"m","kind":"text","attempt":1,"text":"answer"}}));
    p.put(json!({"jsonrpc":"2.0","id":load["id"],"result":{
        "session_id":"s","mode":"logged","models":{},"opening":2,
        "skills":[{"name":"release-checklist","description":"Run the release checklist."}]
    }}));
    p.finish_open(&mut ui);
    let edit = &ui.state.model.draft().unwrap().edit;
    assert_eq!(
        edit.marks(),
        &[rune::MarkRange::new(0..edit.text.len(), rune::Mark::Bold)]
    );

    p.inbox.fail(Failure::Transport("EOF".into()));
    p.inbox = p.reconnections.recv_timeout(WAIT).unwrap();
    p.until(&mut ui, |m| m.status.as_deref() == Some("Reconnecting"));
    p.initialize();
    assert_eq!(
        p.reply(
            "session/attach",
            json!({"session_id":"s","opening":2,"replayed":0})
        ),
        json!({"session_id":"s","after_seq":1})
    );
    p.until(&mut ui, |m| {
        m.status.as_deref() == Some("Connected") && m.blocked.is_none()
    });
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::End));
    ui.key(KeyEvent::from(Key::Text(" /re".into())));
    ui.frame(3.);
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("Run the release checklist.")
    );
    ui.key(KeyEvent::from(Key::Tab));
    ui.frame(4.);
    assert_eq!(
        ui.state.model.draft().unwrap().edit.text,
        "/release-checklist /release-checklist"
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn loaded_session_skills_drive_composer_completion_and_mentions() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[{"session_id":"s","mode":"logged","name":"Selected","created_at":"today","open":false,"working_dir":"-"}],"has_more":false}),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s"}]}),
    );
    p.until(&mut ui, |m| m.session("s").is_some());
    click(&mut ui, "session-s");
    let load = p.take();
    assert_eq!(load["method"], "session/load");
    p.put(json!({"jsonrpc":"2.0","id":load["id"],"result":{
        "session_id":"s","mode":"logged","models":{},"opening":2,"history_before_seq":0,
        "skills":[{"name":"release-checklist","description":"Run the release checklist."}]
    }}));
    p.reply("session/live_state",json!({"opening":2,"state":{"rev":1,"truncated":true,"admission":"open","session":{"id":"s"}}}));
    p.reply("view/open",json!({"view":1,"rev":1,"theme":{},"state":{"session":{"id":"s"},"rev":1,"model":{"chat":"fixture","reasoning":"low"}}}));
    p.reply("view/form",json!({"form":"session","values":{"models.chat":"fixture","reasoning":"low"},"fields":[{"name":"models.chat","kind":"select","label":"Model","options":["fixture"]}]}));
    p.until(&mut ui, |m| {
        m.settings().is_some_and(|f| !f.fields.is_empty())
    });
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text("/re".into())));
    ui.frame(2.);
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("Run the release checklist.")
    );
    ui.key(KeyEvent::from(Key::Tab));
    ui.frame(2.);
    assert_eq!(
        ui.state.model.draft().unwrap().edit.text,
        "/release-checklist"
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn node_refresh_requests_refresh_true() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.node": {"version": 1}
            },
            "models": {}
        }),
    );
    p.wait_reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.wait_reply("session/list", json!({"sessions": [], "has_more": false}));
    let initial = p.wait_for("derby/node.info");
    assert_eq!(initial["params"], json!({}));
    p.answer(
        &initial,
        json!({
            "node": {
                "hostname": "rocky",
                "os": "linux",
                "arch": "amd64",
                "derbyd_version": "1.2.3"
            },
            "harnesses": [
                {"id": "poo", "via": "poo-server", "detected": true, "supported": true, "version": "v0.34.1"},
                {"id": "agy", "via": "avenor", "detected": true, "supported": true, "version": "1.6.1"}
            ],
            "avenor": {"detected": true, "version": "v0.59.0"},
            "paddock": {"detected": false},
            "placements": [],
            "probed_at": "2026-12-22T12:00:00Z"
        }),
    );
    p.until(&mut ui, |m| m.node_info().is_some());
    ui.update(|s, _| crate::launch::chooser_scene(s));
    ui.frame(2.);
    assert!(ui.find("node-refresh").is_some());
    click(&mut ui, "node-refresh");
    let msg = p.wait_pump(&mut ui, "derby/node.info");
    assert_eq!(msg["method"], "derby/node.info");
    assert_eq!(msg["params"], json!({"refresh": true}));
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn harness_catalog_requests_cache_and_refresh() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.harness": {
                    "version": 1,
                    "harnesses": ["agy"],
                    "models": true,
                    "usage": true
                }
            },
            "models": {}
        }),
    );
    p.wait_reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.wait_reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_models_state("agy") == Some(&derby_state::HarnessModelsState::Idle)
            && m.harness_usage() == Some(&derby_state::HarnessUsageState::Idle)
    });
    let capability = ui.state.model.harness.as_ref().expect("capability");
    assert!(capability.models && capability.usage);

    ui.update(|s, _| s.model.refresh_harness_models("agy", false));
    let models = p.wait_pump(&mut ui, "derby/harness.models");
    assert_eq!(models["params"], json!({"harness": "agy"}));
    p.answer(
        &models,
        json!({
            "harness": "agy",
            "models": [{"id": "gemini-4-neon-high", "label": "Gemini Neon (High)"}],
            "probed_at": "2026-12-22T12:00:00Z"
        }),
    );
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("agy"),
            Some(derby_state::HarnessModelsState::Ready(_))
        )
    });
    let derby_state::HarnessModelsState::Ready(result) =
        ui.state.model.harness_models_state("agy").unwrap()
    else {
        unreachable!()
    };
    assert_eq!(result.models[0].id.as_str(), "gemini-4-neon-high");

    while p.wake.try_recv().is_ok() {}
    ui.update(|s, _| s.model.refresh_harness_models("agy", false));
    p.wake.recv_timeout(WAIT).expect("host loop settled");
    ui.frame(2.);
    assert!(
        p.drain()
            .iter()
            .all(|msg| msg["method"] != "derby/harness.models"),
        "cached harness models issued another request"
    );

    ui.update(|s, _| s.model.refresh_harness_models("agy", true));
    let refreshed = p.wait_pump(&mut ui, "derby/harness.models");
    assert_eq!(
        refreshed["params"],
        json!({"harness": "agy", "refresh": true})
    );
    p.answer(
        &refreshed,
        json!({
            "harness": "agy",
            "models": [{"id": "claude-opus-5-5-high", "label": "Claude Opus 5.5 (High)"}],
            "probed_at": "2026-12-22T12:01:00Z"
        }),
    );
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("agy"),
            Some(derby_state::HarnessModelsState::Ready(result))
            if result.models[0].id.as_str() == "claude-opus-5-5-high"
        )
    });

    ui.update(|s, _| s.model.refresh_harness_usage(false));
    let usage = p.wait_pump(&mut ui, "derby/harness.usage");
    assert_eq!(usage["params"], json!({"harness": "agy"}));
    p.answer(
        &usage,
        json!({
            "harness": "agy",
            "groups": [{
                "name": "Gemini Models",
                "buckets": [{
                    "id": "gemini-weekly",
                    "name": "Weekly Limit Remaining",
                    "window": "weekly",
                    "remaining_fraction": 0.3441203534603119,
                    "reset_time": "2026-12-25T05:18:40Z"
                }]
            }],
            "probed_at": "2026-12-22T12:00:00Z"
        }),
    );
    p.until(&mut ui, |m| {
        matches!(
            m.harness_usage(),
            Some(derby_state::HarnessUsageState::Ready(_))
        )
    });
    let derby_state::HarnessUsageState::Ready(result) = ui.state.model.harness_usage().unwrap()
    else {
        unreachable!()
    };
    assert_eq!(result.groups[0].name.as_str(), "Gemini Models");
    assert_eq!(result.groups[0].buckets[0].id.as_str(), "gemini-weekly");

    while p.wake.try_recv().is_ok() {}
    ui.update(|s, _| s.model.refresh_harness_usage(false));
    p.wake.recv_timeout(WAIT).expect("host loop settled");
    ui.frame(2.);
    assert!(
        p.drain()
            .iter()
            .all(|msg| msg["method"] != "derby/harness.usage"),
        "cached harness usage issued another request"
    );

    ui.update(|s, _| s.model.refresh_harness_usage(true));
    let refreshed_usage = p.wait_pump(&mut ui, "derby/harness.usage");
    assert_eq!(
        refreshed_usage["params"],
        json!({"harness": "agy", "refresh": true})
    );
    p.answer(
        &refreshed_usage,
        json!({
            "harness": "agy",
            "groups": [],
            "probed_at": "2026-12-22T12:01:00Z",
            "error": "agy usage requires login"
        }),
    );
    p.until(&mut ui, |m| {
        matches!(
            m.harness_usage(),
            Some(derby_state::HarnessUsageState::Ready(result))
            if result.error.as_ref().is_some_and(|error| error.as_str() == "agy usage requires login")
        )
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn desktop_refusal_is_terminal_and_idle_poll_returns() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.take();
    p.inbox.fail(Failure::Refused(Refusal::Http(403)));
    p.until(&mut ui, |m| {
        m.status.as_deref() == Some("Refused · Owner access required")
    });
    assert!(!ui.state.model.poll());
    drop(ui);
    p.thread.join().unwrap();
}
#[test]
fn steer_uses_published_image_and_refusal_preserves_editor() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":2}}));
    p.reply("session/live_state",json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"closed","run":{"id":"r","phase":"active"},"session":{"id":"s"}}}));
    p.until(&mut ui, Model::working);
    let path = dir.path().join("photo.png");
    std::fs::write(&path, b"png").unwrap();
    ui.update(|s, _| s.model.attach("s".into(), vec![path]));
    p.until(&mut ui, |m| m.draft().unwrap().sendable());
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text("steer".into())));
    ui.frame(2.);
    click(&mut ui, "send");
    let msg = p.take();
    assert_eq!(msg["method"], "run/message");
    assert_eq!(msg["params"]["attachments"], json!([{"blob_id":BLOB}]));
    p.put(json!({"jsonrpc":"2.0","id":msg["id"],"error":{"code":-32000,"message":"refused","data":{"code":"unsupported_attachment"}}}));
    p.until(&mut ui, |m| m.draft().unwrap().unsupported());
    assert_eq!(ui.state.model.draft().unwrap().edit.text, "steer");
    drop(ui);
    p.thread.join().unwrap();
}
#[test]
fn live_permission_decisions_are_neutral_and_final() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    for (seq, clicked, decision, label) in [
        (1, "allow", "allow", "Allowed"),
        (2, "deny", "deny", "Denied"),
        (3, "allow", "deny", "Denied"),
    ] {
        p.put(json!({"jsonrpc":"2.0","method":"permission/ask","id":seq,"params":{"session_id":"s","run_id":"r","ask_id":seq.to_string(),"class":"external","tool":"tool","reason":"test","summary":"example"}}));
        p.until(&mut ui, |m| m.transcript("s").unwrap().ask().is_some());
        click(&mut ui, clicked);
        assert_eq!(p.take()["result"]["decision"], clicked);
        if clicked != decision {
            p.put(json!({"jsonrpc":"2.0","method":"permission/resolved","params":{"session_id":"s","ask_id":seq.to_string(),"decision":decision,"answered_by":"wire"}}));
        }
        p.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"permission.answered","session_id":"s","run_id":"r","seq":seq,"ask_id":seq.to_string(),"decision":decision,"answered_by":"wire","reason":"policy","provenance":"wire"}}));
        p.until(&mut ui, |m| m.transcript("s").unwrap().entries.len() == seq);
        let tree = ui.accessibility_json().to_string();
        assert!(!tree.contains("another client"));
        assert_eq!(
            tree.matches(&format!("Permission · {label}\"")).count(),
            if seq == 3 { 2 } else { 1 }
        );
        assert!(ui.find("allow").is_none() && ui.find("deny").is_none());
    }
    drop(ui);
    p.thread.join().unwrap();
}
#[test]
fn stop_cancels_the_active_run_without_closing_the_session() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":2}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"closed","run":{"id":"r","phase":"active"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, Model::working);
    click(&mut ui, "stop");
    assert_eq!(
        p.reply("run/cancel", json!({})),
        json!({"session_id":"s","run_id":"r"})
    );
    assert!(p.frames.try_recv().is_err());
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":3}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":3,"truncated":true,"admission":"open","session":{"id":"s"}}}),
    );
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[{"session_id":"s","mode":"logged","name":"Selected","created_at":"today","open":true,"working_dir":"-"}],"has_more":false}),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s"}]}),
    );
    p.until(&mut ui, |m| {
        !m.working() && m.session("s").is_some() && m.blocked.is_none()
    });

    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":4}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":4,"truncated":true,"admission":"closed","run":{"id":"r2","phase":"active"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, Model::working);
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Escape));
    ui.frame(2.);
    assert_eq!(
        p.reply("run/cancel", json!({})),
        json!({"session_id":"s","run_id":"r2"})
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn kill_closes_the_session_and_keeps_it_listed() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":2}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"closed","run":{"id":"r","phase":"active"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, Model::working);
    click(&mut ui, "session-actions");
    click(&mut ui, "kill");
    assert_eq!(
        p.reply("session/close", json!({})),
        json!({"session_id":"s"})
    );
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[{"session_id":"s","mode":"logged","name":"Selected","created_at":"today","open":false,"working_dir":"-"}],"has_more":false}),
    );
    assert_eq!(
        p.reply(
            "derby/conversations.bindings",
            json!({"bindings":[{"session_id":"s"}]})
        )["session_ids"],
        json!(["s"])
    );
    p.until(&mut ui, |m| {
        m.session("s").is_some() && m.blocked == Some("Session closed") && !m.working()
    });
    let tree = ui.accessibility_json().to_string();
    assert!(!tree.contains("Session not attached"));
    assert!(!tree.contains("Opening the session"));
    assert!(!tree.contains("Reasoning isn’t available"));
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn live_thinking_and_text_deltas_remain_separate() {
    use crate::transcript::Entry;
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    for (seq, kind, text) in [
        (1, "thinking", "weighing "),
        (2, "thinking", "it"),
        (3, "text", "Hello "),
        (4, "text", "world"),
    ] {
        p.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"message.delta","session_id":"s","run_id":"r","seq":seq,"message_id":"m","kind":kind,"attempt":1,"text":text}}));
    }
    p.until(&mut ui, |m| {
        let t = m.transcript("s").unwrap();
        t.entries.len() == 2
            && matches!(
                t.entries.as_slice(),
                [Entry::Reasoning { source: reasoning, .. }, Entry::Message { source: reply, .. }]
                    if reasoning.as_str() == "weighing it" && reply.as_str() == "Hello world"
            )
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn live_prompt_is_visible_once_to_sender_and_observer() {
    use crate::transcript::Entry;
    let dirs = [tempfile::tempdir().unwrap(), tempfile::tempdir().unwrap()];
    let mut peers = dirs.each_ref().map(Peer::start);
    for (ui, p) in &mut peers {
        p.open(ui);
    }
    let (ui, p) = &mut peers[0];
    click(ui, "message");
    ui.key(KeyEvent::from(Key::Text("live prompt".into())));
    ui.frame(2.);
    click(ui, "send");
    let sent = p.reply("run/prompt", json!({"run_id":"r"}));
    assert_eq!(sent["text"], "live prompt");
    for (ui, p) in &mut peers {
        p.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"run.started","session_id":"s","run_id":"r","seq":1,"trigger":"prompt","prompt_hash":"hash","submission_id":sent["submission_id"]}}));
        p.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"message.delta","session_id":"s","run_id":"r","seq":2,"message_id":"m","kind":"text","attempt":1,"text":"answer"}}));
        p.until(ui, |m| {
            matches!(
                m.transcript("s").unwrap().entries.last(),
                Some(Entry::Message { .. })
            )
        });
        assert!(
            !ui.state
                .model
                .transcript("s")
                .unwrap()
                .entries
                .iter()
                .any(|e| matches!(e, Entry::User(_)))
        );
        p.reply("session/history",json!({"has_more":false,"items":[{"seq":101,"type":"message","role":"user","run_id":"r","text":"live prompt"},{"seq":102,"type":"message","role":"assistant","run_id":"r","text":"answer"}]}));
        p.until(ui, |m| matches!(m.transcript("s").unwrap().entries.as_slice(), [Entry::User(text), Entry::Message{source,..}] if text == "live prompt" && source.as_str() == "answer"));
        assert_eq!(
            ui.accessibility_json()
                .to_string()
                .matches("live prompt")
                .count(),
            1
        );
    }
    for (ui, p) in peers {
        drop(ui);
        p.thread.join().unwrap();
    }
}
#[test]
fn rune_live_permissions_stream_and_settings() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    for decision in ["allow", "deny"] {
        let opaque = format!("rpc-{decision}");
        p.put(json!({"jsonrpc":"2.0","method":"permission/ask","id":opaque,"params":{"session_id":"s","run_id":"r","ask_id":decision,"class":"external","tool":"tool","reason":"test","summary":"example"}}));
        p.until(&mut ui, |m| m.transcript("s").unwrap().ask().is_some());
        click(&mut ui, decision);
        assert_eq!(
            p.take(),
            json!({"jsonrpc":"2.0","id":opaque,"result":{"decision":decision}})
        );
        p.until(&mut ui, |m| m.transcript("s").unwrap().ask().is_none());
    }
    click(&mut ui, "model-chip");
    assert!(ui.find("model-search").is_some());
    let refresh = p.take();
    assert_eq!(refresh["method"], "models/list");
    assert_eq!(refresh["params"], json!({"refresh": true}));
    p.put(json!({
        "jsonrpc":"2.0",
        "id":refresh["id"],
        "result":{"models":[{"name":"fixture","model_id":"fixture","ops":["chat"]}]}
    }));
    p.reply(
        "view/form",
        json!({"form":"session","values":{"models.chat":"fixture","reasoning":"low"},"fields":[{"name":"models.chat","kind":"select","label":"Model","options":["fixture","second"]},{"name":"reasoning","kind":"select","label":"Reasoning","options":["low","high"]}]}),
    );
    p.until(&mut ui, |m| {
        m.settings()
            .is_some_and(|f| f.fields.iter().any(|field| !field.options.is_empty()))
    });
    ui.key(KeyEvent::from(Key::Escape));
    ui.frame(2.);
    ui.update(|s, _| crate::settings::cycle(s));
    let params = p.reply("view/form_submit", json!({}));
    assert_eq!(
        params["values"],
        json!({"models.chat":"fixture","reasoning":"high"})
    );
    p.put(json!({"jsonrpc":"2.0","method":"view/update","params":{"session_id":"s","view":1,"rev":2,"full":false,"state":{"session":{"id":"s"},"rev":2,"model":{"chat":"fixture","reasoning":"high"}}}}));
    p.until(&mut ui, |m| {
        m.settings().unwrap().effective.reasoning.as_deref() == Some("high")
    });
    for (seq, text) in [(1, "Hello"), (2, " world")] {
        p.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"message.delta","session_id":"s","run_id":"r","seq":seq,"message_id":"m","kind":"text","attempt":1,"text":text}}))
    }
    p.until(&mut ui,|m|matches!(m.transcript("s").unwrap().entries.last(),Some(crate::transcript::Entry::Message{source,..}) if source.as_str()=="Hello world"));
    drop(ui);
    p.thread.join().unwrap();
}
#[test]
fn opening_the_model_picker_refreshes_the_catalog_options() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    click(&mut ui, "model-chip");
    assert!(ui.find("model-search").is_some());
    let refresh = p.take();
    assert_eq!(refresh["method"], "models/list");
    assert_eq!(refresh["params"], json!({"refresh": true}));
    p.put(json!({
        "jsonrpc":"2.0",
        "id":refresh["id"],
        "result":{"models":[
            {"name":"fixture","model_id":"fixture","ops":["chat"]},
            {"name":"ollama-cloud/deepseek-v4.1-flash:1214","model_id":"deepseek-v4.1-flash:1214","ops":["chat"]}
        ]}
    }));
    p.reply(
        "view/form",
        json!({"form":"session","values":{"models.chat":"fixture","reasoning":"low"},"fields":[
            {"name":"models.chat","kind":"select","label":"Model","options":["fixture","ollama-cloud/deepseek-v4.1-flash:1214"]},
            {"name":"reasoning","kind":"select","label":"Reasoning","options":["low","high"]}
        ]}),
    );
    p.until(&mut ui, |m| {
        m.settings().is_some_and(|f| {
            f.fields.iter().any(|field| {
                field
                    .options
                    .iter()
                    .any(|option| option == "ollama-cloud/deepseek-v4.1-flash:1214")
            })
        })
    });
    click(
        &mut ui,
        "setting-option-ollama-cloud/deepseek-v4.1-flash:1214",
    );
    let submit = p.reply("view/form_submit", json!({}));
    assert_eq!(
        submit["values"]["models.chat"],
        "ollama-cloud/deepseek-v4.1-flash:1214"
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn late_steer_is_retried_as_a_prompt_transparently() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":2}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"closed","run":{"id":"r","phase":"active"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, Model::working);
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text("late steer".into())));
    ui.frame(2.);
    click(&mut ui, "send");
    let steer = p.take();
    assert_eq!(steer["method"], "run/message");
    let submission_id = steer["params"]["submission_id"].clone();
    p.put(json!({
        "jsonrpc":"2.0",
        "id":steer["id"],
        "error":{"code":-32000,"message":"poo: the session is not running","data":{"code":"not_running"}}
    }));
    let prompt = p.take();
    assert_eq!(prompt["method"], "run/prompt");
    assert_eq!(prompt["params"]["text"], "late steer");
    assert_eq!(prompt["params"]["submission_id"], submission_id);
    assert!(prompt["params"].get("mode").is_none());
    p.put(json!({
        "jsonrpc":"2.0",
        "id":prompt["id"],
        "result":{"run_id":"r2"}
    }));
    p.until(&mut ui, |m| {
        m.draft().is_none_or(|draft| draft.edit.text.is_empty())
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn settling_run_waits_instead_of_offering_a_steer_or_stop() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":2}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"closed","run":{"id":"r","phase":"active"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, Model::working);
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":3}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":3,"truncated":true,"admission":"busy","run":{"id":"r","phase":"settling"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, |m| !m.working());
    assert!(ui.find("stop").is_none());
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text("after the run".into())));
    ui.frame(2.);
    let tree = ui.accessibility_json().to_string();
    assert!(!tree.contains("no run is under way"));
    assert!(tree.contains("Wait for the run to finish."));
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn image_prompt_survives_disconnect_in_only_its_host_journal() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    let path = dir.path().join("photo.png");
    std::fs::write(&path, b"png").unwrap();
    ui.update(|s, _| s.model.attach("s".into(), vec![path]));
    p.until(&mut ui, |m| {
        m.draft()
            .unwrap()
            .attachments
            .first()
            .is_some_and(|a| a.upload.reference() == Some(BLOB))
    });
    click(&mut ui, "message");
    ui.key(KeyEvent::from(Key::Text("look".into())));
    ui.frame(2.);
    let draft = ui.state.model.draft().unwrap();
    assert_eq!(draft.edit.text, "look");
    assert!(draft.sendable(), "{:?}", draft.disabled);
    ui.key(KeyEvent::from(Key::Enter));
    ui.frame(3.);
    assert!(
        !ui.state.model.draft().unwrap().editable(),
        "{:?}",
        ui.state.model.notice
    );
    let msg = p.take();
    assert_eq!(msg["method"], "run/prompt");
    assert_eq!(msg["params"]["attachments"], json!([{"blob_id":BLOB}]));
    assert_eq!(msg["params"]["text"], "look");
    p.inbox.fail(Failure::Transport("EOF".into()));
    p.until(&mut ui, |m| {
        m.status.as_deref() == Some("Reconnecting")
            && matches!(m.draft().unwrap().status(), draft::Status::Uncertain { .. })
    });
    drop(ui);
    p.thread.join().unwrap();
    let mut restored = Store::default();
    let j = Journal::open(dir.path(), &host("remote"), &mut restored).unwrap();
    assert_eq!(j.dir.parent(), Some(dir.path()));
    assert_eq!(j.saved().drafts["s"], "look");
    assert_eq!(j.saved().selected.as_deref(), Some("s"));
    assert!(matches!(
        restored.session("s").unwrap().submission().status(),
        Some(derby_state::submission::Status::Uncertain(_))
    ));
    let other = Journal::open(dir.path(), &host("local"), &mut Store::default()).unwrap();
    assert!(other.saved().records.is_empty() && other.saved().drafts.is_empty());
}

fn runs_available() -> Value {
    json!({
        "session_id": "s",
        "supervisor": "available",
        "truncated": false,
        "runs": [{
            "runtime_id": "rt-1",
            "label": "Cache audit",
            "agent": "horse",
            "backend": "poo",
            "model": "qwen/qwen3-coder",
            "status": "running",
            "phase": "working",
            "phase_label": "",
            "pending_permission": false,
            "parent_id": "",
            "dir": "/tmp",
            "session_id": "s",
            "started_at": 1,
            "latest_seq": 4,
            "children": [],
        }],
    })
}

/// Open a selected session whose server advertises `derby.avenor`.
fn open_avenor(ui: &mut Ui, p: &Peer) {
    open_avenor_with(ui, p, false, false);
}

fn open_avenor_with(ui: &mut Ui, p: &Peer, operator: bool, workflows: bool) {
    p.initialize_avenor_with(operator, workflows);
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply("session/list", json!({"sessions":[{"session_id":"s","mode":"logged","name":"Selected","created_at":"today","open":true,"working_dir":"-"}],"has_more":false}));
    assert_eq!(
        p.reply(
            "derby/conversations.bindings",
            json!({"bindings":[{"session_id":"s"}]})
        )["session_ids"],
        json!(["s"])
    );
    p.until(ui, |m| m.session("s").is_some());
    click(ui, "session-s");
    p.reply(
        "session/load",
        json!({"session_id":"s","mode":"logged","models":{},"opening":2}),
    );
    p.wait_reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":1,"truncated":true,"admission":"open","session":{"id":"s"}}}),
    );
    p.wait_reply(
        "view/open",
        json!({"view":1,"rev":1,"theme":{},"state":{"session":{"id":"s"},"rev":1,"model":{"chat":"fixture","reasoning":"low"}}}),
    );
    p.wait_reply(
        "view/form",
        json!({"form":"session","values":{"models.chat":"fixture","reasoning":"low"},"fields":[{"name":"models.chat","kind":"select","label":"Model","options":["fixture","second"]},{"name":"reasoning","kind":"select","label":"Reasoning","options":["low","high"]}]}),
    );
}

#[test]
fn a_run_tree_pull_coalesces_two_hints_into_one_follow_up() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_avenor(&mut ui, &p);
    let first = p.wait_for("derby/avenor.runs");
    assert_eq!(first["params"], json!({"session_id":"s","watch":true}));
    for _ in 0..2 {
        p.put(json!({"jsonrpc":"2.0","method":"derby/avenor.changed","params":{"session_id":"s"}}));
    }
    ui.frame(1.);
    p.answer(&first, runs_available());
    ui.frame(2.);
    let again = p.wait_for("derby/avenor.runs");
    assert_eq!(again["params"], json!({"session_id":"s","watch":false}));
    p.answer(&again, runs_available());
    ui.frame(3.);
    p.until(&mut ui, |m| {
        m.transcript("s").is_some_and(|t| {
            t.entries.iter().any(
                |entry| matches!(entry, crate::transcript::Entry::Run(row) if row.runtime_id == "rt-1"),
            )
        })
    });
    assert!(
        !p.drain()
            .iter()
            .any(|msg| msg["method"] == "derby/avenor.runs"),
        "two hints during one pull coalesce into exactly one follow-up"
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn a_supervisor_that_goes_away_drops_the_run_rows() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_avenor(&mut ui, &p);
    let first = p.wait_for("derby/avenor.runs");
    p.answer(&first, runs_available());
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.transcript("s").is_some_and(|t| {
            t.entries.iter().any(
                |entry| matches!(entry, crate::transcript::Entry::Run(row) if row.runtime_id == "rt-1"),
            )
        })
    });
    p.put(json!({"jsonrpc":"2.0","method":"derby/avenor.changed","params":{"session_id":"s"}}));
    ui.frame(3.);
    let gone = p.wait_for("derby/avenor.runs");
    assert_eq!(gone["params"], json!({"session_id":"s","watch":false}));
    p.answer(
        &gone,
        json!({"session_id":"s","supervisor":"none","runs":[],"truncated":false}),
    );
    ui.frame(4.);
    p.until(&mut ui, |m| {
        m.transcript("s").is_some_and(|t| {
            !t.entries
                .iter()
                .any(|entry| matches!(entry, crate::transcript::Entry::Run(_)))
        })
    });
    drop(ui);
    p.thread.join().unwrap();
}

fn runs_finished(latest_seq: i64) -> Value {
    let mut runs = runs_available();
    runs["runs"][0]["status"] = json!("done");
    runs["runs"][0]["phase"] = json!("done");
    runs["runs"][0]["latest_seq"] = json!(latest_seq);
    runs
}

#[test]
fn the_run_inspector_reads_the_window_then_follows_latest_seq() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    open_avenor(&mut ui, &p);
    let first = p.wait_for("derby/avenor.runs");
    p.answer(&first, runs_finished(1));
    ui.frame(2.);
    p.until(&mut ui, |m| {
        m.transcript("s").is_some_and(|t| {
            t.entries.iter().any(|entry| match entry {
                crate::transcript::Entry::Run(row) => row.runtime_id == "rt-1",
                crate::transcript::Entry::RunGroup { rows, .. } => {
                    rows.iter().any(|row| row.runtime_id == "rt-1")
                }
                _ => false,
            })
        })
    });
    ui.state
        .model
        .dispatch(crate::model::Action::OpenRun("s".into(), "rt-1".into()));
    ui.frame(3.);
    let window = p.wait_for("derby/avenor.run_events");
    assert_eq!(
        window["params"],
        json!({"session_id":"s","runtime_id":"rt-1","after_seq":0,"limit":200})
    );
    p.answer(
        &window,
        json!({
            "runtime_id": "rt-1",
            "events": [
                {"seq": 1, "ts": 10, "event": "agent.status", "summary": "working"},
                {"seq": 2, "ts": 11, "event": "agent.message_chunk", "summary": "Both indexes share the table."}
            ],
            "latest_seq": 2,
            "has_more": false,
        }),
    );
    let output = p.wait_pump(&mut ui, "derby/avenor.run_result");
    assert_eq!(
        output["params"],
        json!({"session_id":"s","runtime_id":"rt-1"})
    );
    p.answer(
        &output,
        json!({"runtime_id":"rt-1","status":"done","final_output":"All 12 routes checked.","truncated":false}),
    );
    p.until(&mut ui, |m| {
        m.inspecting()
            .is_some_and(|runs| runs.output() == Some("All 12 routes checked."))
    });
    assert_eq!(ui.state.model.inspecting().unwrap().events().len(), 2);
    p.put(json!({"jsonrpc":"2.0","method":"derby/avenor.changed","params":{"session_id":"s"}}));
    let tree = p.wait_pump(&mut ui, "derby/avenor.runs");
    p.answer(&tree, runs_finished(4));
    let more = p.wait_pump(&mut ui, "derby/avenor.run_events");
    assert_eq!(
        more["params"],
        json!({"session_id":"s","runtime_id":"rt-1","after_seq":2,"limit":200})
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn terminal_session_joins_matching_project() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({
            "items": [project_item("atlas", "Atlas", "/home/me/Code/atlas/")],
            "page": {"page_size": 50},
        }),
    );
    p.reply(
        "session/list",
        json!({
            "sessions": [session_row("t", "From terminal", "/home/me/Code/atlas")],
            "has_more": false,
        }),
    );
    p.reply("derby/conversations.bindings", json!({"bindings": []}));
    p.until(&mut ui, |m| m.session("t").is_some());
    let session = ui.state.model.session("t").unwrap();
    assert_eq!(session.project_id.as_deref(), Some("atlas"));
    assert!(!session.terminal);
    assert!(ui.find("group-atlas").is_some());
    assert!(ui.find("session-t").is_some());
    assert!(ui.find("terminal").is_none());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn terminal_session_without_project_goes_to_terminal_section() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({
            "items": [project_item("atlas", "Atlas", "/home/me/Code/atlas")],
            "page": {"page_size": 50},
        }),
    );
    p.reply(
        "session/list",
        json!({
            "sessions": [session_row("t", "From terminal", "/tmp/elsewhere")],
            "has_more": false,
        }),
    );
    p.reply("derby/conversations.bindings", json!({"bindings": []}));
    p.until(&mut ui, |m| m.session("t").is_some());
    let session = ui.state.model.session("t").unwrap();
    assert!(session.project_id.is_none());
    assert!(session.terminal);
    let rows: Vec<String> = ui.state.model.rows.iter().map(|row| row.key()).collect();
    let project = rows.iter().position(|key| key == "group-atlas").unwrap();
    let terminal = rows.iter().position(|key| key == "terminal").unwrap();
    assert!(terminal > project, "{rows:?}");
    assert!(ui.find("terminal").is_some());
    assert!(ui.find("session-t").is_some());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn unbound_rows_never_write_bindings() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({
            "items": [project_item("atlas", "Atlas", "/home/me/Code/atlas")],
            "page": {"page_size": 50},
        }),
    );
    p.reply(
        "session/list",
        json!({
            "sessions": [
                session_row("matched", "Matched", "/home/me/Code/atlas"),
                session_row("unmatched", "Unmatched", "/tmp/elsewhere"),
            ],
            "has_more": false,
        }),
    );
    assert_eq!(
        p.reply("derby/conversations.bindings", json!({"bindings": []}))["session_ids"],
        json!(["matched", "unmatched"])
    );
    p.until(&mut ui, |m| {
        m.session("matched").is_some() && m.session("unmatched").is_some()
    });
    let extra = p.drain();
    assert!(extra.is_empty(), "unexpected writes on read: {extra:?}");
    assert_eq!(
        ui.state
            .model
            .session("matched")
            .unwrap()
            .project_id
            .as_deref(),
        Some("atlas")
    );
    assert!(ui.state.model.session("unmatched").unwrap().terminal);
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn live_badges_reflect_row_counts() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({
            "items": [project_item("atlas", "Atlas", "/home/me/Code/atlas")],
            "page": {"page_size": 50},
        }),
    );
    let mut run = session_row("run", "Running", "/home/me/Code/atlas");
    run["live"] = json!(true);
    run["running"] = json!(true);
    run["active_jobs"] = json!(3);
    run["active_feeds"] = json!(2);
    let mut jobs = session_row("jobs", "Jobs", "/home/me/Code/atlas");
    jobs["live"] = json!(true);
    jobs["running"] = json!(false);
    jobs["active_jobs"] = json!(2);
    let mut feed = session_row("feed", "Feed", "/home/me/Code/atlas");
    feed["live"] = json!(true);
    feed["active_feeds"] = json!(1);
    let mut idle = session_row("idle", "Idle", "/home/me/Code/atlas");
    idle["live"] = json!(true);
    p.reply(
        "session/list",
        json!({
            "sessions": [run, jobs, feed, idle],
            "has_more": false,
        }),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({
            "bindings": [
                {"session_id": "run", "project_id": "atlas"},
                {"session_id": "jobs", "project_id": "atlas"},
                {"session_id": "feed", "project_id": "atlas"},
                {"session_id": "idle", "project_id": "atlas"},
            ],
        }),
    );
    p.until(&mut ui, |m| m.session("idle").is_some());
    let run = ui.state.model.session("run").unwrap();
    assert!(run.live && run.running);
    assert_eq!((run.active_jobs, run.active_feeds), (3, 2));
    let jobs = ui.state.model.session("jobs").unwrap();
    assert!(jobs.live && !jobs.running);
    assert_eq!(jobs.active_jobs, 2);
    assert_eq!(ui.state.model.session("feed").unwrap().active_feeds, 1);
    assert_eq!(marker_names(&ui, "session-run"), vec!["Working"]);
    assert_eq!(marker_names(&ui, "session-jobs"), vec!["2 jobs", "Live"]);
    assert_eq!(marker_names(&ui, "session-feed"), vec!["feed", "Live"]);
    assert_eq!(marker_names(&ui, "session-idle"), vec!["Live"]);
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn kill_on_terminal_row_sends_session_close() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({
            "items": [project_item("atlas", "Atlas", "/home/me/Code/atlas")],
            "page": {"page_size": 50},
        }),
    );
    p.reply(
        "session/list",
        json!({
            "sessions": [session_row("term", "From terminal", "/tmp/elsewhere")],
            "has_more": false,
        }),
    );
    p.reply("derby/conversations.bindings", json!({"bindings": []}));
    p.until(&mut ui, |m| m.session("term").is_some());
    assert!(ui.state.model.session("term").unwrap().terminal);
    click(&mut ui, "session-term");
    let load = p.wait_for("session/load");
    p.put(json!({
        "jsonrpc": "2.0",
        "id": load["id"],
        "error": {"code": -32000, "message": "not found", "data": {"code": "not_found"}},
    }));
    ui.frame(1.);
    click(&mut ui, "session-actions");
    click(&mut ui, "kill");
    let close = p.wait_for("session/close");
    assert_eq!(close["params"], json!({"session_id": "term"}));
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn caps_hide_unsupported_controls() {
    let mut ui = app()
        .with_state(crate::State::default())
        .headless_runtime((1280., 800.), Env::new(true, 1.));
    ui.frame(0.);
    click(&mut ui, "session-b");
    assert!(ui.find("attach").is_some());
    assert!(ui.find("model-chip").is_some());
    assert!(ui.find("effort-chip").is_some());
    click(&mut ui, "session-actions");
    assert!(ui.find("fork").is_some());
    ui.key(KeyEvent::from(Key::Escape));
    ui.frame(0.3);

    ui.update(|s, _| {
        s.model.caps = Some(derby_wire::derby::SessionCapsResult {
            attachments: false,
            configure_model: false,
            fork: false,
            interrupt: false,
            steer: false,
            subthreads: false,
        });
        s.model.transcript_mut("b").unwrap().append("working");
    });
    ui.frame(0.3);
    assert!(ui.state.model.working());
    assert!(ui.find("attach").is_none());
    assert!(ui.find("model-chip").is_none());
    assert!(ui.find("effort-chip").is_none());
    assert!(ui.find("stop").is_none());
    assert!(ui.find("message-mode").is_none());
    click(&mut ui, "session-actions");
    assert!(ui.find("fork").is_none());
    drop(ui);
}

#[test]
fn placement_choice_sends_placement() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.harness": {"version": 1, "harnesses": ["agy"]},
                "derby.node": {"version": 1}
            },
            "models": {}
        }),
    );
    let info = p.wait_for("derby/node.info");
    assert_eq!(info["params"], json!({}));
    p.answer(
        &info,
        json!({
            "node": {
                "hostname": "rocky",
                "os": "linux",
                "arch": "amd64",
                "derbyd_version": "1.2.3"
            },
            "harnesses": [
                {"id": "poo", "via": "poo-server", "detected": true, "supported": true, "version": "v0.34.1"},
                {"id": "agy", "via": "avenor", "detected": true, "supported": true, "version": "1.6.1"}
            ],
            "avenor": {"detected": true, "version": "v0.59.0"},
            "paddock": {"detected": true, "version": "0.4.0"},
            "placements": [
                {"id": "sandbox", "description": "Paddock sandbox", "paddock": true},
                {"id": "plain", "description": "Plain wrapper", "paddock": false}
            ],
            "probed_at": "2026-12-22T12:00:00Z"
        }),
    );
    p.wait_reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.wait_reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.node_info().is_some() && m.harness_choices().is_some()
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "harness-agy");
    assert_eq!(ui.state.model.new_harness(), "agy");
    assert!(ui.find("placement-choice").is_some());
    assert!(ui.find("placement-local").is_some());
    assert!(ui.find("placement-sandbox").is_some());
    click(&mut ui, "placement-sandbox");
    assert_eq!(ui.state.model.new_placement(), "sandbox");
    send_new_prompt(&mut ui, "Start on sandbox");
    let create = p.take();
    assert_eq!(create["method"], "derby/harness.create");
    assert_eq!(
        create["params"],
        json!({"harness": "agy", "working_dir": "-", "placement": "sandbox"})
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn agy_create_calls_harness_create_then_establishes() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.harness": {"version": 1, "harnesses": ["agy"]}
            },
            "models": {}
        }),
    );
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| m.harness_choices().is_some());
    click(&mut ui, "nav-new");
    assert!(ui.find("harness-choice").is_some());
    click(&mut ui, "harness-agy");
    assert_eq!(ui.state.model.new_harness(), "agy");
    assert!(ui.find("harness-model").is_some());
    ui.update(|s, _| {
        s.model.new_model = rune::TextEdit::new("gemini-2.5-pro");
    });
    ui.frame(0.3);
    send_new_prompt(&mut ui, "Start with gemini");
    let create = p.take();
    assert_eq!(create["method"], "derby/harness.create");
    assert_eq!(
        create["params"],
        json!({"harness": "agy", "working_dir": "-", "model": "gemini-2.5-pro"})
    );
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "result": {
            "session_id": "av-01arz3ndektsv4rrffq69g5fav",
            "mode": "logged",
            "models": {},
            "opening": 1
        }
    }));
    // Same establishment as session/create: live-state pull, caps fetch, and selection.
    let caps = p.wait_pump(&mut ui, "derby/session.caps");
    assert_eq!(
        caps["params"],
        json!({"session_id": "av-01arz3ndektsv4rrffq69g5fav"})
    );
    let live_state = p.wait_pump(&mut ui, "session/live_state");
    assert_eq!(
        live_state["params"],
        json!({"session_id": "av-01arz3ndektsv4rrffq69g5fav"})
    );
    let projects = p.wait_pump(&mut ui, "derby/projects.list");
    p.answer(&projects, json!({"items": [], "page": {"page_size": 50}}));
    let list = p.wait_pump(&mut ui, "session/list");
    p.answer(
        &list,
        json!({
            "sessions": [{
                "session_id": "av-01arz3ndektsv4rrffq69g5fav",
                "mode": "logged",
                "name": "New session",
                "created_at": "today",
                "open": true,
                "working_dir": "-"
            }],
            "has_more": false
        }),
    );
    let bindings = p.wait_pump(&mut ui, "derby/conversations.bindings");
    p.answer(
        &bindings,
        json!({"bindings": [{"session_id": "av-01arz3ndektsv4rrffq69g5fav", "harness": "agy"}]}),
    );
    p.answer(
        &live_state,
        json!({
            "opening": 1,
            "state": {
                "rev": 1,
                "truncated": true,
                "admission": "open",
                "session": {"id": "av-01arz3ndektsv4rrffq69g5fav"}
            }
        }),
    );
    p.answer(
        &caps,
        json!({
            "steer": false,
            "interrupt": true,
            "fork": false,
            "attachments": false,
            "configure_model": false,
            "subthreads": false
        }),
    );
    p.until(&mut ui, |m| {
        m.selected()
            .is_some_and(|s| s.id == "av-01arz3ndektsv4rrffq69g5fav")
    });
    assert!(ui.state.model.selected().is_some());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn poo_create_unchanged() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": {
                "compaction": false,
                "decider": false,
                "feeds": false,
                "history_origin": false,
                "jobs": false,
                "attach": true,
                "input_submissions": true,
                "attachment_refs": true,
                "live_state": true,
                "view": {"version": 1},
                "derby": {"version": 1},
                "derby.harness": {"version": 1, "harnesses": ["agy"]}
            },
            "models": {}
        }),
    );
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| m.harness_choices().is_some());
    assert_eq!(ui.state.model.new_harness(), "poo");
    click(&mut ui, "nav-new");
    send_new_prompt(&mut ui, "Start a poo session");
    let create = p.take();
    assert_eq!(create["method"], "session/create");
    assert_eq!(create["params"], json!({"working_dir": "-"}));
    drop(ui);
    p.thread.join().unwrap();
}

fn initialize_caps(p: &Peer, models: bool, usage: bool, node: bool) {
    initialize_caps_with(p, &["agy"], models, usage, node);
}

fn initialize_caps_with(p: &Peer, harnesses: &[&str], models: bool, usage: bool, node: bool) {
    initialize_caps_with_room(p, harnesses, models, usage, node, false);
}

fn initialize_caps_with_room(
    p: &Peer,
    harnesses: &[&str],
    models: bool,
    usage: bool,
    node: bool,
    room: bool,
) {
    let mut capability = json!({"version": 1, "harnesses": harnesses});
    if models {
        capability["models"] = json!(true);
    }
    if usage {
        capability["usage"] = json!(true);
    }
    let mut caps = json!({
        "compaction": false,
        "decider": false,
        "feeds": false,
        "history_origin": false,
        "jobs": false,
        "attach": true,
        "input_submissions": true,
        "attachment_refs": true,
        "live_state": true,
        "view": {"version": 1},
        "derby": {"version": 1}
    });
    caps["derby.harness"] = capability;
    if node {
        caps["derby.node"] = json!({"version": 1});
    }
    if room {
        caps["derby.room"] = json!({"version": 1});
    }
    p.reply(
        "poo/initialize",
        json!({
            "protocol_version": 1,
            "build": {"name": "fake", "version": "1", "poo_version": "v0.34.1"},
            "capabilities": caps,
            "models": {}
        }),
    );
}

fn answer_node(p: &Peer) {
    let info = p.wait_for("derby/node.info");
    assert_eq!(info["params"], json!({}));
    p.answer(
        &info,
        json!({
            "node": {
                "hostname": "rocky",
                "os": "linux",
                "arch": "amd64",
                "derbyd_version": "1.2.3"
            },
            "harnesses": [
                {"id": "poo", "via": "poo-server", "detected": true, "supported": true, "version": "v0.34.1"},
                {"id": "agy", "via": "avenor", "detected": true, "supported": true, "version": "1.6.1"}
            ],
            "avenor": {"detected": true, "version": "v0.59.0"},
            "paddock": {"detected": true, "version": "0.4.0"},
            "placements": [
                {"id": "sandbox", "description": "Paddock sandbox", "paddock": true},
                {"id": "plain", "description": "Plain wrapper", "paddock": false}
            ],
            "probed_at": "2026-12-22T12:00:00Z"
        }),
    );
}

fn answer_created_establishment(ui: &mut Ui, p: &Peer, id: &str, harness: Option<&str>) {
    let caps = p.wait_pump(ui, "derby/session.caps");
    p.answer(
        &caps,
        json!({
            "steer": true,
            "interrupt": true,
            "fork": true,
            "attachments": true,
            "configure_model": true,
            "subthreads": false
        }),
    );
    let live_state = p.wait_pump(ui, "session/live_state");
    p.answer(
        &live_state,
        json!({
            "opening": 1,
            "state": {
                "rev": 1,
                "truncated": true,
                "admission": "open",
                "session": {"id": id}
            }
        }),
    );
    let projects = p.wait_pump(ui, "derby/projects.list");
    p.answer(&projects, json!({"items": [], "page": {"page_size": 50}}));
    let list = p.wait_pump(ui, "session/list");
    p.answer(
        &list,
        json!({
            "sessions": [{
                "session_id": id,
                "mode": "logged",
                "name": "New session",
                "created_at": "today",
                "open": true,
                "working_dir": "-"
            }],
            "has_more": false
        }),
    );
    let bindings = p.wait_pump(ui, "derby/conversations.bindings");
    let binding = match harness {
        Some(harness) => json!({"session_id": id, "harness": harness}),
        None => json!({"session_id": id}),
    };
    p.answer(&bindings, json!({"bindings": [binding]}));
}

#[test]
fn poo_new_session_picker_configures_reasoning_and_prompts() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.set_catalog(json!([
        {"name": "deepseek-v4", "model_id": "deepseek-v4", "ops": ["chat"], "reasoning_levels": ["low", "medium", "high"]},
        {"name": "gemini-flash", "model_id": "gemini-flash", "ops": ["chat"]}
    ]));
    initialize_caps(&p, false, false, false);
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some()
            && m.poo_models.iter().any(|model| model.name == "deepseek-v4")
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "new-model-picker");
    assert!(ui.find("new-model-popover").is_some());
    assert!(ui.find("new-model-option-default").is_some());
    click(&mut ui, "new-model-search");
    ui.key(KeyEvent::from(Key::Text("deep".into())));
    ui.frame(0.3);
    assert!(ui.find("new-model-option-deepseek-v4").is_some());
    assert!(ui.find("new-model-option-gemini-flash").is_none());
    click(&mut ui, "new-model-option-deepseek-v4");
    assert!(ui.find("new-model-popover").is_none());
    assert!(ui.find("new-reasoning-choice").is_some());
    click(&mut ui, "new-reasoning-high");
    send_new_prompt(&mut ui, "Hello poo");
    let create = p.take();
    assert_eq!(create["method"], "session/create");
    assert_eq!(
        create["params"],
        json!({"working_dir": "-", "models": {"chat": "deepseek-v4"}})
    );
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "result": {
            "session_id": "ns-poo-1",
            "mode": "logged",
            "models": {},
            "opening": 1
        }
    }));
    answer_created_establishment(&mut ui, &p, "ns-poo-1", None);
    let configure = p.wait_pump(&mut ui, "session/configure");
    assert_eq!(
        configure["params"],
        json!({"session_id": "ns-poo-1", "reasoning": "high"})
    );
    p.answer(&configure, json!({"models": {}, "reasoning": "high"}));
    let prompt = p.wait_pump(&mut ui, "run/prompt");
    assert_eq!(prompt["params"]["session_id"], "ns-poo-1");
    assert_eq!(prompt["params"]["text"], "Hello poo");
    p.answer(&prompt, json!({"run_id": "run-1"}));
    p.until(&mut ui, |m| {
        m.view() == ActiveView::Session
            && m.selected().is_some_and(|session| session.id == "ns-poo-1")
            && !m.new_draft.creating
            && m.new_draft.prompt.text.is_empty()
    });
    drop(ui);
    p.thread.join().unwrap();
}

fn agy_models_result() -> Value {
    json!({
        "harness": "agy",
        "models": [
            {"id": "gemini-4-neon-high", "label": "Gemini Neon (High)"},
            {"id": "claude-opus-5-5-high", "label": "Claude Opus 5.5 (High)"}
        ],
        "probed_at": "2026-12-22T12:00:00Z"
    })
}

fn agy_usage_result() -> Value {
    json!({
        "harness": "agy",
        "groups": [
            {
                "name": "Gemini Models",
                "buckets": [{
                    "id": "gemini-weekly",
                    "name": "Weekly Limit Remaining",
                    "window": "weekly",
                    "remaining_fraction": 0.3441203534603119,
                    "reset_time": "2026-12-25T05:18:40Z"
                }]
            },
            {
                "name": "Claude and GPT models",
                "buckets": [{
                    "id": "claude-5h",
                    "name": "5 Hour Limit Remaining",
                    "window": "5h",
                    "remaining_fraction": 0.85,
                    "reset_time": "2026-12-22T17:00:00Z"
                }]
            }
        ],
        "probed_at": "2026-12-22T12:00:00Z"
    })
}

#[test]
fn agy_new_session_picker_shows_usage_and_creates_with_prompt() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps(&p, true, true, true);
    answer_node(&p);
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some() && m.node_info().is_some()
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "harness-agy");
    let models = p.wait_pump(&mut ui, "derby/harness.models");
    assert_eq!(models["params"], json!({"harness": "agy"}));
    p.answer(&models, agy_models_result());
    let usage = p.wait_pump(&mut ui, "derby/harness.usage");
    assert_eq!(usage["params"], json!({"harness": "agy"}));
    p.answer(&usage, agy_usage_result());
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("agy"),
            Some(derby_state::HarnessModelsState::Ready(result)) if !result.models.is_empty()
        ) && matches!(
            m.harness_usage(),
            Some(derby_state::HarnessUsageState::Ready(_))
        )
    });
    click(&mut ui, "harness-agy");
    assert!(ui.find("harness-model").is_none());
    assert!(ui.find("new-model-picker").is_some());
    assert!(ui.find("agy-usage").is_some());
    let tree = ui.accessibility_json().to_string();
    assert!(tree.contains("Gemini Models"), "{tree}");
    assert!(tree.contains("34%"), "{tree}");
    assert!(tree.contains("weekly"), "{tree}");
    assert!(tree.contains("5h"), "{tree}");
    click(&mut ui, "agy-usage-refresh");
    let refreshed_usage = p.wait_pump(&mut ui, "derby/harness.usage");
    assert_eq!(
        refreshed_usage["params"],
        json!({"harness": "agy", "refresh": true})
    );
    p.answer(&refreshed_usage, agy_usage_result());
    p.until(&mut ui, |m| {
        matches!(
            m.harness_usage(),
            Some(derby_state::HarnessUsageState::Ready(result)) if !result.groups.is_empty()
        )
    });
    click(&mut ui, "new-model-picker");
    assert!(ui.find("new-model-option-default").is_some());
    click(&mut ui, "new-model-search");
    ui.key(KeyEvent::from(Key::Text("neon".into())));
    ui.frame(0.3);
    assert!(ui.find("new-model-option-gemini-4-neon-high").is_some());
    assert!(ui.find("new-model-option-claude-opus-5-5-high").is_none());
    click(&mut ui, "new-model-option-gemini-4-neon-high");
    assert!(ui.find("new-model-popover").is_none());
    click(&mut ui, "placement-sandbox");
    send_new_prompt(&mut ui, "Hello agy");
    let create = p.take();
    assert_eq!(create["method"], "derby/harness.create");
    assert_eq!(
        create["params"],
        json!({
            "harness": "agy",
            "working_dir": "-",
            "model": "gemini-4-neon-high",
            "placement": "sandbox"
        })
    );
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "result": {
            "session_id": "agy-1",
            "mode": "logged",
            "models": {},
            "opening": 1
        }
    }));
    answer_created_establishment(&mut ui, &p, "agy-1", Some("agy"));
    let prompt = p.wait_pump(&mut ui, "run/prompt");
    assert_eq!(prompt["params"]["session_id"], "agy-1");
    assert_eq!(prompt["params"]["text"], "Hello agy");
    p.answer(&prompt, json!({"run_id": "run-agy"}));
    p.until(&mut ui, |m| {
        m.view() == ActiveView::Session
            && m.selected().is_some_and(|session| session.id == "agy-1")
            && !m.new_draft.creating
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn new_session_setup_changes_make_no_create_rpc() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps(&p, true, true, true);
    answer_node(&p);
    p.reply(
        "derby/projects.list",
        json!({"items": [{"id": "atlas", "name": "Atlas", "source_path_display": "~/Code/atlas", "created_at": "2026-12-13T17:00:00Z", "updated_at": "2026-12-13T17:00:00Z"}], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some()
            && m.node_info().is_some()
            && m.project(Some("atlas")).is_some()
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "harness-agy");
    let models = p.wait_pump(&mut ui, "derby/harness.models");
    p.answer(&models, agy_models_result());
    let usage = p.wait_pump(&mut ui, "derby/harness.usage");
    p.answer(&usage, agy_usage_result());
    click(&mut ui, "new-location");
    click(&mut ui, "location-isolated");
    assert_eq!(ui.state.model.new_project, None);
    click(&mut ui, "harness-agy");
    assert_eq!(ui.state.model.new_harness(), "agy");
    click(&mut ui, "placement-sandbox");
    assert_eq!(ui.state.model.new_placement(), "sandbox");
    click(&mut ui, "harness-poo");
    assert_eq!(ui.state.model.new_harness(), "poo");
    click(&mut ui, "new-model-picker");
    click(&mut ui, "new-model-option-gemini-flash");
    assert_eq!(
        ui.state.model.new_selected_model().as_deref(),
        Some("gemini-flash")
    );
    click(&mut ui, "new-model-picker");
    click(&mut ui, "new-model-option-deepseek-v4");
    click(&mut ui, "new-reasoning-low");
    ui.frame(0.3);
    let frames = p.drain();
    assert!(
        frames.iter().all(|frame| {
            frame["method"] != "session/create" && frame["method"] != "derby/harness.create"
        }),
        "{frames:?}"
    );
    assert_eq!(ui.state.model.view(), ActiveView::NewSession);
    assert!(ui.state.model.selected().is_none());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn agy_model_catalog_failure_falls_back_to_text_input() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps(&p, true, false, false);
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| m.harness_choices().is_some());
    click(&mut ui, "nav-new");
    click(&mut ui, "harness-agy");
    let models = p.wait_pump(&mut ui, "derby/harness.models");
    p.answer(
        &models,
        json!({
            "harness": "agy",
            "models": [],
            "probed_at": "2026-12-22T12:00:00Z",
            "error": "agy models require login"
        }),
    );
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("agy"),
            Some(derby_state::HarnessModelsState::Ready(result)) if result.error.is_some()
        )
    });
    click(&mut ui, "harness-agy");
    assert!(ui.find("new-model-picker").is_none());
    assert!(ui.find("harness-model").is_some());
    let tree = ui.accessibility_json().to_string();
    assert!(tree.contains("agy models require login"), "{tree}");
    ui.update(|s, _| {
        s.model.new_model = rune::TextEdit::new("gemini-2.5-pro");
    });
    ui.frame(0.3);
    send_new_prompt(&mut ui, "Fallback model");
    let create = p.take();
    assert_eq!(create["method"], "derby/harness.create");
    assert_eq!(
        create["params"],
        json!({
            "harness": "agy",
            "working_dir": "-",
            "model": "gemini-2.5-pro"
        })
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn failed_new_session_create_preserves_draft_and_settings() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps(&p, false, false, false);
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some()
            && m.poo_models.iter().any(|model| model.name == "deepseek-v4")
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "new-model-picker");
    click(&mut ui, "new-model-option-deepseek-v4");
    click(&mut ui, "new-reasoning-high");
    send_new_prompt(&mut ui, "Keep this prompt");
    let create = p.take();
    assert_eq!(create["method"], "session/create");
    assert_eq!(
        create["params"],
        json!({"working_dir": "-", "models": {"chat": "deepseek-v4"}})
    );
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "error": {"code": -32000, "message": "create exploded", "data": {"code": "internal"}}
    }));
    p.until(&mut ui, |m| {
        m.new_draft
            .error
            .as_deref()
            .is_some_and(|error| error.contains("create exploded"))
    });
    assert_eq!(ui.state.model.view(), ActiveView::NewSession);
    assert!(!ui.state.model.new_draft.creating);
    assert_eq!(ui.state.model.new_draft.prompt.text, "Keep this prompt");
    assert_eq!(
        ui.state.model.new_selected_model().as_deref(),
        Some("deepseek-v4")
    );
    assert_eq!(
        ui.state.model.new_selected_reasoning().as_deref(),
        Some("high")
    );
    assert!(ui.state.model.selected().is_none());
    assert!(ui.find("new-session-error").is_some());
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("create exploded")
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn disconnect_during_pending_prompt_clears_creating_and_preserves_the_draft() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps(&p, false, false, false);
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some()
            && m.poo_models.iter().any(|model| model.name == "deepseek-v4")
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "new-model-picker");
    click(&mut ui, "new-model-option-deepseek-v4");
    click(&mut ui, "new-reasoning-high");
    send_new_prompt(&mut ui, "Keep this prompt");
    let create = p.take();
    assert_eq!(create["method"], "session/create");
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "result": {
            "session_id": "ns-disconnect",
            "mode": "logged",
            "models": {},
            "opening": 1
        }
    }));
    let _refresh = p.wait_pump(&mut ui, "derby/projects.list");
    p.inbox.fail(Failure::Transport("EOF".into()));
    p.until(&mut ui, |m| {
        m.status.as_deref() == Some("Reconnecting")
            && !m.new_draft.creating
            && m.new_draft.error.as_deref()
                == Some("Connection lost before the session became ready.")
    });
    assert_eq!(ui.state.model.view(), ActiveView::NewSession);
    assert_eq!(ui.state.model.new_draft.prompt.text, "Keep this prompt");
    assert_eq!(
        ui.state.model.new_selected_model().as_deref(),
        Some("deepseek-v4")
    );
    assert_eq!(
        ui.state.model.new_selected_reasoning().as_deref(),
        Some("high")
    );
    assert!(ui.find("new-session-error").is_some());
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("Connection lost before the session became ready.")
    );
    drop(ui);
    p.thread.join().unwrap();
}

fn claude_models_result() -> Value {
    json!({
        "harness": "claude",
        "models": [
            {"id": "sonnet", "label": "Sonnet"},
            {"id": "opus", "label": "Opus"},
            {"id": "haiku", "label": "Haiku"},
            {"id": "opusplan", "label": "Opus Plan"}
        ],
        "probed_at": "2026-12-22T12:00:00Z"
    })
}

fn codex_models_result() -> Value {
    json!({
        "harness": "codex",
        "models": [],
        "probed_at": "2026-12-22T12:00:00Z"
    })
}

#[test]
fn claude_new_session_uses_custom_model_thinking_and_hides_usage() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps_with(&p, &["agy", "claude", "codex"], true, true, true);
    answer_node(&p);
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some() && m.node_info().is_some()
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "harness-claude");
    let models = p.wait_pump(&mut ui, "derby/harness.models");
    assert_eq!(models["params"], json!({"harness": "claude"}));
    p.answer(&models, claude_models_result());
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("claude"),
            Some(derby_state::HarnessModelsState::Ready(_))
        )
    });
    let frames = p.drain();
    assert!(
        frames
            .iter()
            .all(|frame| frame["method"] != "derby/harness.usage"),
        "claude requested usage: {frames:?}"
    );
    assert!(ui.find("agy-usage").is_none());
    assert!(ui.find("new-model-picker").is_some());
    click(&mut ui, "new-model-picker");
    assert!(ui.find("new-model-option-sonnet").is_some());
    assert!(ui.find("new-model-option-opus").is_some());
    assert!(ui.find("new-model-option-haiku").is_some());
    assert!(ui.find("new-model-option-opusplan").is_some());
    click(&mut ui, "new-model-search");
    ui.key(KeyEvent::from(Key::Text("claude-opus-4-6".into())));
    ui.frame(0.3);
    assert!(ui.find("new-model-option-custom").is_some());
    click(&mut ui, "new-model-option-custom");
    ui.frame(0.3);
    click(&mut ui, "new-reasoning-max");
    click(&mut ui, "placement-sandbox");
    send_new_prompt(&mut ui, "Hello claude");
    let create = p.take();
    assert_eq!(create["method"], "derby/harness.create");
    assert_eq!(
        create["params"],
        json!({
            "harness": "claude",
            "working_dir": "-",
            "model": "claude-opus-4-6",
            "thinking": "max",
            "placement": "sandbox"
        })
    );
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "result": {
            "session_id": "claude-1",
            "mode": "logged",
            "models": {},
            "opening": 1
        }
    }));
    answer_created_establishment(&mut ui, &p, "claude-1", Some("claude"));
    let prompt = p.wait_pump(&mut ui, "run/prompt");
    assert_eq!(prompt["params"]["session_id"], "claude-1");
    assert_eq!(prompt["params"]["text"], "Hello claude");
    p.answer(&prompt, json!({"run_id": "run-claude"}));
    p.until(&mut ui, |m| {
        m.view() == ActiveView::Session
            && m.selected().is_some_and(|session| session.id == "claude-1")
            && !m.new_draft.creating
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn codex_new_session_empty_catalog_uses_custom_model_and_thinking() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps_with(&p, &["agy", "claude", "codex"], true, true, true);
    answer_node(&p);
    p.reply(
        "derby/projects.list",
        json!({"items": [], "page": {"page_size": 50}}),
    );
    p.reply("session/list", json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some() && m.node_info().is_some()
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "harness-codex");
    let models = p.wait_pump(&mut ui, "derby/harness.models");
    assert_eq!(models["params"], json!({"harness": "codex"}));
    p.answer(&models, codex_models_result());
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("codex"),
            Some(derby_state::HarnessModelsState::Ready(result)) if result.models.is_empty()
        )
    });
    let frames = p.drain();
    assert!(
        frames
            .iter()
            .all(|frame| frame["method"] != "derby/harness.usage"),
        "codex requested usage: {frames:?}"
    );
    assert!(ui.find("agy-usage").is_none());
    assert!(ui.find("new-model-picker").is_some());
    click(&mut ui, "new-model-picker");
    assert!(ui.find("new-model-option-default").is_some());
    assert!(ui.find("new-model-hint").is_some());
    click(&mut ui, "new-model-search");
    ui.key(KeyEvent::from(Key::Text("gpt-5.4".into())));
    ui.frame(0.3);
    assert!(ui.find("new-model-option-custom").is_some());
    click(&mut ui, "new-model-option-custom");
    ui.frame(0.3);
    for key in [
        "new-reasoning-off",
        "new-reasoning-minimal",
        "new-reasoning-low",
        "new-reasoning-medium",
        "new-reasoning-high",
        "new-reasoning-xhigh",
        "new-reasoning-max",
    ] {
        assert!(ui.find(key).is_some(), "missing {key}");
    }
    click(&mut ui, "new-reasoning-xhigh");
    click(&mut ui, "placement-plain");
    send_new_prompt(&mut ui, "Hello codex");
    let create = p.take();
    assert_eq!(create["method"], "derby/harness.create");
    assert_eq!(
        create["params"],
        json!({
            "harness": "codex",
            "working_dir": "-",
            "model": "gpt-5.4",
            "thinking": "xhigh",
            "placement": "plain"
        })
    );
    p.put(json!({
        "jsonrpc": "2.0",
        "id": create["id"],
        "result": {
            "session_id": "codex-1",
            "mode": "logged",
            "models": {},
            "opening": 1
        }
    }));
    answer_created_establishment(&mut ui, &p, "codex-1", Some("codex"));
    let prompt = p.wait_pump(&mut ui, "run/prompt");
    assert_eq!(prompt["params"]["session_id"], "codex-1");
    assert_eq!(prompt["params"]["text"], "Hello codex");
    p.answer(&prompt, json!({"run_id": "run-codex"}));
    p.until(&mut ui, |m| {
        m.view() == ActiveView::Session
            && m.selected().is_some_and(|session| session.id == "codex-1")
            && !m.new_draft.creating
    });
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn live_room_create_passes_claude_and_codex_head_options() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    initialize_caps_with_room(&p, &["claude", "codex"], true, true, true, true);
    answer_node(&p);
    let rooms = p.wait_for("derby/room.list");
    p.answer(&rooms, json!({"rooms": []}));
    let projects = p.wait_for("derby/projects.list");
    p.answer(&projects, json!({"items": [], "page": {"page_size": 50}}));
    let sessions = p.wait_for("session/list");
    p.answer(&sessions, json!({"sessions": [], "has_more": false}));
    p.until(&mut ui, |m| {
        m.harness_choices().is_some() && m.node_info().is_some()
    });
    click(&mut ui, "nav-new");
    click(&mut ui, "new-session-add-agent");
    click(&mut ui, "new-room-head-0-harness-claude");
    let claude_models = p.wait_pump(&mut ui, "derby/harness.models");
    assert_eq!(claude_models["params"], json!({"harness": "claude"}));
    p.answer(&claude_models, claude_models_result());
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("claude"),
            Some(derby_state::HarnessModelsState::Ready(_))
        )
    });
    ui.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    ui.frame(0.3);
    click(&mut ui, "new-room-head-1-harness-codex");
    let codex_models = p.wait_pump(&mut ui, "derby/harness.models");
    assert_eq!(codex_models["params"], json!({"harness": "codex"}));
    p.answer(&codex_models, codex_models_result());
    p.until(&mut ui, |m| {
        matches!(
            m.harness_models_state("codex"),
            Some(derby_state::HarnessModelsState::Ready(_))
        )
    });

    click(&mut ui, "new-room-head-0-model");
    click(&mut ui, "new-model-search");
    ui.key(KeyEvent::from(Key::Text("claude-opus-4-6".into())));
    ui.frame(0.3);
    assert!(ui.find("room-head-0-model-option-custom").is_some());
    click(&mut ui, "room-head-0-model-option-custom");
    ui.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    ui.frame(0.3);
    click(&mut ui, "new-room-head-0-reasoning-max");
    click(&mut ui, "new-room-head-0-placement-sandbox");

    ui.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    ui.frame(0.3);
    click(&mut ui, "new-room-head-1-model");
    click(&mut ui, "new-model-search");
    ui.key(KeyEvent::from(Key::Text("gpt-5.4".into())));
    ui.frame(0.3);
    assert!(ui.find("room-head-1-model-option-custom").is_some());
    click(&mut ui, "room-head-1-model-option-custom");
    ui.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    ui.frame(0.3);
    click(&mut ui, "new-room-head-1-reasoning-xhigh");
    click(&mut ui, "new-room-head-1-placement-plain");

    type_new_prompt(&mut ui, "Plan the rollout");
    click(&mut ui, "new-session-send");
    let create = p.take();
    assert_eq!(create["method"], "derby/room.create");
    assert_eq!(
        create["params"],
        json!({
            "name": "Plan the rollout",
            "working_dir": "-",
            "heads": [
                {
                    "name": "claude-2",
                    "harness": "claude",
                    "model": "claude-opus-4-6",
                    "reasoning": "max",
                    "placement": "sandbox"
                },
                {
                    "name": "codex",
                    "harness": "codex",
                    "model": "gpt-5.4",
                    "reasoning": "xhigh",
                    "placement": "plain"
                }
            ],
            "parallel_fanout": false
        })
    );
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn session_list_rfc3339_timestamps_hide_old_idle_sessions_until_all_chip_clicked() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    let now = chrono::DateTime::parse_from_rfc3339("2026-06-10T12:00:00Z")
        .unwrap()
        .timestamp();
    ui.state.model.set_now_secs(Some(now));
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({
            "sessions": [
                {
                    "session_id": "old_last",
                    "mode": "logged",
                    "name": "Old last activity",
                    "created_at": "2026-06-08T00:00:00Z",
                    "last_activity": "2026-06-09T11:59:59Z",
                    "open": false,
                    "working_dir": "-"
                },
                {
                    "session_id": "old_created",
                    "mode": "logged",
                    "name": "Old created only",
                    "created_at": "2026-06-09T13:00:00+02:00",
                    "open": false,
                    "working_dir": "-"
                },
                {
                    "session_id": "recent",
                    "mode": "logged",
                    "name": "Recent idle",
                    "created_at": "2026-06-08T00:00:00Z",
                    "last_activity": "2026-06-10T11:30:00Z",
                    "open": false,
                    "working_dir": "-"
                }
            ],
            "has_more": false
        }),
    );
    p.reply("derby/conversations.bindings", json!({"bindings":[]}));
    p.until(&mut ui, |m| m.session("recent").is_some());
    ui.frame(0.3);

    let old_last = ui.state.model.session("old_last").unwrap();
    assert_eq!(
        old_last.last_activity,
        Some(
            chrono::DateTime::parse_from_rfc3339("2026-06-09T11:59:59Z")
                .unwrap()
                .timestamp()
        )
    );
    let old_created = ui.state.model.session("old_created").unwrap();
    assert_eq!(old_created.last_activity, None);
    assert_eq!(
        old_created.created_at,
        Some(
            chrono::DateTime::parse_from_rfc3339("2026-06-09T13:00:00+02:00")
                .unwrap()
                .timestamp()
        )
    );

    assert!(ui.find("session-recent").is_some());
    assert!(ui.find("session-old_last").is_none());
    assert!(ui.find("session-old_created").is_none());
    assert_eq!(ui.state.model.hidden_inactive_count(), 2);
    assert!(ui.accessibility_json().to_string().contains("All (+2)"));

    click(&mut ui, "session-filter-all");
    assert!(ui.find("session-old_last").is_some());
    assert!(ui.find("session-old_created").is_some());
    assert_eq!(ui.state.model.hidden_inactive_count(), 0);

    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn sidebar_bindings_populate_worktree_metadata_chip_filter_and_auto_hide() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[{"id":"atlas","name":"Atlas","source_path_display":"~/Code/atlas","created_at":"2026-12-13T17:00:00Z","updated_at":"2026-12-13T17:00:00Z"}],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[
            {"session_id":"wt","mode":"logged","name":"Worktree work","created_at":"today","open":true,"working_dir":"/w/linked"},
            {"session_id":"gone","mode":"logged","name":"Gone worktree","created_at":"today","open":true,"working_dir":"/w/gone"}
        ],"has_more":false}),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[
            {"session_id":"wt","project_id":"atlas","worktree_id":"wt_0123456789ab","worktree_name":"poo-limit-reset"},
            {"session_id":"gone","project_id":"atlas","worktree_id":"wt_abcdef012345","worktree_name":"old-branch","worktree_gone":true}
        ]}),
    );
    p.until(&mut ui, |m| m.session("wt").is_some());
    ui.frame(0.3);
    let wt = ui.state.model.session("wt").unwrap();
    assert_eq!(wt.worktree_id.as_deref(), Some("wt_0123456789ab"));
    assert_eq!(wt.worktree_name.as_deref(), Some("poo-limit-reset"));
    assert!(!wt.worktree_gone);
    assert_eq!(wt.project_id.as_deref(), Some("atlas"));
    assert!(
        ui.state
            .model
            .session("gone")
            .is_some_and(|s| s.worktree_gone)
    );
    assert!(ui.find("worktree-label-wt").is_some());
    assert!(
        ui.accessibility_json()
            .to_string()
            .contains("poo-limit-reset")
    );
    assert!(ui.find("session-wt").is_some());
    assert!(
        ui.find("session-gone").is_none(),
        "gone worktree session should hide immediately"
    );
    ui.update(|s, _| {
        s.model
            .dispatch(crate::model::Action::Filter("poo-limit".into()))
    });
    ui.frame(0.3);
    assert!(ui.find("session-wt").is_some());
    ui.update(|s, _| {
        s.model
            .dispatch(crate::model::Action::Filter("old-branch".into()))
    });
    ui.frame(0.3);
    assert!(ui.find("session-wt").is_none());
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn work_inherits_selected_session_worktree_and_forwards_it_to_git_and_source() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.initialize();
    p.reply(
        "derby/projects.list",
        json!({"items":[{"id":"atlas","name":"Atlas","source_path_display":"~/Code/atlas","created_at":"2026-12-13T17:00:00Z","updated_at":"2026-12-13T17:00:00Z"}],"page":{"page_size":50}}),
    );
    p.reply(
        "session/list",
        json!({"sessions":[{"session_id":"s","mode":"logged","name":"Worktree session","created_at":"today","open":true,"working_dir":"/w/linked"}],"has_more":false}),
    );
    p.reply(
        "derby/conversations.bindings",
        json!({"bindings":[{"session_id":"s","project_id":"atlas","worktree_id":"wt_0123456789ab","worktree_name":"poo-limit-reset"}]}),
    );
    p.until(&mut ui, |m| m.session("s").is_some());
    ui.update(|s, _| s.model.dispatch(crate::model::Action::Select("s".into())));
    ui.frame(0.3);
    ui.update(|s, _| s.model.dispatch(crate::model::Action::ShowWork));
    ui.frame(1.0);
    assert_eq!(
        ui.state
            .model
            .work_project()
            .unwrap()
            .work
            .worktree_id
            .as_deref(),
        Some("wt_0123456789ab")
    );
    ui.update(|s, _| {
        let work = s.model.work_mut().unwrap();
        work.tab = crate::work::Tab::Git;
        work.git.section = crate::work::git::Section::Status;
        work.fetch = crate::work::Fetch::Ready;
    });
    ui.frame(1.0);
    let status = p.wait_pump(&mut ui, "derby/git.status");
    assert_eq!(status["params"]["project_id"], "atlas");
    assert_eq!(status["params"]["worktree_id"], "wt_0123456789ab");
    p.answer(
        &status,
        json!({"head":{"branch":"poo-limit-reset","commit_sha":"a".repeat(40),"dirty":false},"staged":[],"unstaged":[],"untracked":[]}),
    );
    ui.frame(0.3);
    ui.update(|s, _| {
        s.model.work_mut().unwrap().tab = crate::work::Tab::Source;
    });
    ui.frame(1.0);
    let list = p.wait_pump(&mut ui, "derby/source.list");
    assert_eq!(list["params"]["project_id"], "atlas");
    assert_eq!(list["params"]["worktree_id"], "wt_0123456789ab");
    p.answer(&list, json!({"items":[],"page":{"page_size":50}}));
    ui.frame(0.3);
    drop(ui);
    p.thread.join().unwrap();
}

#[test]
fn working_indicator_replaces_available_between_runs_chatter_across_run_phases() {
    let dir = tempfile::tempdir().unwrap();
    let (mut ui, p) = Peer::start(&dir);
    p.open(&mut ui);
    // Settling / busy before active: must NOT spam "Available between runs." above composer.
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":2}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":2,"truncated":true,"admission":"busy","run":{"id":"r","phase":"reserved"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, |m| m.working_label() == Some("Working"));
    let tree = ui.accessibility_json().to_string();
    assert!(ui.find("composer-working").is_some(), "{tree}");
    assert!(ui.find("settings-notice").is_none(), "{tree}");
    assert!(
        !tree.contains("Chat model: Available between runs."),
        "{tree}"
    );

    // Active run streaming thinking deltas shows "Thinking" above the composer.
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":3}}));
    p.reply(
        "session/live_state",
        json!({"opening":2,"state":{"rev":3,"truncated":true,"admission":"busy","run":{"id":"r","phase":"active"},"session":{"id":"s"}}}),
    );
    p.put(json!({"jsonrpc":"2.0","method":"event","params":{"type":"message.delta","session_id":"s","run_id":"r","seq":1,"message_id":"m","kind":"thinking","attempt":1,"text":"planning..."}}));
    p.until(&mut ui, |m| m.working_label() == Some("Thinking"));
    assert!(ui.find("composer-working").is_some());

    // Settling run shows "Finishing" without "Available between runs." notice.
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":4}}));
    let req = p.wait_pump(&mut ui, "session/live_state");
    p.answer(
        &req,
        json!({"opening":2,"state":{"rev":4,"truncated":true,"admission":"busy","run":{"id":"r","phase":"settling"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, |m| m.working_label() == Some("Finishing"));
    assert!(ui.find("settings-notice").is_none());

    // Provider limit wait (Poo v0.35+) shows "Waiting for rate limit".
    p.put(json!({"jsonrpc":"2.0","method":"session/live_state_changed","params":{"session_id":"s","opening":2,"rev":5}}));
    let req = p.wait_pump(&mut ui, "session/live_state");
    p.answer(
        &req,
        json!({"opening":2,"state":{"rev":5,"truncated":true,"admission":"busy","limit_wait":{"run_id":"r","until":"2026-12-25T12:00:00Z"},"session":{"id":"s"}}}),
    );
    p.until(&mut ui, |m| {
        m.working_label() == Some("Waiting for rate limit")
    });
    assert!(ui.find("composer-working").is_some());
    drop(ui);
    p.thread.join().unwrap();
}
