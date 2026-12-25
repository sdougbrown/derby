//! The room interaction pane: roster, stream, inline permissions and composer.
use crate::{
    Frame, State, option_chip,
    chat_room::{
        self, ComposerHandlers, ComposerProps, MessageAuthor, MessageCard, ParticipantChip,
        ParticipantStatus, PermissionCard,
    },
    model::{Action, ModelPickerTarget},
};
use derby_theme::{COLUMN, HEADING, TranscriptStyle};
use derby_wire::derby::RoomHeadStatus;
use rune::{El, ScrollSpec, Tx, col, icon, row, text};
use rune_kit_core::{TextInput, glyphs};

fn participant_status(status: RoomHeadStatus) -> ParticipantStatus {
    match status {
        RoomHeadStatus::Idle => ParticipantStatus::Idle,
        RoomHeadStatus::Working => ParticipantStatus::Working,
        RoomHeadStatus::Waiting => ParticipantStatus::Waiting,
        RoomHeadStatus::Errored => ParticipantStatus::Errored,
    }
}

fn head_participants(
    detail: &derby_wire::derby::RoomDetail,
    watched: &derby_state::WatchedRoom,
    clickable: bool,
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
                active_tool,
                clickable,
            }
        })
        .collect()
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
    let parallel = detail.is_some_and(|detail| detail.parallel_fanout);
    let heads = detail
        .map(|detail| detail.heads.len())
        .or_else(|| summary.map(|summary| summary.head_count as usize))
        .unwrap_or(0);
    let turn_active = detail.is_some_and(|detail| detail.turn_active);
    let height = frame.layout.target(30.0);
    let mut bar = row()
        .key("room-header")
        .h(52.0)
        .w_full()
        .px(gutter)
        .gap(8.0)
        .center_y()
        .child(
            text(name)
                .key("room-title")
                .font(k.text(HEADING))
                .color(c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        )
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
        .child(
            row()
                .key("room-dispatch")
                .role("status")
                .label(if parallel { "Parallel" } else { "Relay" })
                .h(height)
                .px(8.0)
                .center()
                .radius(k.radius.md)
                .fill(c.layer_01)
                .border(1.0, c.border_base)
                .child(
                    text(if parallel { "Parallel" } else { "Relay" })
                        .font(k.ty.small_medium)
                        .color(c.text_muted),
                ),
        )
        .child(
            row()
                .key("room-head-count")
                .role("status")
                .label(if heads == 1 {
                    "1 head".to_owned()
                } else {
                    format!("{heads} heads")
                })
                .h(height)
                .px(8.0)
                .center()
                .radius(k.radius.md)
                .border(1.0, c.border_base)
                .child(
                    text(if heads == 1 {
                        "1 head".to_owned()
                    } else {
                        format!("{heads} heads")
                    })
                    .font(k.ty.small_medium)
                    .color(c.text_muted),
                ),
        );
    let add_enabled = !turn_active;
    let add_open = s.model.room_view.add_open;
    let mut add = row()
        .key("room-add-head")
        .role("button")
        .label("Add head")
        .expanded(add_open)
        .focusable(add_enabled)
        .press_on_return()
        .disabled(!add_enabled)
        .h(height)
        .px(9.0)
        .center_y()
        .gap(4.0)
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .child(text("+ Add head").font(k.ty.ui).color(if add_enabled {
            c.text_base
        } else {
            c.text_muted
        }));
    if add_enabled {
        add = add
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent)
            .on_press(|s: &mut State, _: &mut Tx| {
                s.model.dispatch(Action::ToggleRoomAddHead);
            });
    }
    bar = bar.child(add);
    if s.model.room_view.delete_confirm {
        let rid = room_id.to_owned();
        bar = bar
            .child(
                text("Delete room?")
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
                    .label("Delete room")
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
        let rid = room_id.to_owned();
        bar = bar.child(
            row()
                .key("room-delete")
                .role("button")
                .label("Delete room")
                .focusable(true)
                .press_on_return()
                .h(height)
                .px(9.0)
                .center()
                .radius(k.radius.md)
                .border(1.0, c.border_base)
                .hover_fill(c.hover)
                .child(text("Delete").font(k.ty.ui).color(c.text_muted))
                .on_press(move |s: &mut State, _: &mut Tx| {
                    s.model.dispatch(Action::BeginDeleteRoom(rid.clone()));
                }),
        );
    }
    bar
}

fn roster(
    frame: Frame,
    detail: &derby_wire::derby::RoomDetail,
    watched: &derby_state::WatchedRoom,
) -> El {
    let participants = head_participants(detail, watched, true);
    col()
        .key("room-roster")
        .w_full()
        .child(chat_room::roster_strip(
            frame,
            &participants,
            None,
            |s, id| {
                let session_id = s.model.watched_room().and_then(|watched| {
                    watched
                        .detail
                        .heads
                        .iter()
                        .find(|head| head.name.to_string() == id)
                        .map(|head| head.session_id.to_string())
                });
                if let Some(session_id) = session_id {
                    s.model.dispatch(Action::Select(session_id));
                }
            },
        ))
}

fn add_head_bar(s: &State, frame: Frame, room_id: &str) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let view = &s.model.room_view;
    let name = TextInput::new(&view.add_name)
        .label("New head name")
        .placeholder("Head name")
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
                    rune::Color::TRANSPARENT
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
        "Choose the model for the new head",
    );
    let role = TextInput::new(&view.add_role)
        .label("New head role")
        .placeholder("Role (optional)")
        .width(None)
        .height(height)
        .on_edit(|s: &mut State| &mut s.model.room_view.add_role)
        .build(k)
        .key("room-add-head-role");
    let rid = room_id.to_owned();
    let submit = row()
        .key("room-add-head-submit")
        .role("button")
        .label("Add head to room")
        .focusable(true)
        .press_on_return()
        .h(height)
        .px(12.0)
        .center()
        .radius(k.radius.md)
        .fill(derby_theme::yellow())
        .hover(c.hover)
        .press(c.pressed)
        .child(
            text("Add head")
                .font(k.ty.ui_medium)
                .color(derby_theme::on_yellow()),
        )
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
        .label("Room stream")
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
            text("Send a message to start the room.")
                .key("room-empty")
                .font(k.ty.ui)
                .color(c.text_muted)
                .py(8.0),
        );
    }
    list
}

fn composer(
    s: &State,
    frame: Frame,
    detail: &derby_wire::derby::RoomDetail,
    watched: &derby_state::WatchedRoom,
) -> El {
    let view = &s.model.room_view;
    let participants = head_participants(detail, watched, false);
    let max_rows = if frame.height < 320.0 {
        1
    } else if frame.height < 500.0 {
        2
    } else {
        6
    };
    let sendable = !view.composer.text.trim().is_empty() && !watched.sending;
    let room_id = detail.room_id.to_string();
    let send_room = room_id.clone();
    let stop_room = room_id;
    chat_room::composer(
        frame,
        ComposerProps {
            key_prefix: "room",
            label: "Message",
            placeholder: "Message the room…",
            hint: "Enter to send · Shift+Enter for a new line",
            edit: &view.composer,
            participants: &participants,
            selected_targets: &view.targets,
            send_enabled: sendable,
            busy: watched.sending,
            turn_active: detail.turn_active,
            allow_stop: true,
            read_only: false,
            max_rows,
        },
        ComposerHandlers {
            on_edit_opt: Box::new(|s| Some(&mut s.model.room_view.composer)),
            toggle_target: Box::new(|s, name| {
                s.model.dispatch(Action::ToggleRoomTarget(name.to_owned()));
            }),
            insert_mention: Box::new(|s, name| {
                s.model.dispatch(Action::InsertRoomMention(name.to_owned()));
            }),
            send: Box::new(move |s| {
                let text = s.model.room_view.composer.text.trim().to_owned();
                if text.is_empty() {
                    return;
                }
                let targets = s.model.room_view.targets.iter().cloned().collect();
                s.model.dispatch(Action::SendRoomMessage {
                    room_id: send_room.clone(),
                    text,
                    targets,
                });
            }),
            stop: Some(Box::new(move |s| {
                s.model.dispatch(Action::AbortRoom(stop_room.clone()));
            })),
        },
    )
}

pub(crate) fn view(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let gutter = frame.layout.gutter();
    let mut main = col()
        .key("main")
        .label("Room")
        .w_full()
        .h_full()
        .fill(k.c.bg_base);
    if frame.compact() {
        main = main.child(crate::sidebar::compact_header(s, frame));
    }
    let Some(room_id) = s.model.selected_room_id().map(str::to_owned) else {
        return main
            .grow(1.0)
            .center()
            .child(text("Select a room").font(k.ty.ui).color(k.c.text_muted));
    };
    let watched = s
        .model
        .watched_room()
        .filter(|watched| watched.detail.room_id.to_string() == room_id);
    let summary = s.model.room_summary(&room_id);
    let name = watched
        .map(|watched| watched.detail.name.clone())
        .or_else(|| summary.map(|summary| summary.name.clone()))
        .unwrap_or_else(|| "Room".into());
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
                .child(text("Opening room…").font(k.ty.ui).color(k.c.text_muted)),
        );
    };
    let detail = &watched.detail;
    let mut body = col()
        .key("room-body")
        .w_full()
        .h_full()
        .min_h(0.0)
        .max_w(COLUMN)
        .gap(10.0)
        .child(roster(frame, detail, watched));
    if s.model.room_view.add_open && !detail.turn_active {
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
