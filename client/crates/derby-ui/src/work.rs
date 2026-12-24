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
        .h(frame.layout.target(derby_theme::TOUCH).max(40.0))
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

pub(crate) fn view(s: &State, frame: Frame, project: &Project) -> El {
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
                .h(frame.layout.target(36.0))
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
