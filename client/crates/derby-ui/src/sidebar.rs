use crate::{
    Frame, State,
    model::{Action, Mode, Row, Section},
};
use derby_hosts::{HostDescriptor, HostId};
use derby_theme::{HEADING, Layout, TOUCH};
use rune::{El, HasPopup, Key, KeyEvent, Tx, col, el, icon, row, text};
use rune_kit_core::{
    Spinner, TextInput, glyphs,
    shell::{Sidebar, SidebarRow},
};

// Host IDs exclude ':'; the remaining key is opaque, even if a session ID contains ':'.
pub(super) fn qualify(host: Option<&HostId>, key: String) -> String {
    match host {
        Some(id) => format!("host-{id}:{key}"),
        None => key,
    }
}

fn activity_label(jobs: i64, feeds: i64) -> Option<String> {
    let jobs = (jobs > 0).then(|| {
        if jobs == 1 {
            "1 job".into()
        } else {
            format!("{jobs} jobs")
        }
    });
    match (jobs, feeds > 0) {
        (Some(jobs), true) => Some(format!("{jobs} · feed")),
        (Some(jobs), false) => Some(jobs),
        (None, true) => Some("feed".into()),
        (None, false) => None,
    }
}

#[cfg(target_arch = "wasm32")]
impl State {
    pub(crate) fn active_host(&self) -> Option<&HostId> {
        None
    }
    pub(crate) fn activate_host(&mut self, id: Option<&HostId>) -> bool {
        id.is_none()
    }
    fn host_model_mut(&mut self, id: Option<&HostId>) -> Option<&mut crate::Model> {
        id.is_none().then_some(&mut self.model)
    }
    fn multi_host(&self) -> bool {
        false
    }
}

#[derive(Clone, Copy)]
struct Group<'a> {
    host: Option<&'a HostDescriptor>,
    model: &'a crate::Model,
}

impl<'a> Group<'a> {
    fn id(self) -> Option<&'a HostId> {
        self.host.map(|h| &h.id)
    }
    fn key(self, key: String) -> String {
        qualify(self.id(), key)
    }
}

impl State {
    // Keep places order stable on activation. Resolve only the virtual rows Rune requests.
    fn groups(&self) -> impl DoubleEndedIterator<Item = Group<'_>> {
        let single = (self.active_host().is_none())
            .then_some(Group {
                host: None,
                model: &self.model,
            })
            .into_iter();
        #[cfg(not(target_arch = "wasm32"))]
        let single = single.chain(self.hosts().map(|(host, model)| Group {
            host: Some(host),
            model,
        }));
        single
    }

    fn row_at(&self, mut index: usize) -> (Group<'_>, &Row) {
        for group in self.groups() {
            if let Some(row) = group.model.rows.get(index) {
                return (group, row);
            }
            index -= group.model.rows.len();
        }
        unreachable!("outside virtual row count")
    }

    pub(super) fn selection_index(&self) -> Option<usize> {
        let before: usize = self
            .groups()
            .take_while(|g| g.id() != self.active_host())
            .map(|g| g.model.rows.len())
            .sum();
        Some(before + self.model.selected_row()?)
    }

    fn apply_filter(&mut self) {
        self.model
            .dispatch(Action::Filter(self.filter.text.clone()));
        #[cfg(not(target_arch = "wasm32"))]
        self.filter_inactive();
    }

    pub(super) fn clear_filter(&mut self) {
        self.filter = Default::default();
        self.apply_filter();
    }

    pub(super) fn focus_selection(&self, tx: &mut Tx) {
        let Some(session) = self.model.selected() else {
            if self.filter_open {
                tx.focus_when_shown("filter", true);
            } else {
                tx.focus_when_shown("open-filter", true);
            }
            return;
        };
        let key = qualify(self.active_host(), format!("session-{}", session.id));
        tx.focus_when_shown(key.clone(), true);
        tx.scroll_into_view(key);
    }

    fn navigate(&mut self, frame: Frame, ev: &KeyEvent, tx: &mut Tx) -> bool {
        let current = self.selection_index();
        let len: usize = self.groups().map(|g| g.model.rows.len()).sum();
        let mut items =
            (0..len).filter(|&i| matches!(self.row_at(i).1, Row::Session(_) | Row::Overview));
        let target = match ev.key {
            Key::Down => items.find(|i| current.is_none_or(|c| *i > c)),
            Key::Up => items.rfind(|i| current.is_none_or(|c| *i < c)),
            Key::Home => items.next(),
            Key::End => items.next_back(),
            _ => return false,
        };
        if let Some(i) = target {
            let (group, row) = self.row_at(i);
            let action = match row {
                Row::Session(id) => Action::Select(id.clone()),
                Row::Overview => Action::OpenOverview,
                Row::Heading { .. } => unreachable!(),
            };
            let host = group.id().cloned();
            if matches!(ev.key, Key::Home | Key::End) {
                tx.scroll_to_instant(
                    "sidebar-scroll",
                    0.0,
                    i as f32 * frame.layout.target(self.appearance.density.row_height()),
                );
            }
            if self.activate_host(host.as_ref()) {
                self.perform(frame, action, tx);
            }
        }
        true
    }
}

fn item(s: &State, frame: crate::Frame, i: usize) -> El {
    let k = frame.k;
    let c = &k.c;
    let (group, item) = s.row_at(i);
    let model = group.model;
    let owner = group.id().cloned();
    let current = s.active_host() == group.id();
    let key = group.key(item.key());
    let height = frame.layout.target(s.appearance.density.row_height());
    match item {
        Row::Overview => {
            let active = current && model.overview().is_some();
            row()
                .key(key.clone())
                .role("button")
                .label("Overview")
                .description("Avenor conversations, groups and workflows")
                .focusable(true)
                .press_on_return()
                .w_full()
                .h(height)
                .center_y()
                .gap(4.0)
                .px(8.0)
                .radius(k.radius.md)
                .focus_ring(1.0, -1.0, c.bg_accent)
                .hover_fill(c.hover)
                .child(icon(&glyphs::EYE, 14.0).color(if active {
                    c.bg_accent
                } else {
                    c.icon_muted
                }))
                .child(
                    text("Overview")
                        .font(k.ty.ui_medium)
                        .color(if active { c.bg_accent } else { c.text_muted })
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    if s.activate_host(owner.as_ref()) {
                        s.perform(frame, Action::OpenOverview, tx)
                    }
                })
        }
        Row::Heading { section, count } => {
            let project_id = match section {
                Section::Project(id) => Some(id.as_str()),
                Section::Isolated | Section::Terminal => None,
            };
            let name = model.project(project_id).map_or(
                match section {
                    Section::Terminal => "Terminal",
                    Section::Project(_) | Section::Isolated => "Isolated",
                },
                |p| &p.name,
            );
            let folder_color =
                project_id.map_or(c.icon_muted, |id| derby_theme::project_color(k, id));
            let collapsed = model.collapsed(section);
            let chip = group.host.filter(|_| s.multi_host()).map(|host| {
                let status = model
                    .status
                    .as_deref()
                    .unwrap_or("Connected")
                    .split(' ')
                    .next()
                    .unwrap();
                let label = if status == "Connected" {
                    host.name.clone()
                } else {
                    format!("{} · {status}", host.name)
                };
                text(&label)
                    .label(&label)
                    .font(k.ty.small_medium)
                    .color(c.text_muted)
                    .truncate()
                    .max_w(if frame.layout == Layout::Medium {
                        74.0
                    } else {
                        126.0
                    })
                    .px(4.0)
                    .radius(k.radius.md)
                    .fill(c.layer_01)
            });
            let toggle_host = owner.clone();
            let toggle_section = section.clone();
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
                .on_press(move |s: &mut State| {
                    if let Some(model) = s.host_model_mut(toggle_host.as_ref()) {
                        model.dispatch(Action::Toggle(toggle_section.clone()));
                    }
                });
            if let Some(p) = model.project(project_id) {
                let id = p.id.clone();
                let active = current && model.work_project().is_some_and(|p| p.id == id);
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
                            .key(group.key(format!("project-{id}")))
                            .w(frame.layout.target(28.0))
                            .center()
                            .label(format!("{name} sessions, {count}")),
                    )
                    .child(
                        row()
                            .key(group.key(format!("work-{id}")))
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
                            .child(icon(&glyphs::FOLDER, 14.0).color(folder_color))
                            .child(
                                text(name)
                                    .font(k.ty.ui_medium)
                                    .color(if active { c.bg_accent } else { c.text_muted })
                                    .grow(1.0)
                                    .min_w(0.0)
                                    .truncate(),
                            )
                            .child(text(count.to_string()).font(k.ty.ui).color(c.text_muted))
                            .children(chip)
                            .on_press(move |s: &mut State, tx: &mut Tx| {
                                if s.activate_host(owner.as_ref()) {
                                    s.perform(frame, Action::OpenWork(id.clone()), tx)
                                }
                            }),
                    )
                    .child(crate::menu::project_trigger(s, frame, group.id(), &p.id))
            } else {
                toggle
                    .w_full()
                    .child(icon(&glyphs::FOLDER, 14.0).color(folder_color))
                    .child(
                        text(name)
                            .font(k.ty.ui_medium)
                            .color(c.text_muted)
                            .grow(1.0)
                            .truncate(),
                    )
                    .child(text(count.to_string()).font(k.ty.ui).color(c.text_muted))
                    .children(chip)
            }
        }
        Row::Session(id) => {
            let session = model.session(id).unwrap();
            let selected = current && model.selected().is_some_and(|v| v.id == *id);
            let select_host = owner.clone();
            let target = id.clone();
            let mut r = SidebarRow::new(&session.title)
                .height(height)
                .selected(selected)
                .depth(1)
                .on_select(move |s: &mut State, tx| {
                    if s.activate_host(select_host.as_ref()) {
                        s.perform(frame, Action::Select(target.clone()), tx)
                    }
                });
            let target = id.clone();
            let editing = !frame.compact() && selected && s.model.mode() == Mode::Rename;
            let mut marker = None;
            let transcript = model.transcript(id);
            if transcript.is_some_and(|t| t.ask().is_some()) {
                marker = Some(if frame.layout == Layout::Medium {
                    el().size(8.0, 8.0)
                        .radius(4.0)
                        .fill(c.warning.fg)
                        .role("status")
                        .label("Waiting")
                } else {
                    text("Waiting").font(k.ty.ui).color(c.warning.fg)
                });
            } else if session.running || transcript.is_some_and(|t| t.streaming()) {
                marker = Some(
                    Spinner::new()
                        .size(14.0)
                        .color(c.text_muted)
                        .build(k)
                        .label("Working"),
                );
            } else if let Some(label) = activity_label(session.active_jobs, session.active_feeds) {
                marker = Some(text(&label).font(k.ty.small_medium).color(c.text_muted));
            }
            let harness_label = session
                .harness
                .as_ref()
                .filter(|harness| **harness != derby_wire::derby::HarnessName::Poo)
                .map(|harness| {
                    let label = match session
                        .placement
                        .as_deref()
                        .filter(|placement| !placement.is_empty())
                    {
                        Some(placement) => format!("{harness} · {placement}"),
                        None => harness.to_string(),
                    };
                    text(&label)
                        .key(format!("harness-label-{id}"))
                        .font(k.ty.small_medium)
                        .color(c.text_muted)
                        .px(4.0)
                        .radius(k.radius.md)
                        .fill(c.layer_01)
                });
            let has_label = harness_label.is_some();
            let has_trailing = has_label || marker.is_some();
            let mut trailing = row().center_y();
            if has_label {
                trailing = trailing.gap(4.0);
            }
            if let Some(label) = harness_label {
                trailing = trailing.child(label);
            }
            if let Some(marker) = marker {
                trailing = trailing.child(marker);
            }
            if frame.layout != Layout::Wide && !editing {
                r = r.trailing(trailing.child(crate::menu::row_trigger(s, frame, group.id(), id)));
            } else if has_trailing {
                r = r.trailing(trailing);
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
            let key_host = owner.clone();
            let project = session.project_id.clone();
            let can_rename = session.can_rename();
            let mut built = r.build(k).role("listitem").a11y_selected(selected).on_key(
                move |s: &mut State, ev: &KeyEvent, tx: &mut Tx| {
                    match ev.key {
                        Key::Left => {
                            let Some(project) = &project else {
                                return false;
                            };
                            tx.scroll_into_view(qualify(
                                key_host.as_ref(),
                                format!("group-{project}"),
                            ));
                            tx.focus_when_shown(
                                qualify(key_host.as_ref(), format!("work-{project}")),
                                true,
                            );
                        }
                        Key::Function(2) if can_rename => {
                            if s.activate_host(key_host.as_ref()) {
                                s.perform(frame, Action::Begin(target.clone(), Mode::Rename), tx)
                            }
                        }
                        Key::Function(2) => return true,
                        Key::Delete => {
                            if s.activate_host(key_host.as_ref()) {
                                s.perform(frame, Action::Begin(target.clone(), Mode::Delete), tx)
                            }
                        }
                        _ => return s.navigate(frame, ev, tx),
                    }
                    true
                },
            );
            if !editing {
                let id = id.clone();
                let anchor = key.clone();
                built = built.on_secondary_press(move |s: &mut State, _, tx| {
                    if s.activate_host(owner.as_ref()) {
                        crate::menu::open_row(s, &id, anchor.clone(), tx);
                    }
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
    } else if session.can_rename() {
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
    } else {
        row().key("session-title").center_y().child(
            text(&session.title)
                .font(k.text(HEADING))
                .color(k.c.text_base)
                .truncate()
                .shrink(),
        )
    };
    header
        .child(title.h(TOUCH).min_w(0.0).shrink().grow(1.0))
        .child(crate::menu::trigger(s, frame))
}

fn activity_block(s: &State, frame: Frame) -> Option<El> {
    let session = s.model.selected()?;
    let activity = &s.model.transcript(&session.id)?.activity;
    if activity.is_empty() {
        return None;
    }
    let k = frame.k;
    let c = &k.c;
    let mut block = col()
        .key("activity")
        .role("group")
        .label("Live activity")
        .w_full()
        .gap(2.0)
        .child(
            text("Activity")
                .font(k.ty.ui_medium)
                .color(c.text_muted)
                .px(8.0)
                .py(2.0),
        );
    let shown = 5usize;
    for (index, item) in activity.iter().take(shown).enumerate() {
        let color = if item.waiting {
            c.warning.fg
        } else {
            match item.kind {
                crate::transcript::ActivityKind::Job => c.warning.fg,
                crate::transcript::ActivityKind::Feed => c.bg_accent,
                crate::transcript::ActivityKind::Avenor => c.success.fg,
            }
        };
        block = block.child(
            row()
                .key(format!("activity-{index}"))
                .w_full()
                .h(frame.layout.target(24.0))
                .gap(8.0)
                .px(8.0)
                .center_y()
                .child(el().size(6.0, 6.0).radius(3.0).fill(color).a11y_hidden())
                .child(
                    text(&item.label)
                        .font(k.ty.ui)
                        .color(c.text_base)
                        .truncate()
                        .shrink(),
                )
                .child(
                    text(&item.detail)
                        .font(k.ty.ui)
                        .color(c.text_muted)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                ),
        );
    }
    if activity.len() > shown {
        block = block.child(
            text(format!("+{} more", activity.len() - shown))
                .font(k.ty.ui)
                .color(c.text_muted)
                .px(8.0),
        );
    }
    Some(block)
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
        .grow(1.0)
        .min_w(0.0)
        .shrink()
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

fn new_session_control(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let quiet = s.model.primary() != Some(crate::model::Primary::New);
    let new = row()
        .key("new")
        .role("button")
        .label("New session")
        .description("Start a new session in the chosen location")
        .focusable(true)
        .press_on_return()
        .size(height, height)
        .center()
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .fill(if quiet {
            c.layer_01
        } else {
            derby_theme::yellow()
        })
        .border(
            1.0,
            if quiet {
                c.border_base
            } else {
                derby_theme::yellow()
            },
        )
        .hover_fill(c.hover)
        .press_fill(c.pressed)
        .child(icon(&crate::icons::ADD, 18.0).color(if quiet {
            c.text_base
        } else {
            derby_theme::on_yellow()
        }))
        .on_press(move |s: &mut State, tx: &mut Tx| {
            #[cfg(not(target_arch = "wasm32"))]
            if crate::launch::choose_host(s, tx) {
                return;
            }
            s.perform(frame, Action::New, tx);
        });
    let mut section = col()
        .w_full()
        .gap(4.0)
        .child(
            text("NEW SESSION")
                .font(k.ty.small_medium)
                .color(c.text_muted)
                .px(8.0),
        )
        .child(
            row()
                .w_full()
                .gap(6.0)
                .center_y()
                .child(new)
                .child(location_control(s, frame)),
        );
    if let Some(harness) = harness_control(s, frame) {
        section = section.child(harness);
    }
    section
}

fn footer_controls(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
    let mut foot = col().w_full().gap(8.0);
    let filter_button = row()
        .key("open-filter")
        .role("button")
        .label(if s.filter_open {
            "Close filter"
        } else {
            "Filter sessions"
        })
        .description("Filter sessions")
        .expanded(s.filter_open)
        .focusable(true)
        .press_on_return()
        .size(height, height)
        .center()
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .hover(k.c.hover)
        .press(k.c.pressed)
        .child(icon(&crate::icons::FILTER_LIST, 18.0).color(
            if s.filter_open || !s.filter.text.is_empty() {
                c.bg_accent
            } else {
                c.text_muted
            },
        ))
        .on_press(|s: &mut State, tx: &mut Tx| {
            s.filter_open = !s.filter_open;
            if s.filter_open {
                tx.focus_when_shown("filter", true);
            } else {
                tx.focus_when_shown("open-filter", true);
            }
        });
    foot = foot.child(
        row()
            .w_full()
            .gap(4.0)
            .center_y()
            .child(crate::silks::trigger(k, height))
            .child(filter_button),
    );
    if s.filter_open {
        let filter = TextInput::new(&s.filter)
            .label("Filter sessions")
            .placeholder("Filter sessions")
            .width(None)
            .height(height)
            .on_edit(|s: &mut State| &mut s.filter)
            .on_change(|s: &mut State, tx| {
                s.apply_filter();
                tx.scroll_to_instant("sidebar-scroll", 0.0, 0.0)
            })
            .build(k)
            .key("filter");
        foot = foot.child(filter);
    }
    foot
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
            text(crate::local_host_name().unwrap_or_else(|| "local".into()))
                .font(k.text(derby_theme::HEADING))
                .color(c.text_base)
                .grow(1.0)
                .truncate(),
        )
        .child(
            el().size(6.0, 6.0)
                .radius(3.0)
                .fill(crate::connection_color(
                    k,
                    s.model.status.as_deref().unwrap_or("Offline"),
                )),
        )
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
    let mut sidebar = Sidebar::new()
        .label("Sessions")
        .header_padding(12.0, 8.0)
        .header_gap(s.appearance.density.gap())
        .header(node)
        .header(new_session_control(s, frame))
        .footer(footer_controls(s, frame));
    let empty = s.groups().all(|g| g.model.is_empty());
    let len = s.groups().map(|g| g.model.rows.len()).sum();
    if empty {
        sidebar = sidebar.header(
            col()
                .center()
                .py(12.0)
                .child(text("No sessions yet").font(k.ty.ui).color(c.text_muted)),
        );
    }
    if let Some(activity) = activity_block(s, frame) {
        sidebar = sidebar.header(activity);
    }
    if !empty && len == 0 {
        sidebar = sidebar.header(text("No matches").font(k.ty.ui).color(c.text_muted));
    }
    let sidebar = sidebar
        .row_height(height)
        .virtual_rows(
            len,
            |s: &State, i| {
                let (group, row) = s.row_at(i);
                group.key(row.key()).into()
            },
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
