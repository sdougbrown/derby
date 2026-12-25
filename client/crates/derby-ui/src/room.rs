//! The unified multi-agent session view: header with Agents popover,
//! stream, inline permissions, mid-session promotion bar, and target-chip composer.
use crate::{
    Frame, State,
    chat_room::{
        self, MessageAuthor, MessageCard, ParticipantChip, ParticipantStatus, PermissionCard,
    },
    model::{Action, ActiveView, ModelPickerTarget, Primary},
    option_chip,
    room_target::{self, ActionVerb, EffectiveTarget, RoomTarget},
};
use derby_theme::{COLUMN, ComposerStyle, HEADING, Layout, TranscriptStyle, on_yellow, yellow};
use derby_wire::derby::RoomHeadStatus;
use rune::{Align, Color, El, HasPopup, Key, ScrollSpec, Side, Tx, col, el, icon, row, text};
use rune_kit_core::{Spinner, TextArea, TextInput, glyphs};

fn participant_status(status: RoomHeadStatus) -> ParticipantStatus {
    match status {
        RoomHeadStatus::Idle => ParticipantStatus::Idle,
        RoomHeadStatus::Working => ParticipantStatus::Working,
        RoomHeadStatus::Waiting => ParticipantStatus::Waiting,
        RoomHeadStatus::Errored => ParticipantStatus::Errored,
    }
}

pub(crate) fn head_participants(
    detail: &derby_wire::derby::RoomDetail,
    watched: &derby_state::WatchedRoom,
) -> Vec<ParticipantChip> {
    detail
        .heads
        .iter()
        .map(|head| {
            let stream = watched.streams.get(head.name.as_str());
            let active_tool = head
                .active_tool
                .clone()
                .or_else(|| stream.and_then(|stream| stream.active_tool.clone()));
            let subtitle = match head.model.as_deref().filter(|model| !model.is_empty()) {
                Some(model) => Some(format!("{} · {model}", head.harness)),
                None => Some(head.harness.to_string()),
            };
            ParticipantChip {
                id: head.name.to_string(),
                name: head.name.to_string(),
                harness: Some(head.harness.to_string()),
                subtitle,
                role: head.role.clone(),
                status: participant_status(head.status),
                steer: head.steer.unwrap_or(false),
                queued_count: head.queued_count.unwrap_or(0),
                active_tool,
                clickable: true,
            }
        })
        .collect()
}

/// Fixed 12px status slot so target chips never shift width as agents transition.
pub(crate) fn status_slot(frame: Frame, status: ParticipantStatus) -> El {
    let k = frame.k;
    let c = &k.c;
    match status {
        ParticipantStatus::Working => Spinner::new()
            .size(12.0)
            .color(c.bg_accent)
            .build(k)
            .role("status")
            .label("Working"),
        ParticipantStatus::Waiting => icon(&crate::icons::PAUSE_CIRCLE, 12.0)
            .color(c.warning.fg)
            .role("status")
            .label("Waiting for permission"),
        ParticipantStatus::Errored => icon(&crate::icons::ERROR_OUTLINE, 12.0)
            .color(c.danger.fg)
            .role("status")
            .label("Errored"),
        ParticipantStatus::Idle | ParticipantStatus::Offline => el().size(12.0, 12.0).a11y_hidden(),
    }
}

fn header(
    s: &State,
    frame: Frame,
    room_id: &str,
    name: &str,
    detail: Option<&derby_wire::derby::RoomDetail>,
    summary: Option<&derby_wire::derby::RoomSummary>,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let gutter = if frame.compact() {
        12.0
    } else {
        frame.layout.gutter()
    };
    let project_id = detail
        .and_then(|detail| detail.project_id.as_ref())
        .or_else(|| summary.and_then(|summary| summary.project_id.as_ref()))
        .map(|id| id.to_string());
    let project = project_id
        .as_deref()
        .and_then(|id| s.model.project(Some(id)));
    let project_name = project.map_or("Isolated", |project| project.name.as_str());
    let tint = project.map_or(c.icon_muted, |project| {
        derby_theme::project_color(k, &project.id)
    });
    let heads = detail
        .map(|detail| detail.heads.len())
        .or_else(|| summary.map(|summary| summary.head_count as usize))
        .unwrap_or(0);
    let height = frame.layout.target(30.0);
    let first_agent_open = detail
        .and_then(|d| d.heads.first())
        .map(|h| format!("room-agent-open-{}", h.name));

    let mut bar = if frame.compact() {
        crate::sidebar::compact_header(s, frame)
    } else {
        row().h(52.0).w_full().px(gutter).gap(8.0).center_y()
    }
    .key("room-header")
    .child(
        text(name)
            .key("room-title")
            .font(k.text(HEADING))
            .color(c.text_base)
            .grow(1.0)
            .min_w(0.0)
            .truncate(),
    );

    if !frame.compact() {
        let agents_label = if heads == 1 {
            "1 agent".to_owned()
        } else {
            format!("{heads} agents")
        };
        let agents_open = s.model.room_view.agents_open;
        let agents_button = row()
            .key("room-agents-trigger")
            .role("button")
            .label(format!("Agents: {agents_label}"))
            .has_popup(HasPopup::Dialog)
            .expanded(agents_open)
            .focusable(true)
            .press_on_return()
            .h(height)
            .px(8.0)
            .gap(5.0)
            .center_y()
            .radius(k.radius.md)
            .border(
                1.0,
                if agents_open {
                    c.bg_accent
                } else {
                    c.border_base
                },
            )
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent)
            .child(
                text(&agents_label)
                    .font(k.ty.small_medium)
                    .color(c.text_base),
            )
            .child(icon(k.glyph.chevron_down, 13.0).color(c.icon_muted))
            .on_press(move |s: &mut State, tx: &mut Tx| {
                let opening = !s.model.room_view.agents_open;
                s.model.dispatch(Action::ToggleRoomAgents);
                if opening && let Some(focus_key) = &first_agent_open {
                    tx.focus_when_shown(focus_key.clone(), true);
                }
            });
        let add_open = s.model.room_view.add_open;
        let add = row()
            .key("room-add-head")
            .role("button")
            .label("Add agent")
            .expanded(add_open)
            .focusable(true)
            .press_on_return()
            .h(height)
            .px(9.0)
            .center_y()
            .gap(4.0)
            .radius(k.radius.md)
            .border(1.0, if add_open { c.bg_accent } else { c.border_base })
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent)
            .child(text("+ Add agent").font(k.ty.ui).color(c.text_base))
            .on_press(|s: &mut State, _: &mut Tx| {
                s.model.dispatch(Action::ToggleRoomAddHead);
            });
        bar = bar
            .child(
                row()
                    .key("room-location")
                    .gap(6.0)
                    .center_y()
                    .max_w(152.0)
                    .h(height)
                    .px(8.0)
                    .radius(k.radius.md)
                    .border(1.0, c.border_base)
                    .child(icon(&glyphs::FOLDER, 13.0).color(tint))
                    .child(
                        text(project_name)
                            .font(k.ty.ui)
                            .color(c.text_muted)
                            .truncate(),
                    ),
            )
            .child(agents_button)
            .child(add);
    }

    if s.model.room_view.delete_confirm {
        let rid = room_id.to_owned();
        bar = bar
            .child(
                text("Delete session?")
                    .font(k.ty.ui)
                    .color(c.text_base)
                    .shrink(),
            )
            .child(
                row()
                    .key("room-delete-cancel")
                    .role("button")
                    .label("Cancel")
                    .focusable(true)
                    .press_on_return()
                    .h(height)
                    .px(9.0)
                    .center()
                    .radius(k.radius.md)
                    .border(1.0, c.border_base)
                    .hover_fill(c.hover)
                    .child(text("Cancel").font(k.ty.ui).color(c.text_base))
                    .on_press(|s: &mut State, _: &mut Tx| {
                        s.model.dispatch(Action::CancelDeleteRoom);
                    }),
            )
            .child(
                row()
                    .key("room-delete-confirm")
                    .role("button")
                    .label("Delete session")
                    .focusable(true)
                    .press_on_return()
                    .h(height)
                    .px(9.0)
                    .center()
                    .radius(k.radius.md)
                    .fill(c.danger.bg)
                    .border(1.0, c.danger.border)
                    .hover(c.hover)
                    .child(text("Delete").font(k.ty.ui_medium).color(c.danger.fg))
                    .on_press(move |s: &mut State, _: &mut Tx| {
                        s.model.dispatch(Action::DeleteRoom(rid.clone()));
                    }),
            );
    } else {
        bar = bar.child(crate::menu::room_trigger(s, frame));
    }
    bar
}

fn add_head_bar(s: &State, frame: Frame, room_id: &str) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let view = &s.model.room_view;
    let name = TextInput::new(&view.add_name)
        .label("New agent name")
        .placeholder("Agent name")
        .width(None)
        .height(height)
        .on_edit(|s: &mut State| &mut s.model.room_view.add_name)
        .build(k)
        .key("room-add-head-name");
    let mut harness = row()
        .w_full()
        .gap(4.0)
        .center_y()
        .flex_wrap()
        .child(text("HARNESS").font(k.ty.small_medium).color(c.text_muted));
    for choice in s.model.room_harness_choices() {
        let active = view.add_harness == choice;
        let target = choice.clone();
        harness = harness.child(
            row()
                .key(format!("room-add-head-harness-{choice}"))
                .role("button")
                .label(format!("Harness: {choice}"))
                .a11y_selected(active)
                .focusable(true)
                .press_on_return()
                .h(frame.layout.target(26.0))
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
                .on_press(move |s: &mut State, _: &mut Tx| {
                    s.model
                        .dispatch(Action::SetRoomAddHeadHarness(target.clone()));
                }),
        );
    }
    let model = crate::new_session::model_trigger_for(
        s,
        frame,
        ModelPickerTarget::RoomAddHead,
        "room-add-head-model",
        "Choose the model for the new agent",
    );
    let role = TextInput::new(&view.add_role)
        .label("New agent role")
        .placeholder("Role (optional)")
        .width(None)
        .height(height)
        .on_edit(|s: &mut State| &mut s.model.room_view.add_role)
        .build(k)
        .key("room-add-head-role");
    let rid = room_id.to_owned();
    let allow_yellow = s.model.primary() == Some(Primary::Send);
    let mut submit = row()
        .key("room-add-head-submit")
        .role("button")
        .label("Add agent to session")
        .focusable(true)
        .press_on_return()
        .h(height)
        .px(12.0)
        .center()
        .radius(k.radius.md)
        .hover(c.hover)
        .press(c.pressed)
        .child(
            text("Add agent")
                .font(k.ty.ui_medium)
                .color(if allow_yellow {
                    on_yellow()
                } else {
                    c.text_base
                }),
        );
    submit = if allow_yellow {
        submit.fill(yellow())
    } else {
        submit.fill(c.bg_base).border(1.0, c.border_base)
    }
    .on_press(move |s: &mut State, _: &mut Tx| {
        let name = s.model.room_view.add_name.text.clone();
        let harness = s.model.room_view.add_harness.clone();
        let model = s.model.room_view.add_model.clone();
        let reasoning = s.model.room_view.add_reasoning.clone();
        let placement = s.model.room_view.add_placement.clone();
        let role = s.model.room_view.add_role.text.trim().to_owned();
        s.model.dispatch(Action::AddRoomHead {
            room_id: rid.clone(),
            name,
            harness,
            model,
            reasoning,
            placement: (!placement.is_empty()).then_some(placement),
            role: (!role.is_empty()).then_some(role),
        });
    });
    let mut bar = col()
        .key("room-add-head-bar")
        .w_full()
        .gap(8.0)
        .padding(10.0)
        .radius(k.radius.md)
        .fill(c.layer_01)
        .border(1.0, c.border_base)
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(name.grow(1.0).min_w(140.0).shrink())
                .child(role.grow(1.0).min_w(120.0).shrink())
                .child(submit),
        )
        .child(harness)
        .child(model);
    let levels = s
        .model
        .reasoning_levels_for(&view.add_harness, view.add_model.as_deref());
    if !levels.is_empty() {
        let selected = view.add_reasoning.clone();
        let mut chips = row().w_full().gap(4.0).flex_wrap().center_y().child(
            text("REASONING")
                .font(k.ty.small_medium)
                .color(c.text_muted),
        );
        chips = chips.child(option_chip(
            frame,
            "room-add-head-reasoning-default".into(),
            "Default",
            "Reasoning: Default".into(),
            selected.is_none(),
            |s, _| s.model.dispatch(Action::SetRoomAddHeadReasoning(None)),
        ));
        for level in levels {
            let active = selected.as_deref() == Some(level.as_str());
            let label = crate::new_session::display_level(&level);
            let value = Some(level.clone());
            chips = chips.child(option_chip(
                frame,
                format!("room-add-head-reasoning-{level}"),
                &label,
                format!("Reasoning: {label}"),
                active,
                move |s, _| {
                    s.model
                        .dispatch(Action::SetRoomAddHeadReasoning(value.clone()));
                },
            ));
        }
        bar = bar.child(chips);
    }
    if let Some((placements, stale)) = s.model.placement_options_for_harness(&view.add_harness) {
        if stale {
            bar = bar.child(
                text("Policy changed; placements are unavailable until the supervisor restarts.")
                    .font(k.ty.small)
                    .color(c.text_muted)
                    .wrap(),
            );
        } else {
            let selected = view.add_placement.clone();
            let mut chips = row().w_full().gap(4.0).flex_wrap().center_y().child(
                text("PLACEMENT")
                    .font(k.ty.small_medium)
                    .color(c.text_muted),
            );
            chips = chips.child(option_chip(
                frame,
                "room-add-head-placement-local".into(),
                "On this machine",
                "Placement: On this machine".into(),
                selected.is_empty(),
                |s, _| {
                    s.model
                        .dispatch(Action::SetRoomAddHeadPlacement(String::new()));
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
                let target = value.clone();
                chips = chips.child(option_chip(
                    frame,
                    format!("room-add-head-placement-{value}"),
                    &label,
                    accessible,
                    active,
                    move |s, _| {
                        s.model
                            .dispatch(Action::SetRoomAddHeadPlacement(target.clone()));
                    },
                ));
            }
            bar = bar.child(chips);
        }
    }
    if let Some(error) = &view.add_error {
        bar = bar.child(
            text(error)
                .key("room-add-head-error")
                .role("alert")
                .font(k.ty.ui)
                .color(c.danger.fg)
                .wrap(),
        );
    }
    bar
}

/// Compact inline `+ Add agent` promotion bar mounted inside a 1-agent session.
pub(crate) fn promote_bar(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let promote = &s.model.session_promote;
    let name = TextInput::new(&promote.name)
        .label("New agent name")
        .placeholder("Agent name")
        .width(None)
        .height(height)
        .on_edit(|s: &mut State| &mut s.model.session_promote.name)
        .build(k)
        .key("session-promote-name");
    let role = TextInput::new(&promote.role)
        .label("New agent role")
        .placeholder("Role (optional)")
        .width(None)
        .height(height)
        .on_edit(|s: &mut State| &mut s.model.session_promote.role)
        .build(k)
        .key("session-promote-role");
    let mut harness = row()
        .w_full()
        .gap(4.0)
        .center_y()
        .flex_wrap()
        .child(text("HARNESS").font(k.ty.small_medium).color(c.text_muted));
    for choice in s.model.room_harness_choices() {
        let active = promote.harness == choice;
        let target = choice.clone();
        harness = harness.child(
            row()
                .key(format!("session-promote-harness-{choice}"))
                .role("button")
                .label(format!("Harness: {choice}"))
                .a11y_selected(active)
                .focusable(true)
                .press_on_return()
                .h(frame.layout.target(26.0))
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
                .on_press(move |s: &mut State, _: &mut Tx| {
                    s.model
                        .dispatch(Action::SetSessionPromoteHarness(target.clone()));
                }),
        );
    }
    let model = crate::new_session::model_trigger_for(
        s,
        frame,
        ModelPickerTarget::SessionPromote,
        "session-promote-model",
        "Choose the model for the new agent",
    );
    let cancel = row()
        .key("session-promote-cancel")
        .role("button")
        .label("Cancel")
        .focusable(true)
        .press_on_return()
        .h(height)
        .px(10.0)
        .center()
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .hover_fill(c.hover)
        .child(text("Cancel").font(k.ty.ui).color(c.text_muted))
        .on_press(|s: &mut State, _: &mut Tx| {
            s.model.dispatch(Action::ToggleSessionAddAgent);
        });
    let submit = if promote.promoting {
        row()
            .key("session-promote-submit")
            .role("status")
            .label("Adding agent")
            .busy(true)
            .h(height)
            .px(12.0)
            .center()
            .gap(6.0)
            .radius(k.radius.md)
            .fill(yellow())
            .child(Spinner::new().size(14.0).color(on_yellow()).build(k))
            .child(text("Adding…").font(k.ty.ui_medium).color(on_yellow()))
    } else {
        row()
            .key("session-promote-submit")
            .role("button")
            .label("Add agent to session")
            .focusable(true)
            .press_on_return()
            .h(height)
            .px(12.0)
            .center()
            .radius(k.radius.md)
            .fill(yellow())
            .hover(c.hover)
            .press(c.pressed)
            .child(text("Add agent").font(k.ty.ui_medium).color(on_yellow()))
            .on_press(|s: &mut State, _: &mut Tx| {
                s.model.dispatch(Action::PromoteSessionToRoom);
            })
    };
    let mut bar = col()
        .key("session-promote-bar")
        .w_full()
        .gap(8.0)
        .padding(10.0)
        .radius(k.radius.md)
        .fill(c.layer_01)
        .border(1.0, c.border_base)
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(name.grow(1.0).min_w(140.0).shrink())
                .child(role.grow(1.0).min_w(120.0).shrink())
                .child(cancel)
                .child(submit),
        )
        .child(harness)
        .child(model);
    let levels = s
        .model
        .reasoning_levels_for(&promote.harness, promote.model.as_deref());
    if !levels.is_empty() {
        let selected = promote.reasoning.clone();
        let mut chips = row().w_full().gap(4.0).flex_wrap().center_y().child(
            text("REASONING")
                .font(k.ty.small_medium)
                .color(c.text_muted),
        );
        chips = chips.child(option_chip(
            frame,
            "session-promote-reasoning-default".into(),
            "Default",
            "Reasoning: Default".into(),
            selected.is_none(),
            |s, _| s.model.dispatch(Action::SetSessionPromoteReasoning(None)),
        ));
        for level in levels {
            let active = selected.as_deref() == Some(level.as_str());
            let label = crate::new_session::display_level(&level);
            let value = Some(level.clone());
            chips = chips.child(option_chip(
                frame,
                format!("session-promote-reasoning-{level}"),
                &label,
                format!("Reasoning: {label}"),
                active,
                move |s, _| {
                    s.model
                        .dispatch(Action::SetSessionPromoteReasoning(value.clone()));
                },
            ));
        }
        bar = bar.child(chips);
    }
    if let Some((placements, stale)) = s.model.placement_options_for_harness(&promote.harness) {
        if stale {
            bar = bar.child(
                text("Policy changed; placements are unavailable until the supervisor restarts.")
                    .font(k.ty.small)
                    .color(c.text_muted)
                    .wrap(),
            );
        } else {
            let selected = promote.placement.clone();
            let mut chips = row().w_full().gap(4.0).flex_wrap().center_y().child(
                text("PLACEMENT")
                    .font(k.ty.small_medium)
                    .color(c.text_muted),
            );
            chips = chips.child(option_chip(
                frame,
                "session-promote-placement-local".into(),
                "On this machine",
                "Placement: On this machine".into(),
                selected.is_empty(),
                |s, _| {
                    s.model
                        .dispatch(Action::SetSessionPromotePlacement(String::new()));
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
                let target = value.clone();
                chips = chips.child(option_chip(
                    frame,
                    format!("session-promote-placement-{value}"),
                    &label,
                    accessible,
                    active,
                    move |s, _| {
                        s.model
                            .dispatch(Action::SetSessionPromotePlacement(target.clone()));
                    },
                ));
            }
            bar = bar.child(chips);
        }
    }
    if let Some(error) = &promote.error {
        bar = bar.child(
            text(error)
                .key("session-promote-error")
                .role("alert")
                .font(k.ty.ui)
                .color(c.danger.fg)
                .wrap(),
        );
    }
    bar
}

fn stream(
    s: &State,
    frame: Frame,
    detail: &derby_wire::derby::RoomDetail,
    watched: &derby_state::WatchedRoom,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let style = TranscriptStyle::new(k, s.appearance.density, frame.layout);
    let participants: Vec<String> = detail
        .heads
        .iter()
        .map(|head| head.name.to_string())
        .collect();
    let mut list = col()
        .key("room-stream")
        .role("region")
        .label("Session stream")
        .focusable(true)
        .tab_index(-1)
        .grow(1.0)
        .min_h(0.0)
        .w_full()
        .scroll(ScrollSpec::stick_bottom())
        .py(10.0)
        .gap(8.0 + style.gap);
    for event in &watched.events {
        let key = format!("room-event-{}", event.seq);
        let timestamp = event.at.format("%H:%M").to_string();
        let mode = event.mode.as_ref().map(|mode| mode.to_string());
        let author_harness = (event.kind == derby_wire::derby::RoomEventKind::HeadOutput)
            .then(|| {
                detail
                    .heads
                    .iter()
                    .find(|head| head.name.as_str() == event.author.as_str())
                    .map(|head| head.harness.to_string())
            })
            .flatten();
        let card = MessageCard {
            key: &key,
            author: &event.author,
            author_kind: match event.kind {
                derby_wire::derby::RoomEventKind::HumanInput => MessageAuthor::Human,
                derby_wire::derby::RoomEventKind::HeadOutput => MessageAuthor::Participant,
                derby_wire::derby::RoomEventKind::Governor
                | derby_wire::derby::RoomEventKind::System => MessageAuthor::System,
            },
            author_harness: author_harness.as_deref(),
            targets: &event.targets,
            timestamp: Some(&timestamp),
            depth: event.depth,
            mode: mode.as_deref(),
            body: &event.body,
            streaming: false,
            active_tool: None,
            participants: &participants,
        };
        list = list.child(chat_room::message_card(frame, &style, card));
    }
    for (head, live) in &watched.streams {
        if !(live.streaming || !live.text.is_empty() || live.active_tool.is_some()) {
            continue;
        }
        let key = format!("room-stream-{head}");
        let author_harness = detail
            .heads
            .iter()
            .find(|item| item.name.as_str() == head.as_str())
            .map(|item| item.harness.to_string());
        let card = MessageCard {
            key: &key,
            author: head,
            author_kind: MessageAuthor::Participant,
            author_harness: author_harness.as_deref(),
            targets: &[],
            timestamp: None,
            depth: 0,
            mode: None,
            body: &live.text,
            streaming: live.streaming || live.active_tool.is_some(),
            active_tool: live.active_tool.as_deref(),
            participants: &participants,
        };
        list = list.child(chat_room::message_card(frame, &style, card));
    }
    for ask in &detail.pending_asks {
        let key = format!("room-permission-{}", ask.ask_id);
        let head = ask.head.to_string();
        let ask_id = ask.ask_id.to_string();
        let card = PermissionCard {
            key: &key,
            head: &head,
            tool: &ask.tool,
            summary: &ask.summary,
            participants: &participants,
        };
        let rid = detail.room_id.to_string();
        let answer_head = head.clone();
        let answer_ask = ask_id.clone();
        list = list.child(chat_room::permission_card(
            frame,
            &style,
            card,
            move |s, decision| {
                s.model.dispatch(Action::AnswerRoomPermission {
                    room_id: rid.clone(),
                    head: answer_head.clone(),
                    ask_id: answer_ask.clone(),
                    decision: decision.to_owned(),
                });
            },
        ));
    }
    if watched.events.is_empty() && watched.streams.is_empty() && detail.pending_asks.is_empty() {
        list = list.child(
            text("Send a message to start the session.")
                .key("room-empty")
                .font(k.ty.ui)
                .color(c.text_muted)
                .py(8.0),
        );
    }
    list
}

fn target_chip_row(
    frame: Frame,
    room_id: &str,
    participants: &[ParticipantChip],
    effective: &EffectiveTarget,
    pending_asks: &[derby_wire::derby::RoomPendingAsk],
) -> El {
    let k = frame.k;
    let c = &k.c;
    let chip_height = if frame.layout == Layout::Wide {
        28.0
    } else {
        44.0
    };
    let all_selected = matches!(effective, EffectiveTarget::All);
    let rid_all = room_id.to_owned();
    let mut strip = row()
        .key("room-targets")
        .role("group")
        .label("Target agent")
        .w_full()
        .gap(4.0)
        .px(8.0)
        .pt(8.0)
        .center_y()
        .scroll_x();
    strip = strip.child(
        row()
            .key("room-target-all")
            .role("button")
            .label("Target: All agents")
            .a11y_selected(all_selected)
            .focusable(true)
            .press_on_return()
            .h(chip_height)
            .px(9.0)
            .center_y()
            .shrink()
            .radius(k.radius.md)
            .border(
                1.0,
                if all_selected {
                    c.bg_accent
                } else {
                    Color::TRANSPARENT
                },
            )
            .fill(if all_selected {
                c.bg_accent.alpha(0.14)
            } else {
                Color::TRANSPARENT
            })
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent)
            .child(text("All").font(k.ty.ui_medium).color(if all_selected {
                c.text_base
            } else {
                c.text_muted
            }))
            .on_press(move |s: &mut State, _: &mut Tx| {
                s.model.dispatch(Action::SelectRoomTarget {
                    room_id: rid_all.clone(),
                    target: RoomTarget::All,
                });
            }),
    );
    for participant in participants {
        let selected = match effective {
            EffectiveTarget::All => false,
            EffectiveTarget::Agents(names) => names
                .iter()
                .any(|n| n.eq_ignore_ascii_case(&participant.name)),
        };
        let rid = room_id.to_owned();
        let name = participant.name.clone();
        let waiting_ask_key = (participant.status == ParticipantStatus::Waiting).then(|| {
            pending_asks
                .iter()
                .find(|ask| ask.head.to_string().eq_ignore_ascii_case(&participant.name))
                .map(|ask| format!("room-permission-{}", ask.ask_id))
        });
        let status_label = match participant.status {
            ParticipantStatus::Idle => "idle",
            ParticipantStatus::Working => "working",
            ParticipantStatus::Waiting => "waiting for permission",
            ParticipantStatus::Errored => "errored",
            ParticipantStatus::Offline => "offline",
        };
        let mut chip = row()
            .key(format!("room-target-{}", participant.id))
            .role("button")
            .label(format!("Target: {}, {status_label}", participant.name))
            .a11y_selected(selected)
            .focusable(true)
            .press_on_return()
            .h(chip_height)
            .px(8.0)
            .gap(6.0)
            .center_y()
            .shrink()
            .radius(k.radius.md)
            .border(
                1.0,
                if selected {
                    c.bg_accent
                } else {
                    Color::TRANSPARENT
                },
            )
            .fill(if selected {
                c.bg_accent.alpha(0.14)
            } else {
                Color::TRANSPARENT
            })
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent);
        if let Some(harness) = participant.harness.as_deref() {
            chip = chip.child(
                icon(crate::icons::harness_icon(harness), 14.0)
                    .color(if selected { c.text_base } else { c.text_muted })
                    .a11y_hidden(),
            );
        }
        chip = chip
            .child(
                text(&participant.name)
                    .font(k.ty.ui_medium)
                    .color(if selected { c.text_base } else { c.text_muted })
                    .shrink(),
            )
            .child(status_slot(frame, participant.status))
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.model.dispatch(Action::SelectRoomTarget {
                    room_id: rid.clone(),
                    target: RoomTarget::Agent(name.clone()),
                });
                if let Some(Some(ask_key)) = &waiting_ask_key {
                    tx.scroll_into_view(ask_key.clone());
                }
            });
        strip = strip.child(chip);
    }
    strip
}

fn compact_target_button(
    s: &State,
    frame: Frame,
    participants: &[ParticipantChip],
    effective: &EffectiveTarget,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let any_waiting = participants
        .iter()
        .any(|p| p.status == ParticipantStatus::Waiting);
    let (label, harness, status) = match effective {
        EffectiveTarget::All => ("All".to_owned(), None, ParticipantStatus::Idle),
        EffectiveTarget::Agents(names) if names.len() == 1 => {
            let p = participants
                .iter()
                .find(|p| p.name.eq_ignore_ascii_case(&names[0]));
            (
                names[0].clone(),
                p.and_then(|p| p.harness.clone()),
                p.map_or(ParticipantStatus::Idle, |p| p.status),
            )
        }
        EffectiveTarget::Agents(names) => (
            format!("{} agents", names.len()),
            None,
            ParticipantStatus::Idle,
        ),
    };
    let display_status = if any_waiting {
        ParticipantStatus::Waiting
    } else {
        status
    };
    let open = s.model.room_view.compact_targets_open;
    let mut btn = row()
        .key("room-target-compact")
        .role("button")
        .label(if any_waiting {
            format!("Target: {label}, waiting for permission")
        } else {
            format!("Target: {label}")
        })
        .has_popup(HasPopup::Dialog)
        .expanded(open)
        .focusable(true)
        .press_on_return()
        .h(frame.layout.target(32.0))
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
    btn = btn.child(text(&label).font(k.ty.ui_medium).color(c.text_base));
    if display_status != ParticipantStatus::Idle {
        btn = btn.child(status_slot(frame, display_status));
    }
    btn.child(icon(k.glyph.chevron_down, 13.0).color(c.icon_muted))
        .on_press(|s: &mut State, tx: &mut Tx| {
            let opening = !s.model.room_view.compact_targets_open;
            s.model.dispatch(Action::ToggleRoomCompactTargets);
            if opening {
                tx.focus_when_shown("room-compact-target-all", true);
            }
        })
}

fn composer(
    s: &State,
    frame: Frame,
    detail: &derby_wire::derby::RoomDetail,
    watched: &derby_state::WatchedRoom,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let style = ComposerStyle::new(k, frame.touch);
    let room_id = detail.room_id.to_string();
    let participants = head_participants(detail, watched);
    let agent_names: Vec<String> = participants.iter().map(|p| p.name.clone()).collect();
    let multi = participants.len() > 1;
    let compact_target_mode =
        multi && (frame.height < 320.0 || (frame.compact() && frame.height < 500.0));
    let max_rows = if frame.height < 320.0 {
        1
    } else if frame.height < 500.0 {
        2
    } else {
        6
    };
    let empty_entry = crate::model::RoomSessionDraft::default();
    let entry = s.model.room_draft(&room_id).unwrap_or(&empty_entry);
    let sending = entry.sending || watched.sending;
    let pills: Vec<_> = entry.draft.edit.pills().map(|(r, _)| r).collect();
    let effective = room_target::effective_target(
        &entry.draft.edit.text,
        &agent_names,
        &pills,
        &entry.target,
        &entry.skipped_mentions,
    );
    let presentation = room_target::present_composer(
        &entry.draft.edit,
        &participants,
        &entry.target,
        &entry.skipped_mentions,
        true,
    );
    let skills = s.model.room_skills();
    let spans = room_target::highlight_spans(
        &entry.draft.edit,
        k,
        skills,
        &agent_names,
        &entry.skipped_mentions,
    );

    let mut wrapper = col().w_full();
    // When dropped back to 1 agent, restore the quiet composer-working strip.
    if !multi
        && frame.height >= 320.0
        && detail.pending_asks.is_empty()
        && let Some(agent) = participants.first()
        && matches!(
            agent.status,
            ParticipantStatus::Working | ParticipantStatus::Waiting
        )
    {
        let label = match agent.active_tool.as_deref() {
            Some(tool) => format!("Working · {tool}"),
            None => "Working".into(),
        };
        wrapper = wrapper.child(
            row()
                .key("composer-working")
                .role("status")
                .label(&label)
                .w_full()
                .center_y()
                .gap(6.0)
                .px(8.0)
                .pb(6.0)
                .child(Spinner::new().size(12.0).color(c.text_muted).build(k))
                .child(text(&label).font(k.ty.ui).color(c.text_muted)),
        );
    }

    let rid_edit = room_id.clone();
    let rid_change = room_id.clone();
    let rid_key = room_id.clone();
    let rid_paste = room_id.clone();
    let rid_copy = room_id.clone();
    let rid_submit = room_id.clone();
    let submit_targets = presentation.explicit_targets.clone();
    let submit_allowed = presentation.has_content && !sending && !entry.draft.edit.is_composing();

    let single_active_esc_head = match &effective {
        EffectiveTarget::Agents(names) if names.len() == 1 => participants
            .iter()
            .find(|p| {
                p.name.eq_ignore_ascii_case(&names[0])
                    && matches!(
                        p.status,
                        ParticipantStatus::Working | ParticipantStatus::Waiting
                    )
            })
            .map(|p| p.name.clone()),
        _ => None,
    };

    let touch = frame.touch;
    let mut field_kit = k.clone();
    field_kit.c.text_faint = c.text_muted;
    let field = TextArea::new(&entry.draft.edit)
        .plain()
        .spans(spans)
        .label("Message")
        .description("Enter sends. Shift+Enter or Ctrl+J adds a line. Alt+Up/Down switches agent.")
        .placeholder(&presentation.placeholder)
        .width(None)
        .auto_grow(1, max_rows)
        .wrap_anywhere()
        .read_only(sending)
        .on_key_preview(move |s: &mut State, event, tx: &mut Tx| {
            if crate::completion::room_key(s, event, tx) {
                return true;
            }
            if !touch
                && event.mods == rune::Mods::NONE
                && matches!(event.key, Key::Up | Key::Down | Key::PageUp | Key::PageDown)
            {
                let top = matches!(event.key, Key::Up | Key::PageUp);
                if tx.input_at_visual_edge("room-input", top) == Some(true) {
                    let direction = if top { -1 } else { 1 };
                    tx.scroll_page("room-stream", direction);
                    return true;
                }
            }
            if multi && event.mods.alt && !event.mods.ctrl && !event.mods.cmd && !event.mods.shift {
                match event.key {
                    Key::Down => {
                        s.model.dispatch(Action::CycleRoomTarget {
                            room_id: rid_key.clone(),
                            forward: true,
                        });
                        return true;
                    }
                    Key::Up => {
                        s.model.dispatch(Action::CycleRoomTarget {
                            room_id: rid_key.clone(),
                            forward: false,
                        });
                        return true;
                    }
                    _ => {}
                }
            }
            if event.mods.ctrl || event.mods.cmd {
                let j = match &event.key {
                    Key::Command(ch) => ch.eq_ignore_ascii_case(&'j'),
                    Key::Text(text) => text.eq_ignore_ascii_case("j") || text == "\n",
                    _ => false,
                };
                if j {
                    s.model.room_draft_mut(&rid_key).draft.edit.insert("\n");
                    s.model.refresh_room_draft(&rid_key);
                    return true;
                }
            }
            if event.key == Key::Escape {
                if let Some(head) = &single_active_esc_head {
                    s.model.dispatch(Action::AbortRoom {
                        room_id: rid_key.clone(),
                        head: Some(head.clone()),
                    });
                    return true;
                }
                tx.focus("room-stream", true);
                return true;
            }
            false
        })
        .on_edit_opt(move |s: &mut State| {
            let entry = s.model.room_draft_mut(&rid_edit);
            (!entry.sending).then_some(&mut entry.draft.edit)
        })
        .on_change(move |s: &mut State, _| s.model.refresh_room_draft(&rid_change))
        .on_input_paste(move |s: &mut State, content, _| {
            let handled = {
                let entry = s.model.room_draft_mut(&rid_paste);
                !entry.sending && entry.draft.paste(content.text())
            };
            if handled {
                s.model.refresh_room_draft(&rid_paste);
            }
            handled
        })
        .on_input_copy(move |s: &mut State, _, _| {
            let entry = s.model.room_draft(&rid_copy)?;
            let (start, end) = entry.draft.edit.range();
            if start == end {
                return None;
            }
            Some(rune::ClipboardContent::new(entry.draft.selected_text()))
        })
        .on_submit(move |s: &mut State, _| {
            if !submit_allowed {
                return;
            }
            let text = s
                .model
                .room_draft(&rid_submit)
                .map(|entry| entry.draft.expanded_text())
                .unwrap_or_default();
            if text.trim().is_empty() {
                return;
            }
            s.model.dispatch(Action::SendRoomMessage {
                room_id: rid_submit.clone(),
                text,
                targets: submit_targets.clone(),
            });
        })
        .build(&field_kit)
        .min_h(style.target)
        .key("room-input");

    let primary_is_send = s.model.primary() == Some(Primary::Send);
    let action_btn = {
        let rid_btn = room_id.clone();
        let targets_btn = presentation.explicit_targets.clone();
        let stop_head = presentation.stop_head.clone();
        let verb = presentation.verb;
        match verb {
            ActionVerb::Stop | ActionVerb::StopAll => row()
                .key("room-stop")
                .role("button")
                .label(verb.label())
                .focusable(true)
                .press_on_return()
                .w(112.0)
                .h(style.target)
                .px(10.0)
                .center()
                .gap(6.0)
                .radius(k.radius.md)
                .fill(c.bg_base)
                .border(1.0, style.border)
                .hover_fill(c.hover)
                .focus_ring(2.0, -1.0, c.bg_accent)
                .child(icon(&crate::icons::STOP, 15.0).color(c.text_base))
                .child(text(verb.label()).font(k.ty.ui_medium).color(c.text_base))
                .on_press(move |s: &mut State, _: &mut Tx| {
                    s.model.dispatch(Action::AbortRoom {
                        room_id: rid_btn.clone(),
                        head: stop_head.clone(),
                    });
                }),
            ActionVerb::Send | ActionVerb::Steer | ActionVerb::FollowUp => {
                if sending {
                    row()
                        .key("room-send")
                        .role("status")
                        .label("Sending")
                        .busy(true)
                        .w(112.0)
                        .h(style.target)
                        .px(10.0)
                        .center()
                        .gap(6.0)
                        .radius(k.radius.md)
                        .fill(c.bg_base)
                        .border(1.0, style.border)
                        .child(Spinner::new().size(14.0).color(c.text_muted).build(k))
                        .child(text("Sending").font(k.ty.ui_medium).color(c.text_muted))
                } else {
                    let enabled = submit_allowed;
                    let (fill, border, fg) = if !enabled {
                        (Some(c.bg_base), true, c.text_muted)
                    } else if verb == ActionVerb::Send && primary_is_send {
                        (Some(yellow()), false, on_yellow())
                    } else if verb == ActionVerb::Steer && primary_is_send {
                        (Some(c.bg_accent), false, c.submit_fg)
                    } else {
                        (Some(c.bg_base), true, c.text_base)
                    };
                    let mut btn = row()
                        .key("room-send")
                        .role("button")
                        .label(verb.label())
                        .focusable(enabled)
                        .press_on_return()
                        .disabled(!enabled)
                        .w(112.0)
                        .h(style.target)
                        .px(10.0)
                        .center()
                        .gap(6.0)
                        .radius(k.radius.md)
                        .focus_ring(2.0, -1.0, c.bg_accent)
                        .child(icon(&crate::icons::ARROW_UPWARD, 15.0).color(fg))
                        .child(text(verb.label()).font(k.ty.ui_medium).color(fg));
                    if let Some(bg) = fill {
                        btn = btn.fill(bg);
                    }
                    if border {
                        btn = btn.border(1.0, style.border);
                    }
                    if enabled {
                        btn = btn.hover(c.hover).press(c.pressed).on_press(
                            move |s: &mut State, _: &mut Tx| {
                                let text = s
                                    .model
                                    .room_draft(&rid_btn)
                                    .map(|entry| entry.draft.expanded_text())
                                    .unwrap_or_default();
                                if text.trim().is_empty() {
                                    return;
                                }
                                s.model.dispatch(Action::SendRoomMessage {
                                    room_id: rid_btn.clone(),
                                    text,
                                    targets: targets_btn.clone(),
                                });
                            },
                        );
                    }
                    btn
                }
            }
        }
    };

    let mut panel = col()
        .key("room-composer")
        .role("group")
        .label("Composer")
        .w_full()
        .fill(style.field)
        .radius(k.radius.lg)
        .border(
            1.0,
            if entry.draft.edit.focused {
                style.focus
            } else {
                style.border
            },
        );
    if multi && !compact_target_mode {
        panel = panel.child(target_chip_row(
            frame,
            &room_id,
            &participants,
            &effective,
            &detail.pending_asks,
        ));
    }
    if let Some(refusal) = &entry.refusal {
        panel = panel.child(
            text(refusal)
                .key("room-send-refusal")
                .role("alert")
                .font(k.ty.ui_medium)
                .color(style.refusal)
                .px(12.0)
                .pt(8.0)
                .wrap(),
        );
    }
    let hint_text = presentation.footer_hint.unwrap_or_else(|| {
        if multi {
            "Enter to send · Alt+↑↓ to switch agent".into()
        } else {
            "Enter to send · Shift+Enter for a new line".into()
        }
    });
    let mut footer = row().w_full().px(8.0).pb(8.0).gap(8.0).center_y();
    if compact_target_mode {
        footer = footer.child(compact_target_button(s, frame, &participants, &effective));
    }
    footer = footer
        .child(
            text(&hint_text)
                .key("room-composer-hint")
                .font(k.ty.small)
                .color(c.text_muted)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        )
        .child(action_btn);
    wrapper.child(panel.child(field).child(footer))
}

/// Agents management popover and compact-height target picker popover.
pub(crate) fn popover(s: &State, frame: Frame) -> Option<El> {
    if s.model.view() != ActiveView::Room {
        return None;
    }
    let watched = s.model.watched_room()?;
    let detail = &watched.detail;
    let room_id = detail.room_id.to_string();
    let k = frame.k;
    let c = &k.c;

    if s.model.room_view.agents_open {
        let can_remove_any = detail.heads.len() > 1;
        let mut rows = col()
            .w_full()
            .gap(4.0)
            .min_h(0.0)
            .shrink()
            .scroll(Default::default());
        for head in &detail.heads {
            let name = head.name.to_string();
            let harness = head.harness.to_string();
            let status = participant_status(head.status);
            let busy = matches!(
                status,
                ParticipantStatus::Working | ParticipantStatus::Waiting
            );
            let queued = head.queued_count.unwrap_or(0);
            let mut meta_parts = Vec::new();
            if let Some(model) = head.model.as_deref().filter(|m| !m.is_empty()) {
                meta_parts.push(model.to_owned());
            } else {
                meta_parts.push(harness.clone());
            }
            if let Some(role) = head.role.as_deref().filter(|r| !r.is_empty()) {
                meta_parts.push(role.to_owned());
            }
            if queued > 0 {
                meta_parts.push(format!("{queued} queued"));
            }
            let meta = meta_parts.join(" · ");
            let sid = head.session_id.to_string();
            let open_btn = row()
                .key(format!("room-agent-open-{name}"))
                .role("button")
                .label(format!("Open {name} session"))
                .focusable(true)
                .press_on_return()
                .h(frame.layout.target(26.0))
                .px(8.0)
                .center()
                .radius(k.radius.md)
                .border(1.0, c.border_base)
                .hover_fill(c.hover)
                .child(text("Open").font(k.ty.small_medium).color(c.text_base))
                .on_press(move |s: &mut State, _: &mut Tx| {
                    s.model.room_view.agents_open = false;
                    s.model.dispatch(Action::Select(sid.clone()));
                });
            let remove_enabled = can_remove_any && !busy;
            let remove_desc = if busy {
                format!("Stop {name} first.")
            } else if !can_remove_any {
                "At least one agent must remain.".into()
            } else {
                format!("Remove {name} from this session")
            };
            let rid = room_id.clone();
            let remove_name = name.clone();
            let mut remove_btn = row()
                .key(format!("room-agent-remove-{name}"))
                .role("button")
                .label(format!("Remove {name}"))
                .description(&remove_desc)
                .focusable(remove_enabled)
                .press_on_return()
                .disabled(!remove_enabled)
                .h(frame.layout.target(26.0))
                .px(8.0)
                .center()
                .radius(k.radius.md)
                .border(1.0, c.border_base)
                .child(
                    text("Remove")
                        .font(k.ty.small_medium)
                        .color(if remove_enabled {
                            c.danger.fg
                        } else {
                            c.text_muted
                        }),
                );
            if remove_enabled {
                remove_btn =
                    remove_btn
                        .hover_fill(c.hover)
                        .on_press(move |s: &mut State, _: &mut Tx| {
                            s.model.dispatch(Action::RemoveRoomHead {
                                room_id: rid.clone(),
                                head: remove_name.clone(),
                            });
                        });
            }
            let mut info = col()
                .grow(1.0)
                .min_w(0.0)
                .gap(1.0)
                .child(
                    row()
                        .gap(6.0)
                        .center_y()
                        .child(
                            icon(crate::icons::harness_icon(&harness), 14.0)
                                .color(c.text_muted)
                                .a11y_hidden(),
                        )
                        .child(
                            text(&name)
                                .font(k.ty.ui_medium)
                                .color(c.text_base)
                                .truncate(),
                        )
                        .child(status_slot(frame, status)),
                )
                .child(text(&meta).font(k.ty.small).color(c.text_muted).truncate());
            if busy {
                info = info.child(
                    text(format!("Stop {name} first."))
                        .font(k.ty.small)
                        .color(c.text_muted),
                );
            }
            rows = rows.child(
                row()
                    .key(format!("room-agent-row-{name}"))
                    .w_full()
                    .gap(8.0)
                    .px(8.0)
                    .py(6.0)
                    .center_y()
                    .radius(k.radius.md)
                    .fill(c.layer_01)
                    .border(1.0, c.border_base)
                    .child(info)
                    .child(open_btn)
                    .child(remove_btn),
            );
        }
        let anchor = if frame.compact() {
            crate::menu::ROOM_TRIGGER
        } else {
            "room-agents-trigger"
        };
        return Some(
            col()
                .key("room-agents-popover")
                .role("dialog")
                .label("Session agents")
                .modal(true, |s: &mut State| s.model.room_view.agents_open = false)
                .focus_return(anchor)
                .w((frame.width - 24.0).min(360.0))
                .max_h(frame.height * 0.6)
                .anchored_fit(anchor, Side::Bottom, Align::End, 4.0)
                .anchored_in("main")
                .radius(k.radius.lg)
                .fill(c.surface_float)
                .border(1.0, c.border_base)
                .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
                .padding(8.0)
                .gap(6.0)
                .child(
                    text("AGENTS")
                        .font(k.ty.small_medium)
                        .color(c.text_muted)
                        .px(4.0),
                )
                .child(rows),
        );
    }

    let compact_target_mode = detail.heads.len() > 1
        && (frame.height < 320.0 || (frame.compact() && frame.height < 500.0));
    if s.model.room_view.compact_targets_open && compact_target_mode {
        let participants = head_participants(detail, watched);
        let agent_names: Vec<String> = participants.iter().map(|p| p.name.clone()).collect();
        let empty_entry = crate::model::RoomSessionDraft::default();
        let entry = s.model.room_draft(&room_id).unwrap_or(&empty_entry);
        let pills: Vec<_> = entry.draft.edit.pills().map(|(r, _)| r).collect();
        let effective = room_target::effective_target(
            &entry.draft.edit.text,
            &agent_names,
            &pills,
            &entry.target,
            &entry.skipped_mentions,
        );
        let rid_all = room_id.clone();
        let all_selected = matches!(effective, EffectiveTarget::All);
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
                    .key("room-compact-target-all")
                    .role("option")
                    .label("All agents")
                    .a11y_selected(all_selected)
                    .focusable(true)
                    .press_on_return()
                    .w_full()
                    .h(frame.layout.target(36.0))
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
                    .on_press(move |s: &mut State, _: &mut Tx| {
                        s.model.dispatch(Action::SelectRoomTarget {
                            room_id: rid_all.clone(),
                            target: RoomTarget::All,
                        });
                    }),
            );
        for p in &participants {
            let selected = match &effective {
                EffectiveTarget::All => false,
                EffectiveTarget::Agents(names) => {
                    names.iter().any(|n| n.eq_ignore_ascii_case(&p.name))
                }
            };
            let rid = room_id.clone();
            let name = p.name.clone();
            let waiting_ask_key = (p.status == ParticipantStatus::Waiting).then(|| {
                detail
                    .pending_asks
                    .iter()
                    .find(|ask| ask.head.to_string().eq_ignore_ascii_case(&p.name))
                    .map(|ask| format!("room-permission-{}", ask.ask_id))
            });
            let mut item = row()
                .key(format!("room-compact-target-{}", p.id))
                .role("option")
                .label(&p.name)
                .a11y_selected(selected)
                .focusable(true)
                .press_on_return()
                .w_full()
                .h(frame.layout.target(36.0))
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
                .child(status_slot(frame, p.status))
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    s.model.dispatch(Action::SelectRoomTarget {
                        room_id: rid.clone(),
                        target: RoomTarget::Agent(name.clone()),
                    });
                    if let Some(Some(ask_key)) = &waiting_ask_key {
                        tx.scroll_into_view(ask_key.clone());
                    }
                });
            list = list.child(item);
        }
        return Some(
            col()
                .key("room-compact-targets-popover")
                .role("dialog")
                .label("Choose target agent")
                .modal(true, |s: &mut State| {
                    s.model.room_view.compact_targets_open = false
                })
                .focus_return("room-target-compact")
                .w((frame.width - 24.0).min(260.0))
                .max_h(frame.height * 0.55)
                .anchored_fit("room-target-compact", Side::Top, Align::Start, 4.0)
                .anchored_in("main")
                .radius(k.radius.lg)
                .fill(c.surface_float)
                .border(1.0, c.border_base)
                .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
                .padding(6.0)
                .child(list),
        );
    }

    None
}

pub(crate) fn view(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let gutter = frame.layout.gutter();
    let main = col()
        .key("main")
        .label("Session")
        .w_full()
        .h_full()
        .fill(k.c.bg_base);
    let Some(room_id) = s.model.selected_room_id().map(str::to_owned) else {
        let main = if frame.compact() {
            main.child(crate::sidebar::compact_header(s, frame))
        } else {
            main
        };
        return main
            .grow(1.0)
            .center()
            .child(text("Select a session").font(k.ty.ui).color(k.c.text_muted));
    };
    let watched = s
        .model
        .watched_room()
        .filter(|watched| watched.detail.room_id.to_string() == room_id);
    let summary = s.model.room_summary(&room_id);
    let name = watched
        .map(|watched| watched.detail.name.clone())
        .or_else(|| summary.map(|summary| summary.name.clone()))
        .unwrap_or_else(|| "Session".into());
    let main = main.child(header(
        s,
        frame,
        &room_id,
        &name,
        watched.map(|watched| &watched.detail),
        summary,
    ));
    let Some(watched) = watched else {
        return main.child(
            col()
                .w_full()
                .grow(1.0)
                .center()
                .child(text("Opening session…").font(k.ty.ui).color(k.c.text_muted)),
        );
    };
    let detail = &watched.detail;
    let mut body = col()
        .key("room-body")
        .w_full()
        .h_full()
        .min_h(0.0)
        .max_w(COLUMN)
        .gap(10.0);
    if s.model.room_view.add_open {
        body = body.child(add_head_bar(s, frame, &room_id));
    }
    if let Some(error) = &watched.error {
        body = body.child(
            text(error)
                .key("room-error")
                .role("alert")
                .font(k.ty.ui)
                .color(k.c.danger.fg)
                .wrap(),
        );
    }
    body = body
        .child(stream(s, frame, detail, watched))
        .child(composer(s, frame, detail, watched));
    main.child(
        row()
            .key("room-pane")
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .center()
            .px(gutter)
            .pb(gutter)
            .child(body),
    )
}
