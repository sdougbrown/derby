use super::*;
use derby_ui::settings::*;
use serde_json::Value;

const DESKTOP: (f32, f32) = (1280.0, 800.0);
const MODEL: &str = "model-chip";
const EFFORT: &str = "effort-chip";
const SEARCH: &str = "model-search";
const PICKER: &str = "setting-picker";
const LIST: &str = "setting-options";

fn control(rt: &Ui, name: &str) -> Value {
    fn find<'a>(node: &'a Value, key: &str) -> Option<&'a Value> {
        if node["key"] == key {
            return Some(node);
        }
        node["children"]
            .as_array()?
            .iter()
            .find_map(|child| find(child, key))
    }
    find(&rt.accessibility_json(), name)
        .unwrap_or_else(|| panic!("missing {name}"))
        .clone()
}

fn click(rt: &mut Ui, key: &str) {
    let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
    rt.pointer_down(x, y);
    rt.pointer_up(x, y);
    rt.frame(0.3);
}

fn update(rt: &mut Ui, f: impl FnOnce(&mut Settings)) {
    rt.update(|s, _| f(s.model.settings_mut("b").unwrap()));
    rt.frame(0.3);
}

fn contains(rt: &Ui, label: &str) -> bool {
    rt.accessibility_json().to_string().contains(label)
}

fn shift_tab(rt: &mut Ui) {
    let mut event = KeyEvent::from(Key::Tab);
    event.mods.shift = true;
    rt.key(event);
    rt.frame(0.3);
}

fn submitted(rt: &Ui, expected: &[(&str, &str)]) {
    let requests = &rt.state.model.settings().unwrap().requests;
    assert_eq!(requests.len(), expected.len());
    for (request, &(model, level)) in requests.iter().zip(expected) {
        let Request::FormSubmit {
            session_id,
            form: "session",
            values,
        } = request
        else {
            panic!("expected a session submit");
        };
        assert_eq!(session_id, "b");
        assert_eq!(values.chat_model.as_deref(), Some(model));
        assert_eq!(values.reasoning.as_deref(), Some(level));
    }
}

fn apply(rt: &mut Ui) {
    update(rt, |s| s.submitted(Ok(s.draft().unwrap())));
}

#[test]
fn model_keyboard_search_navigation_and_focus_return() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    rt.update(|_, tx| tx.focus(MODEL, true));
    rt.frame(0.3);
    key(&mut rt, Key::Enter);
    assert_eq!(focus(&rt), "input");
    assert!(contains(&rt, "deepseek-v4 (current)"));
    assert!(!contains(&rt, "embed-small"));
    assert_eq!(control(&rt, SEARCH)["role"], "combo-box");
    assert_eq!(control(&rt, LIST)["role"], "list-box");
    assert_eq!(
        control(&rt, "input")["activeDescendant"],
        "setting-option-claude-sonnet"
    );
    key(&mut rt, Key::End);
    rt.settle_all();
    rt.frame(0.0);
    let [_, y, _, h] = rect(&rt, LIST);
    let [_, last, _, height] = rect(&rt, "setting-option-qwen-plus");
    assert!(
        last + height <= y + h + 1.0,
        "{last} + {height} vs {y} + {h}"
    );
    key(&mut rt, Key::Home);
    key(&mut rt, Key::Text("DS".into()));
    assert!(contains(&rt, "deepseek-v4 (current)") && contains(&rt, "deepseek-v4.1-flash"));
    assert!(!contains(&rt, "gemini-pro"));
    key(&mut rt, Key::Text("z".into()));
    assert!(contains(&rt, "No matching models"));
    key(&mut rt, Key::Enter);
    submitted(&rt, &[]);
    key(&mut rt, Key::Tab);
    assert_eq!(focus(&rt), "clear-search");
    key(&mut rt, Key::Tab);
    assert_eq!(focus(&rt), "input");
    click(&mut rt, "clear-search");
    assert!(contains(&rt, "gemini-pro"));
    assert_eq!(focus(&rt), "input");
    key(&mut rt, Key::Escape);
    assert_eq!(focus(&rt), MODEL);
    click(&mut rt, MODEL);
    tap_at(&mut rt, 30.0, 80.0);
    assert!(rt.find(PICKER).is_none());
    assert_eq!(focus(&rt), MODEL);
}

#[test]
fn contiguous_then_early_subsequences_win_and_enter_sends_once() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    update(&mut rt, |form| {
        form.fields[0].options = ["deepseek-v4", "zds", "d-s", "ads", "ds2", "ds1", "sd"]
            .map(String::from)
            .into()
    });
    click(&mut rt, MODEL);
    key(&mut rt, Key::Text("dS".into()));
    let mut previous = 0.0;
    for name in ["ds1", "ds2", "ads", "zds", "d-s", "deepseek-v4"] {
        let top = rect(&rt, &format!("setting-option-{name}"))[1];
        assert!(top > previous, "{name}");
        previous = top;
    }
    assert!(rt.find("setting-option-sd").is_none());
    for k in [
        Key::Up,
        Key::Down,
        Key::Down,
        Key::Up,
        Key::Enter,
        Key::Enter,
    ] {
        key(&mut rt, k);
    }
    submitted(&rt, &[("ds2", "low")]);
    assert!(contains(&rt, "Applying…"));
    apply(&mut rt);
    assert!(rt.find(PICKER).is_none());
    assert_eq!(focus(&rt), MODEL);
    assert!(contains(&rt, "Chat model: ds2"));
}

#[test]
fn refused_choice_stays_visible_across_error_and_dismissal() {
    let mut rt = scene("sidebar-selected", PHONE);
    tap(&mut rt, MODEL);
    tap(&mut rt, "setting-option-claude-sonnet");
    submitted(&rt, &[("claude-sonnet", "low")]);
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::Field {
            field: Field::ChatModel,
            message: "Model no longer offered".into(),
        }))
    });
    assert!(contains(&rt, "Draft: claude-sonnet") && contains(&rt, "Model no longer offered"));
    assert!(contains(&rt, "invalid"));
    assert!(rt.find(PICKER).is_some());
    tap(&mut rt, "setting-option-gemini-pro");
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::RequiresFork {
            message: "Cannot read this session".into(),
            reason: Unavailable::ForkUnverified,
        }))
    });
    assert!(contains(&rt, "Cannot read this session") && contains(&rt, "Fork unavailable"));
    assert_eq!(
        control(&rt, "input")["activeDescendant"],
        "setting-option-gemini-pro"
    );
    key(&mut rt, Key::Escape);
    assert!(contains(&rt, "Draft: gemini-pro"));
    assert!(contains(&rt, "Chat model: deepseek-v4"));
    tap(&mut rt, MODEL);
    tap(&mut rt, "setting-option-gemini-flash");
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::InvalidForm {
            message: "Unrecognized validation".into(),
        }))
    });
    assert!(contains(&rt, "Unrecognized validation"));
    assert!(
        !control(&rt, "input")["states"]
            .to_string()
            .contains("invalid")
    );
    assert!(contains(&rt, "Draft: gemini-flash"));
}

#[test]
fn uncertainty_and_wire_retry_never_replay_a_choice() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    click(&mut rt, MODEL);
    key(&mut rt, Key::Enter);
    let lost = UncertainSubmit {
        connection: 3,
        request: 9,
    };
    update(&mut rt, |s| {
        s.unavailable = Some(Unavailable::Uncertain(lost))
    });
    for (form, id) in [
        ("other", lost),
        (
            "session",
            UncertainSubmit {
                connection: 4,
                ..lost
            },
        ),
    ] {
        update(&mut rt, |s| s.read(form, Some(id), s.effective.clone()));
        assert!(contains(&rt, "Outcome unknown — checking status"));
        key(&mut rt, Key::Enter);
        click(&mut rt, "setting-option-gemini-pro");
        submitted(&rt, &[("claude-sonnet", "low")]);
    }
    update(&mut rt, |s| {
        s.read("session", Some(lost), s.effective.clone())
    });
    submitted(&rt, &[("claude-sonnet", "low")]);
    click(&mut rt, "setting-option-gemini-pro");
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::Wire("Server busy".into())))
    });
    assert!(contains(&rt, "Server busy"));
    click(&mut rt, "settings-retry");
    assert!(
        matches!(&rt.state.model.settings().unwrap().requests[..], [_,_,Request::Form{session_id, form:"session"}] if session_id == "b")
    );
    assert!(contains(&rt, "Loading settings"));
    update(&mut rt, |s| s.read("session", None, s.effective.clone()));
    assert!(contains(&rt, "Draft: gemini-pro"));
}

#[test]
fn shift_tab_wraps_only_after_observed_success_and_keeps_focus() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    click(&mut rt, "message");
    key(&mut rt, Key::Text("Keep typing".into()));
    let mut expected = vec![];
    for level in ["medium", "high", "low"] {
        shift_tab(&mut rt);
        shift_tab(&mut rt);
        expected.push(("deepseek-v4", level));
        submitted(&rt, &expected);
        apply(&mut rt);
        assert!(rt.state.model.draft().unwrap().edit.focused);
        assert_eq!(
            rt.state
                .model
                .settings()
                .unwrap()
                .effective
                .reasoning
                .as_deref(),
            Some(level)
        );
    }
    shift_tab(&mut rt);
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::Field {
            field: Field::Reasoning,
            message: "reasoning: the chat model does not declare this level".into(),
        }))
    });
    assert!(
        contains(&rt, "does not declare this level")
            && contains(&rt, "Reasoning: Low")
            && contains(&rt, "Draft: Medium")
    );
    assert_eq!(rt.state.model.draft().unwrap().edit.text, "Keep typing");
    assert!(rt.state.model.draft().unwrap().edit.focused);
    let mut working = scene("composer-working", DESKTOP);
    click(&mut working, "message");
    shift_tab(&mut working);
    submitted(&working, &[]);
    assert!(working.state.model.draft().unwrap().edit.focused);
}

#[test]
fn disabled_chips_explain_why_and_consume_shift_tab() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    click(&mut rt, "message");
    for (reason, message) in [
        (Unavailable::Disconnected, "Disconnected"),
        (Unavailable::ViewNotNegotiated, "hasn’t enabled"),
        (Unavailable::NoSelection, "Select a session"),
        (Unavailable::ViewPending, "Opening"),
        (Unavailable::FormPending, "Loading"),
        (Unavailable::SubmitPending, "Applying"),
        (Unavailable::Table("Read only".into()), "Read only"),
        (
            Unavailable::Uncertain(UncertainSubmit {
                connection: 1,
                request: 1,
            }),
            "Outcome unknown",
        ),
    ] {
        update(&mut rt, |s| s.unavailable = Some(reason));
        shift_tab(&mut rt);
        for chip in [MODEL, EFFORT] {
            let button = control(&rt, chip);
            assert!(
                button["states"].to_string().contains("disabled")
                    && button["description"].to_string().contains(message),
                "{button}"
            );
        }
        assert!(rt.state.model.draft().unwrap().edit.focused);
    }
    update(&mut rt, |s| {
        s.unavailable = None;
        s.fields[1].options.clear();
    });
    shift_tab(&mut rt);
    assert!(contains(&rt, "No reasoning levels available"));
    update(&mut rt, |s| {
        s.fields[1].unavailable = Some("The model sets its own reasoning".into())
    });
    shift_tab(&mut rt);
    assert!(contains(&rt, "The model sets its own reasoning"));
    assert!(rt.state.model.draft().unwrap().edit.focused);
    submitted(&rt, &[]);
}

#[test]
fn effort_keyboard_and_touch_share_the_current_level() {
    let mut rt = scene("sidebar-selected", PHONE);
    tap(&mut rt, EFFORT);
    assert!(contains(&rt, "Low (current)"));
    key(&mut rt, Key::Tab);
    assert_eq!(focus(&rt), LIST);
    key(&mut rt, Key::Escape);
    assert_eq!(focus(&rt), EFFORT);
    key(&mut rt, Key::Enter);
    key(&mut rt, Key::Down);
    key(&mut rt, Key::Enter);
    submitted(&rt, &[("deepseek-v4", "medium")]);
    apply(&mut rt);
    assert_eq!(focus(&rt), EFFORT);
    tap(&mut rt, EFFORT);
    assert!(contains(&rt, "Medium (current)"));
    tap(&mut rt, "setting-option-high");
    submitted(&rt, &[("deepseek-v4", "medium"), ("deepseek-v4", "high")]);
    apply(&mut rt);
    assert!(contains(&rt, "Reasoning: High"));
}

#[test]
fn silks_and_insets_keep_pickers_anchored_at_touch_size() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    let width = rect(&rt, EFFORT)[2];
    click(&mut rt, "appearance");
    for k in [
        Key::End,
        Key::Tab,
        Key::Right,
        Key::Tab,
        Key::Right,
        Key::Tab,
        Key::Right,
        Key::Escape,
    ] {
        key(&mut rt, k);
    }
    assert!(rect(&rt, EFFORT)[2] > width);
    for size in [PHONE, (820.0, 1180.0)] {
        rt.set_viewport(size, 1.0);
        rt.set_safe_area([47.0, 0.0, 34.0, 0.0]);
        rt.set_keyboard_inset(290.0);
        rt.frame(0.3);
        for chip in [MODEL, EFFORT] {
            tap(&mut rt, chip);
            rt.settle_all();
            rt.frame(0.0);
            let [x, y, w, h] = rect(&rt, PICKER);
            assert!(
                x >= 0.0
                    && x + w <= size.0
                    && y >= 47.0
                    && y + h <= size.1 - 290.0
                    && h <= size.1 * 0.6
                    && y + h <= rect(&rt, chip)[1],
                "{chip}: {x} {y} {w} {h}"
            );
            if chip == MODEL {
                for key in [SEARCH, "clear-search", "setting-option-claude-sonnet"] {
                    target(&rt, key);
                }
            } else {
                for key in [
                    "setting-option-low",
                    "setting-option-medium",
                    "setting-option-high",
                ] {
                    target(&rt, key);
                }
            }
            tap_at(&mut rt, 3.0, 70.0);
            assert!(rt.find(PICKER).is_none());
        }
    }
}
