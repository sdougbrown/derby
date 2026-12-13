#![cfg(not(target_arch = "wasm32"))]

use derby_link::{Driver, NativeLink, Refusal, State, SubmitError, Ticket, Timing};
use derby_state::{Entry, Store};
use derby_wire::{CallResult, Event, Method, poo};
use serde_json::{Value, json};
use std::{
    cell::Cell,
    fs,
    io::{self, Read, Write},
    net::TcpStream,
    num::NonZeroUsize,
    path::Path,
    process::{Child, Command, ExitStatus},
    thread,
    time::{Duration, Instant},
};

const LIMIT: Duration = Duration::from_secs(20);
const CAPACITY: NonZeroUsize = NonZeroUsize::new(128).unwrap();

struct Process(Child);

impl Drop for Process {
    fn drop(&mut self) {
        if self.0.try_wait().ok().flatten().is_none() {
            let _ = self.0.kill();
        }
        let _ = self.0.wait();
    }
}

impl Process {
    fn start(command: &mut Command) -> io::Result<Self> {
        let child = command.spawn()?;
        eprintln!("poo WS e2e started PID {}", child.id());
        Ok(Self(child))
    }
}

fn until<T>(limit: Duration, condition: &str, mut ready: impl FnMut() -> Option<T>) -> T {
    let deadline = Instant::now() + limit;
    loop {
        if let Some(value) = ready() {
            return value;
        }
        assert!(
            Instant::now() < deadline,
            "deadline waiting for {condition}"
        );
        thread::sleep(Duration::from_millis(2));
    }
}

fn build_host(module: &Path, binary: &Path) -> Option<ExitStatus> {
    let mut go = match Process::start(
        Command::new("go")
            .current_dir(module)
            .args(["build", "-mod=readonly", "-o"])
            .arg(binary)
            .arg("."),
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
    Some(until(Duration::from_secs(300), "Go host build", || {
        go.0.try_wait().unwrap()
    }))
}

fn control(addr: &str, method: &str, path: &str) -> Value {
    let mut tcp = TcpStream::connect_timeout(&addr.parse().unwrap(), LIMIT).unwrap();
    tcp.set_read_timeout(Some(LIMIT)).unwrap();
    tcp.set_write_timeout(Some(LIMIT)).unwrap();
    write!(
        tcp,
        "{method} {path} HTTP/1.1\r\nHost: {addr}\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
    )
    .unwrap();
    let mut response = String::new();
    tcp.read_to_string(&mut response).unwrap();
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
) -> Driver<NativeLink, impl Fn() -> Duration + 'a, fn() -> u64> {
    let link = NativeLink::for_loopback_test(&format!("ws://{addr}/ws"), CAPACITY, owner).unwrap();
    Driver::new(
        link,
        Store::default(),
        Timing::default(),
        CAPACITY,
        || now.get(),
        || u64::MAX,
    )
}

fn call<C: Fn() -> Duration, R: FnMut() -> u64>(
    driver: &mut Driver<NativeLink, C, R>,
    method: Method,
    params: Value,
) -> CallResult {
    let Ticket { result, .. } = until(LIMIT, method.name(), || {
        driver.pump();
        match driver.request(method, params.clone()) {
            Ok(ticket) => Some(ticket),
            Err(SubmitError::Busy) => None,
            Err(error) => panic!("{}: {error:?}; state={:?}", method.name(), driver.state()),
        }
    });
    until(LIMIT, method.name(), || {
        driver.pump();
        result.try_recv().ok()
    })
    .unwrap()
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

#[test]
fn durable_run_replays_after_server_drop_and_owner_refusal_stops() {
    let workspace = Path::new(env!("CARGO_MANIFEST_DIR")).join("../..");
    let scratch = workspace.join("../.cache");
    fs::create_dir_all(&scratch).unwrap();
    let root = tempfile::Builder::new()
        .prefix("poo-ws-e2e-")
        .tempdir_in(scratch)
        .unwrap();
    let binary = root.path().join(if cfg!(windows) {
        "poo-ws-host.exe"
    } else {
        "poo-ws-host"
    });
    let Some(status) = build_host(&workspace.join("testsupport/poo-ws-host"), &binary) else {
        return;
    };
    assert!(status.success(), "Go host build: {status}");
    let ready = root.path().join("ready");
    let data = root.path().join("data");
    let mut host = Process::start(
        Command::new(binary)
            .args([
                "--require-header",
                "X-Test-Owner:fixture",
                "--lifetime",
                "3m",
                "--root",
            ])
            .arg(&data)
            .arg("--ready")
            .arg(&ready)
            .env("HOME", root.path())
            .env("XDG_CONFIG_HOME", root.path()),
    )
    .unwrap();
    let addr = until(LIMIT, "host readiness", || {
        assert!(
            host.0.try_wait().unwrap().is_none(),
            "Go host exited before ready"
        );
        fs::read_to_string(&ready).ok()
    });
    let now = Cell::new(Duration::ZERO);
    let mut main = client(&addr, Some("fixture"), &now);
    until(LIMIT, "initialize", || {
        main.pump();
        attached(main.state()).then_some(())
    });
    let orig = main.connection().unwrap();
    let CallResult::SessionCreate(info) = call(
        &mut main,
        Method::SessionCreate,
        json!({"mode":"durable", "working_dir":data}),
    ) else {
        panic!("create result")
    };
    assert_eq!(info.mode, "durable");
    assert!(data.join("sessions.db").is_file());
    let id = &info.session_id;
    let CallResult::RunPrompt(run) = call(
        &mut main,
        Method::RunPrompt,
        json!({"session_id":id,"text":"permission turn"}),
    ) else {
        panic!("prompt result")
    };
    let (ask, opaque) = until(LIMIT, "permission ask", || {
        main.pump();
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
    until(LIMIT, "answer admission", || {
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
    until(LIMIT, "permission turn settled", || {
        main.pump();
        settled(main.store(), id, &run.run_id)
    });
    assert!(main.store().session(id).unwrap().asks().is_empty());

    // Independent witness stays attached; it supplies the authoritative event
    // range and proves the model turn settled before the original client dials.
    let mut witness = client(&addr, Some("fixture"), &now);
    until(LIMIT, "witness initialize", || {
        witness.pump();
        attached(witness.state()).then_some(())
    });
    witness
        .dispatch(|store, _| ((), vec![store.attach(id).unwrap()]))
        .unwrap();
    until(LIMIT, "witness attach", || {
        witness.pump();
        witness
            .store()
            .session(id)
            .is_some_and(|s| s.subscribed())
            .then_some(())
    });
    control(&addr, "POST", "/hold");
    let CallResult::RunPrompt(held) = call(
        &mut main,
        Method::RunPrompt,
        json!({"session_id":id,"text":"hold this turn"}),
    ) else {
        panic!("held prompt result")
    };
    until(LIMIT, "model request held", || {
        main.pump();
        control(&addr, "GET", "/status")["held"]
            .as_bool()
            .unwrap()
            .then_some(())
    });
    control(&addr, "POST", "/drop?id=1");
    let retry = until(LIMIT, "server-side loss", || {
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
    control(&addr, "POST", "/release");
    let last = until(LIMIT, "run settled while client was disconnected", || {
        witness.pump();
        settled(witness.store(), id, &held.run_id)
    });
    assert_eq!(control(&addr, "GET", "/status")["accepted"], 2);
    now.set(retry.due);
    let mut wire_events = Vec::new();
    let mut observe = |connection, text: &str| {
        assert_ne!(connection, orig);
        let frame: Value = serde_json::from_str(text).unwrap();
        if frame["method"] == "event" && frame["params"]["session_id"] == *id {
            wire_events.push(frame["params"]["seq"].as_i64().unwrap());
        }
    };
    until(LIMIT, "reconnect and replay", || {
        main.pump_observed(&mut observe);
        (attached(main.state()) && main.store().session(id).unwrap().seq() >= last).then_some(())
    });
    // Read through a later reply on this socket to catch duplicate frames even
    // if they follow the attach reply and the reducer has already settled.
    let barrier = until(LIMIT, "replay observation barrier admission", || {
        main.pump_observed(&mut observe);
        match main.request(Method::SessionGet, json!({"session_id":id})) {
            Ok(ticket) => Some(ticket),
            Err(SubmitError::Busy) => None,
            Err(error) => panic!("barrier: {error:?}"),
        }
    });
    until(LIMIT, "replay observation barrier reply", || {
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
    assert_eq!(settled(main.store(), id, &held.run_id), Some(last));

    let mut refused = client(&addr, None, &now);
    until(LIMIT, "terminal refused upgrade", || {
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
    let stats = control(&addr, "GET", "/status");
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
