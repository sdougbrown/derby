mod data;
pub mod git;
mod panel;
pub mod source;
use crate::{
    Frame, State,
    model::{Action, Project},
};
pub use data::*;
use derby_theme::{PROJECT, WorkStyle};
use rune::{El, Tx, col, el, row, text};
use rune_kit_core::headless::{TabItem, Tabs};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Tab {
    #[default]
    Overview,
    Ledger,
    Tasks,
    Automations,
    Source,
    Git,
}

impl Tab {
    const ALL: [Self; 6] = [
        Self::Overview,
        Self::Ledger,
        Self::Tasks,
        Self::Automations,
        Self::Source,
        Self::Git,
    ];
    fn label(self) -> &'static str {
        match self {
            Self::Overview => "Overview",
            Self::Ledger => "Ledger",
            Self::Tasks => "Tasks",
            Self::Automations => "Automations",
            Self::Source => "Source",
            Self::Git => "Git",
        }
    }
    pub(crate) fn key(self) -> String {
        format!("tab-{}", self.label().to_lowercase())
    }
}

pub fn empty(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let header = if frame.compact() {
        crate::sidebar::compact_header(s, frame)
    } else {
        row().h(52.0).w_full().center_y().px(12.0).gap(8.0)
    };
    let header = header.key("work-header").child(
        text("Work")
            .font(k.text(PROJECT))
            .color(k.c.text_base)
            .grow(1.0)
            .min_w(0.0)
            .truncate(),
    );
    let add = row()
        .key("add-folder")
        .role("button")
        .label("Add folder…")
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, -1.0, k.c.bg_accent)
        .center()
        .h(frame.target(derby_theme::TOUCH).max(40.0))
        .px(16.0)
        .radius(k.radius.md)
        .fill(derby_theme::yellow())
        .hover(k.c.hover)
        .press(k.c.pressed)
        .child(
            text("Add folder…")
                .font(k.ty.ui_medium)
                .color(derby_theme::on_yellow()),
        )
        .on_press(|_s: &mut State, tx: &mut Tx| crate::menu::pick_folder(tx));
    col()
        .key("main")
        .label("Work")
        .w_full()
        .h_full()
        .fill(k.c.bg_base)
        .child(header)
        .child(
            col()
                .grow(1.0)
                .w_full()
                .center()
                .px(frame.layout.gutter())
                .gap(12.0)
                .child(
                    text("No projects yet")
                        .font(k.text(PROJECT))
                        .color(k.c.text_base),
                )
                .child(
                    text("Add a folder to shape work for a project.")
                        .font(k.ty.ui)
                        .color(k.c.text_muted),
                )
                .child(add),
        )
}

fn worktree_switcher(frame: Frame, project: &Project) -> Option<El> {
    let worktrees = &project.work.worktrees;
    if worktrees.len() <= 1 || worktrees.iter().all(|worktree| worktree.is_main) {
        return None;
    }
    let k = frame.k;
    let mut switcher = row().key("worktree-switcher").center_y().gap(4.0);
    for worktree in worktrees {
        let selected = match project.work.worktree_id.as_deref() {
            None => worktree.is_main,
            Some(id) => worktree.id == id,
        };
        let target = (!worktree.is_main).then(|| worktree.id.clone());
        let name = worktree.name.clone();
        let key = format!("worktree-switch-{}", worktree.id);
        let mut pill = row()
            .key(&key)
            .role("button")
            .label(format!("Switch to worktree {name}"))
            .a11y_selected(selected)
            .focusable(true)
            .press_on_return()
            .focus_ring(1.0, -1.0, k.c.bg_accent)
            .hover_fill(k.c.hover)
            .center()
            .h(frame.target(28.0).max(24.0))
            .px(8.0)
            .radius(k.radius.md)
            .child(
                text(&name)
                    .font(k.ty.small_medium)
                    .color(if selected {
                        k.c.bg_accent
                    } else {
                        k.c.text_base
                    })
                    .truncate(),
            );
        if selected {
            pill = pill.fill(k.c.layer_01);
        }
        switcher = switcher.child(pill.on_press(move |s: &mut State, tx: &mut Tx| {
            let normalized = target.as_deref().filter(|value| *value != "main");
            if s.model.work_project().is_some_and(|p| {
                p.work.worktree_id.as_deref() == normalized
                    || p.work.source.editor.as_ref().is_some_and(|e| e.saving)
            }) {
                return;
            }
            if source::guard(
                s,
                source::Confirm::Worktree(target.clone(), key.clone()),
                tx,
            ) {
                return;
            }
            if let Some(work) = s.model.work_mut() {
                work.select_worktree(target.clone());
            }
        }));
    }
    Some(switcher)
}

pub(crate) fn view(s: &State, frame: Frame, project: &Project) -> El {
    let session = s.model.selected_id().and_then(|id| s.model.session(id));
    let Some(session) = session.filter(|session| {
        frame.width >= 1440.0 && session.project_id.as_deref() == Some(project.id.as_str())
    }) else {
        return panel_view(s, frame, project);
    };
    let k = frame.k;
    let mut preview = frame;
    preview.width = 420.0;
    preview.layout = derby_theme::Layout::Medium;
    let id = session.id.clone();
    let title = row()
        .key("resume-session")
        .role("button")
        .label(format!("Return to {}", session.title))
        .focusable(true)
        .press_on_return()
        .h(52.0)
        .w_full()
        .center_y()
        .gap(8.0)
        .px(12.0)
        .hover_fill(k.c.hover)
        .child(
            text(&session.title)
                .font(k.ty.ui_medium)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        )
        .child(text("Resume").font(k.ty.ui).color(k.c.bg_accent))
        .on_press(move |s: &mut State, tx: &mut Tx| {
            s.perform(frame, Action::Select(id.clone()), tx)
        });
    let context = col()
        .key("work-session")
        .w(preview.width)
        .h_full()
        .fill(k.c.bg_base)
        .child(title)
        .child(crate::conversation::view(
            s,
            preview,
            &session.id,
            &project.path,
        ));
    let mut work = frame;
    work.width -= preview.width + 380.0;
    work.layout = derby_theme::Layout::Medium;
    row().w_full().h_full().child(context).child(
        col()
            .grow(1.0)
            .min_w(0.0)
            .h_full()
            .child(panel_view(s, work, project)),
    )
}

fn panel_view(s: &State, frame: Frame, project: &Project) -> El {
    let k = frame.k;
    let style = WorkStyle::new(k, s.appearance.density, frame.layout);
    let header = if frame.compact() {
        crate::sidebar::compact_header(s, frame)
    } else {
        row().h(52.0).w_full().center_y().px(12.0).gap(8.0)
    };
    let header = header
        .child(
            crate::button(frame, "back-sessions", "Sessions", Action::BackToSessions)
                .label("Back to sessions"),
        )
        .child(text("/").font(k.ty.ui).color(style.header))
        .child(
            text(&project.name)
                .font(k.text(PROJECT))
                .color(k.c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        );
    let header = match worktree_switcher(frame, project) {
        Some(switcher) => header.child(switcher),
        None => header,
    };
    let current = project.work.tab;
    let tabs = Tabs::new("work")
        .label("Project work")
        .tablist(
            row()
                .scroll_x()
                .scroll_x_wheel(true)
                .w_full()
                .px(8.0)
                .on_layout_tx(move |_: &mut State, _, tx| {
                    if current == Tab::Git {
                        tx.scroll_into_view(current.key());
                    }
                }),
        )
        .selected(current as usize)
        .on_select_tx(|s: &mut State, index, _, tx| {
            if Tab::ALL[index] != Tab::Source
                && source::guard(s, source::Confirm::Tab(Tab::ALL[index]), tx)
            {
                return;
            }
            if let Some(work) = s.model.work_mut() {
                work.tab = Tab::ALL[index];
                tx.scroll_into_view(work.tab.key());
            }
        })
        .tabs(Tab::ALL.map(|tab| {
            let selected = tab == current;
            let fg = if selected {
                k.c.bg_accent
            } else {
                k.c.text_base
            };
            let mut trigger = col()
                .key(tab.key())
                .h(frame.target(36.0))
                .min_w(derby_theme::TOUCH)
                .focus_ring(1.0, -1.0, k.c.bg_accent)
                .hover_fill(k.c.hover)
                .child(
                    row()
                        .grow(1.0)
                        .center()
                        .px(if frame.compact() { 9.0 } else { 12.0 })
                        .child(text(tab.label()).font(k.ty.ui_medium).color(fg)),
                );
            if selected {
                trigger = trigger.child(el().h(2.0).w_full().fill(fg));
            }
            let item = TabItem::new(tab.key(), tab.label()).trigger(trigger);
            if selected {
                item.panel(panel::view(s, frame, project, style))
            } else {
                item
            }
        }));
    let (list, panel) = tabs.build_parts();
    col()
        .key("main")
        .label("Work")
        .w_full()
        .h_full()
        .fill(style.surface)
        .child(header)
        .child(list)
        .child(el().key("work-rule").w_full().h(1.0).fill(style.rule))
        .children(panel)
}
