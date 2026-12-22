#![cfg(not(target_arch = "wasm32"))]

use derby_link::{
    Driver, Failure, Inbox, Link, NativeLink, Outbound, Refusal, State, SubmitError, Ticket, Timing,
};
use derby_state::{
    Command as StoreCommand, Entry, Store,
    submission::{Acceptance, Effect, Status},
};
use derby_wire::{CallResult, Event, Method, poo};
use serde_json::{Value, json};
#[cfg(unix)]
use std::os::unix::net::UnixStream;
use std::{
    cell::Cell,
    fs,
    io::{self, BufRead, BufReader, Read, Write},
    net::TcpStream,
    num::NonZeroUsize,
    path::{Path, PathBuf},
    process::{Child, ChildStdout, Command, ExitStatus, Stdio},
    sync::mpsc::{self, Receiver, SyncSender},
    thread,
    time::{Duration, Instant},
};

const BUDGET: Duration = Duration::from_secs(360);
const CAPACITY: NonZeroUsize = NonZeroUsize::new(128).unwrap();

fn stop_child(child: &mut Child) {
    if child.try_wait().ok().flatten().is_some() {
        let _ = child.wait();
        return;
    }
    #[cfg(unix)]
    {
        let _ = Command::new("kill")
            .args(["-TERM", &child.id().to_string()])
            .status();
        let deadline = Instant::now() + Duration::from_secs(5);
        while Instant::now() < deadline {
            if child.try_wait().ok().flatten().is_some() {
                let _ = child.wait();
                return;
            }
            thread::park_timeout(Duration::from_millis(25));
        }
    }
    let _ = child.kill();
    let _ = child.wait();
}

struct Process(Child);

impl Drop for Process {
    fn drop(&mut self) {
        stop_child(&mut self.0);
    }
}

impl Process {
    fn start(command: &mut Command) -> io::Result<Self> {
        let child = command.stdout(Stdio::piped()).spawn()?;
        eprintln!("poo WS e2e started PID {}", child.id());
        Ok(Self(child))
    }

    fn output<T: Send + 'static>(
        &mut self,
        wait: &Wait,
        condition: &str,
        read: impl FnOnce(ChildStdout) -> io::Result<T> + Send + 'static,
    ) -> T {
        let stdout = self.0.stdout.take().unwrap();
        let (send, result) = mpsc::channel();
        thread::spawn(move || {
            let _ = send.send(read(stdout));
        });
        result
            .recv_timeout(wait.remaining(condition))
            .unwrap_or_else(|error| panic!("{condition}: {error}"))
            .unwrap_or_else(|error| panic!("{condition}: {error}"))
    }
}

struct Wait {
    end: Instant,
    wake: Receiver<()>,
}

impl Wait {
    fn remaining(&self, condition: &str) -> Duration {
        let remaining = self.end.saturating_duration_since(Instant::now());
        assert!(
            !remaining.is_zero(),
            "overall deadline waiting for {condition}"
        );
        remaining
    }

    fn until<T>(&self, condition: &str, mut ready: impl FnMut() -> Option<T>) -> T {
        loop {
            if let Some(value) = ready() {
                return value;
            }
            self.wake
                .recv_timeout(self.remaining(condition))
                .unwrap_or_else(|error| panic!("waiting for {condition}: {error}"));
        }
    }
}

#[test]
fn event_wait_consumes_signal_before_rechecking() {
    let (signal, wake) = mpsc::sync_channel(1);
    let wait = Wait {
        end: Instant::now() + Duration::from_secs(5),
        wake,
    };
    let mut first = true;
    wait.until("fixture readiness signal", || {
        if std::mem::take(&mut first) {
            signal.try_send(()).unwrap();
            None
        } else {
            assert_eq!(wait.wake.try_recv(), Err(mpsc::TryRecvError::Empty));
            Some(())
        }
    });
}

fn build_derbyd(wait: &Wait, repo: &Path, binary: &Path) -> Option<ExitStatus> {
    let mut go = match Process::start(
        Command::new("go")
            .current_dir(repo)
            .args([
                "build",
                "-mod=readonly",
                "-tags=derby_e2e,ts_omit_peerapiserver",
                "-o",
            ])
            .arg(binary)
            .arg("./bridge/cmd/derbyd"),
    ) {
        Ok(process) => process,
        Err(e)
            if e.kind() == io::ErrorKind::NotFound
                && std::env::var_os("DERBY_REQUIRE_GO").is_none() =>
        {
            eprintln!("SKIP: poo WebSocket e2e requires Go on PATH");
            return None;
        }
        Err(e) => panic!("cannot start Go build: {e}"),
    };
    go.output(wait, "Go host build", |mut stdout| {
        io::copy(&mut stdout, &mut io::sink())
    });
    Some(go.0.wait().unwrap())
}

fn control(wait: &Wait, addr: &str, method: &str, path: &str) -> Value {
    let mut tcp = TcpStream::connect_timeout(&addr.parse().unwrap(), wait.remaining(path)).unwrap();
    tcp.set_write_timeout(Some(wait.remaining(path))).unwrap();
    write!(
        tcp,
        "{method} {path} HTTP/1.1\r\nHost: {addr}\r\nX-Test-Owner: fixture\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
    )
    .unwrap();
    let mut response = Vec::new();
    loop {
        tcp.set_read_timeout(Some(wait.remaining(path))).unwrap();
        let mut chunk = [0; 2048];
        let read = tcp
            .read(&mut chunk)
            .unwrap_or_else(|error| panic!("{method} {path}: {error}"));
        if read == 0 {
            break;
        }
        response.extend_from_slice(&chunk[..read]);
    }
    let response = String::from_utf8(response).unwrap();
    let (head, body) = response.split_once("\r\n\r\n").unwrap();
    assert!(
        head.starts_with("HTTP/1.1 200 ") || head.starts_with("HTTP/1.1 204 "),
        "{method} {path}: {response}"
    );
    if body.is_empty() {
        Value::Null
    } else {
        serde_json::from_str(body).unwrap()
    }
}

fn client<'a>(
    addr: &str,
    owner: Option<&str>,
    now: &'a Cell<Duration>,
    waker: &SyncSender<()>,
) -> Driver<NativeLink, impl Fn() -> Duration + 'a, fn() -> u64> {
    let link = NativeLink::for_loopback_test(&format!("ws://{addr}/ws"), CAPACITY, owner).unwrap();
    driver(link, now, waker)
}

fn driver<'a, L: Link>(
    link: L,
    now: &'a Cell<Duration>,
    waker: &SyncSender<()>,
) -> Driver<L, impl Fn() -> Duration + 'a, fn() -> u64> {
    let mut driver = Driver::new(
        link,
        Store::default(),
        Timing::default(),
        CAPACITY,
        || now.get(),
        (|| u64::MAX) as fn() -> u64,
    );
    driver.set_waker(waker.clone());
    driver
}

struct CountDials<'a> {
    link: NativeLink,
    dials: &'a Cell<usize>,
}

impl Link for CountDials<'_> {
    fn open(&mut self, inbox: Inbox) -> Result<(), Failure> {
        self.dials.set(self.dials.get() + 1);
        self.link.open(inbox)
    }

    fn writable(&self) -> bool {
        self.link.writable()
    }

    fn send(&mut self, frame: Outbound) -> Result<(), Failure> {
        self.link.send(frame)
    }

    fn close(&mut self) {
        self.link.close();
    }

    fn supports_ping(&self) -> bool {
        self.link.supports_ping()
    }
}

fn call<C: Fn() -> Duration, R: FnMut() -> u64>(
    wait: &Wait,
    driver: &mut Driver<NativeLink, C, R>,
    method: Method,
    params: Value,
) -> CallResult {
    let Ticket { result, .. } = wait.until(method.name(), || {
        driver.pump();
        match driver.request(method, params.clone()) {
            Ok(ticket) => Some(ticket),
            Err(SubmitError::Busy) => None,
            Err(error) => panic!("{}: {error:?}; state={:?}", method.name(), driver.state()),
        }
    });
    wait.until(method.name(), || {
        driver.pump();
        result.try_recv().ok()
    })
    .unwrap()
}

fn prompt<C: Fn() -> Duration, R: FnMut() -> u64>(
    wait: &Wait,
    driver: &mut Driver<NativeLink, C, R>,
    journal: &Path,
    session_id: &str,
    text: &str,
) -> String {
    wait.until("prompt ready to persist", || {
        driver.pump();
        match driver.dispatch(|store, _| {
            match store.send_input(StoreCommand::Request {
                method: Method::RunPrompt,
                params: json!({"session_id":session_id,"text":text}),
            }) {
                Ok(command) => (Ok(()), vec![command]),
                Err(error) => (Err(error), vec![]),
            }
        }) {
            Ok(Ok(())) => Some(()),
            Ok(Err(error)) => panic!("store refused prompt: {error:?}"),
            Err(SubmitError::Busy) => None,
            Err(error) => panic!("prompt: {error:?}; state={:?}", driver.state()),
        }
    });
    let [effect]: [_; 1] = driver.take_submission_effects().try_into().unwrap();
    let Effect::PersistSubmission(record) = effect else {
        panic!("expected persistence");
    };
    let file = fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .open(journal)
        .unwrap();
    serde_json::to_writer(&file, &record).unwrap();
    file.sync_all().unwrap();
    if cfg!(unix) {
        fs::File::open(journal.parent().unwrap())
            .unwrap()
            .sync_all()
            .unwrap();
    }
    driver.submission_persisted(record.submission_id());
    let run_id = wait.until("prompt admitted", || {
        driver.pump();
        match driver
            .store()
            .session(session_id)
            .unwrap()
            .submission()
            .status()
        {
            Some(Status::Accepted {
                acceptance: Acceptance::Prompt { run_id },
                submission_id,
            }) if submission_id == record.submission_id() => Some(run_id.clone()),
            Some(Status::Refused(error)) => panic!("prompt refused: {error:?}"),
            _ => None,
        }
    });
    assert_eq!(
        driver.take_submission_effects(),
        [Effect::ForgetSubmission(record.submission_id().into())]
    );
    fs::remove_file(journal).unwrap();
    run_id
}

fn attached(state: &State) -> bool {
    matches!(state, State::Attached { .. })
}

fn events<'a>(store: &'a Store, id: &str) -> Vec<&'a Event> {
    store
        .session(id)
        .unwrap()
        .rows()
        .iter()
        .flatten()
        .filter_map(|entry| match entry {
            Entry::Event(event) => Some(event.as_ref()),
            _ => None,
        })
        .collect()
}

fn settled(store: &Store, session: &str, run: &str) -> Option<i64> {
    events(store, session).iter().find_map(|event| match event {
        Event::RunSettled(event) if event.run_id == run => {
            assert_eq!(event.reason, "end_turn");
            Some(event.seq)
        }
        _ => None,
    })
}

#[path = "poo_ws/attachments.rs"]
mod attachments;

struct PooServer {
    process: Child,
    socket: PathBuf,
    _root: tempfile::TempDir,
}

impl Drop for PooServer {
    fn drop(&mut self) {
        if self.process.try_wait().ok().flatten().is_none() {
            let _ = self.process.kill();
        }
        let _ = self.process.wait();
    }
}

fn isolated_poo_env(
    command: &mut Command,
    home: &Path,
    config: &Path,
    state: &Path,
    runtime: &Path,
    cache: &Path,
) {
    for key in [
        "HOME",
        "XDG_CONFIG_HOME",
        "XDG_STATE_HOME",
        "XDG_RUNTIME_DIR",
        "XDG_CACHE_HOME",
        "XDG_DATA_HOME",
        "POO_SERVER",
        "POO_SETTINGS",
        "POO_BUILTIN_MODELS",
    ] {
        command.env_remove(key);
    }
    command
        .env("HOME", home)
        .env("XDG_CONFIG_HOME", config)
        .env("XDG_STATE_HOME", state)
        .env("XDG_RUNTIME_DIR", runtime)
        .env("XDG_CACHE_HOME", cache);
}

#[cfg(unix)]
fn start_poo_server(wait: &Wait) -> Option<PooServer> {
    use std::os::unix::fs::PermissionsExt;

    let repo = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../..")
        .canonicalize()
        .unwrap();
    let scratch = repo.join(".cache");
    fs::create_dir_all(&scratch).unwrap();
    let root = scratch_dir(&scratch, "poo-ws-poo-");
    let home = root.path().join("home");
    let config = root.path().join("config");
    let state = root.path().join("state");
    let runtime = root.path().join("runtime");
    let cache = root.path().join("cache");
    let session_dir = state.join("sessions");
    for dir in [
        &home,
        &config,
        &state,
        &runtime,
        &cache,
        &config.join("poo"),
    ] {
        fs::create_dir_all(dir).unwrap();
        fs::set_permissions(dir, fs::Permissions::from_mode(0o700)).unwrap();
    }
    let settings_path = config.join("poo").join("settings.yaml");
    let session_dir = session_dir.display().to_string();
    let settings = format!(
        r#"version: 1
session: {{mode: logged, dir: {session_dir:?}}}
permission: {{unmatched: ask}}
endpoints:
  fixture: {{endpoint: 'http://127.0.0.1:9/v1', skip_probe: true}}
models:
  fixture: {{endpoint: fixture, model_id: fixture, api: chat_completions, tools_mode: native, ops: [chat], inputs: [text], context_limit: 32768}}
roles: {{chat: fixture}}
"#
    );
    fs::write(&settings_path, settings).unwrap();
    fs::set_permissions(&settings_path, fs::Permissions::from_mode(0o600)).unwrap();
    let socket = root.path().join("poo.sock");
    let mut command = Command::new("poo");
    command
        .args(["server", "--listen"])
        .arg(&socket)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null());
    isolated_poo_env(&mut command, &home, &config, &state, &runtime, &cache);
    let process = match command.spawn() {
        Ok(process) => process,
        Err(error) if error.kind() == io::ErrorKind::NotFound => {
            eprintln!("SKIP: poo WebSocket e2e requires poo on PATH");
            return None;
        }
        Err(error) => panic!("cannot start poo server: {error}"),
    };
    let mut server = PooServer {
        process,
        socket,
        _root: root,
    };
    let deadline =
        Instant::now() + Duration::from_secs(20).min(wait.remaining("poo server readiness"));
    loop {
        if UnixStream::connect(&server.socket).is_ok() {
            return Some(server);
        }
        if let Some(status) = server.process.try_wait().unwrap() {
            panic!("poo server exited before listening: {status}");
        }
        assert!(
            Instant::now() < deadline,
            "poo server did not listen on {}",
            server.socket.display()
        );
        thread::sleep(Duration::from_millis(25));
    }
}

#[cfg(not(unix))]
fn start_poo_server(_wait: &Wait) -> Option<PooServer> {
    eprintln!("SKIP: poo WebSocket e2e requires a Unix socket");
    None
}

struct Loopback {
    _host: Process,
    _poo: PooServer,
    root: tempfile::TempDir,
    addr: String,
    wait: Wait,
    signal: SyncSender<()>,
}

fn scratch_dir(scratch: &Path, prefix: &str) -> tempfile::TempDir {
    let mut builder = tempfile::Builder::new();
    builder.prefix(prefix);
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        builder.permissions(fs::Permissions::from_mode(0o700));
    }
    builder.tempdir_in(scratch).unwrap()
}

fn loopback(images: bool) -> Option<Loopback> {
    let (signal, wake) = mpsc::sync_channel(1);
    let wait = Wait {
        end: Instant::now() + BUDGET,
        wake,
    };
    let repo = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../..")
        .canonicalize()
        .unwrap();
    let scratch = repo.join(".cache");
    fs::create_dir_all(&scratch).unwrap();
    let root = scratch_dir(&scratch, "poo-ws-e2e-");
    let binary = root.path().join(if cfg!(windows) {
        "derbyd.exe"
    } else {
        "derbyd"
    });
    let status = build_derbyd(&wait, &repo, &binary)?;
    assert!(status.success(), "Go host build: {status}");
    let poo = start_poo_server(&wait)?;
    let data = root.path().join("data");
    let mut host = Process::start(
        Command::new(binary)
            .arg("--home")
            .arg(root.path())
            .args([
                "serve",
                "--loopback-test-owner",
                "fixture",
                "--e2e-fixture-dir",
            ])
            .arg(root.path())
            .env("DERBY_E2E_IMAGE_INPUT", if images { "1" } else { "0" })
            .env("DERBY_STATE_ROOT", &data)
            .env("HOME", root.path())
            .env("XDG_CONFIG_HOME", root.path())
            .env("POO_SERVER", &poo.socket)
            .env_remove("POO_SETTINGS"),
    )
    .unwrap();
    let addr = host
        .output(&wait, "host readiness", |stdout| {
            let mut address = String::new();
            BufReader::new(stdout).read_line(&mut address)?;
            address
                .trim()
                .strip_prefix("listening on ")
                .ok_or_else(|| io::Error::other(format!("unexpected readiness: {address:?}")))?
                .parse::<std::net::SocketAddr>()
                .map_err(io::Error::other)
        })
        .to_string();
    Some(Loopback {
        _host: host,
        _poo: poo,
        root,
        addr,
        wait,
        signal,
    })
}

#[test]
fn derbyd_replays_run_after_drop_and_never_retries_403() {
    let Some(Loopback {
        _host,
        root,
        addr,
        wait,
        signal,
        ..
    }) = loopback(false)
    else {
        return;
    };
    let control = |method, path| control(&wait, &addr, method, path);
    let now = Cell::new(Duration::ZERO);
    let mut main = client(&addr, Some("fixture"), &now, &signal);
    wait.until("initialize", || {
        main.pump();
        attached(main.state()).then_some(())
    });
    let orig = main.connection().unwrap();
    let CallResult::ProjectsList(projects) =
        call(&wait, &mut main, Method::ProjectsList, json!({}))
    else {
        panic!("project list result")
    };
    assert_eq!(
        serde_json::to_value(projects).unwrap(),
        json!({"items":[], "page":{"page_size":50}}),
    );
    let CallResult::SessionCreate(info) = call(
        &wait,
        &mut main,
        Method::SessionCreate,
        json!({"working_dir":"-"}),
    ) else {
        panic!("create result")
    };
    assert_eq!(info.mode, "logged");
    assert!(
        root.path()
            .join("poo")
            .join(format!("{}.jsonl", info.session_id))
            .is_file()
    );
    let id = &info.session_id;
    let CallResult::ConversationsBindings(bindings) = call(
        &wait,
        &mut main,
        Method::ConversationsBindings,
        json!({"session_ids":[id]}),
    ) else {
        panic!("binding result")
    };
    assert_eq!(
        serde_json::to_value(bindings).unwrap(),
        json!({"bindings":[{"session_id":id}]}),
    );
    let journal = root.path().join("submission.json");
    let run_id = prompt(&wait, &mut main, &journal, id, "permission turn");
    let (ask, opaque) = wait.until("permission ask", || {
        main.pump();
        assert!(
            attached(main.state()),
            "connection lost before permission ask: {:?}",
            main.state()
        );
        let run_events = events(main.store(), id);
        assert!(
            !run_events.iter().any(
                |event| matches!(event, Event::RunSettled(settled) if settled.run_id == run_id)
            ),
            "permission run settled before asking: {run_events:?}"
        );
        main.store()
            .session(id)
            .unwrap()
            .asks()
            .iter()
            .next()
            .map(|(ask, request)| (ask.clone(), request.id().clone()))
    });
    assert!(
        opaque.is_string(),
        "expected opaque server request ID: {opaque}"
    );
    wait.until("answer admission", || {
        match main.dispatch(|store, connection| {
            (
                (),
                vec![
                    store
                        .answer(
                            connection,
                            id,
                            &ask,
                            &opaque,
                            poo::AskResult {
                                decision: "allow".into(),
                                message: None,
                            },
                        )
                        .expect("live ask and exact opaque ID"),
                ],
            )
        }) {
            Ok(()) => Some(()),
            Err(SubmitError::Busy) => {
                main.pump();
                None
            }
            Err(error) => panic!("{error:?}"),
        }
    });
    wait.until("permission turn settled", || {
        main.pump();
        settled(main.store(), id, &run_id)
    });
    assert!(main.store().session(id).unwrap().asks().is_empty());

    // Independent witness stays attached; it supplies the authoritative event
    // range and proves the model turn settled before the original client dials.
    let mut witness = client(&addr, Some("fixture"), &now, &signal);
    wait.until("witness initialize", || {
        witness.pump();
        attached(witness.state()).then_some(())
    });
    witness
        .dispatch(|store, _| ((), vec![store.attach(id).unwrap()]))
        .unwrap();
    wait.until("witness attach", || {
        witness.pump();
        witness
            .store()
            .session(id)
            .is_some_and(|s| s.subscribed())
            .then_some(())
    });
    control("POST", "/hold");
    let held = prompt(&wait, &mut main, &journal, id, "hold this turn");
    control("GET", "/held");
    control("POST", "/drop?id=1");
    let retry = wait.until("server-side loss", || {
        main.pump();
        match main.state() {
            State::BackingOff { timer, .. } => Some(*timer),
            state if attached(state) => None,
            state => panic!("unexpected {state:?}"),
        }
    });
    let cursor = main.store().session(id).unwrap().seq();
    assert!(cursor > 0);
    assert!(!main.store().session(id).unwrap().subscribed());
    control("POST", "/release");
    let last = wait.until("run settled while client was disconnected", || {
        witness.pump();
        settled(witness.store(), id, &held)
    });
    assert_eq!(control("GET", "/status")["accepted"], 2);
    now.set(retry.due);
    let mut wire_events = Vec::new();
    let mut observe = |connection, text: &str| {
        assert_ne!(connection, orig);
        let frame: Value = serde_json::from_str(text).unwrap();
        if frame["method"] == "event" && frame["params"]["session_id"] == *id {
            wire_events.push(frame["params"]["seq"].as_i64().unwrap());
        }
    };
    wait.until("reconnect and replay", || {
        main.pump_observed(&mut observe);
        (attached(main.state()) && main.store().session(id).unwrap().seq() >= last).then_some(())
    });
    // Read through a later reply on this socket to catch duplicate frames even
    // if they follow the attach reply and the reducer has already settled.
    let barrier = wait.until("replay observation barrier admission", || {
        main.pump_observed(&mut observe);
        match main.request(Method::SessionGet, json!({"session_id":id})) {
            Ok(ticket) => Some(ticket),
            Err(SubmitError::Busy) => None,
            Err(error) => panic!("barrier: {error:?}"),
        }
    });
    wait.until("replay observation barrier reply", || {
        main.pump_observed(&mut observe);
        barrier.result.try_recv().ok()
    })
    .unwrap();
    assert_eq!(wire_events, ((cursor + 1)..=last).collect::<Vec<_>>());
    assert_ne!(main.connection(), Some(orig));
    assert!(main.store().session(id).unwrap().subscribed());
    let between = |event: &&Event| {
        event
            .position()
            .is_some_and(|(_, seq)| seq > cursor && seq <= last)
    };
    let expected: Vec<_> = events(witness.store(), id)
        .into_iter()
        .filter(between)
        .collect();
    let actual: Vec<_> = events(main.store(), id)
        .into_iter()
        .filter(between)
        .collect();
    assert_eq!(actual, expected);
    assert_eq!(
        actual
            .iter()
            .map(|event| event.position().unwrap().1)
            .collect::<Vec<_>>(),
        ((cursor + 1)..=last).collect::<Vec<_>>()
    );
    assert!(!actual.is_empty());
    assert_eq!(settled(main.store(), id, &held), Some(last));

    let refused_dials = Cell::new(0);
    let link = NativeLink::for_loopback_test(&format!("ws://{addr}/ws"), CAPACITY, None).unwrap();
    let mut refused = driver(
        CountDials {
            link,
            dials: &refused_dials,
        },
        &now,
        &signal,
    );
    wait.until("terminal refused upgrade", || {
        refused.pump();
        matches!(
            refused.state(),
            State::Refused {
                reason: Refusal::Http(403)
            }
        )
        .then_some(())
    });
    for _ in 0..8 {
        now.set(now.get() + Duration::from_secs(60));
        refused.pump();
    }
    assert_eq!(refused_dials.get(), 1, "driver scheduled a dial after 403");
    let stats = control("GET", "/status");
    assert_eq!(stats["accepted"], 3);
    assert_eq!(stats["refused"], 1);
    assert_eq!(stats["attaches"]["3"], json!([cursor]));
    assert_eq!(stats["prompts"], json!({"1":2}));
    for connection in ["1", "2", "3"] {
        let cap = &stats["clients"][connection]["client"]["capabilities"];
        assert_eq!(cap["permission_answers"], true);
        assert_eq!(cap["live_state"], true);
        assert_eq!(cap["view"]["version"], 1);
    }
    eprintln!(
        "poo WS e2e: {} missed events ({cursor} -> {last}), no duplicate wire seq, 1 reconnect, 1 witness, 1 refused upgrade (0 retries)",
        actual.len()
    );
}

#[cfg(target_os = "linux")]
#[test]
fn derbyd_live_tailnet_owner_and_browser_origin() {
    use std::net::ToSocketAddrs;
    use tungstenite::{Error, client::IntoClientRequest};

    if std::env::var("DERBY_LIVE_TAILNET").as_deref() != Ok("1") || std::env::var_os("CI").is_some()
    {
        eprintln!("SKIP: live tailnet test requires DERBY_LIVE_TAILNET=1 outside CI");
        return;
    }
    fn status() -> Value {
        let output = Command::new("tailscale")
            .args(["status", "--json"])
            .output()
            .unwrap();
        assert!(output.status.success(), "tailscale status failed");
        serde_json::from_slice(&output.stdout).unwrap()
    }
    let grace = status();
    assert_eq!(grace["Self"]["HostName"], "grace");
    let owner = grace["User"][grace["Self"]["UserID"].to_string()]["LoginName"]
        .as_str()
        .expect("tailnet owner login");
    assert!(!owner.is_empty());

    let (signal, wake) = mpsc::sync_channel(1);
    let wait = Wait {
        end: Instant::now() + Duration::from_secs(570),
        wake,
    };
    let repo = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../..")
        .canonicalize()
        .unwrap();
    let scratch = repo.join(".cache");
    fs::create_dir_all(&scratch).unwrap();
    let root = scratch_dir(&scratch, "derby-test-");
    let hostname = root
        .path()
        .file_name()
        .unwrap()
        .to_str()
        .unwrap()
        .to_ascii_lowercase();
    let Some(key_file) = std::env::var_os("DERBY_LIVE_AUTHKEY_FILE") else {
        eprintln!("SKIP: set DERBY_LIVE_AUTHKEY_FILE to the Tailscale auth key file path");
        return;
    };
    let key_file = std::path::PathBuf::from(key_file);
    let binary = root.path().join("derbyd");
    assert!(
        build_derbyd(&wait, &repo, &binary)
            .expect("live test requires Go")
            .success()
    );
    let Some(poo) = start_poo_server(&wait) else {
        return;
    };
    eprintln!("live tailnet node hostname: {hostname}");

    let start = |login: &str, logout: bool| {
        let fixture_dir = root.path().join(if logout { "refuse" } else { "admit" });
        fs::create_dir(&fixture_dir).unwrap();
        let mut cmd = Command::new(&binary);
        cmd.arg("--home")
            .arg(root.path())
            .args(["serve", "--e2e-live-tailnet", "--e2e-fixture-dir"])
            .arg(fixture_dir)
            .args([
                "--tailnet-hostname",
                &hostname,
                "--owner-login",
                login,
                "--auth-key-file",
            ])
            .arg(&key_file)
            .arg("--tsnet-state-dir")
            .arg(root.path().join("tsnet"))
            .env("DERBY_STATE_ROOT", root.path().join("data"))
            .env("DERBY_BACKUP_ROOT", root.path().join("backups"))
            .env("HOME", root.path())
            .env("XDG_CONFIG_HOME", root.path())
            .env("POO_SERVER", &poo.socket)
            .env_remove("POO_SETTINGS");
        if logout {
            cmd.arg("--e2e-logout-on-close");
        }
        let mut host = Process::start(&mut cmd).unwrap();
        let origin = host.output(&wait, "tailnet HTTPS readiness", |stdout| {
            let mut line = String::new();
            BufReader::new(stdout).read_line(&mut line)?;
            line.trim()
                .strip_prefix("listening on https://")
                .map(|host| format!("https://{host}"))
                .ok_or_else(|| io::Error::other("derbyd did not publish an HTTPS address"))
        });
        (host, origin)
    };
    let stop = |mut host: Process| {
        if host.0.try_wait().unwrap().is_none() {
            assert!(
                Command::new("kill")
                    .args(["-TERM", &host.0.id().to_string()])
                    .status()
                    .unwrap()
                    .success()
            );
        }
        let end = Instant::now() + Duration::from_secs(5);
        loop {
            if let Some(code) = host.0.try_wait().unwrap() {
                assert!(code.success(), "derbyd shutdown: {code}");
                break;
            }
            if Instant::now() >= end {
                let _ = host.0.kill();
                let _ = host.0.wait();
                panic!("derbyd did not shut down after SIGTERM");
            }
            thread::park_timeout(Duration::from_millis(50));
        }
    };
    let (host, origin) = start(owner, false);
    let domain = origin.strip_prefix("https://").unwrap();
    let endpoint = format!("wss://{domain}/ws");
    let clock = Cell::new(Duration::ZERO);
    let mut native = driver(
        NativeLink::new(&endpoint, CAPACITY).unwrap(),
        &clock,
        &signal,
    );
    wait.until("live initialize", || {
        native.pump();
        assert!(
            !matches!(native.state(), State::Refused { .. }),
            "live native dial refused: {:?}",
            native.state()
        );
        attached(native.state()).then_some(())
    });
    let CallResult::SessionCreate(session) = call(
        &wait,
        &mut native,
        Method::SessionCreate,
        json!({"working_dir":"-"}),
    ) else {
        panic!("expected logged session");
    };
    let run = prompt(
        &wait,
        &mut native,
        &root.path().join("submission.json"),
        &session.session_id,
        "live tailnet fixture",
    );
    wait.until("live model settled", || {
        native.pump();
        settled(native.store(), &session.session_id, &run)
    });
    drop(native);
    eprintln!("live native owner admitted: initialize, create, prompt, settle");

    for (browser_origin, expected) in [
        ("https://foreign.example", 403),
        ("null", 403),
        (&origin, 101),
    ] {
        let mut request = endpoint.as_str().into_client_request().unwrap();
        request
            .headers_mut()
            .insert("Origin", browser_origin.parse().unwrap());
        let tcp = (domain, 443)
            .to_socket_addrs()
            .unwrap()
            .find_map(|addr| {
                TcpStream::connect_timeout(
                    &addr,
                    wait.remaining("browser connect")
                        .min(Duration::from_secs(5)),
                )
                .ok()
            })
            .expect("connect browser to node");
        let io_timeout = wait
            .remaining("browser upgrade")
            .min(Duration::from_secs(10));
        tcp.set_read_timeout(Some(io_timeout)).unwrap();
        tcp.set_write_timeout(Some(io_timeout)).unwrap();
        match tungstenite::client_tls(request, tcp) {
            Ok((mut ws, response)) => {
                assert_eq!(response.status().as_u16(), expected);
                let _ = ws.close(None);
            }
            Err(tungstenite::HandshakeError::Failure(Error::Http(response))) => {
                assert_eq!(response.status().as_u16(), expected);
            }
            Err(err) => panic!("browser upgrade: {err}"),
        }
    }
    eprintln!("live browser origin: foreign and null refused, assigned HTTPS origin admitted");
    stop(host);
    let (host, restarted_origin) = start("other-owner@example.invalid", true);
    assert_eq!(
        restarted_origin, origin,
        "restart did not reuse enrolled node"
    );
    let dials = Cell::new(0);
    let mut refused = driver(
        CountDials {
            link: NativeLink::new(&endpoint, CAPACITY).unwrap(),
            dials: &dials,
        },
        &clock,
        &signal,
    );
    wait.until("live wrong-owner refusal", || {
        refused.pump();
        if let State::Refused { reason } = refused.state() {
            assert_eq!(*reason, Refusal::Http(403));
            return Some(());
        }
        assert!(!attached(refused.state()), "wrong owner was admitted");
        None
    });
    for _ in 0..8 {
        clock.set(clock.get() + Duration::from_secs(60));
        refused.pump();
    }
    assert_eq!(dials.get(), 1, "derby-link retried an owner refusal");
    drop(refused);
    eprintln!("live wrong owner refused with HTTP 403 and zero retries");
    stop(host);

    let end = Instant::now() + Duration::from_secs(15).min(wait.remaining("node removal"));
    loop {
        let listed = status()["Peer"].as_object().is_some_and(|peers| {
            peers.values().any(|peer| {
                peer["HostName"] == hostname
                    || peer["DNSName"]
                        .as_str()
                        .is_some_and(|name| name.trim_end_matches('.') == domain)
            })
        });
        if !listed {
            eprintln!("tailscale status: ephemeral node {hostname} is gone");
            break;
        }
        assert!(
            Instant::now() < end,
            "tailscale status still lists ephemeral node {hostname}"
        );
        thread::park_timeout(Duration::from_millis(200));
    }
}
