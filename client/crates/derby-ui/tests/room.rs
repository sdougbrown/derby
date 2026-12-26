use derby_ui::{State, app, model::ActiveView, room_scene};
use rune::{Env, Key, KeyEvent, Mods, Runtime};

type Ui = Runtime<State>;
const ROOM_ID: &str = "rm-01ARZ3NDEKTSV4RRFFQ69G5FA0";

fn room_rt() -> Ui {
    let mut state = State::default();
    room_scene(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}

fn click(rt: &mut Ui, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}

fn key(rt: &mut Ui, key: Key) {
    rt.key(KeyEvent::from(key));
    rt.frame(0.3);
}

fn key_mods(rt: &mut Ui, key: Key, mods: Mods) {
    let mut ev = KeyEvent::from(key);
    ev.mods = mods;
    rt.key(ev);
    rt.frame(0.3);
}

fn contains(rt: &Ui, text: &str) -> bool {
    rt.accessibility_json().to_string().contains(text)
}

fn node<'a>(value: &'a serde_json::Value, key: &str) -> Option<&'a serde_json::Value> {
    if value["key"].as_str() == Some(key) {
        return Some(value);
    }
    value
        .get("children")?
        .as_array()?
        .iter()
        .find_map(|child| node(child, key))
}

fn selected(rt: &Ui, key: &str) -> bool {
    node(&rt.accessibility_json(), key)
        .and_then(|node| node["states"].as_array())
        .is_some_and(|states| {
            states
                .iter()
                .any(|state| state.as_str() == Some("selected"))
        })
}

fn disabled(rt: &Ui, key: &str) -> bool {
    node(&rt.accessibility_json(), key)
        .and_then(|node| node["states"].as_array())
        .is_some_and(|states| {
            states
                .iter()
                .any(|state| state.as_str() == Some("disabled"))
        })
}

#[test]
fn new_session_add_agent_transitions_smoothly_and_collapses_back_to_single_agent() {
    let mut rt = room_rt();
    click(&mut rt, "nav-new");
    assert_eq!(rt.state.model.view(), ActiveView::NewSession);
    // No separate Session | Room mode toggle; starts as 1 agent with + Add agent.
    assert!(rt.find("new-mode-session").is_none());
    assert!(rt.find("new-mode-room").is_none());
    assert!(rt.find("new-session-add-agent").is_some());
    assert!(rt.find("new-room-name").is_none());

    click(&mut rt, "new-session-add-agent");
    assert!(rt.find("new-room-name").is_some());
    assert!(rt.find("new-room-head-0-name").is_some());
    assert!(rt.find("new-room-head-1-name").is_some());
    assert!(selected(&rt, "new-room-head-1-harness-agy"));

    // Removing down to 1 agent collapses back to single-agent form.
    click(&mut rt, "new-room-head-1-remove");
    assert!(rt.find("new-room-name").is_none());
    assert!(rt.find("new-session-add-agent").is_some());

    // Re-adding creates default harness-named agents (`poo`, `agy`) and supports adding a 3rd.
    click(&mut rt, "new-session-add-agent");
    rt.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    rt.frame(0.3);
    click(&mut rt, "new-room-add-head");
    assert!(rt.find("new-room-head-2-name").is_some());
    click(&mut rt, "new-room-head-2-remove");
    assert!(rt.find("new-room-head-2-name").is_none());

    click(&mut rt, "new-room-head-0-model");
    assert!(rt.find("room-head-0-model-option-deepseek-v4").is_some());
    click(&mut rt, "room-head-0-model-option-deepseek-v4");
    assert!(rt.find("new-model-popover").is_none());

    click(&mut rt, "new-session-input");
    key(&mut rt, Key::Text("Plan the rollout".into()));
    rt.frame(0.3);
    assert!(
        contains(&rt, "Plan the rollout"),
        "prompt input did not receive the text"
    );
    click(&mut rt, "new-session-send");
    rt.frame(0.3);

    assert_eq!(
        rt.state.model.view(),
        ActiveView::Room,
        "multi-agent session create failed: {}",
        rt.accessibility_json()
    );
    let room_id = rt
        .state
        .model
        .selected_room_id()
        .expect("selected room")
        .to_owned();
    let watched = rt.state.model.watched_room().expect("watched room");
    assert_eq!(watched.detail.name, "Plan the rollout");
    assert_eq!(watched.detail.heads.len(), 2);
    assert_eq!(watched.detail.heads[0].name.to_string(), "poo");
    assert_eq!(
        watched.detail.heads[0].model.as_deref(),
        Some("deepseek-v4")
    );
    assert_eq!(watched.detail.heads[1].name.to_string(), "agy");
    assert_eq!(
        watched.detail.heads[1].harness,
        derby_wire::derby::HarnessName::Agy
    );
    assert!(contains(&rt, "Plan the rollout"));
    assert!(rt.find(&format!("room-{room_id}")).is_some());
}

#[test]
fn mid_session_add_agent_promotes_single_session_and_targets_original_agent() {
    let mut rt = room_rt();
    click(&mut rt, "nav-sessions");
    click(&mut rt, "session-a");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert!(rt.find("session-add-agent").is_some());
    assert!(!disabled(&rt, "session-add-agent"));

    click(&mut rt, "session-add-agent");
    assert!(rt.find("session-promote-bar").is_some());
    click(&mut rt, "session-promote-submit");
    rt.frame(0.3);

    assert_eq!(rt.state.model.view(), ActiveView::Room);
    let watched = rt.state.model.watched_room().expect("promoted room");
    assert_eq!(watched.detail.heads.len(), 2);
    // Starting target after promotion is the original agent, not All.
    assert!(selected(&rt, "room-target-poo"));
    assert!(!selected(&rt, "room-target-all"));
}

#[test]
fn sidebar_room_rows_expand_to_heads_and_jump_to_sessions_with_back_link() {
    let mut rt = room_rt();
    click(&mut rt, "nav-sessions");
    assert_eq!(rt.state.model.view(), ActiveView::Room);
    click(&mut rt, "session-a");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert!(rt.find(&format!("room-{ROOM_ID}")).is_some());
    assert!(rt.find("session-room-alpha").is_none());
    assert!(rt.find("session-room-beta").is_none());
    assert!(rt.find("session-a").is_some());
    assert!(rt.find(&format!("room-{ROOM_ID}-head-alpha")).is_none());

    click(&mut rt, &format!("room-expand-{ROOM_ID}"));
    assert!(rt.find(&format!("room-{ROOM_ID}-head-alpha")).is_some());
    assert!(rt.find(&format!("room-{ROOM_ID}-head-beta")).is_some());
    assert!(contains(&rt, "deepseek-v4"));
    click(&mut rt, &format!("room-expand-{ROOM_ID}"));
    assert!(rt.find(&format!("room-{ROOM_ID}-head-alpha")).is_none());
    click(&mut rt, &format!("room-expand-{ROOM_ID}"));

    click(&mut rt, &format!("room-{ROOM_ID}"));
    assert_eq!(rt.state.model.view(), ActiveView::Room);
    assert_eq!(rt.state.model.selected_room_id(), Some(ROOM_ID));
    assert!(rt.find("room-title").is_some());

    click(&mut rt, &format!("room-{ROOM_ID}-head-alpha"));
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert_eq!(
        rt.state.model.selected().map(|session| session.id.as_str()),
        Some("room-alpha")
    );
    assert!(rt.find("back-to-room").is_some());
    assert!(contains(&rt, "← Rollout room"));
    click(&mut rt, "back-to-room");
    assert_eq!(rt.state.model.view(), ActiveView::Room);
    assert_eq!(rt.state.model.selected_room_id(), Some(ROOM_ID));

    // Header Agents popover jumps to an underlying agent session.
    click(&mut rt, "room-agents-trigger");
    assert!(rt.find("room-agents-popover").is_some());
    click(&mut rt, "room-agent-open-beta");
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert_eq!(
        rt.state.model.selected().map(|session| session.id.as_str()),
        Some("room-beta")
    );
    click(&mut rt, "back-to-room");
    assert_eq!(rt.state.model.view(), ActiveView::Room);
}

#[test]
fn room_pane_renders_events_streams_permissions_and_drives_unified_composer() {
    let mut rt = room_rt();
    assert_eq!(rt.state.model.view(), ActiveView::Room);
    assert!(contains(&rt, "Rollout room"));
    assert!(contains(&rt, "Plan the rollout for the new cache."));
    assert!(contains(&rt, "I’ll inspect the build first."));
    assert!(contains(&rt, "please review the plan."));
    assert!(contains(&rt, "ask-peer"));
    assert!(contains(&rt, "round 1 · react"));
    assert!(contains(&rt, "@beta"));
    assert!(
        !rt.accessibility_json().to_string().contains("<|room:"),
        "raw room tokens leaked"
    );
    // Roster strip is replaced by target chips inside the composer.
    assert!(rt.find("roster-strip").is_none());
    assert!(rt.find("room-targets").is_some());
    assert!(rt.find("room-stream-alpha").is_some());
    assert!(contains(&rt, "Running the test suite…"));
    assert!(rt.find("room-stream-alpha-tool").is_some());
    assert!(rt.find("room-permission-ask-1").is_some());
    assert!(rt.find("room-permission-ask-1-allow").is_some());
    assert!(rt.find("room-permission-ask-1-deny").is_some());

    // Target selection persists across messages; Alt+Down cycles target.
    assert!(selected(&rt, "room-target-all"));
    click(&mut rt, "room-target-alpha");
    assert!(selected(&rt, "room-target-alpha"));
    assert!(!selected(&rt, "room-target-all"));

    click(&mut rt, "room-input");
    key(&mut rt, Key::Text("Check the routes now".into()));
    rt.frame(0.3);
    click(&mut rt, "room-send");
    rt.frame(0.3);
    assert!(contains(&rt, "Check the routes now"));
    assert!(
        rt.accessibility_json().to_string().contains("@alpha"),
        "targeted message did not render its target pill"
    );
    // Persisted target stays on alpha after sending.
    assert!(selected(&rt, "room-target-alpha"));

    // Typing `@be` opens unified completion popover and Tab completes `@beta `,
    // auto-retargeting without mutating persisted target.
    click(&mut rt, "room-input");
    key(&mut rt, Key::Text("@be".into()));
    rt.frame(0.3);
    assert!(rt.find("completion-option-@beta").is_some());
    key(&mut rt, Key::Tab);
    assert!(contains(&rt, "@beta"));
    assert!(selected(&rt, "room-target-beta"));
    // Clicking alpha overrides the typed @beta via skipped_mentions.
    click(&mut rt, "room-target-alpha");
    assert!(selected(&rt, "room-target-alpha"));
    // Clear draft via Ctrl+A + Backspace so Stop button appears for working alpha.
    click(&mut rt, "room-input");
    key_mods(&mut rt, Key::Command('a'), Mods::CTRL);
    key(&mut rt, Key::Backspace);

    // Alt+Up cycles back to All.
    click(&mut rt, "room-input");
    key_mods(&mut rt, Key::Up, Mods::ALT);
    assert!(selected(&rt, "room-target-all"));

    // Empty draft with working alpha and All selected shows Stop all.
    assert!(rt.find("room-stop").is_some());
    assert!(contains(&rt, "Stop all"));
    // Esc on All does NOT abort all.
    click(&mut rt, "room-input");
    key(&mut rt, Key::Escape);
    assert!(rt.find("room-stop").is_some());

    // Add agent works even while alpha is working!
    click(&mut rt, "room-add-head");
    rt.frame(1.0);
    assert!(rt.find("room-add-head-bar").is_some());
    click(&mut rt, "room-add-head-name");
    key_mods(&mut rt, Key::Command('a'), Mods::CTRL);
    key(&mut rt, Key::Backspace);
    key(&mut rt, Key::Text("gamma".into()));
    click(&mut rt, "room-add-head-submit");
    rt.frame(0.3);
    let head_names: Vec<String> = rt
        .state
        .model
        .watched_room()
        .unwrap()
        .detail
        .heads
        .iter()
        .map(|h| h.name.to_string())
        .collect();
    assert_eq!(head_names.len(), 3, "heads: {head_names:?}");
    assert!(
        contains(&rt, "gamma"),
        "expected gamma in room UI; heads={head_names:?}"
    );

    // Stop alpha alone via Esc when alpha is targeted.
    click(&mut rt, "room-target-alpha");
    click(&mut rt, "room-input");
    key(&mut rt, Key::Escape);
    assert!(rt.find("room-stop").is_none());

    // Answer permission so beta becomes idle, then remove gamma via Agents popover.
    click(&mut rt, "room-permission-ask-1-allow");
    rt.frame(0.3);
    assert!(rt.find("room-permission-ask-1").is_none());

    click(&mut rt, "room-agents-trigger");
    assert!(rt.find("room-agents-popover").is_some());
    click(&mut rt, "room-agent-remove-gamma");
    assert_eq!(rt.state.model.watched_room().unwrap().detail.heads.len(), 2);
    // Remove beta down to 1 agent: target chip row disappears cleanly.
    click(&mut rt, "room-agent-remove-beta");
    assert_eq!(rt.state.model.watched_room().unwrap().detail.heads.len(), 1);
    assert!(rt.find("room-targets").is_none());
    // Close Agents popover before deleting.
    click(&mut rt, "room-agents-trigger");

    click(&mut rt, "room-actions");
    click(&mut rt, "room-delete");
    assert!(rt.find("room-delete-confirm").is_some());
    click(&mut rt, "room-delete-cancel");
    assert!(rt.find("room-delete-confirm").is_none());
    click(&mut rt, "room-actions");
    click(&mut rt, "room-delete");
    click(&mut rt, "room-delete-confirm");
    rt.frame(0.3);
    assert_eq!(rt.state.model.view(), ActiveView::Session);
    assert!(rt.find(&format!("room-{ROOM_ID}")).is_none());
    assert!(rt.find("session-room-alpha").is_some());
    assert!(rt.find("session-room-beta").is_some());
}

#[test]
fn room_permission_deny_answers_and_removes_the_card() {
    let mut rt = room_rt();
    assert!(rt.find("room-permission-ask-1-deny").is_some());
    click(&mut rt, "room-permission-ask-1-deny");
    assert!(rt.find("room-permission-ask-1").is_none());
    assert!(contains(&rt, "Permission deny for beta: bash"));
}

fn harness_rt() -> Ui {
    let mut state = State::default();
    derby_ui::harness_scene(&mut state);
    let mut rt = app()
        .with_state(state)
        .headless_runtime((1280.0, 800.0), Env::new(true, 1.0));
    rt.frame(0.0);
    rt
}

#[test]
fn new_room_with_claude_and_codex_heads_passes_model_reasoning_and_placement() {
    let mut rt = harness_rt();
    click(&mut rt, "nav-new");
    click(&mut rt, "new-session-add-agent");

    click(&mut rt, "new-room-head-0-harness-claude");
    click(&mut rt, "new-room-head-0-model");
    click(&mut rt, "new-model-search");
    key(&mut rt, Key::Text("claude-opus-4-6".into()));
    assert!(rt.find("room-head-0-model-option-custom").is_some());
    click(&mut rt, "room-head-0-model-option-custom");
    rt.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    rt.frame(0.3);
    click(&mut rt, "new-room-head-0-reasoning-max");
    click(&mut rt, "new-room-head-0-placement-sandbox");

    rt.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    rt.frame(0.3);
    click(&mut rt, "new-room-head-1-harness-codex");
    click(&mut rt, "new-room-head-1-model");
    click(&mut rt, "new-model-search");
    key(&mut rt, Key::Text("gpt-5.4".into()));
    assert!(rt.find("room-head-1-model-option-custom").is_some());
    click(&mut rt, "room-head-1-model-option-custom");
    rt.update(|_, tx| tx.scroll_to_instant("new-session-scroll", 0.0, 1000.0));
    rt.frame(0.3);
    click(&mut rt, "new-room-head-1-reasoning-xhigh");
    click(&mut rt, "new-room-head-1-placement-plain");

    click(&mut rt, "new-session-input");
    key(&mut rt, Key::Text("Plan the rollout".into()));
    rt.frame(0.3);
    click(&mut rt, "new-session-send");
    rt.frame(0.3);

    let watched = rt.state.model.watched_room().expect("watched room");
    assert_eq!(watched.detail.heads.len(), 2);
    let claude = &watched.detail.heads[0];
    assert_eq!(claude.name.to_string(), "claude");
    assert_eq!(claude.harness, derby_wire::derby::HarnessName::Claude);
    assert_eq!(claude.model.as_deref(), Some("claude-opus-4-6"));
    assert_eq!(claude.reasoning.as_deref(), Some("max"));
    assert_eq!(claude.placement.as_deref(), Some("sandbox"));
    let codex = &watched.detail.heads[1];
    assert_eq!(codex.name.to_string(), "codex");
    assert_eq!(codex.harness, derby_wire::derby::HarnessName::Codex);
    assert_eq!(codex.model.as_deref(), Some("gpt-5.4"));
    assert_eq!(codex.reasoning.as_deref(), Some("xhigh"));
    assert_eq!(codex.placement.as_deref(), Some("plain"));
}

#[test]
fn room_add_head_form_passes_claude_reasoning_and_placement() {
    let mut rt = room_rt();
    click(&mut rt, "room-add-head");
    rt.frame(1.0);
    click(&mut rt, "room-add-head-harness-claude");
    click(&mut rt, "room-add-head-name");
    key_mods(&mut rt, Key::Command('a'), Mods::CTRL);
    key(&mut rt, Key::Backspace);
    key(&mut rt, Key::Text("gamma".into()));
    click(&mut rt, "room-add-head-model");
    click(&mut rt, "new-model-search");
    key(&mut rt, Key::Text("claude-opus-4-6".into()));
    assert!(
        rt.find("room-add-head-model-option-custom").is_some(),
        "missing custom model option; search_node={:?} popover={:?}",
        node(&rt.accessibility_json(), "new-model-search"),
        node(&rt.accessibility_json(), "new-model-list"),
    );
    click(&mut rt, "room-add-head-model-option-custom");
    assert!(rt.find("room-add-head-reasoning-max").is_some());
    click(&mut rt, "room-add-head-reasoning-max");
    click(&mut rt, "room-add-head-placement-sandbox");
    click(&mut rt, "room-add-head-submit");
    let watched = rt.state.model.watched_room().expect("watched room");
    let head = watched
        .detail
        .heads
        .iter()
        .find(|head| head.name.to_string() == "gamma")
        .expect("gamma head");
    assert_eq!(head.harness, derby_wire::derby::HarnessName::Claude);
    assert_eq!(head.model.as_deref(), Some("claude-opus-4-6"));
    assert_eq!(head.reasoning.as_deref(), Some("max"));
    assert_eq!(head.placement.as_deref(), Some("sandbox"));
}
