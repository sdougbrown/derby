//! The lazy new-session screen: a blank session's composer with its setup
//! controls above it. No session exists on the host until the first prompt.
use crate::{
    Frame, State,
    model::{Action, ActiveView},
};
use derby_theme::{COLUMN, ComposerStyle, HEADING, PickerStyle, on_yellow, yellow};
use rune::{
    Align, AutoComplete, Color, El, HasPopup, Key, KeyEvent, Side, Tx, col, el, icon, row, text,
};
use rune_kit_core::{Spinner, TextArea, TextInput, glyphs};

fn header(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let bar = if frame.compact() {
        crate::sidebar::compact_header(s, frame)
    } else {
        row().h(52.0).w_full().center_y().px(12.0).gap(8.0)
    };
    bar.key("new-session-header").child(
        text("New session")
            .font(k.text(HEADING))
            .color(k.c.text_base)
            .grow(1.0)
            .min_w(0.0)
            .truncate(),
    )
}

fn section_label(frame: Frame, label: &str) -> El {
    let k = frame.k;
    text(label)
        .font(k.ty.small_medium)
        .color(k.c.text_muted)
        .px(4.0)
}

fn location_control(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let project = s
        .model
        .new_project
        .as_deref()
        .and_then(|id| s.model.project(Some(id)));
    let label = project.map_or("Isolated workspace", |p| p.name.as_str());
    let tint = project.map_or(c.icon_muted, |p| derby_theme::project_color(k, &p.id));
    row()
        .key("new-location")
        .role("button")
        .label(format!("New session location: {label}"))
        .description("Choose where new sessions start")
        .has_popup(HasPopup::Menu)
        .expanded(s.menu_anchor.as_deref() == Some("new-location"))
        .focusable(true)
        .press_on_return()
        .h(height)
        .w_full()
        .gap(8.0)
        .px(8.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .hover_fill(c.hover)
        .press_fill(c.pressed)
        .child(icon(&glyphs::FOLDER, 14.0).color(tint))
        .child(
            text(label)
                .font(k.ty.ui)
                .color(c.text_muted)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        )
        .child(icon(k.glyph.chevron_down, 14.0).color(c.icon_muted))
        .on_press(|s: &mut State, tx: &mut Tx| {
            s.menu_anchor = Some("new-location".into());
            tx.focus_when_shown("location-add", true);
        })
}

fn location_section(s: &State, frame: Frame) -> El {
    col()
        .w_full()
        .gap(4.0)
        .child(section_label(frame, "LOCATION"))
        .child(location_control(s, frame))
}

fn host_section(s: &State, frame: Frame) -> El {
    #[cfg(target_arch = "wasm32")]
    {
        let _ = s;
        let _ = frame;
        col()
            .w_full()
            .gap(4.0)
            .child(section_label(frame, "HOST / NODE"))
            .child(
                row()
                    .key("new-host")
                    .w_full()
                    .gap(8.0)
                    .center_y()
                    .px(4.0)
                    .child(
                        text("This host")
                            .font(frame.k.ty.ui)
                            .color(frame.k.c.text_muted),
                    ),
            )
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        let k = frame.k;
        let c = &k.c;
        if s.multi_host() {
            let height = frame.layout.target(30.0);
            let mut group = col()
                .key("host-choice")
                .role("group")
                .label("Host")
                .w_full()
                .gap(4.0);
            for (host, model) in s.hosts() {
                let id = host.id.clone();
                let active = s.active_host() == Some(&id);
                let status = model.status.as_deref().unwrap_or("Connected");
                let label = format!("Host: {} · {status}", host.name);
                group = group.child(
                    row()
                        .key(format!("new-host-{id}"))
                        .role("button")
                        .label(&label)
                        .description(&host.endpoint)
                        .focusable(true)
                        .press_on_return()
                        .h(height)
                        .w_full()
                        .gap(8.0)
                        .px(8.0)
                        .center_y()
                        .radius(k.radius.md)
                        .border(1.0, if active { c.bg_accent } else { c.border_base })
                        .hover_fill(c.hover)
                        .a11y_selected(active)
                        .fill(if active {
                            c.layer_01
                        } else {
                            Color::TRANSPARENT
                        })
                        .child(
                            text(&host.name)
                                .font(if active { k.ty.ui_medium } else { k.ty.ui })
                                .color(if active { c.text_base } else { c.text_muted })
                                .grow(1.0)
                                .min_w(0.0)
                                .truncate(),
                        )
                        .child(text(status).font(k.ty.small).color(c.text_muted))
                        .on_press(move |s: &mut State, _tx: &mut Tx| {
                            s.activate_host(Some(&id));
                        }),
                );
            }
            return col()
                .w_full()
                .gap(4.0)
                .child(section_label(frame, "HOST / NODE"))
                .child(group);
        }
        let name = s
            .active_host()
            .and_then(|id| {
                s.hosts()
                    .find(|(host, _)| &host.id == id)
                    .map(|(host, _)| host.name.clone())
            })
            .or_else(crate::local_host_name)
            .unwrap_or_else(|| "This host".into());
        col()
            .w_full()
            .gap(4.0)
            .child(section_label(frame, "HOST / NODE"))
            .child(
                row()
                    .key("new-host")
                    .w_full()
                    .gap(8.0)
                    .center_y()
                    .px(4.0)
                    .child(icon(&crate::icons::DNS, 14.0).color(c.icon_muted))
                    .child(text(name).font(k.ty.ui).color(c.text_muted).truncate()),
            )
    }
}

fn harness_section(s: &State, frame: Frame) -> Option<El> {
    let choices = s.model.harness_choices()?;
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(28.0);
    let mut choices_row = row()
        .key("harness-choice")
        .role("group")
        .label("Harness")
        .w_full()
        .gap(4.0);
    for choice in choices {
        let active = s.model.new_harness() == choice;
        let target = choice.clone();
        let label = format!("Harness: {choice}");
        let item = row()
            .key(format!("harness-{choice}"))
            .role("button")
            .label(&label)
            .focusable(true)
            .press_on_return()
            .h(height)
            .px(8.0)
            .center_y()
            .radius(k.radius.md)
            .border(1.0, if active { c.bg_accent } else { c.border_base })
            .hover_fill(c.hover)
            .a11y_selected(active)
            .fill(if active {
                c.layer_01
            } else {
                Color::TRANSPARENT
            })
            .child(
                text(&choice)
                    .font(if active { k.ty.ui_medium } else { k.ty.ui })
                    .color(if active { c.text_base } else { c.text_muted }),
            )
            .on_press(move |s: &mut State, _tx: &mut Tx| {
                s.model.dispatch(Action::SetHarness(target.clone()));
            });
        choices_row = choices_row.child(item);
    }
    Some(
        col()
            .w_full()
            .gap(4.0)
            .child(section_label(frame, "HARNESS"))
            .child(choices_row),
    )
}

fn model_trigger(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let label = s.model.new_model_trigger_label();
    row()
        .key("new-model-picker")
        .role("button")
        .label(format!("Model: {label}"))
        .description("Choose the model for this session")
        .has_popup(HasPopup::Dialog)
        .expanded(s.model.new_draft.picker_open)
        .focusable(true)
        .press_on_return()
        .h(height)
        .w_full()
        .gap(8.0)
        .px(8.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .hover_fill(c.hover)
        .press_fill(c.pressed)
        .child(icon(&crate::icons::SMART_TOY, 14.0).color(c.bg_accent))
        .child(
            text(label)
                .font(k.ty.ui)
                .color(c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        )
        .child(icon(k.glyph.chevron_down, 14.0).color(c.icon_muted))
        .on_press(|s: &mut State, tx: &mut Tx| {
            s.model.open_new_model_picker();
            tx.focus_when_shown("new-model-search", true);
        })
}

fn display_level(level: &str) -> String {
    let mut label = level.to_owned();
    if let Some(first) = label.get_mut(..1) {
        first.make_ascii_uppercase();
    }
    label
}

fn reasoning_chip(
    frame: Frame,
    key: &str,
    label: &str,
    active: bool,
    value: Option<String>,
    height: f32,
) -> El {
    let k = frame.k;
    let c = &k.c;
    row()
        .key(key)
        .role("button")
        .label(format!("Reasoning: {label}"))
        .focusable(true)
        .press_on_return()
        .h(height)
        .px(8.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, if active { c.bg_accent } else { c.border_base })
        .hover_fill(c.hover)
        .a11y_selected(active)
        .fill(if active {
            c.layer_01
        } else {
            Color::TRANSPARENT
        })
        .child(
            text(label)
                .font(if active { k.ty.ui_medium } else { k.ty.ui })
                .color(if active { c.text_base } else { c.text_muted }),
        )
        .on_press(move |s: &mut State, _tx: &mut Tx| {
            s.model.dispatch(Action::SetNewReasoning(value.clone()));
        })
}

fn reasoning_section(s: &State, frame: Frame) -> Option<El> {
    let levels = s.model.poo_reasoning_levels();
    if levels.is_empty() {
        return None;
    }
    let height = frame.layout.target(28.0);
    let selected = s.model.new_draft.poo_reasoning.clone();
    let mut choices = row()
        .key("new-reasoning-choice")
        .role("group")
        .label("Reasoning")
        .w_full()
        .gap(4.0)
        .child(reasoning_chip(
            frame,
            "new-reasoning-default",
            "Default",
            selected.is_none(),
            None,
            height,
        ));
    for level in levels {
        let active = selected.as_deref() == Some(level.as_str());
        choices = choices.child(reasoning_chip(
            frame,
            &format!("new-reasoning-{level}"),
            &display_level(level),
            active,
            Some(level.clone()),
            height,
        ));
    }
    Some(
        col()
            .w_full()
            .gap(4.0)
            .child(section_label(frame, "REASONING"))
            .child(choices),
    )
}

fn model_section(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let mut section = col()
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "MODEL & REASONING"));
    if s.model.new_harness() == "poo" {
        section = section.child(model_trigger(s, frame));
        if let Some(reasoning) = reasoning_section(s, frame) {
            section = section.child(reasoning);
        }
    } else {
        if s.model.new_model_picker_available() {
            section = section.child(model_trigger(s, frame));
        } else {
            let input = TextInput::new(s.model.new_model_edit())
                .label("Model")
                .placeholder("Model (agy default)")
                .width(None)
                .height(frame.layout.target(32.0))
                .on_edit(|s: &mut State| s.model.new_model_edit_mut())
                .build(k)
                .key("harness-model");
            section = section.child(input);
            if let Some(note) = s.model.new_model_fallback_note() {
                section = section.child(
                    text(note)
                        .key("harness-model-note")
                        .font(k.ty.ui)
                        .color(c.text_muted)
                        .px(4.0)
                        .wrap(),
                );
            }
        }
        if let Some(usage) = crate::usage::section(
            s,
            frame,
            crate::usage::Keys {
                container: "agy-usage",
                refresh: "agy-usage-refresh",
                label: "USAGE",
            },
            false,
        ) {
            section = section.child(usage);
        }
    }
    section
}

fn placement_section(s: &State, frame: Frame) -> Option<El> {
    let (placements, stale) = s.model.placement_options()?;
    let k = frame.k;
    let c = &k.c;
    let selected = s.model.new_placement().to_owned();
    let mut options: Vec<(String, String, String, bool)> = vec![(
        "placement-local".into(),
        "On this machine".into(),
        String::new(),
        false,
    )];
    for placement in placements {
        options.push((
            format!("placement-{}", placement.id.as_str()),
            placement.description.clone(),
            placement.id.as_str().to_owned(),
            placement.paddock,
        ));
    }
    let height = frame.layout.target(28.0);
    let mut choices = row()
        .key("placement-choice")
        .role("group")
        .label("Placement")
        .w_full()
        .gap(4.0);
    for (key, label, value, paddock) in options {
        let active = selected == value;
        let target = value.clone();
        let accessibility = if paddock {
            format!("Placement: {label} (Paddock)")
        } else {
            format!("Placement: {label}")
        };
        let mut item = row()
            .key(key)
            .role("button")
            .label(&accessibility)
            .focusable(!stale)
            .press_on_return()
            .disabled(stale)
            .h(height)
            .px(8.0)
            .center_y()
            .gap(4.0)
            .radius(k.radius.md)
            .border(
                1.0,
                if active && !stale {
                    c.bg_accent
                } else {
                    c.border_base
                },
            )
            .hover_fill(c.hover)
            .a11y_selected(active)
            .fill(if active && !stale {
                c.layer_01
            } else {
                Color::TRANSPARENT
            })
            .child(
                text(&label)
                    .font(if active && !stale {
                        k.ty.ui_medium
                    } else {
                        k.ty.ui
                    })
                    .color(if active && !stale {
                        c.text_base
                    } else {
                        c.text_muted
                    }),
            );
        if paddock {
            item = item.child(
                text("Paddock")
                    .font(k.ty.small_medium)
                    .color(c.text_muted)
                    .px(6.0)
                    .py(3.0)
                    .radius(k.radius.md)
                    .border(1.0, c.border_base),
            );
        }
        choices = choices.child(item.on_press(move |s: &mut State, _tx: &mut Tx| {
            s.model.dispatch(Action::SetPlacement(target.clone()));
        }));
    }
    let mut section = col()
        .w_full()
        .gap(4.0)
        .child(section_label(frame, "PLACEMENT"))
        .child(choices);
    if stale {
        section = section.child(
            text("Policy changed; placements are unavailable until the supervisor restarts.")
                .key("placement-stale")
                .font(k.ty.ui)
                .color(c.text_muted)
                .px(4.0)
                .wrap(),
        );
    }
    Some(section)
}

fn config_card(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let mut card = col()
        .key("new-session-config")
        .w_full()
        .fill(c.layer_01)
        .border(1.0, c.border_base)
        .radius(k.radius.lg)
        .padding(16.0)
        .gap(12.0)
        .child(host_section(s, frame))
        .child(location_section(s, frame));
    if let Some(harness) = harness_section(s, frame) {
        card = card.child(harness);
    }
    card = card.child(model_section(s, frame));
    if let Some(placement) = placement_section(s, frame) {
        card = card.child(placement);
    }
    card
}

fn error_notice(s: &State, frame: Frame) -> Option<El> {
    let error = s.model.new_draft.error.as_ref()?;
    Some(
        text(error.as_str())
            .key("new-session-error")
            .role("alert")
            .font(frame.k.ty.ui)
            .color(frame.k.c.danger.fg)
            .px(6.0)
            .wrap(),
    )
}

fn send_button(s: &State, frame: Frame, style: &ComposerStyle) -> El {
    let k = frame.k;
    let c = &k.c;
    let creating = s.model.new_draft.creating;
    if creating {
        return row()
            .key("new-session-send")
            .role("status")
            .label("Creating session")
            .busy(true)
            .size(style.target, style.target)
            .center()
            .radius(k.radius.md)
            .fill(yellow())
            .child(Spinner::new().size(16.0).color(on_yellow()).build(k));
    }
    let sendable = !s.model.new_draft.prompt.text.trim().is_empty()
        && !s.model.new_draft.prompt.is_composing();
    let mut button = row()
        .key("new-session-send")
        .role("button")
        .label("Send")
        .description("Create the session and send this prompt")
        .focusable(sendable)
        .press_on_return()
        .disabled(!sendable)
        .min_w(style.target)
        .h(style.target)
        .px(12.0)
        .center()
        .gap(6.0)
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .child(icon(&crate::icons::ARROW_UPWARD, 16.0).color(if sendable {
            on_yellow()
        } else {
            c.text_muted
        }))
        .child(text("Send").font(k.ty.ui_medium).color(if sendable {
            on_yellow()
        } else {
            c.text_muted
        }));
    if sendable {
        button = button
            .fill(yellow())
            .hover(c.hover)
            .press(c.pressed)
            .on_press(|s: &mut State, _tx: &mut Tx| s.model.send_new_session());
    } else {
        button = button.border(1.0, style.border);
    }
    button
}

fn composer(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let style = ComposerStyle::new(k, frame.touch);
    let draft = &s.model.new_draft;
    let max_rows = if frame.height < 320.0 {
        1
    } else if frame.height < 500.0 {
        2
    } else {
        6
    };
    let mut field_kit = k.clone();
    field_kit.c.text_faint = k.c.text_muted;
    let field = TextArea::new(&draft.prompt)
        .plain()
        .label("Prompt")
        .description("Enter sends. Shift+Enter or Ctrl+J adds a line.")
        .on_key_preview(|s: &mut State, event, _| {
            if !(event.mods.ctrl || event.mods.cmd) {
                return false;
            }
            let j = match &event.key {
                Key::Command(c) => c.eq_ignore_ascii_case(&'j'),
                Key::Text(text) => text.eq_ignore_ascii_case("j") || text == "\n",
                _ => false,
            };
            if j {
                s.model.new_draft.prompt.insert("\n");
                return true;
            }
            false
        })
        .placeholder("Ask anything to start a session…")
        .width(None)
        .auto_grow(1, max_rows)
        .wrap_anywhere()
        .on_edit(|s: &mut State| &mut s.model.new_draft.prompt)
        .on_submit(|s: &mut State, _| s.model.send_new_session())
        .build(&field_kit)
        .min_h(style.target)
        .key("new-session-input");
    col()
        .key("new-composer")
        .role("group")
        .label("Composer")
        .w_full()
        .fill(style.field)
        .radius(k.radius.lg)
        .border(
            1.0,
            if draft.prompt.focused {
                style.focus
            } else {
                style.border
            },
        )
        .child(field)
        .child(
            row()
                .w_full()
                .px(8.0)
                .pb(8.0)
                .gap(8.0)
                .center_y()
                .child(
                    text("Enter to send · Shift+Enter for a new line")
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .child(send_button(s, frame, &style)),
        )
}

fn navigate(s: &mut State, event: &KeyEvent, tx: &mut Tx) -> bool {
    let choices = s.model.new_model_filtered_choices();
    let last = choices.len().saturating_sub(1);
    let index = match event.key {
        Key::Up => s.model.new_draft.picker_active.saturating_sub(1),
        Key::Down => (s.model.new_draft.picker_active + 1).min(last),
        Key::Home => 0,
        Key::End => last,
        Key::Enter => {
            if let Some(choice) = choices.get(s.model.new_draft.picker_active) {
                let value = choice.value.clone();
                s.model.dispatch(Action::SetNewModel(value));
            }
            return true;
        }
        _ => return false,
    };
    if let Some(choice) = choices.get(index) {
        tx.scroll_into_view(choice.key.clone());
        s.model.new_draft.picker_active = index;
    }
    true
}

pub(crate) fn popover(s: &State, frame: Frame) -> Option<El> {
    if s.model.view() != ActiveView::NewSession
        || !s.model.new_draft.picker_open
        || !s.model.new_model_picker_available()
    {
        return None;
    }
    let k = frame.k;
    let c = &k.c;
    let style = PickerStyle::new(k, frame.layout);
    let choices = s.model.new_model_filtered_choices();
    let active = s
        .model
        .new_draft
        .picker_active
        .min(choices.len().saturating_sub(1));
    let active_key = choices.get(active).map(|choice| choice.key.clone());
    let is_agy = s.model.new_harness() == "agy";
    let current = if is_agy {
        s.model.new_draft.agy_model.clone()
    } else {
        s.model.new_draft.poo_model.clone()
    };
    let loading = is_agy
        && matches!(
            s.model.harness_models.as_ref(),
            Some(derby_state::HarnessModelsState::Idle | derby_state::HarnessModelsState::Loading)
        );
    let mut search_kit = k.clone();
    search_kit.c.text_faint = c.text_muted;
    search_kit.c.border_focus = c.bg_accent;
    let search = TextInput::new(&s.model.new_draft.picker_search)
        .label("Search models")
        .placeholder("Search models")
        .auto_complete(AutoComplete::List)
        .active_descendant(active_key.as_deref())
        .width(None)
        .height(frame.layout.target(36.0))
        .text_style(k.ty.ui)
        .on_edit(|s: &mut State| &mut s.model.new_draft.picker_search)
        .on_change(|s: &mut State, tx| {
            s.model.new_draft.picker_active = 0;
            tx.scroll_to_instant("new-model-list", 0.0, 0.0);
        })
        .build(&search_kit)
        .key("new-model-search")
        .role("combobox")
        .label("Search models")
        .controls("new-model-list")
        .expanded(true)
        .on_key_preview(navigate)
        .grow(1.0)
        .shrink()
        .min_w(0.0);
    let refresh = row()
        .key("new-model-refresh")
        .role("button")
        .label("Refresh models")
        .focusable(true)
        .press_on_return()
        .min_w(style.target)
        .h(style.target)
        .center()
        .px(8.0)
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .hover_fill(c.hover)
        .press_fill(c.pressed)
        .child(text("Refresh").font(k.ty.ui).color(c.text_muted))
        .on_press(move |s: &mut State, _tx: &mut Tx| {
            if is_agy {
                s.model.refresh_harness_models(true);
            } else {
                s.model.refresh_models();
            }
        });
    let mut panel = col()
        .key("new-model-popover")
        .role("dialog")
        .label("Choose model")
        .modal(true, |s: &mut State| s.model.close_new_model_picker())
        .focus_return("new-model-picker")
        .w(360.0)
        .max_h(frame.height * 0.6)
        .anchored_fit("new-model-picker", Side::Bottom, Align::Start, 4.0)
        .anchored_in("main")
        .radius(k.radius.lg)
        .fill(c.surface_float)
        .border(1.0, c.border_base)
        .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
        .px(6.0)
        .pb(6.0)
        .pt(1.0)
        .gap(4.0)
        .child(el().w_full().h(1.0).fill(Color::WHITE.alpha(0.12)))
        .child(
            row()
                .w_full()
                .center_y()
                .gap(4.0)
                .child(search)
                .child(refresh),
        );
    if loading {
        panel = panel.child(
            text("Loading models…")
                .key("new-model-loading")
                .padding(8.0)
                .font(k.ty.ui)
                .color(c.text_muted)
                .role("status")
                .label("Loading models"),
        );
    }
    let mut list = col()
        .key("new-model-list")
        .w_full()
        .role("listbox")
        .label("Models")
        .max_h(style.target * 10.0)
        .min_h(0.0)
        .shrink()
        .scroll(Default::default());
    if choices.is_empty() {
        list = list.child(
            text("No matching models")
                .padding(8.0)
                .font(k.ty.ui)
                .color(c.text_muted)
                .role("status")
                .label("No matching models"),
        );
    }
    for (i, choice) in choices.into_iter().enumerate() {
        let selected = current == choice.value;
        let mut accessible = choice.label.clone();
        if let Some(detail) = &choice.detail {
            accessible.push_str(" · ");
            accessible.push_str(detail);
        }
        let mut item = row()
            .key(choice.key.clone())
            .role("option")
            .label(&accessible)
            .a11y_selected(i == active)
            .w_full()
            .h(style.target)
            .center_y()
            .gap(8.0)
            .px(10.0)
            .radius(k.radius.md)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .press_offset(0.0, 1.0)
            .child(
                text(&choice.label)
                    .font(k.ty.ui)
                    .color(k.c.text_base)
                    .grow(1.0)
                    .min_w(0.0)
                    .truncate(),
            );
        if let Some(detail) = &choice.detail {
            item = item.child(
                text(detail)
                    .font(k.ty.mono)
                    .color(k.c.text_muted)
                    .truncate()
                    .shrink(),
            );
        }
        if selected {
            item = item
                .fill(style.selected)
                .border(1.0, k.c.bg_accent)
                .child(icon(&glyphs::CHECK, 14.0).color(k.c.bg_accent));
        }
        let value = choice.value.clone();
        item = item.on_press(move |s: &mut State, _tx: &mut Tx| {
            s.model.dispatch(Action::SetNewModel(value.clone()));
        });
        list = list.child(item);
    }
    Some(panel.child(list))
}

pub fn view(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let gutter = frame.layout.gutter();
    let mut column = col().w_full().max_w(COLUMN).h_full().gap(12.0).child(
        col()
            .key("new-session-scroll")
            .scroll(Default::default())
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .child(row().w_full().center().child(config_card(s, frame))),
    );
    if let Some(error) = error_notice(s, frame) {
        column = column.child(error);
    }
    column = column.child(composer(s, frame));
    col()
        .key("main")
        .label("New session")
        .w_full()
        .h_full()
        .fill(k.c.bg_base)
        .child(header(s, frame))
        .child(
            row()
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .center()
                .px(gutter)
                .pt(12.0)
                .pb(gutter)
                .child(column),
        )
}
