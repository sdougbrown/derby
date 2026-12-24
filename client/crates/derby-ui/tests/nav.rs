use derby_theme::{Accent, Appearance, Density, FontSize, Scheme};
use derby_ui::{AppearanceStore, SCENES, State, app, model::ActiveView};
use rune::{Env, Runtime, TouchPhase};
use serde_json::Value;

type Ui = Runtime<State>;
const PHONE: (f32, f32) = (390.0, 844.0);
const DESKTOP: (f32, f32) = (1280.0, 800.0);

fn scene(name: &str, size: (f32, f32)) -> Ui {
    let mut state = State::default();
    SCENES.iter().find(|(n, _)| *n == name).unwrap().1(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime(size, Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}

fn click(rt: &mut Ui, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}

fn tap_at(rt: &mut Ui, x: f32, y: f32) {
    let at = rt.clock();
    rt.touch(1, TouchPhase::Started, x, y, at);
    rt.touch(1, TouchPhase::Ended, x, y, at + 0.05);
    rt.frame(0.3);
}

fn tap(rt: &mut Ui, key: &str) {
    let [_, _, w, h] = rt
        .presented(key)
        .unwrap_or_else(|| panic!("missing {key}"))
        .0;
    assert!(w >= 44.0 && h >= 44.0, "{key}: {w} x {h}");
    let (x, y) = rt.find(key).unwrap();
    tap_at(rt, x, y);
}

fn contains(rt: &Ui, needle: &str) -> bool {
    rt.accessibility_json().to_string().contains(needle)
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

fn node_text(rt: &Ui, key: &str) -> String {
    node(&rt.accessibility_json(), key)
        .unwrap_or_else(|| panic!("missing node {key}"))
        .to_string()
}

fn pick_at(rt: &mut Ui, key: &str, fraction: f32) {
    let [x, y, w, h] = rt
        .presented(key)
        .unwrap_or_else(|| panic!("missing {key}"))
        .0;
    rt.pointer_down(x + w * fraction, y + h / 2.0);
    rt.pointer_up(x + w * fraction, y + h / 2.0);
    rt.frame(0.3);
}

#[test]
fn right_nav_rail_switches_top_level_views() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert!(rt.find("nav-rail").is_some());
    for key in [
        "nav-sessions",
        "nav-overview",
        "nav-work",
        "nav-nodes",
        "nav-new",
    ] {
        let [x, _, w, h] = rt
            .presented(key)
            .unwrap_or_else(|| panic!("missing {key}"))
            .0;
        assert!(x >= DESKTOP.0 - 52.0 - 0.5, "{key}: {x}");
        assert!(w > 0.0 && h > 0.0, "{key}: {w} x {h}");
    }
    click(&mut rt, "nav-work");
    assert_eq!(rt.state.model.view(), ActiveView::Work);
    assert_eq!(rt.state.model.work_project().unwrap().id, "atlas");
    assert!(rt.find("tab-overview").is_some());

    click(&mut rt, "nav-overview");
    assert_eq!(rt.state.model.view(), ActiveView::Overview);
    assert!(contains(&rt, "Avenor overview is unavailable on this host"));

    click(&mut rt, "nav-nodes");
    assert_eq!(rt.state.model.view(), ActiveView::Nodes);
    assert!(rt.find("Color scheme").is_some());
    assert!(rt.find("Accent").is_some());
    assert!(rt.find("Density").is_some());
    assert!(rt.find("Font size").is_some());
    assert!(rt.find("appearance").is_some());

    click(&mut rt, "nav-new");
    assert_eq!(rt.state.model.view(), ActiveView::NewSession);
    assert!(rt.find("new-session-input").is_some());
    assert!(rt.find("new-session-send").is_some());
    assert!(rt.find("new-location").is_some());
    assert!(rt.find("new").is_none());

    click(&mut rt, "nav-sessions");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert_eq!(rt.state.model.selected().unwrap().id, "b");
}

#[test]
fn nav_new_pins_to_bottom_of_desktop_rail() {
    let rt = scene("sidebar-selected", DESKTOP);
    let [_, nodes_y, _, nodes_h] = rt.presented("nav-nodes").unwrap().0;
    let [_, new_y, _, new_h] = rt.presented("nav-new").unwrap().0;
    assert!(new_y > 650.0, "nav-new y {new_y} stays near the bottom");
    assert!(
        new_y > nodes_y + nodes_h,
        "nav-new {new_y} sits below nav-nodes {}",
        nodes_y + nodes_h
    );
    assert!(new_y + new_h <= DESKTOP.1, "nav-new fits in the window");
}

#[test]
fn empty_work_view_offers_add_folder_and_overview_shows_attention() {
    let mut rt = scene("sidebar-empty", DESKTOP);
    click(&mut rt, "nav-work");
    assert_eq!(rt.state.model.view(), ActiveView::Work);
    assert!(contains(&rt, "No projects yet"));
    assert!(rt.find("add-folder").is_some());

    let mut rt = scene("overview-attention", DESKTOP);
    assert_eq!(rt.state.model.view(), ActiveView::Overview);
    assert!(rt.find("overview-tab-attention").is_some());
    assert!(rt.find("nav-overview-attention").is_some());
    click(&mut rt, "nav-sessions");
    click(&mut rt, "nav-overview");
    assert_eq!(rt.state.model.view(), ActiveView::Overview);
    assert!(rt.find("overview-refresh").is_some());
    assert!(!contains(
        &rt,
        "Avenor overview is unavailable on this host"
    ));

    let rt = scene("transcript-permission-ask", DESKTOP);
    assert!(rt.find("nav-overview-attention").is_some());
}

#[test]
fn compact_bottom_nav_switches_views_and_opens_the_sessions_drawer() {
    let mut rt = scene("sidebar-selected", PHONE);
    assert!(rt.find("nav-rail").is_none());
    assert!(rt.find("nav-bottom").is_some());
    let [_, by, _, bh] = rt.presented("nav-bottom").unwrap().0;
    assert!(by + bh <= PHONE.1 && bh >= 55.0);
    for key in [
        "nav-sessions",
        "nav-overview",
        "nav-work",
        "nav-nodes",
        "nav-new",
    ] {
        let [_, _, w, h] = rt
            .presented(key)
            .unwrap_or_else(|| panic!("missing {key}"))
            .0;
        assert!(w >= 44.0 && h >= 44.0, "{key}: {w} x {h}");
    }
    tap(&mut rt, "nav-sessions");
    assert!(rt.find("drawer").is_some());
    tap(&mut rt, "close-sessions");
    assert!(rt.find("drawer").is_none());

    tap(&mut rt, "nav-nodes");
    assert_eq!(rt.state.model.view(), ActiveView::Nodes);
    assert!(rt.find("Color scheme").is_some());

    tap(&mut rt, "nav-new");
    assert_eq!(rt.state.model.view(), ActiveView::NewSession);
    assert!(rt.find("new-session-input").is_some());

    tap(&mut rt, "nav-work");
    assert_eq!(rt.state.model.view(), ActiveView::Work);
    assert!(rt.find("tab-overview").is_some());

    tap(&mut rt, "nav-sessions");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert_eq!(rt.state.model.selected().unwrap().id, "b");
    assert!(rt.find("drawer").is_none());
}

#[test]
fn sidebar_status_indicators_track_running_waiting_errored_and_live() {
    let rt = scene("composer-working", DESKTOP);
    assert!(node_text(&rt, "status-b").contains("Working"));

    let rt = scene("transcript-permission-ask", DESKTOP);
    let waiting = node_text(&rt, "status-b");
    assert!(waiting.contains("Waiting"), "{waiting}");

    let rt = scene("transcript-tools", DESKTOP);
    let errored = node_text(&rt, "status-b");
    assert!(errored.contains("Errored"), "{errored}");

    let rt = scene("sidebar-terminal", DESKTOP);
    assert!(node_text(&rt, "status-b").contains("Working"));
    let idle = node_text(&rt, "status-t2");
    assert!(idle.contains("Live"), "{idle}");

    let rt = scene("sidebar-projects", DESKTOP);
    assert!(rt.find("status-a").is_none());
}

#[test]
fn sidebar_expands_nested_sub_threads_and_opens_the_run_inspector() {
    let mut rt = scene("transcript-avenor-runs", DESKTOP);
    assert!(rt.find("toggle-thread-b").is_some());
    for run in [
        "rt-audit",
        "rt-storage",
        "rt-schema",
        "rt-routes",
        "rt-import",
    ] {
        assert!(
            rt.find(&format!("subrun-b-{run}")).is_none(),
            "{run} starts collapsed"
        );
    }
    click(&mut rt, "toggle-thread-b");
    assert!(rt.find("session-b").is_some());
    for run in [
        "rt-audit",
        "rt-storage",
        "rt-schema",
        "rt-routes",
        "rt-import",
    ] {
        assert!(
            rt.find(&format!("subrun-b-{run}")).is_some(),
            "missing {run}"
        );
    }
    let storage = node_text(&rt, "subrun-b-rt-storage");
    assert!(storage.contains("Storage audit"), "{storage}");
    assert!(storage.contains("needs permission"), "{storage}");
    let routes = node_text(&rt, "subrun-b-rt-routes");
    assert!(routes.contains("Route comparison"), "{routes}");

    click(&mut rt, "toggle-thread-b");
    assert!(rt.find("subrun-b-rt-audit").is_none());
    click(&mut rt, "toggle-thread-b");
    assert!(rt.find("subrun-b-rt-audit").is_some());

    click(&mut rt, "session-a");
    assert_eq!(rt.state.model.selected().unwrap().id, "a");
    click(&mut rt, "subrun-b-rt-audit");
    assert_eq!(rt.state.model.selected().unwrap().id, "b");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert!(rt.find("run-inspector").is_some());
    assert!(contains(&rt, "Cache audit"));
}

#[test]
fn nodes_view_edits_and_persists_appearance() {
    let dir = tempfile::tempdir().unwrap();
    let store = || AppearanceStore::new(dir.path().join("appearance.json"));
    let mut rt = app()
        .with_state(State::with_store(store()))
        .headless_runtime(DESKTOP, Env::new(true, 1.0));
    rt.frame(0.0);
    click(&mut rt, "nav-nodes");
    pick_at(&mut rt, "Color scheme", 0.84);
    pick_at(&mut rt, "Accent", 0.875);
    pick_at(&mut rt, "Density", 0.75);
    pick_at(&mut rt, "Font size", 0.84);
    let chosen = Appearance {
        scheme: Scheme::Light,
        accent: Accent::Crimson,
        density: Density::Compact,
        font_size: FontSize::Large,
    };
    assert_eq!(rt.state.appearance(), chosen);
    assert_eq!(State::with_store(store()).appearance(), chosen);
}

#[test]
fn nodes_view_reports_an_appearance_save_failure() {
    let dir = tempfile::tempdir().unwrap();
    let blocker = dir.path().join("blocker");
    std::fs::write(&blocker, b"file").unwrap();
    let store = AppearanceStore::new(blocker.join("appearance.json"));
    let mut rt = app()
        .with_state(State::with_store(store))
        .headless_runtime(DESKTOP, Env::new(true, 1.0));
    rt.frame(0.0);
    click(&mut rt, "nav-nodes");
    pick_at(&mut rt, "Color scheme", 0.84);
    assert!(rt.find("silks-error").is_some());
    assert!(contains(&rt, "Could not save appearance"));
}
