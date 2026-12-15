use super::*;
use derby_hosts::LocalProbe;
use rune::{Env, Runtime};
use std::{fs, path::Path, time::Duration};

fn store(root: &Path) -> PlacesStore {
    PlacesStore::new(root.join("places.json"))
}
fn server(address: &str, places: &Places) -> HostDescriptor {
    let mut form = remote::Form::default();
    form.address.text = address.into();
    form.descriptor(places).unwrap()
}
fn start(
    root: &Path,
    work: impl Fn(Task) -> Local + Send + Sync + 'static,
) -> (State, mpsc::Receiver<()>) {
    let (wake, rx) = mpsc::channel();
    let mut s = State::new(Model::load(vec![], vec![], Default::default()));
    Launch::new(
        Some(store(root)),
        Some(root.into()),
        Some(root.join("derbyd.sock")),
        Arc::new(move || {
            let _ = wake.send(());
        }),
        Arc::new(move |task, _| work(task)),
    )
    .open(&mut s);
    (s, rx)
}
fn local(installed: bool, running: bool) -> Local {
    Local {
        missing_binary: false,
        probe: LocalProbe {
            installed,
            running,
            ..Default::default()
        },
        error: None,
    }
}
fn ui(s: State) -> Runtime<State> {
    let mut rt = crate::app()
        .with_state(s)
        .headless_runtime((820.0, 1180.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}
fn click(rt: &mut Runtime<State>, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.1);
}
fn wait(rx: &mpsc::Receiver<()>) {
    rx.recv_timeout(Duration::from_secs(10))
        .expect("worker did not wake Rune");
}

#[test]
fn local_boot_probes_before_reopening_the_active_place() {
    for running in [false, true] {
        let tmp = tempfile::tempdir().unwrap();
        let mut places = Places::new();
        places
            .upsert(
                HostDescriptor::local(
                    HostId::local(),
                    "This computer",
                    &tmp.path().join("derbyd.sock"),
                )
                .unwrap(),
            )
            .unwrap();
        places.set_active(Some(&HostId::local())).unwrap();
        store(tmp.path()).save(&places).unwrap();
        let (mut s, wake) = start(tmp.path(), move |_| local(true, running));
        assert!(s.model.status.is_none());
        wait(&wake);
        assert!(poll(&mut s));
        let rt = ui(s);
        assert_eq!(rt.find("host-trigger").is_some(), running);
        assert_eq!(rt.find("local-action").is_some(), !running);
        assert_eq!(rt.state.model.status.is_some(), running);
    }
}

#[test]
fn first_run_and_local_retry_wake_the_chooser_and_connect_only_on_success() {
    for (installed, running, expected) in [
        (false, false, Task::Install),
        (true, false, Task::Start),
        (true, true, Task::Check),
    ] {
        let tmp = tempfile::tempdir().unwrap();
        let (tx, rx) = mpsc::channel();
        let attempts = std::sync::atomic::AtomicUsize::new(0);
        let (s, wake) = start(tmp.path(), move |task| {
            tx.send(task).unwrap();
            match attempts.fetch_add(1, std::sync::atomic::Ordering::SeqCst) {
                0 => local(installed, running),
                1 => Local {
                    error: Some("Service refused".into()),
                    ..local(installed, running)
                },
                _ => local(true, true),
            }
        });
        wait(&wake);
        let mut rt = ui(s);
        assert!(rt.state.model.is_empty() && !store(tmp.path()).exists());
        assert_eq!(rx.recv().unwrap(), Task::Check);
        click(&mut rt, "local-action");
        wait(&wake);
        rt.frame(0.1);
        assert_eq!(rx.recv().unwrap(), expected);
        assert!(
            rt.accessibility_json()
                .to_string()
                .contains("Service refused")
        );
        assert!(!store(tmp.path()).exists());
        click(&mut rt, "local-check");
        wait(&wake);
        rt.frame(0.1);
        assert_eq!(rx.recv().unwrap(), Task::Check);
        click(&mut rt, "local-action");
        wait(&wake);
        rt.frame(0.1);
        assert_eq!(
            store(tmp.path()).load().unwrap().active(),
            Some(&HostId::local())
        );
        assert!(rt.find("host-trigger").is_some());
    }
}

#[test]
fn corrupt_places_are_visible_and_cannot_be_overwritten_by_a_switch() {
    let tmp = tempfile::tempdir().unwrap();
    let store = store(tmp.path());
    fs::write(store.path(), b"bad").unwrap();
    let (mut s, _) = start(tmp.path(), |_| local(false, false));
    switch_host(&mut s, server("127.0.0.1:0", &Places::new()));
    let rt = ui(s);
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("invalid places file")
    );
    assert!(rt.state.model.status.is_none());
    assert_eq!(fs::read(store.path()).unwrap(), b"bad");
}

#[test]
fn remote_addresses_keep_full_urls_and_reuse_saved_identity() {
    let mut places = Places::new();
    let host = server("node.tailnet.ts.net", &places);
    assert_eq!(host.endpoint, "wss://node.tailnet.ts.net/ws");
    assert_eq!(host.name, "node.tailnet.ts.net");
    assert_eq!(host, server("https://node.tailnet.ts.net", &places));
    let full = "wss://node.tailnet.ts.net:443/custom/ws?a=2";
    assert_eq!(server(full, &places).endpoint, full);
    let mut old = host.clone();
    old.id = HostId::new("imported").unwrap();
    places.upsert(old.clone()).unwrap();
    let mut form = remote::Form::default();
    form.address.text = host.endpoint;
    form.name.text = "New name".into();
    form.identity.text = "Work".into();
    places.upsert(form.descriptor(&places).unwrap()).unwrap();
    assert_eq!(places.hosts().len(), 1);
    assert_eq!(
        places.get(&old.id).unwrap().identity.as_deref(),
        Some("Work")
    );
    for bad in [
        "https://node/path",
        "ws://node",
        "user:password@node",
        "wss://node#frag",
        "host?q",
    ] {
        form.address.text = bad.into();
        assert!(form.descriptor(&places).is_err());
    }
}

#[test]
fn saved_switch_resets_transients_keeps_appearance_and_confirms_active_removal() {
    let tmp = tempfile::tempdir().unwrap();
    let store = store(tmp.path());
    let mut places = Places::new();
    let a = server("127.0.0.1:0", &places);
    let b = server("wss://127.0.0.1:0/other", &places);
    for h in [&a, &b] {
        places.upsert(h.clone()).unwrap();
    }
    places.set_active(Some(&a.id)).unwrap();
    store.save(&places).unwrap();
    let (mut s, _) = start(tmp.path(), |_| local(false, false));
    assert!(s.model.status.is_some());
    assert_eq!(s.active_host(), Some(&a.id));
    assert!(launch(&mut s).inactive.contains_key(&b.id));
    s.appearance.scheme = derby_theme::Scheme::Light;
    s.filter.text = "old filter".into();
    s.rename.text = "old title".into();
    let mut rt = ui(s);
    click(&mut rt, "host-trigger");
    click(&mut rt, &format!("switch-{}", b.id));
    assert_eq!(rt.state.active_host(), Some(&b.id));
    assert!(rt.state.filter.text.is_empty() && rt.state.rename.text.is_empty());
    assert_eq!(rt.state.appearance().scheme, derby_theme::Scheme::Light);
    assert_eq!(store.load().unwrap().active(), Some(&b.id));
    click(&mut rt, "host-trigger");
    click(&mut rt, "host-places");
    click(&mut rt, &format!("remove-{}", b.id));
    assert_eq!(store.load().unwrap().active(), Some(&b.id));
    click(&mut rt, "confirm-remove");
    assert_eq!(store.load().unwrap().active(), Some(&a.id));
    assert_eq!(rt.state.active_host(), Some(&a.id));
    assert_eq!(store.load().unwrap().hosts(), &[a]);
}

#[test]
fn endpoint_override_bypasses_invalid_places_without_writing() {
    const CHILD: &str = "DERBY_LAUNCH_TEST_HOME";
    if let Some(home) = env::var_os(CHILD) {
        let home = PathBuf::from(home);
        let path = PlacesStore::user().unwrap();
        assert!(path.path().starts_with(&home));
        fs::create_dir_all(path.path().parent().unwrap()).unwrap();
        fs::write(path.path(), b"invalid").unwrap();
        let s = boot(|| {});
        assert!(s.model.status.is_some());
        assert!(s.launch.is_none());
        assert_eq!(fs::read(path.path()).unwrap(), b"invalid");
        return;
    }
    let tmp = tempfile::tempdir().unwrap();
    let status = std::process::Command::new(env::current_exe().unwrap())
        .args([
            "--exact",
            "launch::tests::endpoint_override_bypasses_invalid_places_without_writing",
        ])
        .env(CHILD, tmp.path())
        .env("HOME", tmp.path())
        .env("XDG_CONFIG_HOME", tmp.path())
        .env("XDG_STATE_HOME", tmp.path())
        .env(
            "DERBY_ENDPOINT",
            format!("unix:{}/test.sock", tmp.path().display()),
        )
        .env("DERBY_HOST_ID", "test")
        .status()
        .unwrap();
    assert!(status.success());
}

#[test]
fn conflicting_places_edit_preserves_the_live_host() {
    let tmp = tempfile::tempdir().unwrap();
    let mut places = Places::new();
    let initial = server("127.0.0.1:0", &places);
    places.upsert(initial.clone()).unwrap();
    places.set_active(Some(&initial.id)).unwrap();
    store(tmp.path()).save(&places).unwrap();
    let (mut s, _) = start(tmp.path(), |_| local(false, false));
    store(tmp.path()).save(&Places::new()).unwrap();
    switch_host(&mut s, server("127.0.0.1:1", &places));
    assert_eq!(s.active_host(), Some(&initial.id));
    assert!(s.model.status.is_some());
    assert_eq!(store(tmp.path()).load().unwrap(), Places::new());
}
