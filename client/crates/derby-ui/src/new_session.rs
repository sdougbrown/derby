//! The lazy new-session screen: a blank session's composer with its setup
//! controls above it. No session exists on the host until the first prompt.
use crate::{
    Frame, State,
    chat_room::{ParticipantChip, ParticipantStatus},
    model::{Action, ActiveView, ModelPickerTarget, NewSessionWorktree},
    room_target::{self, RoomTarget},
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
    let height = frame.target(32.0);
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

fn add_agent_button(frame: Frame, key: &str) -> El {
    let k = frame.k;
    let c = &k.c;
    row()
        .key(key)
        .role("button")
        .label("Add agent")
        .description("Add another agent to start a multi-agent session")
        .focusable(true)
        .press_on_return()
        .h(frame.layout.target(24.0))
        .px(8.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .hover_fill(c.hover)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .child(
            text("+ Add agent")
                .font(k.ty.small_medium)
                .color(c.text_base),
        )
        .on_press(|s: &mut State, _tx: &mut Tx| {
            s.model.dispatch(Action::AddRoomHeadDraft);
        })
}

fn harness_section(
    s: &State,
    frame: Frame,
    form: &derby_state::new_session_form::NewSessionFormView,
) -> Option<El> {
    if !form.harness_visible() {
        if form.add_agent_visible() && !form.multi_agent_sections_visible() {
            return Some(
                row()
                    .key("new-agent-header")
                    .w_full()
                    .center_y()
                    .child(section_label(frame, "AGENT").grow(1.0))
                    .child(add_agent_button(frame, "new-session-add-agent")),
            );
        }
        return None;
    }
    let choices = s.model.harness_choices()?;
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(28.0);
    let mut header = row()
        .w_full()
        .center_y()
        .child(section_label(frame, "HARNESS").grow(1.0));
    if form.add_agent_visible() {
        header = header.child(add_agent_button(frame, "new-session-add-agent"));
    }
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
            .child(header)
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
    let height = frame.target(32.0);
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

fn room_name_section(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let input = TextInput::new(&s.model.new_draft.room.name)
        .label("Session name")
        .placeholder("Session name (optional — defaults from prompt)")
        .width(None)
        .height(frame.layout.target(32.0))
        .on_edit(|s: &mut State| &mut s.model.new_draft.room.name)
        .build(k)
        .key("new-room-name");
    col()
        .key("new-room-name-section")
        .w_full()
        .gap(6.0)
        .child(section_label(frame, "SESSION"))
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
                "Every agent answers each round"
            } else {
                "Agents relay the turn between them"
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

pub(crate) fn head_harness_chips(
    s: &State,
    frame: Frame,
    target: crate::model::HeadDraftTarget,
    key_prefix: &str,
    label_prefix: &str,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let chip_height = frame.target(26.0);
    let current = s
        .model
        .head_draft(target)
        .map(|head| head.harness.as_str())
        .unwrap_or("poo");
    let mut controls = row()
        .w_full()
        .gap(4.0)
        .center_y()
        .flex_wrap()
        .child(section_label(frame, "HARNESS"));
    for choice in s.model.room_harness_choices() {
        let active = current == choice;
        let harness = choice.clone();
        controls = controls.child(
            row()
                .key(format!("{key_prefix}-harness-{choice}"))
                .role("button")
                .label(format!("{label_prefix}: {choice}"))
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
                    s.model.dispatch(Action::SetHeadHarness {
                        target,
                        harness: harness.clone(),
                    });
                }),
        );
    }
    controls
}

pub(crate) fn head_reasoning_section(
    s: &State,
    frame: Frame,
    target: crate::model::HeadDraftTarget,
    key_prefix: &str,
) -> Option<El> {
    let head = s.model.head_draft(target)?;
    let levels = s
        .model
        .reasoning_levels_for(&head.harness, head.model.as_deref());
    if levels.is_empty() {
        return None;
    }
    let selected = head.reasoning.clone();
    let mut chips = row()
        .w_full()
        .gap(4.0)
        .flex_wrap()
        .center_y()
        .child(section_label(frame, "REASONING"));
    chips = chips.child(crate::option_chip(
        frame,
        format!("{key_prefix}-reasoning-default"),
        "Default",
        "Reasoning: Default".into(),
        selected.is_none(),
        move |s, _| {
            s.model.dispatch(Action::SetHeadReasoning {
                target,
                level: None,
            });
        },
    ));
    for level in &levels {
        let active = selected.as_deref() == Some(level.as_str());
        let label = display_level(level);
        let value = Some(level.clone());
        chips = chips.child(crate::option_chip(
            frame,
            format!("{key_prefix}-reasoning-{level}"),
            &label,
            format!("Reasoning: {label}"),
            active,
            move |s, _| {
                s.model.dispatch(Action::SetHeadReasoning {
                    target,
                    level: value.clone(),
                });
            },
        ));
    }
    Some(chips)
}

pub(crate) fn head_placement_section(
    s: &State,
    frame: Frame,
    target: crate::model::HeadDraftTarget,
    key_prefix: &str,
) -> Option<El> {
    let head = s.model.head_draft(target)?;
    let (placements, stale) = s.model.placement_options_for_harness(&head.harness)?;
    let k = frame.k;
    let c = &k.c;
    if stale {
        return Some(
            text(derby_state::new_session_form::STALE_PLACEMENTS_REASON)
                .font(k.ty.small)
                .color(c.text_muted)
                .wrap(),
        );
    }
    let selected = head.placement.clone();
    let mut chips = row()
        .w_full()
        .gap(4.0)
        .flex_wrap()
        .center_y()
        .child(section_label(frame, "PLACEMENT"));
    chips = chips.child(crate::option_chip(
        frame,
        format!("{key_prefix}-placement-local"),
        "On this machine",
        "Placement: On this machine".into(),
        selected.is_empty(),
        move |s, _| {
            s.model.dispatch(Action::SetHeadPlacement {
                target,
                placement: String::new(),
            });
        },
    ));
    for placement in placements {
        let value = placement.id.as_str().to_owned();
        let active = selected == value;
        let label = placement.description.clone();
        let accessible = if placement.paddock {
            format!("Placement: {label} (Paddock)")
        } else {
            format!("Placement: {label}")
        };
        let next = value.clone();
        chips = chips.child(crate::option_chip(
            frame,
            format!("{key_prefix}-placement-{value}"),
            &label,
            accessible,
            active,
            move |s, _| {
                s.model.dispatch(Action::SetHeadPlacement {
                    target,
                    placement: next.clone(),
                });
            },
        ));
    }
    Some(chips)
}

fn room_head_card(s: &State, frame: Frame, index: usize) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.target(32.0);
    let chip_height = frame.target(26.0);
    let head = &s.model.new_draft.room.heads[index];
    let name_input = TextInput::new(&head.name)
        .label(format!("Agent {} name", index + 1))
        .placeholder("Agent name")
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
        .on_change(|s: &mut State, _| s.model.refresh_new_session_prompt())
        .build(k)
        .key(format!("new-room-head-{index}-name"));
    let mut header = row()
        .w_full()
        .gap(8.0)
        .center_y()
        .child(name_input.grow(1.0).min_w(0.0).shrink());
    if s.model.new_draft.room.heads.len() > 1 {
        let can_remove = !s.model.new_draft.creating;
        let mut remove = row()
            .key(format!("new-room-head-{index}-remove"))
            .role("button")
            .label(format!("Remove agent {}", index + 1))
            .focusable(can_remove)
            .press_on_return()
            .disabled(!can_remove)
            .h(height)
            .px(8.0)
            .center()
            .radius(k.radius.md)
            .border(1.0, c.border_base)
            .child(text("Remove").font(k.ty.ui).color(c.text_muted));
        if can_remove {
            remove = remove
                .hover_fill(c.hover)
                .on_press(move |s: &mut State, _tx: &mut Tx| {
                    s.model.dispatch(Action::RemoveRoomHeadDraft(index));
                });
        }
        header = header.child(remove);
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
    let target = crate::model::HeadDraftTarget::RoomHead(index);
    let key_prefix = format!("new-room-head-{index}");
    let controls = head_harness_chips(
        s,
        frame,
        target,
        &key_prefix,
        &format!("Agent {} harness", index + 1),
    );
    let model = model_trigger_for(
        s,
        frame,
        target.picker_target(),
        &format!("{key_prefix}-model"),
        "Choose the model for this agent",
    );
    card = card.child(controls.child(row().grow(1.0).min_w(180.0).shrink().child(model)));
    let role_input = TextInput::new(&head.role)
        .label(format!("Agent {} role", index + 1))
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
        .key(format!("{key_prefix}-role"));
    card = card.child(role_input);
    if let Some(reasoning) = head_reasoning_section(s, frame, target, &key_prefix) {
        card = card.child(reasoning);
    }
    if let Some(placement) = head_placement_section(s, frame, target, &key_prefix) {
        card = card.child(placement);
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
        .child(section_label(frame, "AGENTS"));
    for index in 0..count {
        section = section.child(room_head_card(s, frame, index));
    }
    let can_add = count < 32 && !s.model.new_draft.creating;
    let mut add = row()
        .key("new-room-add-head")
        .role("button")
        .label("Add agent")
        .focusable(can_add)
        .press_on_return()
        .disabled(!can_add)
        .h(frame.layout.target(30.0))
        .px(10.0)
        .center()
        .gap(6.0)
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .child(text("+ Add agent").font(k.ty.ui).color(if can_add {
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
    let height = frame.target(28.0);
    let selected = s.model.new_selected_reasoning();
    let mut choices = row()
        .key("new-reasoning-choice")
        .role("group")
        .label("Reasoning")
        .w_full()
        .flex_wrap()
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
    let height = frame.target(28.0);
    let mut choices = row()
        .key("placement-choice")
        .role("group")
        .label("Placement")
        .w_full()
        .flex_wrap()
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
    card = card
        .child(host_section(s, frame))
        .child(location_section(s, frame));
    if let Some(worktree) = worktree_section(s, frame, &form) {
        card = card.child(worktree);
    }
    if form.multi_agent_sections_visible() {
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
        .description(if frame.touch {
            ""
        } else {
            "Enter sends. Shift+Enter or Ctrl+J adds a line."
        })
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
                .child(if frame.touch {
                    el().grow(1.0)
                } else {
                    text("Enter to send · Shift+Enter for a new line")
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate()
                })
                .child(send_button(s, frame, &style)),
        )
}

fn new_room_participants(s: &State) -> Vec<ParticipantChip> {
    s.model
        .new_draft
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
                id: index.to_string(),
                name: name.to_owned(),
                harness: Some(head.harness.clone()),
                subtitle,
                role: (!role.is_empty()).then(|| format!("{role} (#{})", index + 1)),
                status,
                steer: head.harness == "poo",
                queued_count: 0,
                active_tool: None,
                clickable: true,
            })
        })
        .collect()
}

fn compact_target_button(
    s: &State,
    frame: Frame,
    participants: &[ParticipantChip],
    effective: &room_target::EffectiveTarget,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let (label, harness) = match effective {
        room_target::EffectiveTarget::All => ("All".to_owned(), None),
        room_target::EffectiveTarget::Agents(names) if names.len() == 1 => {
            let p = participants
                .iter()
                .find(|p| p.name.eq_ignore_ascii_case(&names[0]));
            (names[0].clone(), p.and_then(|p| p.harness.clone()))
        }
        room_target::EffectiveTarget::Agents(names) => (format!("{} agents", names.len()), None),
    };
    let open = s.model.new_draft.room.compact_targets_open;
    let mut btn = row()
        .key("new-session-target-compact")
        .role("button")
        .label(format!("Target: {label}"))
        .has_popup(HasPopup::Dialog)
        .expanded(open)
        .focusable(true)
        .press_on_return()
        .h(frame.target(32.0))
        .px(8.0)
        .gap(6.0)
        .center_y()
        .shrink()
        .radius(k.radius.md)
        .border(1.0, if open { c.bg_accent } else { c.border_base })
        .hover_fill(c.hover)
        .focus_ring(2.0, -1.0, c.bg_accent);
    if let Some(harness) = harness.as_deref() {
        btn = btn.child(
            icon(crate::icons::harness_icon(harness), 14.0)
                .color(c.text_base)
                .a11y_hidden(),
        );
    }
    btn.child(text(&label).font(k.ty.ui_medium).color(c.text_base))
        .child(icon(k.glyph.chevron_down, 13.0).color(c.icon_muted))
        .on_press(|s: &mut State, tx: &mut Tx| {
            let opening = !s.model.new_draft.room.compact_targets_open;
            s.model.dispatch(Action::ToggleNewRoomCompactTargets);
            if opening {
                tx.focus_when_shown("new-session-compact-target-all", true);
            }
        })
}

fn room_composer(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let style = ComposerStyle::new(k, frame.touch);
    let draft = &s.model.new_draft;
    let max_rows = if frame.height < 320.0 {
        1
    } else if frame.height < 500.0 {
        2
    } else {
        6
    };
    let participants = new_room_participants(s);
    let compact_target_mode = participants.len() > 1
        && (frame.height < 320.0 || (frame.compact() && frame.height < 500.0));
    let agent_names: Vec<String> = participants.iter().map(|p| p.name.clone()).collect();
    let presentation = room_target::present_composer(
        &draft.prompt,
        &participants,
        &draft.room.target,
        &draft.room.skipped_mentions,
        false,
    );
    let effective = &presentation.effective;
    let spans = room_target::highlight_spans(
        &draft.prompt,
        k,
        s.model.new_session_skills(),
        &agent_names,
        &draft.room.skipped_mentions,
    );
    let chips = crate::chat_room::agent_target_strip(
        frame,
        "new-session",
        &participants,
        effective,
        |s, _| {
            s.model
                .dispatch(Action::SelectNewRoomTarget(RoomTarget::All));
        },
        |s, _, participant| {
            s.model
                .dispatch(Action::SelectNewRoomTarget(RoomTarget::Agent(
                    participant.name.clone(),
                )));
        },
    );
    let sendable = presentation.has_content && !draft.creating && !draft.prompt.is_composing();
    let mut field_kit = k.clone();
    field_kit.c.text_faint = c.text_muted;
    let field = TextArea::new(&draft.prompt)
        .plain()
        .spans(spans)
        .label("Prompt")
        .description(if frame.touch {
            ""
        } else {
            "Enter sends. Shift+Enter or Ctrl+J adds a line. Alt+Up/Down switches agent."
        })
        .on_key_preview(|s: &mut State, event, tx: &mut Tx| {
            if crate::completion::new_session_key(s, event, tx) {
                return true;
            }
            if event.mods.alt && !event.mods.ctrl && !event.mods.cmd && !event.mods.shift {
                match event.key {
                    Key::Down => {
                        s.model.dispatch(Action::CycleNewRoomTarget(true));
                        return true;
                    }
                    Key::Up => {
                        s.model.dispatch(Action::CycleNewRoomTarget(false));
                        return true;
                    }
                    _ => {}
                }
            }
            if !(event.mods.ctrl || event.mods.cmd) {
                return false;
            }
            let j = match &event.key {
                Key::Command(ch) => ch.eq_ignore_ascii_case(&'j'),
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
        .placeholder(&presentation.placeholder)
        .width(None)
        .auto_grow(1, max_rows)
        .wrap_anywhere()
        .read_only(draft.creating)
        .on_edit(|s: &mut State| &mut s.model.new_draft.prompt)
        .on_change(|s: &mut State, _| s.model.refresh_new_session_prompt())
        .on_submit(move |s: &mut State, _| {
            if sendable {
                s.model.send_new_session();
            }
        })
        .build(&field_kit)
        .min_h(style.target)
        .key("new-session-input");
    let send_btn = if draft.creating {
        row()
            .key("new-session-send")
            .role("status")
            .label("Creating session")
            .busy(true)
            .w(112.0)
            .h(style.target)
            .center()
            .radius(k.radius.md)
            .fill(yellow())
            .child(Spinner::new().size(16.0).color(on_yellow()).build(k))
    } else {
        let mut button = row()
            .key("new-session-send")
            .role("button")
            .label("Send")
            .description("Create the multi-agent session and send this prompt")
            .focusable(sendable)
            .press_on_return()
            .disabled(!sendable)
            .w(112.0)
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
    };
    let mut panel = col()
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
        );
    if !compact_target_mode {
        panel = panel.child(chips);
    }
    let mut footer = row().w_full().px(8.0).pb(8.0).gap(8.0).center_y();
    if compact_target_mode {
        footer = footer.child(compact_target_button(s, frame, &participants, effective));
    }
    footer = footer
        .child(if frame.touch {
            el().grow(1.0)
        } else {
            text("Enter to send · Alt+↑↓ to switch agent")
                .font(k.ty.small)
                .color(c.text_muted)
                .grow(1.0)
                .min_w(0.0)
                .truncate()
        })
        .child(send_btn);
    panel.child(field).child(footer)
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
    if view == ActiveView::NewSession && s.model.new_draft.room.compact_targets_open {
        let participants = new_room_participants(s);
        let compact_target_mode = participants.len() > 1
            && (frame.height < 320.0 || (frame.compact() && frame.height < 500.0));
        if compact_target_mode {
            let k = frame.k;
            let c = &k.c;
            let draft = &s.model.new_draft;
            let agent_names: Vec<String> = participants.iter().map(|p| p.name.clone()).collect();
            let pills: Vec<_> = draft.prompt.pills().map(|(r, _)| r).collect();
            let effective = room_target::effective_target(
                &draft.prompt.text,
                &agent_names,
                &pills,
                &draft.room.target,
                &draft.room.skipped_mentions,
            );
            let all_selected = matches!(effective, room_target::EffectiveTarget::All);
            let mut list = col()
                .role("listbox")
                .label("Target agent")
                .w_full()
                .gap(2.0)
                .min_h(0.0)
                .shrink()
                .scroll(Default::default())
                .child(
                    row()
                        .key("new-session-compact-target-all")
                        .role("option")
                        .label("All agents")
                        .a11y_selected(all_selected)
                        .focusable(true)
                        .press_on_return()
                        .w_full()
                        .h(frame.target(36.0))
                        .px(10.0)
                        .center_y()
                        .radius(k.radius.md)
                        .fill(if all_selected {
                            c.bg_accent.alpha(0.14)
                        } else {
                            Color::TRANSPARENT
                        })
                        .hover_fill(c.hover)
                        .child(text("All").font(k.ty.ui_medium).color(c.text_base))
                        .on_press(|s: &mut State, _: &mut Tx| {
                            s.model
                                .dispatch(Action::SelectNewRoomTarget(RoomTarget::All));
                        }),
                );
            for p in &participants {
                let selected = match &effective {
                    room_target::EffectiveTarget::All => false,
                    room_target::EffectiveTarget::Agents(names) => {
                        names.iter().any(|n| n.eq_ignore_ascii_case(&p.name))
                    }
                };
                let name = p.name.clone();
                let mut item = row()
                    .key(format!("new-session-compact-target-{}", p.id))
                    .role("option")
                    .label(&p.name)
                    .a11y_selected(selected)
                    .focusable(true)
                    .press_on_return()
                    .w_full()
                    .h(frame.target(36.0))
                    .px(10.0)
                    .gap(8.0)
                    .center_y()
                    .radius(k.radius.md)
                    .fill(if selected {
                        c.bg_accent.alpha(0.14)
                    } else {
                        Color::TRANSPARENT
                    })
                    .hover_fill(c.hover);
                if let Some(harness) = p.harness.as_deref() {
                    item = item.child(
                        icon(crate::icons::harness_icon(harness), 14.0)
                            .color(c.text_muted)
                            .a11y_hidden(),
                    );
                }
                item = item
                    .child(
                        text(&p.name)
                            .font(k.ty.ui_medium)
                            .color(c.text_base)
                            .grow(1.0)
                            .min_w(0.0)
                            .truncate(),
                    )
                    .on_press(move |s: &mut State, _: &mut Tx| {
                        s.model
                            .dispatch(Action::SelectNewRoomTarget(RoomTarget::Agent(name.clone())));
                    });
                list = list.child(item);
            }
            return Some(
                col()
                    .key("new-session-compact-targets-popover")
                    .role("dialog")
                    .label("Choose target agent")
                    .modal(true, |s: &mut State| {
                        s.model.new_draft.room.compact_targets_open = false
                    })
                    .focus_return("new-session-target-compact")
                    .w((frame.width - 24.0).min(260.0))
                    .max_h(frame.height * 0.55)
                    .anchored_fit("new-session-target-compact", Side::Top, Align::Start, 4.0)
                    .anchored_in("main")
                    .radius(k.radius.lg)
                    .fill(c.surface_float)
                    .border(1.0, c.border_base)
                    .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
                    .padding(6.0)
                    .child(list),
            );
        }
    }
    if !(view == ActiveView::NewSession || view == ActiveView::Room || view == ActiveView::Session)
        || !s.model.new_draft.picker_open
    {
        return None;
    }
    let target = s.model.new_draft.picker_target?;
    if view == ActiveView::Session && target != ModelPickerTarget::SessionPromote {
        return None;
    }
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
        ModelPickerTarget::SessionPromote => "session-promote-model".to_owned(),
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
        .height(frame.target(36.0))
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
        .w((frame.width - 24.0).min(360.0))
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
    column = column.child(if s.model.new_session_is_multi_agent() {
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
