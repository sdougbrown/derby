#![cfg(unix)]

use derby_ui::{
    app,
    live::{HostDescriptor, HostId, HostKind, HostManager},
    model::Model,
    work::Fetch,
};
use rune::Env;
use std::{
    fs,
    io::{self, BufRead, BufReader},
    os::unix::fs::PermissionsExt,
    os::unix::net::UnixStream,
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::mpsc,
    thread,
    time::{Duration, Instant},
};

fn stop_child(child: &mut Child) {
    if child.try_wait().ok().flatten().is_some() {
        let _ = child.wait();
        return;
    }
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
    let _ = child.kill();
    let _ = child.wait();
}

struct Daemon(Child);
impl Drop for Daemon {
    fn drop(&mut self) {
        stop_child(&mut self.0);
    }
}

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

fn start_poo_server() -> Option<PooServer> {
    let root = tempfile::tempdir().unwrap();
    fs::set_permissions(root.path(), fs::Permissions::from_mode(0o700)).unwrap();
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
    let settings_path = config.join("poo").join("settings.yaml");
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
        .env("HOME", &home)
        .env("XDG_CONFIG_HOME", &config)
        .env("XDG_STATE_HOME", &state)
        .env("XDG_RUNTIME_DIR", &runtime)
        .env("XDG_CACHE_HOME", &cache);
    let process = match command.spawn() {
        Ok(process) => process,
        Err(error) if error.kind() == io::ErrorKind::NotFound => {
            eprintln!("SKIP: local derbyd needs poo on PATH");
            return None;
        }
        Err(error) => panic!("cannot start poo server: {error}"),
    };
    let mut server = PooServer {
        process,
        socket,
        _root: root,
    };
    let deadline = Instant::now() + Duration::from_secs(20);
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

#[test]
fn local_derbyd_reads_and_replaces_a_registered_file() {
    let dir = tempfile::tempdir().unwrap();
    let home = dir.path().canonicalize().unwrap();
    fs::set_permissions(&home, fs::Permissions::from_mode(0o700)).unwrap();
    let repo = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("../../..")
        .canonicalize()
        .unwrap();
    let binary = home.join("derbyd");
    match Command::new("go")
        .current_dir(&repo)
        .args([
            "build",
            "-mod=readonly",
            "-tags=derby_e2e,ts_omit_peerapiserver",
            "-o",
        ])
        .arg(&binary)
        .arg("./bridge/cmd/derbyd")
        .status()
    {
        Err(e)
            if e.kind() == std::io::ErrorKind::NotFound
                && std::env::var_os("DERBY_REQUIRE_GO").is_none() =>
        {
            eprintln!("SKIP: local derbyd needs Go");
            return;
        }
        status => assert!(status.unwrap().success()),
    }
    let Some(poo) = start_poo_server() else {
        return;
    };
    let project = home.join("Code/demo");
    fs::create_dir_all(&project).unwrap();
    let file = project.join("note.txt");
    fs::write(&file, "Before").unwrap();
    let command = || {
        let mut c = Command::new(&binary);
        c.arg("--home")
            .arg(&home)
            .env("HOME", &home)
            .env("DERBY_STATE_ROOT", home.join("data"))
            .env("XDG_CONFIG_HOME", &home)
            .env("POO_SERVER", &poo.socket)
            .env_remove("POO_SETTINGS");
        c
    };
    let budget = Duration::from_secs(60);
    let serve = || {
        let socket = home.join("s");
        let mut server = Daemon(
            command()
                .args(["serve", "--local-socket"])
                .arg(&socket)
                .stdout(Stdio::piped())
                .spawn()
                .unwrap(),
        );
        let stdout = server.0.stdout.take().unwrap();
        let (tx, rx) = mpsc::channel();
        std::thread::spawn(move || {
            let _ = tx.send(BufReader::new(stdout).lines().next().unwrap().unwrap());
        });
        let endpoint = format!("unix:{}", socket.display());
        assert_eq!(
            rx.recv_timeout(budget).unwrap(),
            format!("listening on {endpoint}")
        );
        (server, endpoint)
    };
    // Only serve initializes the state root. Release its lock before registration.
    drop(serve());
    assert!(
        command()
            .args(["projects", "add", "demo"])
            .arg(&project)
            .status()
            .unwrap()
            .success()
    );
    let (_server, endpoint) = serve();
    let id = HostId::new("local").unwrap();
    let mut manager = HostManager::default();
    let (notify, wake) = mpsc::channel();
    manager.connect(
        HostDescriptor {
            id: id.clone(),
            kind: HostKind::Local,
            name: "Local".into(),
            endpoint,
            identity: None,
        },
        home.join("client"),
        move || {
            let _ = notify.send(());
        },
    );
    let mut ui = app().headless_runtime((820., 1180.), Env::new(true, 1.));
    ui.state.model = Model::live(manager, id);
    ui.frame(0.);
    let until = |ui: &mut rune::Runtime<derby_ui::State>, pred: fn(&Model) -> bool| {
        let start = Instant::now();
        while !pred(&ui.state.model) {
            if let Some(p) = ui.state.model.work_project() {
                assert!(
                    !matches!(p.work.fetch, Fetch::Failed(..)),
                    "{:?}",
                    p.work.fetch
                );
            }
            wake.recv_timeout(budget.saturating_sub(start.elapsed()))
                .expect("derbyd did not publish Work");
            ui.frame(1.);
        }
    };
    until(&mut ui, |m| m.project(Some("demo")).is_some());
    for key in ["work-demo", "tab-source", "entry-note.txt", "save"] {
        if key == "save" {
            ui.update(|s, _| {
                let editor = s.model.work_mut().unwrap().source.editor.as_mut().unwrap();
                assert_eq!(editor.draft.text, "Before");
                editor.draft = rune::TextEdit::new("After");
            });
            ui.frame(1.);
        }
        let (x, y) = ui.find(key).unwrap_or_else(|| panic!("missing {key}"));
        ui.pointer_down(x, y);
        ui.pointer_up(x, y);
        ui.frame(1.);
        until(&mut ui, |m| {
            m.work_project()
                .is_some_and(|p| matches!(p.work.fetch, Fetch::Ready))
        });
    }
    assert_eq!(fs::read_to_string(file).unwrap(), "After");
}
