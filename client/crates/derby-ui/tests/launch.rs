#![cfg(not(target_arch = "wasm32"))]
use derby_ui::{SCENES, State, app};
use rune::{Env, Key, KeyEvent, Runtime, TouchPhase};

type Ui = Runtime<State>;
const PHONE: (f32, f32) = (390.0, 844.0);
fn scene(name: &str, size: (f32, f32)) -> Ui {
    let mut state = State::default();
    SCENES.iter().find(|(n, _)| *n == name).unwrap().1(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime(size, Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}
fn target(rt: &Ui, key: &str) {
    let [x, y, w, h] = rt
        .presented(key)
        .unwrap_or_else(|| panic!("missing {key}"))
        .0;
    let (width, height) = rt.viewport();
    assert!(
        w >= 44.0 && h >= 44.0 && x >= 0.0 && x + w <= width && y >= 0.0 && y + h <= height,
        "{key}: {x} {y} {w} {h}"
    );
}
fn tap(rt: &mut Ui, key: &str) {
    target(rt, key);
    let (x, y) = rt.find(key).unwrap();
    let at = rt.clock();
    rt.touch(1, TouchPhase::Started, x, y, at);
    rt.touch(1, TouchPhase::Ended, x, y, at + 0.05);
    rt.frame(0.3);
}
fn key(rt: &mut Ui, key: Key) {
    rt.key(KeyEvent::from(key));
    rt.frame(0.3);
}

#[test]
fn chooser_and_server_form_fit_inside_phone_and_tablet() {
    for size in [PHONE, (820.0, 1180.0), (1280.0, 800.0)] {
        let mut rt = scene("phone-launch-chooser", size);
        for key in [
            "local-action",
            "local-check",
            "connect-studio",
            "remove-studio",
            "add-server",
        ] {
            target(&rt, key);
        }
        let [_, y, _, h] = rt.presented("launch-card").unwrap().0;
        assert!(y >= 47.0 && y + h <= size.1 - 34.0);
        tap(&mut rt, "add-server");
        key(&mut rt, Key::Text("http://example/ws".into()));
        for key in [
            "server-address",
            "server-name",
            "server-identity",
            "server-connect",
            "launch-back",
        ] {
            target(&rt, key);
        }
        key(&mut rt, Key::Enter);
        assert!(
            rt.accessibility_json()
                .to_string()
                .contains("http://example/ws")
        );
        assert!(rt.find("server-error").is_some());
        key(&mut rt, Key::Escape);
        assert_eq!(rt.presented_focus_key(), Some("add-server"));
        tap(&mut rt, "remove-studio");
        target(&rt, "confirm-remove");
        key(&mut rt, Key::Escape);
        assert_eq!(rt.presented_focus_key(), Some("remove-studio"));
    }
}

#[test]
fn host_switcher_returns_focus_in_sidebar_and_drawer() {
    for size in [PHONE, (820.0, 1180.0), (1280.0, 800.0)] {
        let mut rt = scene("host-menu", size);
        target(&rt, "switch-studio");
        key(&mut rt, Key::Escape);
        assert_eq!(rt.presented_focus_key(), Some("host-trigger"));
        key(&mut rt, Key::Enter);
        assert!(rt.find("host-menu").is_some());
        tap(&mut rt, "host-close");
        tap(&mut rt, "host-trigger");
        tap(&mut rt, "host-add");
        assert!(rt.find("server-address").is_some());
        key(&mut rt, Key::Escape);
        key(&mut rt, Key::Escape);
        assert_eq!(rt.presented_focus_key(), Some("host-trigger"));
    }
}

#[test]
fn merged_drawer_keeps_touch_targets_and_restores_new_session_focus() {
    let mut rt = scene("phone-hosts-unified", PHONE);
    for host in ["studio", "oak"] {
        for key in [
            "work-atlas",
            "project-atlas",
            "project-actions-atlas",
            "session-b",
            "actions-b",
        ] {
            target(&rt, &format!("host-{host}:{key}"));
        }
    }
    tap(&mut rt, "host-studio:session-b");
    assert!(rt.find("drawer").is_none());
    assert!(
        rt.accessibility_json()
            .to_string()
            .contains("cache on Studio")
    );
    let mut rt = scene("hosts-new-choice", PHONE);
    target(&rt, "new-host-studio");
    target(&rt, "new-host-oak");
    for host in ["oak", "studio"] {
        tap(&mut rt, &format!("new-host-{host}"));
        assert!(rt.find("new-session-input").is_some());
        assert!(rt.find("new-session-send").is_some());
    }
    tap(&mut rt, "new-session-input");
    key(&mut rt, Key::Text("Start on studio".into()));
    tap(&mut rt, "new-session-send");
    assert_eq!(rt.state.model.selected().unwrap().title, "New session");
    assert!(rt.find("drawer").is_none());
}
