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
    io::{BufRead, BufReader},
    os::unix::fs::PermissionsExt,
    path::Path,
    process::{Child, Command, Stdio},
    sync::mpsc,
    time::{Duration, Instant},
};

struct Daemon(Child);
impl Drop for Daemon {
    fn drop(&mut self) {
        let _ = self.0.kill();
        let _ = self.0.wait();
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
            .env("XDG_CONFIG_HOME", &home);
        c
    };
    let budget = Duration::from_secs(60);
    let serve = || {
        let socket = home.join("s");
        let mut server = Daemon(
            command()
                .args(["serve", "--local-socket"])
                .arg(&socket)
                .arg("--poo-settings")
                .arg(repo.join("bridge/cmd/derbyd/testdata/local.json"))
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
