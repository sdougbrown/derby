use derby_theme::{Accent, Appearance, Density, FontSize, Scheme};
use derby_ui::{
    AppearanceStore, State, app,
    model::{Mode, Model, Session},
};
use rune::{Env, Key, KeyEvent, Runtime};
use serde_json::Value;

fn runtime() -> Runtime<State> {
    let mut rt = app().headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}

fn click(rt: &mut Runtime<State>, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("cannot find {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}
fn key(rt: &mut Runtime<State>, key: Key) {
    rt.key(KeyEvent::from(key));
    rt.frame(0.3);
}
fn focused(node: &Value) -> Option<&str> {
    if node["states"]
        .as_array()
        .is_some_and(|s| s.iter().any(|v| v == "focused"))
    {
        return node["key"].as_str();
    }
    node["children"].as_array()?.iter().find_map(focused)
}
fn focus(rt: &Runtime<State>, key: &str) {
    assert_eq!(focused(&rt.accessibility_json()), Some(key));
}
fn contains(rt: &Runtime<State>, needle: &str) -> bool {
    rt.accessibility_json().to_string().contains(needle)
}

fn start_new_session(rt: &mut Runtime<State>, prompt: &str) {
    click(rt, "new-session-input");
    key(rt, Key::Text(prompt.into()));
    click(rt, "new-session-send");
}

fn pick_at(rt: &mut Runtime<State>, key: &str, fraction: f32) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("cannot find {key}"));
    let [rx, ry, w, h] = rt.presented(key).unwrap().0;
    let _ = (x, y);
    let x = rx + w * fraction;
    let y = ry + h * 0.5;
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}

#[test]
fn silks_edits_in_the_nodes_view_and_persists_across_restart() {
    let dir = tempfile::tempdir().unwrap();
    let store = || AppearanceStore::new(dir.path().join("appearance.json"));
    let mut rt = app()
        .with_state(State::with_store(store()))
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    let before = rt.state.appearance().kit(true);
    let row_y = rt.find("session-b").unwrap().1;
    click(&mut rt, "nav-nodes");
    assert!(rt.find("Color scheme").is_some());
    assert!(rt.find("appearance").is_some());
    pick_at(&mut rt, "Color scheme", 0.84);
    let light = rt.state.appearance().kit(true);
    assert!(!light.dark);
    pick_at(&mut rt, "Accent", 0.875);
    assert_ne!(
        rt.state.appearance().kit(true).c.bg_accent,
        light.c.bg_accent
    );
    pick_at(&mut rt, "Density", 0.75);
    pick_at(&mut rt, "Font size", 0.84);
    let chosen = Appearance {
        scheme: Scheme::Light,
        accent: Accent::Crimson,
        density: Density::Compact,
        font_size: FontSize::Large,
    };
    assert_eq!(rt.state.appearance(), chosen);
    assert!(chosen.kit(true).ty.body.size > before.ty.body.size);
    assert_eq!(State::with_store(store()).appearance(), chosen);
    click(&mut rt, "nav-sessions");
    assert!(rt.find("session-b").unwrap().1 < row_y);
    assert_eq!(rt.state.appearance(), chosen);
}

#[test]
fn keyboard_menu_returns_focus_or_hands_it_to_the_action() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    key(&mut rt, Key::Function(6));
    focus(&rt, "session-actions");
    key(&mut rt, Key::Enter);
    focus(&rt, "start-rename");
    key(&mut rt, Key::Down);
    focus(&rt, "bind");
    key(&mut rt, Key::Escape);
    focus(&rt, "session-actions");
    key(&mut rt, Key::Enter);
    key(&mut rt, Key::End);
    focus(&rt, "delete");
    key(&mut rt, Key::Enter);
    assert_eq!(rt.state.model.mode(), Mode::Delete);
    focus(&rt, "cancel");
}

#[test]
fn row_menu_targets_that_session_and_dismisses_outside() {
    let mut rt = runtime();
    click(&mut rt, "session-a");
    let (x, y) = rt.find("session-c").unwrap();
    rt.secondary_down(x, y);
    rt.secondary_up(x, y);
    rt.frame(0.3);
    assert_eq!(rt.state.model.selected().unwrap().id, "c");
    focus(&rt, "start-rename");
    rt.pointer_down(750.0, 400.0);
    rt.pointer_up(750.0, 400.0);
    rt.frame(0.3);
    assert!(rt.find("actions-menu").is_none());
    focus(&rt, "session-c");
}

#[test]
fn select_and_move_by_keyboard() {
    let mut rt = runtime();
    click(&mut rt, "session-a");
    assert_eq!(rt.state.model.selected().unwrap().id, "a");
    key(&mut rt, Key::Down);
    assert_eq!(rt.state.model.selected().unwrap().id, "b");
    focus(&rt, "session-b");
}

#[test]
fn filter_and_collapse_preserve_the_open_session() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    click(&mut rt, "project-atlas");
    assert!(rt.find("session-b").is_none());
    assert_eq!(rt.state.model.selected().unwrap().id, "b");
    key(&mut rt, Key::Function(6));
    focus(&rt, "session-actions");
    click(&mut rt, "open-filter");
    focus(&rt, "input");
    key(&mut rt, Key::Text("SQL".into()));
    assert!(rt.find("session-d").is_none());
    assert!(rt.find("session-e").is_some());
}

#[test]
fn jump_across_unmounted_sessions() {
    let mut rt = runtime();
    let (_, load) = derby_ui::SCENES
        .iter()
        .find(|(name, _)| *name == "sidebar-long-list")
        .unwrap();
    rt.update(|s, _| load(s));
    rt.frame(0.3);
    assert!(rt.find("session-run-9999").is_none());
    click(&mut rt, "session-a");
    key(&mut rt, Key::End);
    rt.frame(0.3);
    focus(&rt, "session-h");
    assert!(rt.find("session-run-9999").is_some());
    key(&mut rt, Key::Home);
    rt.frame(0.3);
    focus(&rt, "session-a");
}

#[test]
fn rename_and_restore_focus() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    key(&mut rt, Key::Function(2));
    focus(&rt, "rename");
    key(&mut rt, Key::Text("Migration".into()));
    key(&mut rt, Key::Enter);
    assert_eq!(rt.state.model.selected().unwrap().title, "Migration");
    focus(&rt, "session-b");
}

#[test]
fn cancel_then_confirm_delete() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    key(&mut rt, Key::Delete);
    assert_eq!(rt.state.model.mode(), Mode::Delete);
    key(&mut rt, Key::Escape);
    assert!(rt.state.model.session("b").is_some());
    focus(&rt, "session-b");
    click(&mut rt, "session-actions");
    click(&mut rt, "delete");
    click(&mut rt, "confirm-delete");
    assert!(rt.state.model.session("b").is_none());
    focus(&rt, "open-filter");
}

#[test]
fn kill_stops_generation_without_hiding_the_session() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    rt.update(|s, _| {
        s.model.transcript_mut("b").unwrap().append("working");
    });
    rt.frame(0.3);
    assert!(rt.state.model.working());
    click(&mut rt, "session-actions");
    click(&mut rt, "kill");
    assert!(rt.state.model.session("b").is_some());
    assert!(rt.state.model.selected().is_some_and(|s| s.id == "b"));
    assert!(!rt.state.model.working());
}

#[test]
fn bind_and_fork_unbound_session() {
    let mut rt = runtime();
    click(&mut rt, "session-g");
    click(&mut rt, "session-actions");
    click(&mut rt, "bind");
    assert_eq!(rt.state.model.mode(), Mode::Bind);
    click(&mut rt, "bind-atlas");
    assert_eq!(
        rt.state.model.selected().unwrap().project_id.as_deref(),
        Some("atlas")
    );
    focus(&rt, "session-g");
    click(&mut rt, "session-actions");
    click(&mut rt, "fork");
    let fork = rt.state.model.selected().unwrap();
    assert_ne!(fork.id, "g");
    assert_eq!(fork.project_id.as_deref(), Some("atlas"));
}

#[test]
fn work_heading_tabs_and_project_menu_by_keyboard() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    key(&mut rt, Key::Left);
    focus(&rt, "work-atlas");
    key(&mut rt, Key::Enter);
    focus(&rt, "tab-overview");
    key(&mut rt, Key::Right);
    focus(&rt, "tab-ledger");
    assert!(rt.find("ledger-2026-12-14").is_some());
    click(&mut rt, "project-actions-quarry");
    focus(&rt, "open-work");
    key(&mut rt, Key::Down);
    focus(&rt, "toggle-project");
    key(&mut rt, Key::Escape);
    focus(&rt, "project-actions-quarry");
    key(&mut rt, Key::Enter);
    key(&mut rt, Key::End);
    key(&mut rt, Key::Enter);
    assert_eq!(
        rt.state.model.view(),
        derby_ui::model::ActiveView::NewSession
    );
    start_new_session(&mut rt, "Work on quarry");
    assert_eq!(
        rt.state.model.selected().unwrap().project_id.as_deref(),
        Some("quarry")
    );
    click(&mut rt, "work-atlas");
    assert!(rt.find("ledger-2026-12-14").is_some());
    click(&mut rt, "back-sessions");
    assert_eq!(
        rt.state.model.selected().unwrap().project_id.as_deref(),
        Some("atlas")
    );
}

#[test]
fn work_tables_follow_silks() {
    let mut rt = runtime();
    click(&mut rt, "work-atlas");
    click(&mut rt, "tab-tasks");
    let row_height = rt.presented("task-t0").unwrap().0[3];
    let title_width = rt.presented("tab-automations").unwrap().0[2];
    click(&mut rt, "nav-nodes");
    pick_at(&mut rt, "Color scheme", 0.84);
    pick_at(&mut rt, "Accent", 0.875);
    pick_at(&mut rt, "Density", 0.75);
    pick_at(&mut rt, "Font size", 0.84);
    click(&mut rt, "nav-work");
    assert!(rt.presented("task-t0").unwrap().0[3] < row_height);
    assert!(rt.presented("tab-automations").unwrap().0[2] > title_width);
    assert_eq!(rt.state.appearance().scheme, Scheme::Light);
    assert_eq!(rt.state.appearance().accent, Accent::Crimson);
}

#[test]
fn opening_a_project_selects_it_as_the_new_session_location() {
    let mut rt = runtime();
    click(&mut rt, "work-atlas");
    click(&mut rt, "nav-new");
    start_new_session(&mut rt, "Work on atlas");
    assert_eq!(
        rt.state.model.selected().unwrap().project_id.as_deref(),
        Some("atlas")
    );
    click(&mut rt, "work-quarry");
    click(&mut rt, "nav-new");
    start_new_session(&mut rt, "Work on quarry");
    assert_eq!(
        rt.state.model.selected().unwrap().project_id.as_deref(),
        Some("quarry")
    );
    click(&mut rt, "work-tide");
    click(&mut rt, "nav-new");
    click(&mut rt, "new-location");
    click(&mut rt, "location-isolated");
    assert!(contains(&rt, "Isolated workspace"));
}

#[test]
fn new_session_opens_without_creating_and_picks_poo_model_and_reasoning() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    click(&mut rt, "nav-new");
    assert_eq!(
        rt.state.model.view(),
        derby_ui::model::ActiveView::NewSession
    );
    assert!(rt.find("new-model-picker").is_some());
    assert!(rt.find("new-model-popover").is_none());
    click(&mut rt, "new-model-picker");
    assert!(rt.find("new-model-popover").is_some());
    assert!(rt.find("new-model-option-default").is_some());
    click(&mut rt, "new-model-search");
    key(&mut rt, Key::Text("flash".into()));
    assert!(rt.find("new-model-option-deepseek-v4.1-flash").is_some());
    assert!(rt.find("new-model-option-claude-sonnet").is_none());
    click(&mut rt, "new-model-option-deepseek-v4.1-flash");
    assert!(rt.find("new-model-popover").is_none());
    assert!(contains(&rt, "deepseek-v4.1-flash"));
    assert!(rt.find("new-reasoning-choice").is_some());
    click(&mut rt, "new-reasoning-high");
    // Selecting setup controls must not create a session.
    assert!(rt.state.model.selected().is_none());
    click(&mut rt, "nav-sessions");
    assert_eq!(rt.state.model.selected().unwrap().id, "b");
}

#[test]
fn new_session_enter_sends_and_shift_enter_adds_a_line() {
    let mut rt = runtime();
    click(&mut rt, "nav-new");
    click(&mut rt, "new-session-input");
    key(&mut rt, Key::Text("First line".into()));
    let mut shift = KeyEvent::from(Key::Enter);
    shift.mods.shift = true;
    rt.key(shift);
    rt.frame(0.3);
    key(&mut rt, Key::Text("Second line".into()));
    assert_eq!(
        rt.state.model.view(),
        derby_ui::model::ActiveView::NewSession
    );
    assert!(rt.state.model.selected().is_none());
    key(&mut rt, Key::Enter);
    let session = rt.state.model.selected().unwrap();
    assert_ne!(session.id, "b");
    assert!(matches!(
        rt.state
            .model
            .transcript(&session.id)
            .unwrap()
            .entries
            .first(),
        Some(derby_ui::transcript::Entry::User(text)) if text == "First line\nSecond line"
    ));
}

#[test]
fn new_session_sends_first_prompt_and_creates_only_on_send() {
    let mut rt = runtime();
    click(&mut rt, "session-b");
    click(&mut rt, "nav-new");
    assert!(rt.state.model.requests.is_empty());
    start_new_session(&mut rt, "Start a fresh session");
    assert_eq!(rt.state.model.view(), derby_ui::model::ActiveView::Session);
    let session = rt.state.model.selected().unwrap();
    assert_ne!(session.id, "b");
    assert_eq!(session.title, "New session");
    let transcript = rt.state.model.transcript(&session.id).unwrap();
    assert!(matches!(
        transcript.entries.first(),
        Some(derby_ui::transcript::Entry::User(text)) if text == "Start a fresh session"
    ));
}

#[test]
fn filter_pane_opens_under_the_sidebar_header() {
    let mut rt = runtime();
    let closed = rt.presented("session-b").unwrap().0[1];
    click(&mut rt, "open-filter");
    let open = rt.presented("session-b").unwrap().0[1];
    assert!(open > closed, "{open} !> {closed}");
    let input = rt.presented("input").unwrap().0;
    assert!(input[1] < open, "{input:?} not above {open}");
    assert!(input[1] > 0.0);
    click(&mut rt, "open-filter");
    assert!(rt.find("input").is_none());
    assert_eq!(rt.presented("session-b").unwrap().0[1], closed);
}

#[test]
fn harness_choice_hidden_without_capability() {
    let mut rt = runtime();
    click(&mut rt, "nav-new");
    assert!(rt.find("harness-choice").is_none());
    assert!(rt.find("harness-poo").is_none());
    assert!(rt.find("harness-agy").is_none());
    assert!(rt.find("harness-model").is_none());
}

#[test]
fn sidebar_labels_non_poo_harness() {
    let mut rt = runtime();
    let (_, load) = derby_ui::SCENES
        .iter()
        .find(|(name, _)| *name == "sidebar-harness")
        .unwrap();
    rt.update(|s, _| load(s));
    rt.frame(0.3);
    assert!(rt.find("harness-label-a").is_some());
    assert!(rt.find("harness-label-b").is_none());
    assert!(contains(&rt, "agy"));
    let (_, load) = derby_ui::SCENES
        .iter()
        .find(|(name, _)| *name == "sidebar-harness-placement")
        .unwrap();
    rt.update(|s, _| load(s));
    rt.frame(0.3);
    assert!(contains(&rt, "agy · sandbox"));
}

fn element_disabled(rt: &Runtime<State>, key: &str) -> bool {
    rt.elements()
        .into_iter()
        .find(|el| el.key.as_deref() == Some(key))
        .unwrap_or_else(|| panic!("missing {key}"))
        .disabled
}

#[test]
fn placement_choice_hidden_without_placements() {
    let mut rt = runtime();
    let (_, load) = derby_ui::SCENES
        .iter()
        .find(|(name, _)| *name == "new-session-harness")
        .unwrap();
    rt.update(|s, _| load(s));
    rt.frame(0.3);
    click(&mut rt, "nav-new");
    assert!(rt.find("placement-choice").is_none());
    assert!(rt.find("placement-local").is_none());
    let (_, load) = derby_ui::SCENES
        .iter()
        .find(|(name, _)| *name == "new-session-empty-placements")
        .unwrap();
    rt.update(|s, _| load(s));
    rt.frame(0.3);
    assert!(rt.find("placement-choice").is_none());
}

#[test]
fn stale_placements_disable_choice() {
    let mut rt = runtime();
    let (_, load) = derby_ui::SCENES
        .iter()
        .find(|(name, _)| *name == "new-session-placement-stale")
        .unwrap();
    rt.update(|s, _| load(s));
    rt.frame(0.3);
    click(&mut rt, "nav-new");
    assert!(rt.find("placement-choice").is_some());
    for key in ["placement-local", "placement-sandbox", "placement-plain"] {
        assert!(element_disabled(&rt, key), "{key} is enabled while stale");
    }
    assert!(rt.find("placement-stale").is_some());
    assert!(contains(&rt, "Policy changed"));
    assert!(contains(&rt, "Paddock"));
    let (x, y) = rt.find("placement-sandbox").unwrap();
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
    assert_eq!(rt.state.model.new_placement(), "");
}

fn harness_runtime() -> Runtime<State> {
    let mut state = State::default();
    derby_ui::harness_scene(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}

#[test]
fn claude_new_session_shows_aliases_reasoning_placement_and_custom_model() {
    let mut rt = harness_runtime();
    click(&mut rt, "nav-new");
    click(&mut rt, "harness-claude");
    assert_eq!(rt.state.model.new_harness(), "claude");
    assert!(rt.find("harness-model").is_none());
    assert!(rt.find("new-model-picker").is_some());
    assert!(rt.find("agy-usage").is_none());
    for key in [
        "new-reasoning-low",
        "new-reasoning-medium",
        "new-reasoning-high",
        "new-reasoning-xhigh",
        "new-reasoning-max",
    ] {
        assert!(rt.find(key).is_some(), "missing {key}");
    }
    assert!(rt.find("placement-choice").is_some());

    click(&mut rt, "new-model-picker");
    assert!(rt.find("new-model-option-sonnet").is_some());
    assert!(rt.find("new-model-option-opus").is_some());
    assert!(rt.find("new-model-option-haiku").is_some());
    assert!(rt.find("new-model-option-opusplan").is_some());
    click(&mut rt, "new-model-search");
    key(&mut rt, Key::Text("claude-opus-4-6".into()));
    assert!(rt.find("new-model-option-custom").is_some());
    assert!(contains(&rt, "claude-opus-4-6"));
    assert!(contains(&rt, "Custom model ID"));
    click(&mut rt, "new-model-option-custom");
    assert!(rt.find("new-model-popover").is_none());
    assert!(contains(&rt, "claude-opus-4-6"));
    click(&mut rt, "new-reasoning-max");
    click(&mut rt, "placement-sandbox");
    start_new_session(&mut rt, "Hello claude");
    let session = rt.state.model.selected().expect("created session");
    assert_eq!(
        session.harness,
        Some(derby_wire::derby::HarnessName::Claude)
    );
    assert_eq!(session.placement.as_deref(), Some("sandbox"));
}

#[test]
fn codex_new_session_empty_catalog_accepts_custom_model_and_reasoning() {
    let mut rt = harness_runtime();
    click(&mut rt, "nav-new");
    click(&mut rt, "harness-codex");
    assert_eq!(rt.state.model.new_harness(), "codex");
    assert!(rt.find("agy-usage").is_none());
    click(&mut rt, "new-model-picker");
    assert!(rt.find("new-model-option-default").is_some());
    assert!(rt.find("new-model-hint").is_some());
    assert!(contains(
        &rt,
        "Type any model ID to use it, or leave Default."
    ));
    click(&mut rt, "new-model-search");
    key(&mut rt, Key::Text("gpt-5.4".into()));
    assert!(rt.find("new-model-option-custom").is_some());
    assert!(contains(&rt, "gpt-5.4"));
    assert!(contains(&rt, "Custom model ID"));
    click(&mut rt, "new-model-option-custom");
    assert!(rt.find("new-model-popover").is_none());
    for key in [
        "new-reasoning-off",
        "new-reasoning-minimal",
        "new-reasoning-low",
        "new-reasoning-medium",
        "new-reasoning-high",
        "new-reasoning-xhigh",
        "new-reasoning-max",
    ] {
        assert!(rt.find(key).is_some(), "missing {key}");
    }
    click(&mut rt, "new-reasoning-xhigh");
    click(&mut rt, "placement-plain");
    start_new_session(&mut rt, "Hello codex");
    let session = rt.state.model.selected().expect("created session");
    assert_eq!(session.harness, Some(derby_wire::derby::HarnessName::Codex));
    assert_eq!(session.placement.as_deref(), Some("plain"));
}

#[test]
fn sidebar_labels_claude_and_codex_badges_and_disables_rename() {
    let mut rt = harness_runtime();
    assert!(rt.find("harness-label-a").is_some());
    assert!(rt.find("harness-label-b").is_some());
    assert!(contains(&rt, "claude"));
    assert!(contains(&rt, "codex"));
    click(&mut rt, "session-a");
    key(&mut rt, Key::Function(2));
    assert_eq!(rt.state.model.mode(), Mode::Browse);
}

fn plain_session(id: &str, title: &str) -> Session {
    Session {
        id: id.into(),
        title: title.into(),
        project_id: None,
        harness: None,
        placement: None,
        room_id: None,
        can_fork: false,
        working_dir: "-".into(),
        untitled: false,
        live: false,
        running: false,
        active_jobs: 0,
        active_feeds: 0,
        terminal: false,
        created_at: None,
        last_activity: None,
        worktree_id: None,
        worktree_name: None,
        worktree_gone: false,
    }
}

#[test]
fn ctrl_k_opens_sidebar_filter_and_enter_selects_the_first_match() {
    let mut rt = runtime();
    rt.key(KeyEvent {
        key: Key::Command('k'),
        mods: rune::Mods {
            ctrl: true,
            ..Default::default()
        },
    });
    rt.frame(0.3);
    assert!(rt.find("filter").is_some());
    focus(&rt, "input");
    key(&mut rt, Key::Text("SQL".into()));
    assert!(rt.find("session-d").is_none());
    assert!(rt.find("session-e").is_some());
    key(&mut rt, Key::Enter);
    assert_eq!(rt.state.model.selected().unwrap().id, "e");

    rt.key(KeyEvent {
        key: Key::Command('k'),
        mods: rune::Mods {
            cmd: true,
            ..Default::default()
        },
    });
    rt.frame(0.3);
    focus(&rt, "input");
    key(&mut rt, Key::Escape);
    assert!(rt.find("filter").is_none());
    assert!(rt.find("session-d").is_some());
}

#[test]
fn active_filter_hides_old_sessions_and_all_chip_reveals_them() {
    let now = 1_800_000_000;
    let mut old = plain_session("old", "Old idle");
    old.last_activity = Some(now - 25 * 3600);
    let mut recent = plain_session("recent", "Recent idle");
    recent.last_activity = Some(now - 3600);
    let mut state = State::default();
    state.model = Model::load(vec![], vec![old, recent], Default::default());
    state.model.set_now_secs(Some(now));
    let mut rt = app()
        .with_state(state)
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    assert!(rt.find("session-old").is_none());
    assert!(rt.find("session-recent").is_some());
    assert!(rt.find("session-filter-all").is_some());
    assert!(contains(&rt, "All (+1)"));

    click(&mut rt, "session-filter-all");
    assert!(rt.find("session-old").is_some());
    assert_eq!(rt.state.model.hidden_inactive_count(), 0);

    click(&mut rt, "session-filter-active");
    assert!(rt.find("session-old").is_none());
    assert_eq!(rt.state.model.hidden_inactive_count(), 1);
}

#[test]
fn sidebar_filter_chips_narrow_waiting_and_running_sessions() {
    let mut running = plain_session("running", "Running one");
    running.running = true;
    let mut state = State::default();
    state.model = Model::load(
        vec![],
        vec![
            plain_session("idle", "Idle one"),
            running,
            plain_session("waiting", "Waiting one"),
        ],
        Default::default(),
    );
    state
        .model
        .transcript_mut("waiting")
        .unwrap()
        .open(derby_ui::transcript::Ask {
            ask_id: "ask".into(),
            run_id: "run".into(),
            tool: "bash".into(),
            summary: "Run the tests".into(),
            related_handle: None,
            disclosure: Default::default(),
        });
    state.model.set_now_secs(Some(1000));
    let mut rt = app()
        .with_state(state)
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt.try_click("open-filter").unwrap();
    rt.frame(0.3);
    rt.try_click("session-filter-waiting").unwrap();
    rt.frame(0.3);
    assert!(rt.find("session-waiting").is_some());
    assert!(rt.find("session-running").is_none());
    assert!(rt.find("session-idle").is_none());

    rt.try_click("session-filter-running").unwrap();
    rt.frame(0.3);
    assert!(rt.find("session-running").is_some());
    assert!(rt.find("session-waiting").is_none());

    rt.try_click("session-filter-active").unwrap();
    rt.frame(0.3);
    assert!(rt.find("session-idle").is_some());
}
