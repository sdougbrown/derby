use super::*;
use derby_ui::settings::*;
use serde_json::Value;

const DESKTOP: (f32, f32) = (1280.0, 800.0);
const APPLY: &str = "settings-apply";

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

fn blocked(rt: &Ui, reason: &str) {
    let button = control(rt, APPLY);
    assert!(
        button["states"].to_string().contains("disabled"),
        "{button}"
    );
    assert!(
        button["description"].as_str().unwrap().contains(reason),
        "{button}"
    );
}

fn open(rt: &mut Ui) {
    click(rt, "session-actions");
    click(rt, "open-settings");
}

#[test]
fn keyboard_enters_traps_and_restores_focus() {
    let mut rt = scene("sidebar-projects", DESKTOP);
    click(&mut rt, "session-b");
    for k in [
        Key::Function(6),
        Key::Enter,
        Key::Down,
        Key::Down,
        Key::Enter,
    ] {
        key(&mut rt, k);
    }
    assert_eq!(focus(&rt), "settings-close");
    for name in [
        "models.chat-trigger",
        "reasoning-trigger",
        "settings-cancel",
        "settings-close",
    ] {
        key(&mut rt, Key::Tab);
        assert_eq!(focus(&rt), name);
    }
    key(&mut rt, Key::Tab);
    key(&mut rt, Key::Enter);
    assert!(contains(&rt, "DeepSeek V4.1 Flash"));
    key(&mut rt, Key::Escape);
    assert_eq!(focus(&rt), "models.chat-trigger");
    key(&mut rt, Key::Escape);
    assert_eq!(focus(&rt), "session-actions");
}

#[test]
fn touch_draft_survives_resize_but_not_cancel() {
    let mut rt = scene("sidebar-selected", PHONE);
    rt.set_safe_area([47.0, 0.0, 34.0, 0.0]);
    rt.frame(0.3);
    tap(&mut rt, "session-actions");
    tap(&mut rt, "open-settings");
    rt.settle_all();
    rt.frame(0.0);
    assert!(rect(&rt, "settings")[1] >= 47.0);
    let actions = rect(&rt, "settings-actions");
    assert!(actions[1] + actions[3] <= 810.0);
    blocked(&rt, "No changes");
    tap(&mut rt, "reasoning-trigger");
    for level in ["low", "medium", "high"] {
        target(&rt, &format!("reasoning-option-{level}"));
    }
    tap(&mut rt, "reasoning-option-high");
    assert_eq!(rect(&rt, "settings-actions"), actions);
    target(&rt, APPLY);
    assert!(contains(&rt, "Unsaved changes"));
    for size in [(844.0, 390.0), DESKTOP, PHONE] {
        rt.set_viewport(size, 1.0);
        rt.settle_all();
        rt.frame(0.3);
        assert!(contains(&rt, "Current: Low") && contains(&rt, "Draft: High"));
        let [x, y, w, h] = rect(&rt, APPLY);
        assert!(x >= 0.0 && x + w <= size.0 && y + h <= size.1 - 34.0);
    }
    tap(&mut rt, "settings-cancel");
    assert_eq!(focus(&rt), "session-actions");
    tap(&mut rt, "session-actions");
    tap(&mut rt, "open-settings");
    assert_eq!(control(&rt, "reasoning-trigger")["value"], "Low");
    tap(&mut rt, "settings-close");
    assert_eq!(focus(&rt), "session-actions");
}

fn submitted(rt: &Ui, expected: &[&str]) {
    let requests = &rt.state.model.settings().unwrap().requests;
    assert_eq!(requests.len(), expected.len());
    for (request, level) in requests.iter().zip(expected) {
        let Request::FormSubmit {
            session_id,
            form,
            values,
        } = request
        else {
            panic!("expected submit")
        };
        assert_eq!((session_id.as_str(), *form), ("b", "session"));
        assert_eq!(values.chat_model.as_deref(), Some("fixture"));
        assert_eq!(values.reasoning.as_deref(), Some(*level));
    }
}

#[test]
fn apply_sends_complete_values_once_and_only_corrected_draft_after_error() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    open(&mut rt);
    click(&mut rt, "reasoning-trigger");
    click(&mut rt, "reasoning-option-high");
    click(&mut rt, APPLY);
    blocked(&rt, "Applying changes");
    click(&mut rt, APPLY);
    submitted(&rt, &["high"]);
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::Field {
            field: Field::Reasoning,
            message: "Choose a lower level.".into(),
        }))
    });
    let field = control(&rt, "reasoning-trigger");
    assert!(field["states"].to_string().contains("invalid"));
    assert_eq!(field["description"], "Choose a lower level.");
    assert!(contains(&rt, "Current: Low") && contains(&rt, "Draft: High"));
    blocked(&rt, "highlighted");
    click(&mut rt, "reasoning-trigger");
    click(&mut rt, "reasoning-option-medium");
    click(&mut rt, APPLY);
    submitted(&rt, &["high", "medium"]);
    update(&mut rt, |s| {
        s.submitted(Ok(Values {
            chat_model: Some("fixture".into()),
            reasoning: Some("medium".into()),
        }))
    });
    blocked(&rt, "Saved");
    assert!(!contains(&rt, "Draft:"));
    click(&mut rt, "settings-close");
    open(&mut rt);
    assert_eq!(control(&rt, "reasoning-trigger")["value"], "Medium");
}

#[test]
fn unavailable_and_table_reasons_disable_apply() {
    use Unavailable::*;
    let mut rt = scene("session-settings-draft", PHONE);
    for (state, reason) in [
        (Disconnected, "Disconnected"),
        (ViewNotNegotiated, "hasn’t enabled"),
        (NoSelection, "Select a session"),
        (ViewPending, "Opening"),
        (FormPending, "Loading settings"),
        (SubmitPending, "Applying changes"),
        (NoDraft, "No changes"),
        (ForkUnverified, "hasn’t been verified"),
        (Table("Running a tool".into()), "Running a tool"),
    ] {
        update(&mut rt, |s| s.unavailable = Some(state));
        blocked(&rt, reason);
        tap(&mut rt, APPLY);
        submitted(&rt, &[]);
    }
}

#[test]
fn unknown_validation_is_form_level_and_incompatibility_keeps_draft() {
    for reason in [
        "Provider rejected this combination",
        "provider check failed: default is no chat model of the catalog's",
    ] {
        let mut rt = scene("session-settings-draft", PHONE);
        tap(&mut rt, APPLY);
        update(&mut rt, |s| {
            s.submitted(Err(SettingsError::InvalidForm {
                message: reason.into(),
            }))
        });
        blocked(&rt, reason);
        assert!(!contains(&rt, "\"invalid\""));
        assert!(contains(&rt, "Draft: High"));
    }
    let mut rt = scene("session-settings-draft", DESKTOP);
    click(&mut rt, APPLY);
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::RequiresFork {
            message: "The new model cannot read this session".into(),
            reason: Unavailable::ForkUnverified,
        }))
    });
    blocked(&rt, "Fork unavailable");
    assert!(
        contains(&rt, "cannot read this session")
            && contains(&rt, "Current: Low")
            && contains(&rt, "Draft: High")
    );
}

#[test]
fn retry_reads_instead_of_replaying_and_uncertainty_needs_matching_read() {
    let mut rt = scene("session-settings-draft", PHONE);
    tap(&mut rt, APPLY);
    let lost = UncertainSubmit {
        connection: 2,
        request: 7,
    };
    update(&mut rt, |s| {
        s.unavailable = Some(Unavailable::Uncertain(lost))
    });
    blocked(&rt, "Outcome unknown — checking status");
    for (form, request) in [
        ("other", lost),
        (
            "session",
            UncertainSubmit {
                connection: 3,
                ..lost
            },
        ),
    ] {
        update(&mut rt, |s| {
            s.read(form, Some(request), s.effective.clone())
        });
        tap(&mut rt, APPLY);
        submitted(&rt, &["high"]);
    }
    update(&mut rt, |s| {
        s.read("session", Some(lost), s.effective.clone())
    });
    submitted(&rt, &["high"]);
    tap(&mut rt, APPLY);
    submitted(&rt, &["high", "high"]);
    update(&mut rt, |s| {
        s.submitted(Err(SettingsError::Wire("Server busy".into())))
    });
    blocked(&rt, "Server busy");
    tap(&mut rt, "settings-retry");
    assert!(
        matches!(&rt.state.model.settings().unwrap().requests[..],[_,_,Request::Form{session_id,form:"session"}] if session_id=="b")
    );
    blocked(&rt, "Loading");
    update(&mut rt, |s| s.read("session", None, s.effective.clone()));
    assert!(contains(&rt, "Draft: High"));
}

#[test]
fn snapshot_order_text_mask_and_unknown_controls() {
    let mut rt = scene("session-settings", PHONE);
    update(&mut rt, |s| {
        s.fields.reverse();
        s.fields[0].kind = "text".into();
        s.fields[0].label = "Effort".into();
        s.fields[1].kind = "text".into();
        s.fields[1].masked = true;
        s.effective.chat_model = Some("secret-model".into());
        s.fields
            .push(FormField::select("future", "Future", &["other"]));
    });
    assert!(rect(&rt, "reasoning")[1] < rect(&rt, "models.chat")[1]);
    assert!(contains(&rt, "Effort"));
    tap(&mut rt, "reasoning");
    key(&mut rt, Key::End);
    key(&mut rt, Key::Text("er".into()));
    assert!(contains(&rt, "Draft: lower"));
    tap(&mut rt, "models.chat");
    key(&mut rt, Key::Text("hidden".into()));
    assert!(!contains(&rt, "secret-model") && !contains(&rt, "hidden"));
    assert!(contains(&rt, "Draft: ••••••"));
    update(&mut rt, |s| {
        s.error = Some(SettingsError::Field {
            field: Field::ChatModel,
            message: "secret-model was rejected".into(),
        });
    });
    assert!(!contains(&rt, "secret-model"));
    assert!(
        control(&rt, "future")["states"]
            .to_string()
            .contains("disabled")
    );
    update(&mut rt, |s| s.fields[0].kind = "dial".into());
    assert!(
        control(&rt, "reasoning")["description"]
            .as_str()
            .unwrap()
            .contains("isn’t supported")
    );
}

#[test]
fn silks_reflows_settings_and_long_failures_keep_actions_reachable() {
    let mut rt = scene("sidebar-selected", DESKTOP);
    open(&mut rt);
    let width = rect(&rt, "settings-cancel")[2];
    click(&mut rt, "settings-cancel");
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
    open(&mut rt);
    assert!(rect(&rt, "settings-cancel")[2] > width);
    rt.set_viewport(PHONE, 1.0);
    rt.set_safe_area([47.0, 0.0, 34.0, 0.0]);
    rt.set_keyboard_inset(290.0);
    update(&mut rt, |s| {
        s.error = Some(SettingsError::InvalidForm {
            message: "The selected model is unavailable. ".repeat(32),
        })
    });
    rt.settle_all();
    rt.frame(0.0);
    for key in ["settings-close", APPLY, "settings-cancel"] {
        target(&rt, key);
        let [x, y, w, h] = rect(&rt, key);
        assert!(
            x >= 0.0 && x + w <= 390.0 && y >= 47.0 && y + h <= 554.0,
            "{key} at {x} {y} {w} {h}"
        );
    }
}
