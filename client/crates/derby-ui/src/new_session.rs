//! The dedicated new-session setup view. Track 3b turns this into the composer
//! with lazy creation; today it hosts the setup controls.
use crate::{Frame, State, model::Action};
use derby_theme::{COLUMN, HEADING, TOUCH, on_yellow, yellow};
use rune::{El, HasPopup, Tx, col, icon, row, text};
use rune_kit_core::{TextInput, glyphs};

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

fn host_selector(s: &State, frame: Frame) -> Option<El> {
    #[cfg(target_arch = "wasm32")]
    {
        let _ = (s, frame);
        None
    }
    #[cfg(not(target_arch = "wasm32"))]
    {
        if !s.multi_host() {
            return None;
        }
        let k = frame.k;
        let c = &k.c;
        let height = frame.layout.target(32.0);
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
                        rune::Color::TRANSPARENT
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
        Some(
            col()
                .w_full()
                .gap(4.0)
                .child(
                    text("HOST")
                        .font(k.ty.small_medium)
                        .color(c.text_muted)
                        .px(8.0),
                )
                .child(group),
        )
    }
}

fn harness_control(s: &State, frame: Frame) -> Option<El> {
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
                rune::Color::TRANSPARENT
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
    let mut section = col()
        .w_full()
        .gap(4.0)
        .child(
            text("HARNESS")
                .font(k.ty.small_medium)
                .color(c.text_muted)
                .px(8.0),
        )
        .child(choices_row);
    if s.model.new_harness() == "agy" {
        let input = TextInput::new(s.model.new_model_edit())
            .label("Model")
            .placeholder("Model (agy default)")
            .width(None)
            .height(frame.layout.target(32.0))
            .on_edit(|s: &mut State| s.model.new_model_edit_mut())
            .build(k)
            .key("harness-model");
        section = section
            .child(
                text("MODEL")
                    .font(k.ty.small_medium)
                    .color(c.text_muted)
                    .px(8.0),
            )
            .child(input);
        if let Some((placements, stale)) = s.model.placement_options() {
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
                        rune::Color::TRANSPARENT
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
            section = section
                .child(
                    text("PLACEMENT")
                        .font(k.ty.small_medium)
                        .color(c.text_muted)
                        .px(8.0),
                )
                .child(choices);
            if stale {
                section = section.child(
                    text(
                        "Policy changed; placements are unavailable until the supervisor restarts.",
                    )
                    .key("placement-stale")
                    .font(k.ty.ui)
                    .color(c.text_muted)
                    .px(8.0)
                    .wrap(),
                );
            }
        }
    }
    Some(section)
}

fn start_button(frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    row()
        .key("new")
        .role("button")
        .label("Start session")
        .description("Start a new session in the chosen location")
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, -1.0, c.bg_accent)
        .center()
        .h(frame.layout.target(TOUCH).max(40.0))
        .w_full()
        .radius(k.radius.md)
        .fill(yellow())
        .hover(c.hover)
        .press(c.pressed)
        .child(
            text("Start session")
                .font(k.ty.ui_medium)
                .color(on_yellow()),
        )
        .on_press(move |s: &mut State, tx: &mut Tx| {
            s.perform(frame, Action::New, tx);
        })
}

pub fn view(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let gutter = frame.layout.gutter();
    let mut controls = col().w_full().max_w(COLUMN).gap(16.0).child(
        col()
            .w_full()
            .gap(4.0)
            .child(
                text("LOCATION")
                    .font(k.ty.small_medium)
                    .color(k.c.text_muted)
                    .px(8.0),
            )
            .child(location_control(s, frame)),
    );
    if let Some(hosts) = host_selector(s, frame) {
        controls = controls.child(hosts);
    }
    if let Some(harness) = harness_control(s, frame) {
        controls = controls.child(harness);
    }
    controls = controls.child(start_button(frame));
    col()
        .key("main")
        .label("New session")
        .w_full()
        .h_full()
        .fill(k.c.bg_base)
        .child(header(s, frame))
        .child(
            col()
                .key("new-session-scroll")
                .scroll(Default::default())
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .px(gutter)
                .py(gutter)
                .child(row().w_full().center().child(controls)),
        )
}
