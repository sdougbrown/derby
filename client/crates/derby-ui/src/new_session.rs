//! The lazy new-session screen: a blank session's composer with its setup
//! controls above it. No session exists on the host until the first prompt.
use crate::{
    Frame, State,
    chat_room::{self, ComposerHandlers, ComposerProps, ParticipantChip, ParticipantStatus},
    model::{Action, ActiveView, ModelPickerTarget, NewSessionMode, NewSessionWorktree},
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
    text(label).font(k.ty.small_medium).color(k.c.text_muted)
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
        .key("new-location-section")
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "LOCATION"))
        .child(location_control(s, frame))
}

fn worktree_chip(
    frame: Frame,
    key: &str,
    label: &str,
    active: bool,
    target: NewSessionWorktree,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(28.0);
    row()
        .key(key)
        .role("button")
        .label(format!("Worktree: {label}"))
        .a11y_selected(active)
        .focusable(true)
        .press_on_return()
        .h(height)
        .px(8.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, if active { c.bg_accent } else { c.border_base })
        .hover_fill(c.hover)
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
            s.model
                .dispatch(Action::SetNewSessionWorktree(target.clone()));
        })
}

fn worktree_section(
    s: &State,
    frame: Frame,
    form: &derby_state::new_session_form::NewSessionFormView,
) -> Option<El> {
    if !form.worktree_visible() {
        return None;
    }
    let project = s
        .model
        .new_project
        .as_deref()
        .and_then(|id| s.model.project(Some(id)))?;
    let k = frame.k;
    let selected = &s.model.new_draft.worktree;
    let mut chips = row()
        .key("new-worktree-choice")
        .role("group")
        .label("Worktree")
        .w_full()
        .gap(4.0)
        .scroll_x()
        .child(worktree_chip(
            frame,
            "new-worktree-main",
            "Main",
            *selected == NewSessionWorktree::Main,
            NewSessionWorktree::Main,
        ));
    for worktree in project
        .work
        .worktrees
        .iter()
        .filter(|worktree| !worktree.is_main)
    {
        let active = matches!(selected, NewSessionWorktree::Existing(id) if id == &worktree.id);
        chips = chips.child(worktree_chip(
            frame,
            &format!("new-worktree-{}", worktree.id),
            &worktree.name,
            active,
            NewSessionWorktree::Existing(worktree.id.clone()),
        ));
    }
    chips = chips.child(worktree_chip(
        frame,
        "new-worktree-new",
        "+ New worktree",
        *selected == NewSessionWorktree::New,
        NewSessionWorktree::New,
    ));
    let mut section = col()
        .key("new-worktree-section")
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "WORKTREE"))
        .child(chips);
    if form.new_worktree_inputs_visible() {
        let name = TextInput::new(&s.model.new_draft.new_worktree_name)
            .label("Worktree name")
            .placeholder("Worktree name (e.g. fix-cache)")
            .width(None)
            .height(frame.layout.target(32.0))
            .on_edit(|s: &mut State| &mut s.model.new_draft.new_worktree_name)
            .build(k)
            .key("new-worktree-name");
        let branch = TextInput::new(&s.model.new_draft.new_worktree_branch)
            .label("Branch (optional)")
            .placeholder("Branch (optional — defaults to name)")
            .width(None)
            .height(frame.layout.target(32.0))
            .on_edit(|s: &mut State| &mut s.model.new_draft.new_worktree_branch)
            .build(k)
            .key("new-worktree-branch");
        section = section.child(name).child(branch);
    }
    Some(section)
}

fn host_section(s: &State, frame: Frame) -> El {
    #[cfg(target_arch = "wasm32")]
    {
        let _ = s;
        let _ = frame;
        col()
            .key("new-host-section")
            .w_full()
            .gap(6.0)
            .child(section_label(frame, "HOST"))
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
                .key("new-host-section")
                .w_full()
                .gap(6.0)
                .child(section_label(frame, "HOST"))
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
            .key("new-host-section")
            .w_full()
            .gap(6.0)
            .child(section_label(frame, "HOST"))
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

fn harness_section(
    s: &State,
    frame: Frame,
    form: &derby_state::new_session_form::NewSessionFormView,
) -> Option<El> {
    if !form.harness_visible() {
        return None;
    }
    let choices = s.model.harness_choices()?;
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(28.0);
    let mut choices_row = row()
        .key("harness-choice")
        .role("group")
        .label("Harness")
        .w_full()
        .gap(4.0)
        .flex_wrap()
        .center_y();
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
            .gap(6.0)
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
                icon(crate::icons::harness_icon(&choice), 14.0)
                    .color(if active { c.text_base } else { c.text_muted })
                    .a11y_hidden(),
            )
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
            .key("new-harness-section")
            .w_full()
            .gap(6.0)
            .child(section_label(frame, "HARNESS"))
            .child(choices_row),
    )
}

pub(crate) fn model_trigger_for(
    s: &State,
    frame: Frame,
    target: ModelPickerTarget,
    key: &str,
    description: &str,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let label = s.model.new_model_trigger_label_for(target);
    let available = s.model.new_model_picker_available_for(target);
    let expanded = s.model.new_draft.picker_open && s.model.new_draft.picker_target == Some(target);
    let mut trigger = row()
        .key(key)
        .role("button")
        .label(format!("Model: {label}"))
        .description(description)
        .has_popup(HasPopup::Dialog)
        .expanded(expanded)
        .focusable(available)
        .h(height)
        .w_full()
        .gap(8.0)
        .px(8.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .child(icon(&crate::icons::SMART_TOY, 14.0).color(if available {
            c.bg_accent
        } else {
            c.icon_muted
        }))
        .child(
            text(label)
                .font(k.ty.ui)
                .color(if available { c.text_base } else { c.text_muted })
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        )
        .child(icon(k.glyph.chevron_down, 14.0).color(c.icon_muted));
    if available {
        trigger = trigger
            .press_on_return()
            .hover_fill(c.hover)
            .press_fill(c.pressed)
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.model.open_model_picker(target);
                tx.focus_when_shown("new-model-search", true);
            });
    }
    trigger
}

fn model_trigger(s: &State, frame: Frame) -> El {
    model_trigger_for(
        s,
        frame,
        ModelPickerTarget::Session,
        "new-model-picker",
        "Choose the model for this session",
    )
}

fn mode_toggle(
    s: &State,
    frame: Frame,
    form: &derby_state::new_session_form::NewSessionFormView,
) -> Option<El> {
    if !form.mode_toggle_visible() {
        return None;
    }
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(28.0);
    let current = s.model.new_draft.mode;
    let item = |mode: NewSessionMode, key: &'static str, label: &'static str| -> El {
        let active = current == mode;
        row()
            .key(key)
            .role("button")
            .label(label)
            .a11y_selected(active)
            .focusable(true)
            .press_on_return()
            .h(height)
            .px(12.0)
            .center_y()
            .radius(k.radius.md)
            .border(1.0, if active { c.bg_accent } else { c.border_base })
            .hover_fill(c.hover)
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
                s.model.dispatch(Action::SetNewSessionMode(mode));
            })
    };
    Some(
        col()
            .key("new-mode-section")
            .w_full()
            .gap(6.0)
            .child(section_label(frame, "MODE"))
            .child(
                row()
                    .key("new-session-mode")
                    .role("group")
                    .label("Session or room")
                    .w_full()
                    .gap(4.0)
                    .child(item(NewSessionMode::Session, "new-mode-session", "Session"))
                    .child(item(NewSessionMode::Room, "new-mode-room", "Room")),
            ),
    )
}

fn room_name_section(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let input = TextInput::new(&s.model.new_draft.room.name)
        .label("Room name")
        .placeholder("Room name (optional — defaults from prompt)")
        .width(None)
        .height(frame.layout.target(32.0))
        .on_edit(|s: &mut State| &mut s.model.new_draft.room.name)
        .build(k)
        .key("new-room-name");
    col()
        .key("new-room-name-section")
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "ROOM"))
        .child(input)
}

fn room_dispatch_section(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(28.0);
    let current = s.model.new_draft.room.parallel;
    let item = |parallel: bool, key: &'static str, label: &'static str| -> El {
        let active = current == parallel;
        row()
            .key(key)
            .role("button")
            .label(label)
            .description(if parallel {
                "Every head answers each round"
            } else {
                "Heads relay the turn between them"
            })
            .a11y_selected(active)
            .focusable(true)
            .press_on_return()
            .h(height)
            .px(10.0)
            .center_y()
            .radius(k.radius.md)
            .border(1.0, if active { c.bg_accent } else { c.border_base })
            .hover_fill(c.hover)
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
                s.model.dispatch(Action::SetRoomParallel(parallel));
            })
    };
    col()
        .key("new-room-dispatch-section")
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "DISPATCH"))
        .child(
            row()
                .key("new-room-dispatch")
                .role("group")
                .label("Dispatch mode")
                .w_full()
                .gap(4.0)
                .child(item(false, "new-room-dispatch-relay", "Relay"))
                .child(item(true, "new-room-dispatch-parallel", "Parallel")),
        )
}

fn room_head_card(s: &State, frame: Frame, index: usize) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let chip_height = frame.layout.target(26.0);
    let head = &s.model.new_draft.room.heads[index];
    let name_input = TextInput::new(&head.name)
        .label(format!("Head {} name", index + 1))
        .placeholder("Head name")
        .width(None)
        .height(height)
        .on_edit_opt(move |s: &mut State| {
            s.model
                .new_draft
                .room
                .heads
                .get_mut(index)
                .map(|head| &mut head.name)
        })
        .build(k)
        .key(format!("new-room-head-{index}-name"));
    let mut header = row()
        .w_full()
        .gap(8.0)
        .center_y()
        .child(name_input.grow(1.0).min_w(0.0).shrink());
    if s.model.new_draft.room.heads.len() > 1 {
        header = header.child(
            row()
                .key(format!("new-room-head-{index}-remove"))
                .role("button")
                .label(format!("Remove head {}", index + 1))
                .focusable(true)
                .press_on_return()
                .h(height)
                .px(8.0)
                .center()
                .radius(k.radius.md)
                .border(1.0, c.border_base)
                .hover_fill(c.hover)
                .child(text("Remove").font(k.ty.ui).color(c.text_muted))
                .on_press(move |s: &mut State, _tx: &mut Tx| {
                    s.model.dispatch(Action::RemoveRoomHeadDraft(index));
                }),
        );
    }
    let mut card = col()
        .key(format!("new-room-head-{index}"))
        .w_full()
        .gap(8.0)
        .padding(10.0)
        .radius(k.radius.md)
        .fill(c.bg_base)
        .border(1.0, c.border_base)
        .child(header);
    let mut controls = row()
        .w_full()
        .gap(6.0)
        .center_y()
        .flex_wrap()
        .child(section_label(frame, "HARNESS"));
    for choice in s.model.room_harness_choices() {
        let active = head.harness == choice;
        let target = choice.clone();
        controls = controls.child(
            row()
                .key(format!("new-room-head-{index}-harness-{choice}"))
                .role("button")
                .label(format!("Head {} harness: {choice}", index + 1))
                .a11y_selected(active)
                .focusable(true)
                .press_on_return()
                .h(chip_height)
                .px(8.0)
                .gap(6.0)
                .center_y()
                .radius(k.radius.md)
                .border(1.0, if active { c.bg_accent } else { c.border_base })
                .hover_fill(c.hover)
                .fill(if active {
                    c.layer_01
                } else {
                    Color::TRANSPARENT
                })
                .child(
                    icon(crate::icons::harness_icon(&choice), 14.0)
                        .color(if active { c.text_base } else { c.text_muted })
                        .a11y_hidden(),
                )
                .child(
                    text(&choice)
                        .font(if active { k.ty.ui_medium } else { k.ty.ui })
                        .color(if active { c.text_base } else { c.text_muted }),
                )
                .on_press(move |s: &mut State, _tx: &mut Tx| {
                    s.model.dispatch(Action::SetRoomHeadHarness {
                        index,
                        harness: target.clone(),
                    });
                }),
        );
    }
    let model = model_trigger_for(
        s,
        frame,
        ModelPickerTarget::RoomHead(index),
        &format!("new-room-head-{index}-model"),
        "Choose the model for this head",
    );
    card = card.child(controls.child(row().grow(1.0).min_w(180.0).shrink().child(model)));
    let role_input = TextInput::new(&head.role)
        .label(format!("Head {} role", index + 1))
        .placeholder("Role (optional), e.g. reviewer")
        .width(None)
        .height(height)
        .on_edit_opt(move |s: &mut State| {
            s.model
                .new_draft
                .room
                .heads
                .get_mut(index)
                .map(|head| &mut head.role)
        })
        .build(k)
        .key(format!("new-room-head-{index}-role"));
    card = card.child(role_input);
    let levels = s
        .model
        .reasoning_levels_for(&head.harness, head.model.as_deref());
    if !levels.is_empty() {
        let mut chips = row()
            .w_full()
            .gap(4.0)
            .flex_wrap()
            .center_y()
            .child(section_label(frame, "REASONING"));
        let selected = head.reasoning.clone();
        let make = |key: String, label: String, value: Option<String>| -> El {
            let active = selected == value;
            let target = value.clone();
            row()
                .key(key)
                .role("button")
                .label(format!("Reasoning: {label}"))
                .a11y_selected(active)
                .focusable(true)
                .press_on_return()
                .h(chip_height)
                .px(8.0)
                .center_y()
                .radius(k.radius.md)
                .border(1.0, if active { c.bg_accent } else { c.border_base })
                .hover_fill(c.hover)
                .fill(if active {
                    c.layer_01
                } else {
                    Color::TRANSPARENT
                })
                .child(
                    text(&label)
                        .font(if active { k.ty.ui_medium } else { k.ty.ui })
                        .color(if active { c.text_base } else { c.text_muted }),
                )
                .on_press(move |s: &mut State, _tx: &mut Tx| {
                    s.model.dispatch(Action::SetRoomHeadReasoning {
                        index,
                        level: target.clone(),
                    });
                })
        };
        chips = chips.child(make(
            format!("new-room-head-{index}-reasoning-default"),
            "Default".into(),
            None,
        ));
        for level in &levels {
            chips = chips.child(make(
                format!("new-room-head-{index}-reasoning-{level}"),
                display_level(level),
                Some(level.clone()),
            ));
        }
        card = card.child(chips);
    }
    if let Some((placements, stale)) = s.model.placement_options_for_harness(&head.harness) {
        if stale {
            card = card.child(
                text("Policy changed; placements are unavailable until the supervisor restarts.")
                    .font(k.ty.small)
                    .color(c.text_muted)
                    .wrap(),
            );
        } else {
            let mut chips = row()
                .w_full()
                .gap(4.0)
                .flex_wrap()
                .center_y()
                .child(section_label(frame, "PLACEMENT"));
            let mut options = vec![(
                format!("new-room-head-{index}-placement-local"),
                "On this machine".to_owned(),
                String::new(),
            )];
            for placement in placements {
                options.push((
                    format!("new-room-head-{index}-placement-{}", placement.id.as_str()),
                    placement.description.clone(),
                    placement.id.as_str().to_owned(),
                ));
            }
            for (key, label, value) in options {
                let active = head.placement == value;
                let target = value;
                chips = chips.child(
                    row()
                        .key(key)
                        .role("button")
                        .label(format!("Placement: {label}"))
                        .a11y_selected(active)
                        .focusable(true)
                        .press_on_return()
                        .h(chip_height)
                        .px(8.0)
                        .center_y()
                        .radius(k.radius.md)
                        .border(1.0, if active { c.bg_accent } else { c.border_base })
                        .hover_fill(c.hover)
                        .fill(if active {
                            c.layer_01
                        } else {
                            Color::TRANSPARENT
                        })
                        .child(
                            text(&label)
                                .font(if active { k.ty.ui_medium } else { k.ty.ui })
                                .color(if active { c.text_base } else { c.text_muted }),
                        )
                        .on_press(move |s: &mut State, _tx: &mut Tx| {
                            s.model.dispatch(Action::SetRoomHeadPlacement {
                                index,
                                placement: target.clone(),
                            });
                        }),
                );
            }
            card = card.child(chips);
        }
    }
    let attached = head
        .session_id
        .as_deref()
        .and_then(|id| s.model.session(id))
        .map(|session| session.title.clone());
    let attach_label = attached.as_deref().map_or_else(
        || "Attach session".to_owned(),
        |title| format!("Attached: {title}"),
    );
    let mut attach = row().w_full().gap(4.0).flex_wrap().center_y().child(
        row()
            .key(format!("new-room-head-{index}-attach"))
            .role("button")
            .label(&attach_label)
            .expanded(head.attach_open)
            .a11y_selected(head.session_id.is_some())
            .focusable(true)
            .press_on_return()
            .h(chip_height)
            .px(8.0)
            .center_y()
            .radius(k.radius.md)
            .border(1.0, c.border_base)
            .hover_fill(c.hover)
            .child(
                text(&attach_label)
                    .font(k.ty.ui)
                    .color(if head.session_id.is_some() {
                        c.text_base
                    } else {
                        c.text_muted
                    }),
            )
            .on_press(move |s: &mut State, _tx: &mut Tx| {
                s.model.dispatch(Action::ToggleRoomHeadAttach(index));
            }),
    );
    if head.attach_open {
        let choices = s.model.session_choices();
        if choices.is_empty() {
            attach = attach.child(
                text("No sessions on this host.")
                    .font(k.ty.small)
                    .color(c.text_muted),
            );
        } else {
            attach = attach.child(
                row()
                    .key(format!("new-room-head-{index}-session-new"))
                    .role("button")
                    .label("Start a new session")
                    .a11y_selected(head.session_id.is_none())
                    .focusable(true)
                    .press_on_return()
                    .h(chip_height)
                    .px(8.0)
                    .center_y()
                    .radius(k.radius.md)
                    .border(1.0, c.border_base)
                    .hover_fill(c.hover)
                    .child(text("New session").font(k.ty.small).color(c.text_muted))
                    .on_press(move |s: &mut State, _tx: &mut Tx| {
                        s.model.dispatch(Action::SetRoomHeadSession {
                            index,
                            session_id: None,
                        });
                    }),
            );
            for (id, title) in choices.into_iter().take(12) {
                let active = head.session_id.as_deref() == Some(id.as_str());
                let target = id.clone();
                attach = attach.child(
                    row()
                        .key(format!("new-room-head-{index}-session-{id}"))
                        .role("button")
                        .label(format!("Attach {title}"))
                        .a11y_selected(active)
                        .focusable(true)
                        .press_on_return()
                        .h(chip_height)
                        .px(8.0)
                        .center_y()
                        .radius(k.radius.md)
                        .border(1.0, if active { c.bg_accent } else { c.border_base })
                        .hover_fill(c.hover)
                        .child(
                            text(&title)
                                .font(k.ty.small)
                                .color(if active { c.text_base } else { c.text_muted })
                                .truncate(),
                        )
                        .on_press(move |s: &mut State, _tx: &mut Tx| {
                            s.model.dispatch(Action::SetRoomHeadSession {
                                index,
                                session_id: Some(target.clone()),
                            });
                        }),
                );
            }
        }
    }
    card.child(attach)
}

fn room_heads_section(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let count = s.model.new_draft.room.heads.len();
    let mut section = col()
        .key("new-room-heads")
        .w_full()
        .gap(8.0)
        .child(section_label(frame, "HEADS"));
    for index in 0..count {
        section = section.child(room_head_card(s, frame, index));
    }
    let can_add = count < 32;
    let mut add = row()
        .key("new-room-add-head")
        .role("button")
        .label("Add head")
        .focusable(can_add)
        .press_on_return()
        .disabled(!can_add)
        .h(frame.layout.target(30.0))
        .px(10.0)
        .center()
        .gap(6.0)
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .child(text("+ Add head").font(k.ty.ui).color(if can_add {
            c.text_base
        } else {
            c.text_muted
        }));
    if can_add {
        add = add
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent)
            .on_press(|s: &mut State, _tx: &mut Tx| {
                s.model.dispatch(Action::AddRoomHeadDraft);
            });
    }
    section.child(add)
}

pub(crate) fn display_level(level: &str) -> String {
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

fn reasoning_section(
    s: &State,
    frame: Frame,
    form: &derby_state::new_session_form::NewSessionFormView,
) -> Option<El> {
    if !form.reasoning_enabled() {
        return None;
    }
    let model = s.model.new_selected_model();
    let levels = s
        .model
        .reasoning_levels_for(s.model.new_harness(), model.as_deref());
    if levels.is_empty() {
        return None;
    }
    let height = frame.layout.target(28.0);
    let selected = s.model.new_selected_reasoning();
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
            &display_level(&level),
            active,
            Some(level.clone()),
            height,
        ));
    }
    Some(
        col()
            .key("new-reasoning-section")
            .w_full()
            .gap(4.0)
            .child(section_label(frame, "REASONING"))
            .child(choices),
    )
}

fn model_section(
    s: &State,
    frame: Frame,
    form: &derby_state::new_session_form::NewSessionFormView,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let mut section = col()
        .key("new-model-section")
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "MODEL & REASONING"));
    if form.model_picker_enabled() {
        section = section.child(model_trigger(s, frame));
    } else if form.model_input_enabled() {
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
    if let Some(reasoning) = reasoning_section(s, frame, form) {
        section = section.child(reasoning);
    }
    if form.agy_usage_visible()
        && let Some(usage) = crate::usage::section(
            s,
            frame,
            crate::usage::Keys {
                container: "agy-usage",
                refresh: "agy-usage-refresh",
                label: "USAGE",
            },
            false,
        )
    {
        section = section.child(usage);
    }
    section
}

fn placement_section(
    s: &State,
    frame: Frame,
    form: &derby_state::new_session_form::NewSessionFormView,
) -> Option<El> {
    if !form.placement_section_visible() {
        return None;
    }
    let (placements, _) = s.model.placement_options()?;
    let stale_reason = form.placement_stale_reason();
    let stale = stale_reason.is_some();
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
        .key("new-placement-section")
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "PLACEMENT"))
        .child(choices);
    if let Some(reason) = stale_reason {
        section = section.child(
            text(reason)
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
    let form = s.model.new_session_form();
    let mut card = col()
        .key("new-session-config")
        .w_full()
        .fill(c.layer_01)
        .border(1.0, c.border_base)
        .radius(k.radius.lg)
        .padding(16.0)
        .gap(16.0);
    if let Some(toggle) = mode_toggle(s, frame, &form) {
        card = card.child(toggle);
    }
    card = card
        .child(host_section(s, frame))
        .child(location_section(s, frame));
    if let Some(worktree) = worktree_section(s, frame, &form) {
        card = card.child(worktree);
    }
    if form.room_sections_visible() {
        card = card
            .child(room_name_section(s, frame))
            .child(room_dispatch_section(s, frame))
            .child(room_heads_section(s, frame));
    } else {
        if let Some(harness) = harness_section(s, frame, &form) {
            card = card.child(harness);
        }
        card = card.child(model_section(s, frame, &form));
        if let Some(placement) = placement_section(s, frame, &form) {
            card = card.child(placement);
        }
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
        .spans(crate::draft::skill_highlight_spans(
            &draft.prompt,
            k.c.bg_accent,
        ))
        .label("Prompt")
        .description("Enter sends. Shift+Enter or Ctrl+J adds a line.")
        .on_key_preview(|s: &mut State, event, tx: &mut Tx| {
            if crate::completion::new_session_key(s, event, tx) {
                return true;
            }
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
                s.model.refresh_new_session_prompt();
                return true;
            }
            false
        })
        .placeholder("Ask anything to start a session…")
        .width(None)
        .auto_grow(1, max_rows)
        .wrap_anywhere()
        .read_only(draft.creating)
        .on_edit(|s: &mut State| &mut s.model.new_draft.prompt)
        .on_change(|s: &mut State, _| s.model.refresh_new_session_prompt())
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

fn room_composer(s: &State, frame: Frame) -> El {
    let draft = &s.model.new_draft;
    let max_rows = if frame.height < 320.0 {
        1
    } else if frame.height < 500.0 {
        2
    } else {
        6
    };
    let participants: Vec<ParticipantChip> = draft
        .room
        .heads
        .iter()
        .enumerate()
        .filter_map(|(index, head)| {
            let name = head.name.text.trim();
            if name.is_empty() {
                return None;
            }
            let subtitle = match head.model.as_deref().filter(|model| !model.is_empty()) {
                Some(model) => Some(format!("{} · {model}", head.harness)),
                None => Some(head.harness.clone()),
            };
            let role = head.role.text.trim();
            let status = if s.model.room_harness_choices().contains(&head.harness) {
                ParticipantStatus::Idle
            } else {
                ParticipantStatus::Offline
            };
            Some(ParticipantChip {
                id: name.to_owned(),
                name: name.to_owned(),
                harness: Some(head.harness.clone()),
                subtitle,
                role: (!role.is_empty()).then(|| format!("{role} (#{})", index + 1)),
                status,
                active_tool: None,
                clickable: false,
            })
        })
        .collect();
    let sendable =
        !draft.prompt.text.trim().is_empty() && !draft.creating && !draft.prompt.is_composing();
    chat_room::composer(
        frame,
        ComposerProps {
            key_prefix: "new-session",
            label: "Prompt",
            placeholder: "Ask anything to start a room…",
            hint: "Enter to send · Shift+Enter for a new line",
            edit: &draft.prompt,
            participants: &participants,
            selected_targets: &draft.room.targets,
            send_enabled: sendable,
            busy: draft.creating,
            turn_active: false,
            allow_stop: false,
            read_only: false,
            max_rows,
        },
        ComposerHandlers {
            on_edit_opt: Box::new(|s| Some(&mut s.model.new_draft.prompt)),
            toggle_target: Box::new(|s, name| {
                s.model
                    .dispatch(Action::ToggleNewRoomTarget(name.to_owned()));
            }),
            insert_mention: Box::new(|s, name| {
                s.model
                    .dispatch(Action::InsertNewRoomMention(name.to_owned()));
            }),
            send: Box::new(|s| s.model.send_new_session()),
            stop: None,
        },
    )
}

fn navigate(s: &mut State, event: &KeyEvent, tx: &mut Tx) -> bool {
    let target = s
        .model
        .new_draft
        .picker_target
        .unwrap_or(ModelPickerTarget::Session);
    let choices = s.model.new_model_filtered_choices_for(target);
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
    let view = s.model.view();
    if !(view == ActiveView::NewSession || view == ActiveView::Room)
        || !s.model.new_draft.picker_open
    {
        return None;
    }
    let target = s.model.new_draft.picker_target?;
    if !s.model.new_model_picker_available_for(target) {
        return None;
    }
    let k = frame.k;
    let c = &k.c;
    let style = PickerStyle::new(k, frame.layout);
    let choices = s.model.new_model_filtered_choices_for(target);
    let active = s
        .model
        .new_draft
        .picker_active
        .min(choices.len().saturating_sub(1));
    let active_key = choices.get(active).map(|choice| choice.key.clone());
    let picker_harness = s.model.picker_harness(target);
    let current = s.model.picker_model(target);
    let focus_return = match target {
        ModelPickerTarget::Session => "new-model-picker".to_owned(),
        ModelPickerTarget::RoomHead(index) => format!("new-room-head-{index}-model"),
        ModelPickerTarget::RoomAddHead => "room-add-head-model".to_owned(),
    };
    let anchor = focus_return.clone();
    let is_harness = picker_harness != "poo";
    let loading = is_harness
        && matches!(
            s.model.harness_models.get(&picker_harness),
            Some(derby_state::HarnessModelsState::Idle | derby_state::HarnessModelsState::Loading)
        );
    let codex_empty = picker_harness == "codex"
        && matches!(
            s.model.harness_models.get(&picker_harness),
            Some(derby_state::HarnessModelsState::Ready(result))
                if result.models.is_empty() && result.error.is_none()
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
            if is_harness {
                s.model.refresh_harness_models(&picker_harness, true);
            } else {
                s.model.refresh_models();
            }
        });
    let mut panel = col()
        .key("new-model-popover")
        .role("dialog")
        .label("Choose model")
        .modal(true, |s: &mut State| s.model.close_new_model_picker())
        .focus_return(focus_return)
        .w(360.0)
        .max_h(frame.height * 0.6)
        .anchored_fit(anchor, Side::Bottom, Align::Start, 4.0)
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
    if codex_empty {
        panel = panel.child(
            text("Type any model ID to use it, or leave Default.")
                .key("new-model-hint")
                .padding(8.0)
                .font(k.ty.ui)
                .color(c.text_muted)
                .wrap(),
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
    column = column.child(if s.model.new_draft.mode == NewSessionMode::Room {
        room_composer(s, frame)
    } else {
        composer(s, frame)
    });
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
