use crate::{
    Frame, State,
    model::{Action, Mode, Row},
};
use derby_theme::{HEADING, Layout, TOUCH};
use rune::{El, Key, KeyEvent, Tx, col, el, icon, row, text};
use rune_kit_core::{
    Spinner, TextInput,
    shell::{Sidebar, SidebarRow},
};

impl State {
    pub(super) fn focus_selection(&self, tx: &mut Tx) {
        let Some(session) = self.model.selected() else {
            tx.focus("filter", true);
            return;
        };
        let key = format!("session-{}", session.id);
        tx.focus_when_shown(key.clone(), true);
        tx.scroll_into_view(key);
    }

    fn navigate(&mut self, frame: Frame, ev: &KeyEvent, tx: &mut Tx) -> bool {
        let rows = &self.model.rows;
        let current = self.model.selected_row();
        let mut items = rows.iter().enumerate().filter_map(|(i, r)| {
            if let Row::Session(id) = r {
                Some((i, id))
            } else {
                None
            }
        });
        let target = match ev.key {
            Key::Down => items.find(|(i, _)| current.is_none_or(|c| *i > c)),
            Key::Up => items.rfind(|(i, _)| current.is_none_or(|c| *i < c)),
            Key::Home => items.next(),
            Key::End => items.next_back(),
            _ => return false,
        };
        if let Some((i, id)) = target {
            if matches!(ev.key, Key::Home | Key::End) {
                tx.scroll_to_instant(
                    "sidebar-scroll",
                    0.0,
                    i as f32 * frame.layout.target(self.appearance.density.row_height()),
                );
            }
            self.perform(frame, Action::Select(id.clone()), tx);
        }
        true
    }
}

fn item(s: &State, frame: crate::Frame, i: usize) -> El {
    let k = frame.k;
    let c = &k.c;
    let item = &s.model.rows[i];
    let key = item.key();
    let height = frame.layout.target(s.appearance.density.row_height());
    match item {
        Row::Heading { project_id, count } => {
            let name = s
                .model
                .project(project_id.as_deref())
                .map_or("Unbound", |p| &p.name);
            let collapsed = s.model.collapsed(project_id);
            let project = project_id.clone();
            let toggle = row()
                .role("button")
                .label(format!("{name}, {count}"))
                .expanded(!collapsed)
                .focusable(true)
                .press_on_return()
                .center_y()
                .h(height)
                .gap(8.0)
                .px(8.0)
                .radius(k.radius.md)
                .hover_fill(c.hover)
                .child(
                    icon(
                        if collapsed {
                            k.glyph.caret_right
                        } else {
                            k.glyph.chevron_down
                        },
                        12.0,
                    )
                    .color(c.icon_muted),
                )
                .on_press(move |s: &mut State| s.model.dispatch(Action::Toggle(project.clone())));
            if let Some(p) = s.model.project(project_id.as_deref()) {
                let id = p.id.clone();
                let active = s.model.work_project().is_some_and(|p| p.id == id);
                row()
                    .focus_group()
                    .w_full()
                    .h(height)
                    .center_y()
                    .radius(k.radius.md)
                    .fill(if active {
                        c.pressed
                    } else {
                        rune::Color::TRANSPARENT
                    })
                    .child(
                        toggle
                            .key(format!("project-{id}"))
                            .w(frame.layout.target(28.0))
                            .center()
                            .label(format!("{name} sessions, {count}")),
                    )
                    .child(
                        row()
                            .key(format!("work-{id}"))
                            .role("button")
                            .label(format!("Open work for {name}"))
                            .focus_selected(true)
                            .focusable(true)
                            .press_on_return()
                            .focus_ring(1.0, -1.0, c.bg_accent)
                            .grow(1.0)
                            .min_w(0.0)
                            .shrink()
                            .h(height)
                            .center_y()
                            .gap(4.0)
                            .hover_fill(c.hover)
                            .child(
                                text(name)
                                    .font(k.ty.ui_medium)
                                    .color(if active { c.bg_accent } else { c.text_muted })
                                    .grow(1.0)
                                    .min_w(0.0)
                                    .truncate(),
                            )
                            .child(text(count.to_string()).font(k.ty.ui).color(c.text_muted))
                            .on_press(move |s: &mut State, tx: &mut Tx| {
                                s.perform(frame, Action::OpenWork(id.clone()), tx)
                            }),
                    )
                    .child(crate::menu::project_trigger(s, frame, &p.id))
            } else {
                toggle
                    .w_full()
                    .child(
                        text(name)
                            .font(k.ty.ui_medium)
                            .color(c.text_muted)
                            .grow(1.0)
                            .truncate(),
                    )
                    .child(text(count.to_string()).font(k.ty.ui).color(c.text_muted))
            }
        }
        Row::Session(id) => {
            let session = s.model.session(id).unwrap();
            let selected = s.model.selected().is_some_and(|v| v.id == *id);
            let target = id.clone();
            let mut r = SidebarRow::new(&session.title)
                .height(height)
                .selected(selected)
                .depth(1)
                .on_select(move |s: &mut State, tx| {
                    s.perform(frame, Action::Select(target.clone()), tx)
                });
            let target = id.clone();
            let editing = !frame.compact() && selected && s.model.mode() == Mode::Rename;
            let mut marker = None;
            if let Some(t) = s.model.transcript(id) {
                if t.ask().is_some() {
                    marker = Some(if frame.layout == Layout::Medium {
                        el().size(8.0, 8.0)
                            .radius(4.0)
                            .fill(c.warning.fg)
                            .role("status")
                            .label("Waiting")
                    } else {
                        text("Waiting").font(k.ty.ui).color(c.warning.fg)
                    });
                } else if t.streaming() {
                    marker = Some(
                        Spinner::new()
                            .size(14.0)
                            .color(c.text_muted)
                            .build(k)
                            .label("Working"),
                    );
                }
            }
            if frame.layout != Layout::Wide && !editing {
                r = r.trailing(
                    row()
                        .center_y()
                        .children(marker)
                        .child(crate::menu::row_trigger(s, frame, id)),
                );
            } else if let Some(marker) = marker {
                r = r.trailing(marker);
            }
            if editing {
                r = r.renaming(
                    &s.rename,
                    |s: &mut State| &mut s.rename,
                    move |s: &mut State, tx| {
                        s.perform(
                            frame,
                            Action::Rename(target.clone(), s.rename.text.clone()),
                            tx,
                        )
                    },
                    move |s: &mut State, tx| s.perform(frame, Action::Cancel, tx),
                );
            }
            let target = id.clone();
            let mut built = r.build(k).role("listitem").a11y_selected(selected).on_key(
                move |s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
                    match ev.key {
                        Key::Left => {
                            let Some(project) = s
                                .model
                                .session(&target)
                                .and_then(|s| s.project_id.as_deref())
                            else {
                                return false;
                            };
                            tx.scroll_into_view(format!("group-{project}"));
                            tx.focus_when_shown(format!("work-{project}"), true);
                        }
                        Key::Function(2) => {
                            s.perform(frame, Action::Begin(target.clone(), Mode::Rename), tx)
                        }
                        Key::Delete => {
                            s.perform(frame, Action::Begin(target.clone(), Mode::Delete), tx)
                        }
                        _ => return s.navigate(frame, ev, tx),
                    }
                    true
                },
            );
            if !editing {
                let id = id.clone();
                let anchor = item.key();
                built = built.on_secondary_press(move |s: &mut State, _, tx| {
                    crate::menu::open_row(s, &id, anchor.clone(), tx);
                });
            }
            if selected {
                built = built.child(
                    el().absolute(4.0, (height - 16.0) / 2.0)
                        .size(2.0, 16.0)
                        .fill(c.bg_accent),
                );
            }
            built
        }
    }
    .key(key.clone())
    .on_intersection(
        rune::IntersectionSpec::new()
            .root("sidebar-scroll")
            .thresholds(&[0.0, 0.5, 1.0]),
        move |s: &mut State, entry, tx| {
            let y = entry.target_rect[1] - entry.root_rect[1];
            if entry.is_intersecting && y <= 0.0 && y > -height {
                s.sidebar_anchor = Some(rune::ScrollAnchor::from_viewport_offset(
                    key.clone(),
                    f64::from(y),
                ));
            }
            tx.live_only();
        },
    )
}

pub fn compact_header(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let open = col()
        .key("open-sessions")
        .role("button")
        .label("Open sessions")
        .expanded(s.drawer)
        .focusable(true)
        .press_on_return()
        .size(TOUCH, TOUCH)
        .center()
        .gap(4.0)
        .children((0..3).map(|_| el().size(18.0, 1.5).fill(k.c.text_base)))
        .on_press(|s: &mut State, tx: &mut Tx| {
            s.drawer = true;
            tx.focus_when_shown("close-sessions", true);
        });
    row()
        .w_full()
        .h(52.0)
        .px(8.0)
        .center_y()
        .gap(4.0)
        .child(open)
}

pub fn header(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let header = compact_header(s, frame);
    let Some(session) = s.model.selected() else {
        return header.child(text("Derby").font(k.text(HEADING)).color(k.c.text_base));
    };
    let id = session.id.clone();
    let title = if s.model.mode() == Mode::Rename {
        rune::text_input(&s.rename, k.text(HEADING))
            .key("rename")
            .label("Session title")
            .single_line()
            .focus_selected(true)
            .color(k.c.text_base)
            .caret(k.c.text_base, k.selection())
            .on_edit(|s: &mut State| &mut s.rename)
            .on_submit(move |s: &mut State, tx| {
                s.perform(frame, Action::Rename(id.clone(), s.rename.text.clone()), tx)
            })
            .on_input_key(move |s: &mut State, ev, tx| {
                if ev.key != Key::Escape {
                    return false;
                }
                s.perform(frame, Action::Cancel, tx);
                true
            })
    } else {
        row()
            .key("session-title")
            .role("button")
            .label(&session.title)
            .description("Rename session")
            .focusable(true)
            .press_on_return()
            .center_y()
            .child(
                text(&session.title)
                    .font(k.text(HEADING))
                    .color(k.c.text_base)
                    .truncate()
                    .shrink(),
            )
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.perform(frame, Action::Begin(id.clone(), Mode::Rename), tx)
            })
    };
    header
        .child(title.h(TOUCH).min_w(0.0).shrink().grow(1.0))
        .child(crate::menu::trigger(s, frame))
}

pub fn view(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(s.appearance.density.row_height());
    let mut node = row()
        .w_full()
        .h(height)
        .px(8.0)
        .gap(8.0)
        .center_y()
        .child(
            text("local")
                .font(k.text(derby_theme::HEADING))
                .color(c.text_base)
                .grow(1.0),
        )
        .child(el().size(6.0, 6.0).radius(3.0).fill(c.icon_muted))
        .child(
            text(s.model.status.as_deref().unwrap_or("Offline"))
                .font(k.ty.ui)
                .color(c.text_muted),
        );
    #[cfg(not(target_arch = "wasm32"))]
    if let Some(trigger) = crate::launch::trigger(s, frame) {
        node = row().w_full().h(TOUCH).child(trigger);
    }
    if frame.compact() {
        node = node.child(
            row()
                .key("close-sessions")
                .role("button")
                .label("Close sessions")
                .size(TOUCH, TOUCH)
                .center()
                .focusable(true)
                .press_on_return()
                .child(icon(k.glyph.close, 18.0).color(c.text_base))
                .on_press(|s: &mut State| s.drawer = false),
        );
    }
    let mut filter = TextInput::new(&s.filter)
        .label("Filter sessions")
        .placeholder("Filter sessions")
        .width(None)
        .on_edit(|s: &mut State| &mut s.filter)
        .on_change(|s: &mut State, tx| {
            s.model.dispatch(Action::Filter(s.filter.text.clone()));
            tx.scroll_to_instant("sidebar-scroll", 0.0, 0.0)
        });
    if frame.layout != Layout::Wide {
        filter = filter.height(height);
    }
    let filter = filter.build(k).key("filter");
    let quiet = s.model.primary() != Some(crate::model::Primary::New);
    let new = row()
        .key("new")
        .role("button")
        .label("New session")
        .focusable(true)
        .press_on_return()
        .center()
        .h(height)
        .w_full()
        .fill(if quiet {
            c.layer_01
        } else {
            derby_theme::yellow()
        })
        .radius(k.radius.md)
        .child(
            text("New session")
                .color(if quiet {
                    c.text_base
                } else {
                    derby_theme::on_yellow()
                })
                .font(k.ty.ui_medium),
        )
        .on_press(move |s: &mut State, tx: &mut Tx| s.perform(frame, Action::New, tx));
    let mut sidebar = Sidebar::new()
        .label("Sessions")
        .header_padding(12.0, 8.0)
        .header_gap(s.appearance.density.gap())
        .header(node)
        .header(filter)
        .footer(crate::silks::trigger(k));
    if s.model.is_empty() {
        sidebar = sidebar.header(
            col()
                .center()
                .py(12.0)
                .child(text("No sessions yet").font(k.ty.ui).color(c.text_muted)),
        );
    }
    sidebar = sidebar.header(new);
    if !s.model.is_empty() && s.model.rows.is_empty() {
        sidebar = sidebar.header(text("No matches").font(k.ty.ui).color(c.text_muted));
    }
    let sidebar = sidebar
        .row_height(height)
        .virtual_rows(
            s.model.rows.len(),
            |s: &State, i| s.model.rows[i].key().into(),
            move |s, i| item(s, frame, i),
        )
        .build(k)
        .fill(c.bg_deep);
    // Only restore a position observed before this mount, never its own first visible row.
    let restore = s.sidebar_anchor.clone();
    sidebar.on_mount(move |_: &mut State, tx| {
        if let Some(anchor) = &restore {
            tx.scroll_to_anchor(anchor.clone());
        } else {
            tx.live_only();
        }
    })
}
