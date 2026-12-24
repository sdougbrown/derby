use super::*;
use derby_hosts::LocalProbe;
use rune::{Env, Key, KeyEvent, Runtime};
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
fn local(running: bool) -> Local {
    Local {
        missing_binary: false,
        update_available: false,
        probe: LocalProbe {
            installed: true,
            running,
            version: running.then(|| "1.2.3".into()),
            pid: running.then_some(4242),
            endpoint: Some("unix:/run/derby/derbyd.sock".into()),
            ..Default::default()
        },
        error: None,
    }
}

fn outdated(running: bool) -> Local {
    Local {
        update_available: true,
        ..local(running)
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
fn local_boot_ensures_the_active_place_without_waiting_for_a_click() {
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
        let (tx, rx) = mpsc::channel();
        let (mut s, wake) = start(tmp.path(), move |task| {
            tx.send(task).unwrap();
            local(running)
        });
        assert!(s.model.status.is_none());
        wait(&wake);
        assert!(poll(&mut s));
        let mut rt = ui(s);
        assert_eq!(rx.recv().unwrap(), Task::Ensure);
        if running {
            click(&mut rt, "nav-nodes");
            assert!(rt.find("host-trigger").is_some());
        } else {
            assert!(rt.find("local-action").is_some());
        }
        assert_eq!(rt.state.model.status.is_some(), running);
    }
}

#[test]
fn local_boot_moves_a_saved_place_to_the_configured_socket() {
    let tmp = tempfile::tempdir().unwrap();
    let mut places = Places::new();
    places
        .upsert(
            HostDescriptor::local(
                HostId::local(),
                "This computer",
                &tmp.path().join("old.sock"),
            )
            .unwrap(),
        )
        .unwrap();
    places.set_active(Some(&HostId::local())).unwrap();
    store(tmp.path()).save(&places).unwrap();
    let (_s, _wake) = start(tmp.path(), |_| local(true));
    assert_eq!(
        store(tmp.path()).load().unwrap().local().unwrap().endpoint,
        format!("unix:{}", tmp.path().join("derbyd.sock").display())
    );
}

#[test]
fn local_host_menu_opens_the_derby_config_file() {
    for (files, expected) in [
        (&["local-service.json"][..], "local-service.json"),
        (&["local-service.json", "config.json"][..], "config.json"),
    ] {
        let tmp = tempfile::tempdir().unwrap();
        for name in files {
            fs::write(tmp.path().join(name), b"{}").unwrap();
        }
        let config = tmp.path().join(expected);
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
        let (mut s, wake) = start(tmp.path(), |_| local(true));
        wait(&wake);
        assert!(poll(&mut s));
        let mut rt = ui(s);
        click(&mut rt, "nav-nodes");
        click(&mut rt, "host-trigger");
        assert!(rt.find("host-config").is_some());
        click(&mut rt, "host-config");
        assert_eq!(
            rt.take_path_requests(),
            [rune::PathRequest {
                path: config,
                action: rune::PathAction::Open
            }]
        );
    }
}

#[test]
fn first_launch_auto_ensures_local_daemon_and_connects_only_on_success() {
    let tmp = tempfile::tempdir().unwrap();
    let (tx, rx) = mpsc::channel();
    let attempts = std::sync::atomic::AtomicUsize::new(0);
    let (mut s, wake) = start(tmp.path(), move |task| {
        tx.send(task).unwrap();
        match attempts.fetch_add(1, std::sync::atomic::Ordering::SeqCst) {
            0 => local(false),
            1 => Local {
                error: Some("Service refused".into()),
                ..local(false)
            },
            2 => local(false),
            _ => local(true),
        }
    });
    wait(&wake);
    assert!(poll(&mut s));
    let mut rt = ui(s);
    assert_eq!(rx.recv().unwrap(), Task::Ensure);
    assert!(rt.state.model.is_empty() && !store(tmp.path()).exists());
    assert!(rt.find("host-trigger").is_none());
    assert!(rt.find("local-action").is_some());
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("Start local daemon")
    );
    click(&mut rt, "local-action");
    wait(&wake);
    rt.frame(0.1);
    assert_eq!(rx.recv().unwrap(), Task::Ensure);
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
    assert_eq!(rx.recv().unwrap(), Task::Ensure);
    assert_eq!(
        store(tmp.path()).load().unwrap().active(),
        Some(&HostId::local())
    );
    click(&mut rt, "nav-nodes");
    assert!(rt.find("host-trigger").is_some());
}

#[test]
fn running_local_with_a_newer_binary_connects_and_offers_restart() {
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
    let (tx, rx) = mpsc::channel();
    let (mut s, wake) = start(tmp.path(), move |task| {
        tx.send(task).unwrap();
        if task == Task::Restart {
            local(true)
        } else {
            outdated(true)
        }
    });
    wait(&wake);
    assert!(poll(&mut s));
    let mut rt = ui(s);
    assert_eq!(rx.recv().unwrap(), Task::Ensure);
    click(&mut rt, "nav-nodes");
    assert!(rt.find("host-trigger").is_some());
    click(&mut rt, "host-trigger");
    assert!(rt.find("host-restart").is_some());
    click(&mut rt, "host-places");
    wait(&wake);
    rt.frame(0.1);
    assert_eq!(rx.recv().unwrap(), Task::Check);
    let tree = rt.accessibility_json().to_string();
    assert!(tree.contains("Running · 1.2.3"));
    assert!(tree.contains("PID 4242"));
    assert!(tree.contains("/run/derby/derbyd.sock"));
    assert!(tree.contains("Restart to update"));
    assert!(rt.find("local-restart").is_some());
    click(&mut rt, "local-restart");
    wait(&wake);
    rt.frame(0.1);
    assert_eq!(rx.recv().unwrap(), Task::Restart);
    assert!(rt.find("host-trigger").is_some());
}

#[test]
fn running_local_without_an_update_offers_a_plain_restart() {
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
    let (mut s, wake) = start(tmp.path(), |_| local(true));
    wait(&wake);
    assert!(poll(&mut s));
    let mut rt = ui(s);
    click(&mut rt, "nav-nodes");
    click(&mut rt, "host-trigger");
    click(&mut rt, "host-places");
    wait(&wake);
    rt.frame(0.1);
    let tree = rt.accessibility_json().to_string();
    assert!(tree.contains("Restart local daemon"));
    assert!(!tree.contains("Restart to update"));
}

#[test]
fn corrupt_places_are_visible_and_cannot_be_overwritten_by_a_switch() {
    let tmp = tempfile::tempdir().unwrap();
    let store = store(tmp.path());
    fs::write(store.path(), b"bad").unwrap();
    let (mut s, _) = start(tmp.path(), |_| local(false));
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
    let (mut s, _) = start(tmp.path(), |_| local(false));
    assert!(s.model.status.is_some());
    assert_eq!(s.active_host(), Some(&a.id));
    assert!(launch(&mut s).inactive.contains_key(&b.id));
    s.appearance.scheme = derby_theme::Scheme::Light;
    s.filter.text = "old filter".into();
    s.rename.text = "old title".into();
    let mut rt = ui(s);
    click(&mut rt, "nav-nodes");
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
    let (mut s, _) = start(tmp.path(), |_| local(false));
    store(tmp.path()).save(&Places::new()).unwrap();
    switch_host(&mut s, server("127.0.0.1:1", &places));
    assert_eq!(s.active_host(), Some(&initial.id));
    assert!(s.model.status.is_some());
    assert_eq!(store(tmp.path()).load().unwrap(), Places::new());
}

fn key(rt: &mut Runtime<State>, key: Key) {
    rt.key(KeyEvent::from(key));
    rt.frame(0.1);
}

fn start_new(rt: &mut Runtime<State>, prompt: &str) {
    click(rt, "new-session-input");
    key(rt, Key::Text(prompt.into()));
    click(rt, "new-session-send");
}

fn pair(choice: bool) -> State {
    let mut s = State::default();
    hosts_scene(&mut s, choice);
    launch(&mut s).page = Page::Sessions;
    s
}

#[test]
fn identical_rows_route_selection_rename_bind_fork_and_delete_to_one_host() {
    let mut s = pair(false);
    let studio = HostId::new("studio").unwrap();
    s.host_model_mut(Some(&studio)).unwrap().status = None;
    let mut rt = ui(s);
    for host in ["studio", "oak"] {
        for row in [
            "group-atlas",
            "work-atlas",
            "session-b",
            "unbound",
            "session-g",
        ] {
            assert!(
                rt.find(&format!("host-{host}:{row}")).is_some(),
                "{host} {row}"
            );
        }
    }
    for (host, text) in [
        ("studio", "cache on Studio"),
        ("oak", "restart on Oak Hill"),
        ("studio", "cache on Studio"),
    ] {
        let row = format!("host-{host}:session-b");
        click(&mut rt, &row);
        assert_eq!(rt.presented_focus_key(), Some(row.as_str()));
        assert!(rt.accessibility_json().to_string().contains(text));
    }
    key(&mut rt, Key::Function(2));
    key(&mut rt, Key::Text("Studio only".into()));
    key(&mut rt, Key::Enter);
    assert_eq!(rt.state.model.selected().unwrap().title, "Studio only");
    for item in [
        "host-oak:session-b",
        "host-studio:actions-g",
        "bind",
        "bind-atlas",
    ] {
        click(&mut rt, item);
    }
    assert_eq!(
        rt.state.model.selected().unwrap().project_id.as_deref(),
        Some("atlas")
    );
    click(&mut rt, "host-studio:actions-b");
    click(&mut rt, "fork");
    let fork = rt.state.model.selected().unwrap().id.clone();
    assert_eq!(
        rt.state.model.selected().unwrap().title,
        "Studio only (fork)"
    );
    for item in ["host-studio:actions-b", "delete", "confirm-delete"] {
        click(&mut rt, item);
    }
    assert!(rt.state.model.session("b").is_none());
    click(&mut rt, "host-oak:session-b");
    assert_eq!(
        rt.state.model.selected().unwrap().title,
        "Review cache invalidation"
    );
    assert!(rt.state.model.session("g").unwrap().project_id.is_none());
    assert!(rt.state.model.session(&fork).is_none());
}

#[test]
fn shared_filter_independent_collapse_and_navigation_across_hosts() {
    let mut rt = ui(pair(false));
    click(&mut rt, "host-studio:project-atlas");
    assert_eq!(rt.state.active_host().unwrap().as_str(), "oak");
    assert!(rt.find("host-studio:session-b").is_none());
    assert!(rt.find("host-oak:session-b").is_some());
    click(&mut rt, "host-studio:project-atlas");
    click(&mut rt, "open-filter");
    key(&mut rt, Key::Text("cache".into()));
    for host in ["studio", "oak"] {
        assert!(rt.find(&format!("host-{host}:session-a")).is_none());
        assert!(rt.find(&format!("host-{host}:session-b")).is_some());
    }
    click(&mut rt, "host-studio:session-b");
    key(&mut rt, Key::Down);
    assert_eq!(rt.presented_focus_key(), Some("host-oak:session-b"));
    key(&mut rt, Key::Up);
    assert_eq!(rt.presented_focus_key(), Some("host-studio:session-b"));
    key(&mut rt, Key::Left);
    assert_eq!(rt.presented_focus_key(), Some("host-studio:work-atlas"));
    key(&mut rt, Key::Enter);
    assert_eq!(rt.state.model.work_project().unwrap().id, "atlas");
    click(&mut rt, "back-sessions");
    assert!(rt.find("host-oak:session-a").is_some());
    assert!(rt.find("host-studio:session-a").is_some());
}

#[test]
fn new_session_starts_on_the_chosen_host_and_in_project_context() {
    for host in ["studio", "oak"] {
        let mut rt = ui(pair(true));
        assert_eq!(rt.state.model.view(), crate::model::ActiveView::NewSession);
        for key in [
            "new-host-studio",
            "new-host-oak",
            "new-session-input",
            "new-session-send",
        ] {
            assert!(rt.find(key).is_some(), "missing {key}");
        }
        click(&mut rt, &format!("new-host-{host}"));
        assert_eq!(rt.state.active_host().unwrap().as_str(), host);
        assert_eq!(rt.state.model.view(), crate::model::ActiveView::NewSession);
        start_new(&mut rt, "Start on the chosen host");
        assert_eq!(rt.state.model.selected().unwrap().title, "New session");
        let other = rt
            .state
            .hosts()
            .find(|(h, _)| h.id.as_str() != host)
            .unwrap()
            .1;
        assert!(
            other
                .session(&rt.state.model.selected().unwrap().id)
                .is_none()
        );
    }
    let mut rt = ui(pair(false));
    click(&mut rt, "nav-new");
    start_new(&mut rt, "Start in the project context");
    assert_eq!(rt.state.active_host().unwrap().as_str(), "oak");
    let session = rt.state.model.selected().unwrap();
    assert_eq!(session.title, "New session");
    assert_eq!(session.project_id.as_deref(), Some("atlas"));
    click(&mut rt, "host-studio:work-atlas");
    click(&mut rt, "nav-new");
    start_new(&mut rt, "Start on studio");
    assert_eq!(rt.state.active_host().unwrap().as_str(), "studio");
    let session = rt.state.model.selected().unwrap();
    assert_eq!(session.title, "New session");
    assert_eq!(session.project_id.as_deref(), Some("atlas"));
    click(&mut rt, "host-oak:project-actions-atlas");
    click(&mut rt, "new-in-project");
    assert_eq!(rt.state.model.view(), crate::model::ActiveView::NewSession);
    assert_eq!(rt.state.active_host().unwrap().as_str(), "oak");
    start_new(&mut rt, "Start in the project menu");
    let session = rt.state.model.selected().unwrap();
    assert_eq!(session.title, "New session");
    assert_eq!(session.project_id.as_deref(), Some("atlas"));
    let mut rt = ui(State::default());
    click(&mut rt, "nav-new");
    start_new(&mut rt, "Start without projects");
    assert_eq!(rt.state.model.selected().unwrap().title, "New session");
}

#[test]
fn switching_preserves_dirty_source_settings_and_uncertain_drafts() {
    use crate::{
        Action,
        draft::{Resolution, Status},
    };
    let mut s = pair(false);
    let oak = HostId::new("oak").unwrap();
    let studio = HostId::new("studio").unwrap();
    for id in [&oak, &studio] {
        let model = s.host_model_mut(Some(id)).unwrap();
        model.settings_mut("b").unwrap().effective.chat_model = Some(id.to_string());
        let d = model.draft_mut("b").unwrap();
        d.edit.text = id.to_string();
        d.update(Status::Uncertain {
            submission_id: id.to_string(),
            resolution: Resolution::Unknown,
        });
    }
    for id in [&studio, &oak, &studio, &oak] {
        assert!(s.activate_host(Some(id)));
        let draft = s.model.draft().unwrap();
        assert_eq!(draft.edit.text, id.as_str());
        assert!(
            matches!(draft.status(), Status::Uncertain { submission_id, .. } if submission_id == id.as_str())
        );
        assert_eq!(
            s.model.settings().unwrap().effective.chat_model.as_deref(),
            Some(id.as_str())
        );
        assert!(s.model.requests.is_empty());
    }
    let mut editor = State::default();
    crate::SCENES
        .iter()
        .find(|(n, _)| *n == "work-editor")
        .unwrap()
        .1(&mut editor);
    s.model = editor.model;
    let text = s
        .model
        .work_project()
        .unwrap()
        .work
        .source
        .editor
        .as_ref()
        .unwrap()
        .draft
        .text
        .clone();
    let mut rt = ui(s);
    click(&mut rt, "host-studio:session-b");
    rt.state.model.dispatch(Action::Recover(
        "b".into(),
        "studio".into(),
        crate::draft::Recovery::Discard,
    ));
    assert!(rt.state.model.draft().unwrap().confirming);
    click(&mut rt, "nav-nodes");
    click(&mut rt, "host-trigger");
    click(&mut rt, "switch-oak");
    click(&mut rt, "nav-work");
    let source = &rt.state.model.work_project().unwrap().work.source;
    assert_eq!(source.editor.as_ref().unwrap().draft.text, text);
    assert!(source.editor.as_ref().unwrap().dirty());
    assert!(rt.state.model.requests.is_empty());
}

#[test]
fn offline_rows_are_local_and_cannot_steal_composer_requests() {
    use crate::{
        Action,
        draft::{AttachmentAction, Request},
    };
    let mut s = pair(false);
    let studio = HostId::new("studio").unwrap();
    let oak = HostId::new("oak").unwrap();
    s.model.draft_mut("b").unwrap().edit.text = "only on oak".into();
    s.model
        .dispatch(Action::Attachment("b".into(), AttachmentAction::Add));
    s.model.dispatch(Action::Send("b".into()));
    let mut rt = ui(s);
    click(&mut rt, "nav-nodes");
    for status in ["Offline", "Reconnecting", "Refused · Owner access required"] {
        rt.state.host_model_mut(Some(&studio)).unwrap().status = Some(status.into());
        click(&mut rt, "host-trigger");
        let tree = rt.accessibility_json().to_string();
        assert!(tree.contains(&format!("Studio · Work · {status}")));
        assert!(tree.contains("Oak Hill · Connected · Active"));
        key(&mut rt, Key::Escape);
    }
    click(&mut rt, "host-studio:session-b");
    assert!(rt.state.model.requests.is_empty());
    assert!(rt.state.model.draft().unwrap().edit.text.is_empty());
    assert!(rt.state.activate_host(Some(&oak)));
    assert!(
        matches!(&rt.state.model.requests[..], [(_, Request::Attachment(AttachmentAction::Add)), (_, Request::Send { text, .. })] if text == "only on oak")
    );
}

#[test]
fn save_conflicts_neither_switch_nor_remove_any_running_model() {
    let tmp = tempfile::tempdir().unwrap();
    let mut s = pair(false);
    let l = launch(&mut s);
    l.store = Some(store(tmp.path()));
    let snapshot = l.places.clone();
    let studio = HostId::new("studio").unwrap();
    let oak = HostId::new("oak").unwrap();
    assert!(!s.activate_host(Some(&studio)));
    for id in [&oak, &studio] {
        assert!(
            remove(&mut s, id)
                .unwrap_err()
                .contains("Saved places changed")
        );
        assert_eq!(s.active_host(), Some(&oak));
        assert_eq!(s.hosts().count(), 2);
        assert_eq!(launch(&mut s).places, snapshot);
        assert_eq!(s.model.selected().unwrap().id, "b");
    }
    store(tmp.path()).save(&snapshot).unwrap();
    remove(&mut s, &studio).unwrap();
    assert_eq!(s.active_host(), Some(&oak));
    assert!(!s.multi_host());
    remove(&mut s, &oak).unwrap();
    assert!(s.active_host().is_none());
    assert_eq!(s.hosts().count(), 0);
    assert_eq!(store(tmp.path()).load().unwrap(), Places::new());
}

fn drain_until(s: &mut State, wake: &mpsc::Receiver<()>, ready: impl Fn(&State) -> bool) {
    let end = std::time::Instant::now() + Duration::from_secs(30);
    while !ready(s) {
        wake.recv_timeout(end.saturating_duration_since(std::time::Instant::now()))
            .expect("missing host wake");
        poll(s);
    }
}

#[test]
fn background_local_probe_never_dials_a_stopped_host_or_overrides_a_switch() {
    for running in [true, false] {
        let tmp = tempfile::tempdir().unwrap();
        let mut places = Places::new();
        let remote = server("127.0.0.1:0", &places);
        let local_host = HostDescriptor::local(
            HostId::local(),
            "This computer",
            &tmp.path().join("derbyd.sock"),
        )
        .unwrap();
        places.upsert(local_host.clone()).unwrap();
        places.upsert(remote.clone()).unwrap();
        places.set_active(Some(&remote.id)).unwrap();
        store(tmp.path()).save(&places).unwrap();
        let (mut s, wake) = start(tmp.path(), move |_| local(running));
        let other = server("127.0.0.1:1", &places);
        switch_host(&mut s, other.clone());
        drain_until(&mut s, &wake, |s| {
            s.launch.as_ref().unwrap().probes.is_empty()
        });
        assert_eq!(s.active_host(), Some(&other.id));
        assert_eq!(launch(&mut s).connected(&local_host.id), running);
        assert!(launch(&mut s).connected(&remote.id));
        if running {
            switch_host(&mut s, local_host.clone());
            assert_eq!(s.active_host(), Some(&local_host.id));
            assert!(launch(&mut s).pending.is_none());
        }
        remove(&mut s, &local_host.id).unwrap();
        assert_eq!(s.hosts().count(), 2);
        assert!(launch(&mut s).connected(&remote.id));
        assert!(launch(&mut s).connected(&other.id));
    }
}

#[test]
fn poll_drains_inactive_mailboxes_and_switching_never_reopens_the_journal() {
    let tmp = tempfile::tempdir().unwrap();
    let mut places = Places::new();
    let good = server("127.0.0.1:0", &places);
    let bad = server("127.0.0.1:1", &places);
    for host in [&good, &bad] {
        places.upsert(host.clone()).unwrap();
    }
    places.set_active(Some(&good.id)).unwrap();
    store(tmp.path()).save(&places).unwrap();
    let dir = |h: &HostDescriptor| {
        tmp.path()
            .join(format!("{:x}", Sha256::digest(h.id.as_str())))
    };
    fs::write(dir(&bad), b"not a directory").unwrap();
    let (mut s, wake) = start(tmp.path(), |_| local(false));
    drain_until(&mut s, &wake, |s| {
        s.hosts()
            .all(|(_, m)| m.status.as_deref() != Some("Connecting"))
    });
    assert_eq!(s.model.status.as_deref(), Some("Reconnecting"));
    for _ in 0..3 {
        switch_host(&mut s, bad.clone());
        assert_eq!(
            s.model.status.as_deref(),
            Some("Offline · Cannot open host state")
        );
        let lock = fs::File::options()
            .write(true)
            .open(dir(&good).join("lock"))
            .unwrap();
        assert!(lock.try_lock().is_err());
        switch_host(&mut s, good.clone());
        assert_eq!(s.model.status.as_deref(), Some("Reconnecting"));
    }
}

#[test]
fn node_section_lists_supported_and_detected() {
    let mut s = State::default();
    node_scene(&mut s);
    let rt = ui(s);
    let tree = rt.accessibility_json().to_string();
    for expected in [
        "This node",
        "rocky",
        "v0.34.1",
        "1.6.1",
        "claude",
        "not yet supported",
        "Avenor v0.59.0",
        "Paddock 0.4.0",
        "Paddock sandbox",
        "Paddock",
        "Plain wrapper",
    ] {
        assert!(tree.contains(expected), "missing {expected:?} in {tree}");
    }
    assert!(rt.find("node-info").is_some());
    assert!(rt.find("node-refresh").is_some());
    assert!(rt.find("node-harness-poo").is_some());
    assert!(rt.find("node-harness-agy").is_some());
    assert!(rt.find("node-harness-claude").is_some());
    assert!(rt.find("node-placement-sandbox").is_some());
    assert!(rt.find("node-placement-plain").is_some());

    let mut error = State::default();
    node_scene(&mut error);
    error.model.node_info = Some(derby_state::NodeInfoState::Ready(Box::new(
        serde_json::from_value(serde_json::json!({
            "node": {
                "hostname": "rocky",
                "os": "linux",
                "arch": "amd64",
                "derbyd_version": "1.2.3"
            },
            "harnesses": [
                {"id": "poo", "via": "poo-server", "detected": false, "supported": false, "reason": "poo server unreachable"},
                {"id": "agy", "via": "avenor", "detected": false, "supported": true}
            ],
            "avenor": {"detected": false},
            "paddock": {"detected": false},
            "placements": [],
            "placements_error": "launch wrapper policy not found: /etc/derby/policy.json",
            "probed_at": "2026-12-22T12:01:00Z"
        }))
        .unwrap(),
    )));
    let rt = ui(error);
    assert!(rt.find("node-placements-error").is_some());
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("launch wrapper policy not found: /etc/derby/policy.json")
    );
}

#[test]
fn node_section_shows_unreachable_poo_reason() {
    let mut s = State::default();
    node_scene(&mut s);
    s.model.node_info = Some(derby_state::NodeInfoState::Ready(Box::new(
        serde_json::from_value(serde_json::json!({
            "node": {
                "hostname": "rocky",
                "os": "linux",
                "arch": "amd64",
                "derbyd_version": "1.2.3"
            },
            "harnesses": [
                {"id": "poo", "via": "poo-server", "detected": false, "supported": false, "reason": "poo server unreachable"},
                {"id": "agy", "via": "avenor", "detected": false, "supported": true}
            ],
            "avenor": {"detected": false},
            "paddock": {"detected": false},
            "placements": [],
            "probed_at": "2026-12-22T12:00:00Z"
        }))
        .unwrap(),
    )));
    let rt = ui(s);
    assert!(rt.find("node-harness-poo").is_some());
    let tree = rt.accessibility_json().to_string();
    assert!(
        tree.contains("poo · poo server unreachable"),
        "missing unreachable poo row in {tree}"
    );
}

#[test]
fn node_info_failure_shows_retry() {
    let mut s = State::default();
    node_scene(&mut s);
    s.model.node_info = Some(derby_state::NodeInfoState::Failed(
        "node probe unavailable".into(),
    ));
    let rt = ui(s);
    assert!(rt.find("node-info").is_some());
    assert!(rt.find("node-refresh").is_some());
    let tree = rt.accessibility_json().to_string();
    assert!(
        tree.contains("node probe unavailable"),
        "missing failure message in {tree}"
    );
}

#[test]
fn node_section_renders_loading() {
    let mut s = State::default();
    node_scene(&mut s);
    s.model.node_info = Some(derby_state::NodeInfoState::Loading);
    let rt = ui(s);
    assert!(rt.find("node-info").is_some());
    assert!(rt.find("node-loading").is_some());
    let tree = rt.accessibility_json().to_string();
    assert!(
        tree.contains("Loading node info"),
        "missing loading message in {tree}"
    );
}
