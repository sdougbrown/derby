use crate::{
    Frame, State,
    model::{
        Action, ActiveView, Mode, Row, Section, SessionFilter, SessionStatus, room_status,
        session_status,
    },
};
use derby_hosts::{HostDescriptor, HostId};
use derby_theme::{HEADING, Layout, TOUCH};
use rune::{El, Key, KeyEvent, Tx, col, el, icon, row, text};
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
    pub(crate) fn host_model_mut(&mut self, id: Option<&HostId>) -> Option<&mut crate::Model> {
        id.is_none().then_some(&mut self.model)
    }
    pub(crate) fn multi_host(&self) -> bool {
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
            .set_filters(&self.filter.text, self.session_filter);
        #[cfg(not(target_arch = "wasm32"))]
        self.filter_inactive();
    }

    fn apply_session_filter(&mut self, filter: SessionFilter) {
        self.session_filter = filter;
        self.apply_filter();
    }

    pub(super) fn clear_filter(&mut self) {
        self.filter = Default::default();
        self.apply_filter();
    }

    pub(crate) fn open_filter(&mut self, tx: &mut Tx) {
        self.filter_open = true;
        self.drawer = true;
        self.pane.set_open(true);
        tx.focus_when_shown("filter", true);
    }

    fn select_first_row(&mut self, frame: Frame, tx: &mut Tx) -> bool {
        let hit = self.groups().find_map(|group| {
            let action = group.model.rows.iter().find_map(|row| match row {
                Row::Session(id) => Some(Action::Select(id.clone())),
                Row::Room(id) => Some(Action::SelectRoom(id.clone())),
                _ => None,
            })?;
            Some((group.id().cloned(), action))
        });
        if let Some((host, action)) = hit {
            self.activate_host(host.as_ref());
            self.perform(frame, action, tx);
            true
        } else {
            false
        }
    }

    pub(super) fn focus_selection(&self, tx: &mut Tx) {
        if self.model.view() == ActiveView::Room
            && let Some(room) = self.model.selected_room_id()
        {
            let key = qualify(self.active_host(), format!("room-{room}"));
            tx.focus_when_shown(key.clone(), true);
            tx.scroll_into_view(key);
            return;
        }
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
        let mut items = (0..len).filter(|&i| {
            matches!(
                self.row_at(i).1,
                Row::Session(_) | Row::Room(_) | Row::RoomHead { .. }
            )
        });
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
                Row::Room(id) => Action::SelectRoom(id.clone()),
                Row::RoomHead { head, .. } => Action::Select(head.session_id.to_string()),
                Row::SubRun { .. } | Row::Heading { .. } => unreachable!(),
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

fn status_marker(
    k: &rune_kit_core::Kit,
    layout: Layout,
    id: &str,
    status: SessionStatus,
) -> Option<El> {
    let c = &k.c;
    let key = format!("status-{id}");
    match status {
        SessionStatus::Waiting => {
            let glyph = icon(&crate::icons::PAUSE_CIRCLE, 14.0).color(c.warning.fg);
            let glyph = if layout == Layout::Wide {
                glyph.a11y_hidden()
            } else {
                glyph.role("status").label("Waiting")
            };
            let mut marker = row().key(key).center_y().gap(4.0).child(glyph);
            if layout == Layout::Wide {
                marker = marker.child(text("Waiting").font(k.ty.ui).color(c.warning.fg));
            }
            Some(marker)
        }
        SessionStatus::Running => Some(
            Spinner::new()
                .size(14.0)
                .color(c.bg_accent)
                .build(k)
                .key(key)
                .label("Working"),
        ),
        SessionStatus::Errored => Some(
            icon(&crate::icons::ERROR_OUTLINE, 14.0)
                .color(c.danger.fg)
                .key(key)
                .role("status")
                .label("Errored"),
        ),
        SessionStatus::LiveIdle => Some(
            icon(&crate::icons::CHECK_CIRCLE, 14.0)
                .color(c.success.fg)
                .key(key)
                .role("status")
                .label("Live"),
        ),
        SessionStatus::Idle => None,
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
            let selected = current && model.selected_id() == Some(id.as_str());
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
            let status = session_status(model, session);
            let marker = status_marker(k, frame.layout, id, status);
            let activity = match status {
                SessionStatus::Waiting | SessionStatus::Running | SessionStatus::Errored => None,
                SessionStatus::LiveIdle | SessionStatus::Idle => {
                    activity_label(session.active_jobs, session.active_feeds)
                        .map(|label| text(&label).font(k.ty.small_medium).color(c.text_muted))
                }
            };
            let sub_runs = model
                .transcript(id)
                .map(crate::transcript::Transcript::sub_runs)
                .unwrap_or_default();
            let expanded = model.thread_expanded(id);
            let toggle = (!sub_runs.is_empty() && !editing).then(|| {
                let toggle_host = owner.clone();
                let toggle_id = id.clone();
                let count = sub_runs.len();
                row()
                    .key(group.key(format!("toggle-thread-{id}")))
                    .role("button")
                    .label(if expanded {
                        format!("Collapse {count} sub-threads")
                    } else {
                        format!("Expand {count} sub-threads")
                    })
                    .expanded(expanded)
                    .focusable(true)
                    .press_on_return()
                    .center()
                    .gap(2.0)
                    .size(frame.layout.target(24.0).max(24.0), height)
                    .radius(k.radius.md)
                    .focus_ring(1.0, -1.0, c.bg_accent)
                    .hover_fill(c.hover)
                    .child(
                        icon(
                            if expanded {
                                k.glyph.chevron_down
                            } else {
                                k.glyph.caret_right
                            },
                            12.0,
                        )
                        .color(c.icon_muted),
                    )
                    .child(
                        text(count.to_string())
                            .font(k.ty.small_medium)
                            .color(c.text_muted),
                    )
                    .on_press(move |s: &mut State, _tx: &mut Tx| {
                        if let Some(model) = s.host_model_mut(toggle_host.as_ref()) {
                            model.dispatch(Action::ToggleThread(toggle_id.clone()));
                        }
                    })
            });
            let harness_label = session
                .harness
                .as_ref()
                .filter(|harness| **harness != derby_wire::derby::HarnessName::Poo)
                .map(|harness| {
                    let harness_name = harness.to_string();
                    let label = match session
                        .placement
                        .as_deref()
                        .filter(|placement| !placement.is_empty())
                    {
                        Some(placement) => format!("{harness_name} · {placement}"),
                        None => harness_name.clone(),
                    };
                    row()
                        .key(format!("harness-label-{id}"))
                        .center_y()
                        .gap(4.0)
                        .px(5.0)
                        .py(1.0)
                        .radius(k.radius.md)
                        .fill(c.layer_01)
                        .child(
                            icon(crate::icons::harness_icon(&harness_name), 12.0)
                                .color(c.text_muted)
                                .a11y_hidden(),
                        )
                        .child(text(&label).font(k.ty.small_medium).color(c.text_muted))
                });
            let worktree_label = session.worktree_name.as_deref().map(|name| {
                text(name)
                    .key(format!("worktree-label-{id}"))
                    .font(k.ty.small_medium)
                    .color(c.text_muted)
                    .px(4.0)
                    .radius(k.radius.md)
                    .fill(c.layer_01)
            });
            let has_label = harness_label.is_some() || worktree_label.is_some();
            let has_trailing =
                toggle.is_some() || has_label || activity.is_some() || marker.is_some();
            let mut trailing = row().center_y().gap(4.0);
            if let Some(toggle) = toggle {
                trailing = trailing.child(toggle);
            }
            if let Some(label) = harness_label {
                trailing = trailing.child(label);
            }
            if let Some(label) = worktree_label {
                trailing = trailing.child(label);
            }
            if let Some(activity) = activity {
                trailing = trailing.child(activity);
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
        Row::Room(id) => {
            let Some(room) = model.room_summary(id) else {
                return row()
                    .key(group.key(format!("room-{id}")))
                    .child(text("Session").font(k.ty.ui).color(c.text_muted));
            };
            let selected = current
                && model.view() == ActiveView::Room
                && model.selected_room_id() == Some(id.as_str());
            let expanded = model.room_expanded(id);
            let toggle_host = owner.clone();
            let toggle_id = id.clone();
            let toggle = row()
                .key(group.key(format!("room-expand-{id}")))
                .role("button")
                .label(if expanded {
                    format!("Collapse {} agents", room.name)
                } else {
                    format!("Expand {} agents", room.name)
                })
                .expanded(expanded)
                .focusable(true)
                .press_on_return()
                .center()
                .size(frame.layout.target(24.0).max(24.0), height)
                .radius(k.radius.md)
                .focus_ring(1.0, -1.0, c.bg_accent)
                .hover_fill(c.hover)
                .child(
                    icon(
                        if expanded {
                            k.glyph.chevron_down
                        } else {
                            k.glyph.caret_right
                        },
                        12.0,
                    )
                    .color(c.icon_muted),
                )
                .on_press(move |s: &mut State, _tx: &mut Tx| {
                    if let Some(model) = s.host_model_mut(toggle_host.as_ref()) {
                        model.dispatch(Action::ToggleRoom(toggle_id.clone()));
                    }
                });
            let head_count = room.heads.len().max(room.head_count as usize);
            let head_label = if head_count == 1 {
                "1 agent".to_owned()
            } else {
                format!("{head_count} agents")
            };
            let harnesses: Vec<String> = room
                .heads
                .iter()
                .map(|head| head.harness.to_string())
                .collect();
            let harness_summary = if harnesses.is_empty() {
                head_label.clone()
            } else {
                format!("{head_label} ({})", harnesses.join(", "))
            };
            let status = room_status(room);
            let state_label = match status {
                SessionStatus::Waiting => "Waiting",
                SessionStatus::Running => "Running",
                SessionStatus::Errored => "Errored",
                SessionStatus::LiveIdle => "Live",
                SessionStatus::Idle => "Idle",
            };
            let select_host = owner.clone();
            let select_id = id.clone();
            let accessible = format!(
                "Session {}, {}, {}, {}",
                room.name, harness_summary, state_label, room.working_dir
            );
            let mut marks = row().gap(3.0).center_y().shrink();
            if room.heads.is_empty() {
                marks = marks.child(
                    icon(&crate::icons::GROUPS, 13.0)
                        .color(c.text_muted)
                        .a11y_hidden(),
                );
            } else {
                for head in room.heads.iter().take(3) {
                    marks = marks.child(
                        icon(crate::icons::harness_icon(&head.harness.to_string()), 13.0)
                            .color(if selected { c.text_base } else { c.text_muted })
                            .a11y_hidden(),
                    );
                }
                if head_count > 3 {
                    marks = marks.child(
                        text(format!("+{}", head_count - 3))
                            .font(k.ty.small_medium)
                            .color(c.text_muted),
                    );
                }
            }
            let select = row()
                .key(group.key(format!("room-select-{id}")))
                .role("button")
                .label(&accessible)
                .focusable(true)
                .press_on_return()
                .focus_ring(1.0, -1.0, c.bg_accent)
                .grow(1.0)
                .min_w(0.0)
                .h(height)
                .center_y()
                .gap(6.0)
                .radius(k.radius.md)
                .hover_fill(c.hover)
                .child(marks)
                .child(
                    text(&room.name)
                        .font(k.ty.ui_medium)
                        .color(c.text_base)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .children(status_marker(
                    k,
                    frame.layout,
                    &format!("room-{id}"),
                    status,
                ))
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    if s.activate_host(select_host.as_ref()) {
                        s.perform(frame, Action::SelectRoom(select_id.clone()), tx)
                    }
                });
            let mut built = row()
                .focus_group()
                .w_full()
                .h(height)
                .center_y()
                .radius(k.radius.md)
                .fill(if selected {
                    c.pressed
                } else {
                    rune::Color::TRANSPARENT
                })
                .child(toggle)
                .child(select);
            if selected {
                built = built.child(
                    el().absolute(4.0, (height - 16.0) / 2.0)
                        .size(2.0, 16.0)
                        .fill(c.bg_accent),
                );
            }
            built
        }
        Row::RoomHead { head, .. } => {
            let session_id = head.session_id.to_string();
            let selected = current
                && model.view() == ActiveView::Session
                && model.selected_id() == Some(session_id.as_str());
            let meta = match head.model.as_deref().filter(|model| !model.is_empty()) {
                Some(model) => format!("{} · {model}", head.harness),
                None => head.harness.to_string(),
            };
            let model_label = head
                .model
                .as_deref()
                .filter(|model| !model.is_empty())
                .unwrap_or("default");
            let accessible = format!(
                "{} · {} · {} · {}",
                head.name,
                head.harness,
                model_label,
                match head.status {
                    derby_wire::derby::RoomHeadStatus::Idle => "Idle",
                    derby_wire::derby::RoomHeadStatus::Working => "Working",
                    derby_wire::derby::RoomHeadStatus::Waiting => "Waiting",
                    derby_wire::derby::RoomHeadStatus::Errored => "Errored",
                }
            );
            let status = match head.status {
                derby_wire::derby::RoomHeadStatus::Idle => {
                    crate::chat_room::ParticipantStatus::Idle
                }
                derby_wire::derby::RoomHeadStatus::Working => {
                    crate::chat_room::ParticipantStatus::Working
                }
                derby_wire::derby::RoomHeadStatus::Waiting => {
                    crate::chat_room::ParticipantStatus::Waiting
                }
                derby_wire::derby::RoomHeadStatus::Errored => {
                    crate::chat_room::ParticipantStatus::Errored
                }
            };
            let select_host = owner.clone();
            let target = session_id.clone();
            row()
                .role("button")
                .label(&accessible)
                .description(format!("Jump to {} session", head.name))
                .focusable(true)
                .press_on_return()
                .focus_ring(1.0, -1.0, c.bg_accent)
                .hover_fill(c.hover)
                .w_full()
                .h(height)
                .pl(30.0)
                .pr(8.0)
                .gap(6.0)
                .center_y()
                .fill(if selected {
                    c.pressed
                } else {
                    rune::Color::TRANSPARENT
                })
                .child(
                    icon(crate::icons::harness_icon(&head.harness.to_string()), 13.0)
                        .color(if selected { c.text_base } else { c.text_muted })
                        .a11y_hidden(),
                )
                .child(
                    text(head.name.to_string())
                        .font(k.ty.ui)
                        .color(c.text_base)
                        .shrink(),
                )
                .child(
                    text(&meta)
                        .font(k.ty.small)
                        .color(c.text_muted)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .child(crate::chat_room::status_dot(frame, status))
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    if s.activate_host(select_host.as_ref()) {
                        s.perform(frame, Action::Select(target.clone()), tx)
                    }
                })
        }
        Row::SubRun { session_id, run } => {
            let owner_press = owner.clone();
            let target = session_id.clone();
            let runtime = run.runtime_id.clone();
            let inspectable = run.inspectable;
            let color = match run.state {
                crate::transcript::RunState::Working => c.bg_accent,
                crate::transcript::RunState::Permission | crate::transcript::RunState::Waiting => {
                    c.warning.fg
                }
                crate::transcript::RunState::Failed => c.danger.fg,
                crate::transcript::RunState::Done => c.success.fg,
                crate::transcript::RunState::Cancelled => c.text_muted,
            };
            let dot = if run.state == crate::transcript::RunState::Working {
                Spinner::new()
                    .size(12.0)
                    .color(color)
                    .build(k)
                    .label("Working")
            } else {
                el().size(7.0, 7.0)
                    .radius(3.5)
                    .fill(color)
                    .role("status")
                    .label(run.state.label())
            };
            let meta = crate::transcript::format_run_detail(&run.agent, &run.model, "");
            let label = if meta.is_empty() {
                format!("{}, {}", run.label, run.state.label())
            } else {
                format!("{}, {}, {}", run.label, meta, run.state.label())
            };
            let description = run
                .current_tool
                .as_deref()
                .filter(|tool| !tool.is_empty())
                .unwrap_or_else(|| run.state.label());
            let selected = current && model.selected_id() == Some(session_id.as_str());
            row()
                .role("button")
                .label(&label)
                .description(description)
                .focusable(true)
                .press_on_return()
                .focus_ring(1.0, -1.0, c.bg_accent)
                .hover_fill(c.hover)
                .w_full()
                .h(height)
                .pl(24.0 + run.depth as f32 * 10.0)
                .pr(8.0)
                .gap(6.0)
                .center_y()
                .fill(if selected {
                    c.pressed
                } else {
                    rune::Color::TRANSPARENT
                })
                .child(dot)
                .child(
                    text(&run.label)
                        .font(k.ty.ui)
                        .color(c.text_muted)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .children((!meta.is_empty()).then(|| {
                    text(meta)
                        .font(k.ty.small)
                        .color(c.text_muted)
                        .shrink()
                        .truncate()
                }))
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    if s.activate_host(owner_press.as_ref()) {
                        s.perform(frame, Action::Select(target.clone()), tx);
                        if inspectable {
                            s.perform(frame, Action::OpenRun(target.clone(), runtime.clone()), tx);
                        }
                    }
                })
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
    let mut header = compact_header(s, frame);
    let Some(session) = s.model.selected() else {
        return header.child(text("Derby").font(k.text(HEADING)).color(k.c.text_base));
    };
    if let Some((room_id, name)) = session.room_id.as_deref().and_then(|room_id| {
        s.model
            .room_summary(room_id)
            .map(|room| (room_id.to_owned(), room.name.clone()))
    }) {
        let label = format!("← {name}");
        let accessible = format!("Return to multi-agent session: {name}");
        header = header.child(
            row()
                .key("back-to-room")
                .role("button")
                .label(&accessible)
                .description("Return to multi-agent session")
                .focusable(true)
                .press_on_return()
                .h(TOUCH)
                .min_w(TOUCH)
                .max_w(132.0)
                .px(8.0)
                .center_y()
                .shrink()
                .radius(k.radius.md)
                .border(1.0, k.c.border_base)
                .hover_fill(k.c.hover)
                .focus_ring(2.0, -1.0, k.c.bg_accent)
                .child(
                    text(&label)
                        .font(k.ty.small_medium)
                        .color(k.c.text_muted)
                        .truncate(),
                )
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    s.perform(frame, Action::SelectRoom(room_id.clone()), tx)
                }),
        );
    }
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

fn sessions_header(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(32.0);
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
        .hover(c.hover)
        .press(c.pressed)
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
    let mut bar = row()
        .key("sessions-header-bar")
        .w_full()
        .h(height)
        .px(8.0)
        .gap(4.0)
        .center_y()
        .child(
            text("Sessions")
                .font(k.text(derby_theme::HEADING))
                .color(c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        )
        .child(filter_button);
    if frame.compact() {
        bar = bar.child(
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
    let mut header = col().w_full().gap(4.0).child(bar);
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
            .on_submit(move |s: &mut State, tx| {
                s.select_first_row(frame, tx);
            })
            .on_key(|s: &mut State, ev, tx| {
                if ev.key != Key::Escape {
                    return false;
                }
                s.filter_open = false;
                s.clear_filter();
                tx.focus_when_shown("open-filter", true);
                true
            })
            .build(k)
            .key("filter");
        header = header.child(filter);
    }
    let hidden_inactive: usize = s
        .groups()
        .map(|group| group.model.hidden_inactive_count())
        .sum();
    if s.filter_open || hidden_inactive > 0 || s.session_filter != SessionFilter::Active {
        header = header.child(session_filter_chips(s, frame, hidden_inactive));
    }
    header
}

fn session_filter_chips(s: &State, frame: Frame, hidden_inactive: usize) -> El {
    let current = s.session_filter;
    let chip = |filter: SessionFilter, key: &'static str, label: &str| {
        crate::option_chip(
            frame,
            key.into(),
            label,
            label.into(),
            current == filter,
            move |s, _tx| {
                s.apply_session_filter(filter);
            },
        )
    };
    let all = if current == SessionFilter::Active && hidden_inactive > 0 {
        format!("All (+{hidden_inactive})")
    } else {
        "All".into()
    };
    row()
        .key("session-filters")
        .w_full()
        .px(8.0)
        .gap(4.0)
        .flex_wrap()
        .center_y()
        .child(chip(
            SessionFilter::Active,
            "session-filter-active",
            "Active",
        ))
        .child(chip(
            SessionFilter::Waiting,
            "session-filter-waiting",
            "Waiting",
        ))
        .child(chip(
            SessionFilter::Running,
            "session-filter-running",
            "Running",
        ))
        .child(chip(SessionFilter::All, "session-filter-all", &all))
}

pub fn view(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let c = &k.c;
    let height = frame.layout.target(s.appearance.density.row_height());
    let mut sidebar = Sidebar::new()
        .label("Sessions")
        .header_padding(12.0, 8.0)
        .header_gap(s.appearance.density.gap())
        .header(sessions_header(s, frame));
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
