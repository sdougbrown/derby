//! The Avenor overview: conversations across the hub, the groups board, and the
//! workflow root. One screen per host that advertises `derby.avenor`, opened from
//! the sidebar and refreshed by its own reads rather than a stream.
mod attention;
mod groups;
mod workflows;
use crate::{Frame, State, model::Action};
pub(crate) use attention::Attention;
use derby_theme::{COLUMN, PROJECT, WorkStyle};
pub(crate) use groups::{Conflict, GroupDetail, Groups, Write};
use rune::{El, col, el, row, text};
use rune_kit_core::{
    Button, ButtonVariant,
    headless::{TabItem, Tabs},
};
pub(crate) use workflows::{WorkflowDetail, Workflows};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Tab {
    #[default]
    Attention,
    Groups,
    Workflows,
}

impl Tab {
    const ALL: [Self; 3] = [Self::Attention, Self::Groups, Self::Workflows];
    fn label(self) -> &'static str {
        match self {
            Self::Attention => "Attention",
            Self::Groups => "Groups",
            Self::Workflows => "Workflows",
        }
    }
    pub(crate) fn key(self) -> String {
        format!("overview-tab-{}", self.label().to_lowercase())
    }
}

/// How a tab's read is going. `Refresh` is a request for a fresh read from a
/// control; the poller turns it into `Loading` when it submits.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum Load {
    #[default]
    Idle,
    Loading,
    Ready,
    Refresh,
    Failed(String),
}

impl Load {
    pub(crate) fn message(&self) -> Option<&str> {
        match self {
            Self::Failed(message) => Some(message),
            _ => None,
        }
    }
}

#[derive(Default)]
pub struct Overview {
    pub tab: Tab,
    pub attention: Attention,
    pub groups: Groups,
    pub workflows: Workflows,
}

impl Overview {
    /// Ask for a fresh read of whatever the tab is showing.
    pub(crate) fn refresh(&mut self) {
        let load = match self.tab {
            Tab::Attention => &mut self.attention.load,
            Tab::Groups => &mut self.groups.load,
            Tab::Workflows => &mut self.workflows.load,
        };
        if *load != Load::Loading {
            *load = Load::Refresh;
        }
    }
}

pub(crate) fn view(s: &State, frame: Frame) -> El {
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
            text("Overview")
                .font(k.text(PROJECT))
                .color(k.c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        );
    let Some(overview) = s.model.overview().filter(|_| s.model.avenor().is_some()) else {
        let message = if s.model.avenor().is_some() {
            "Loading overview…"
        } else {
            "Avenor overview is unavailable on this host"
        };
        return col()
            .key("main")
            .label("Overview")
            .w_full()
            .h_full()
            .fill(style.surface)
            .child(header.key("overview-header"))
            .child(
                col()
                    .key("overview-unavailable")
                    .grow(1.0)
                    .min_h(0.0)
                    .center()
                    .px(frame.layout.gutter())
                    .child(text(message).font(k.ty.ui).color(k.c.text_muted)),
            );
    };
    let header = header.child(
        Button::new("Refresh")
            .variant(ButtonVariant::Ghost)
            .on_press(|s: &mut State| {
                if let Some(overview) = s.model.overview_mut() {
                    overview.refresh();
                }
            })
            .build(k)
            .key("overview-refresh")
            .press_on_return(),
    );
    let current = overview.tab;
    let tabs = Tabs::new("overview")
        .label("Avenor overview")
        .tablist(row().scroll_x().scroll_x_wheel(true).w_full().px(8.0))
        .selected(current as usize)
        .on_select_tx(|s: &mut State, index, _, tx| {
            if let Some(overview) = s.model.overview_mut() {
                overview.tab = Tab::ALL[index];
                let key = overview.tab.key();
                tx.scroll_into_view(key);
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
                item.panel(panel(s, frame, overview, style))
            } else {
                item
            }
        }));
    let (list, panel) = tabs.build_parts();
    col()
        .key("main")
        .label("Overview")
        .w_full()
        .h_full()
        .fill(style.surface)
        .child(header.key("overview-header"))
        .child(list)
        .child(el().key("overview-rule").w_full().h(1.0).fill(style.rule))
        .children(panel)
}

pub(crate) fn panel(s: &State, frame: Frame, overview: &Overview, style: WorkStyle) -> El {
    let body = match overview.tab {
        Tab::Attention => attention::view(s, frame, &overview.attention, style),
        Tab::Groups => groups::view(s, frame, &overview.groups, style),
        Tab::Workflows => workflows::view(s, frame, &overview.workflows, style),
    };
    col().grow(1.0).min_h(0.0).shrink().w_full().child(
        col()
            .key(format!("overview-{}", overview.tab.key()))
            .scroll(Default::default())
            .w_full()
            .h_full()
            .px(frame.layout.gutter())
            .py(20.0)
            .child(row().w_full().center().child(body.w_full().max_w(COLUMN))),
    )
}

/// A tab's read did not land.
pub(crate) fn failure(style: WorkStyle, message: &str) -> El {
    text(message)
        .role("alert")
        .pt(12.0)
        .color(style.failed)
        .font(style.cell)
        .wrap_anywhere()
}

/// The muted one-line explanation a read-only surface carries.
pub(crate) fn muted(style: WorkStyle, label: &str) -> El {
    text(label).font(style.cell).color(style.header).wrap()
}

pub(crate) fn rule(style: WorkStyle) -> El {
    el().w_full().h(1.0).fill(style.rule)
}

pub(crate) fn section(style: WorkStyle, label: &str) -> El {
    text(label).font(style.cell).color(style.header)
}
