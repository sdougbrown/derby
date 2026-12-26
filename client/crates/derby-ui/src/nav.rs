//! Top-level navigation: a narrow right rail on desktop and a bottom bar on
//! compact layouts. Each item selects one main-pane view.
use crate::{
    Frame, State, icons,
    model::{Action, ActiveView, Primary},
};
use derby_theme::{on_yellow, yellow};
use rune::{El, Icon, Tx, col, el, icon, row, text};

pub const RAIL_WIDTH: f32 = 52.0;
pub const BOTTOM_BAR_HEIGHT: f32 = 56.0;

struct Item {
    key: &'static str,
    label: &'static str,
    description: &'static str,
    icon: &'static Icon,
    active: bool,
    highlight: bool,
    attention: bool,
}

fn button(
    frame: Frame,
    def: Item,
    compact: bool,
    press: impl Fn(&mut State, &mut Tx) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let glyph_color = if def.highlight {
        on_yellow()
    } else if def.active {
        c.bg_accent
    } else {
        c.text_muted
    };
    let mut glyph = row()
        .size(22.0, 22.0)
        .center()
        .child(icon(def.icon, 20.0).color(glyph_color));
    if def.attention {
        glyph = glyph.child(
            el().key(format!("{}-attention", def.key))
                .pin(None, Some(-1.0), Some(-1.0), None)
                .size(7.0, 7.0)
                .radius(3.5)
                .fill(c.warning.fg)
                .role("status")
                .label("Needs attention"),
        );
    }
    let mut item = row()
        .key(def.key)
        .role("button")
        .label(def.label)
        .description(def.description)
        .focusable(true)
        .press_on_return()
        .center()
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .fill(if def.highlight {
            yellow()
        } else if def.active && !compact {
            c.pressed
        } else {
            rune::Color::TRANSPARENT
        });
    if def.highlight {
        item = item.hover(c.hover).press(c.pressed);
    } else {
        item = item.hover_fill(c.hover).press_fill(c.pressed);
    }
    if compact {
        item = item
            .grow(1.0)
            .min_w(0.0)
            .h(BOTTOM_BAR_HEIGHT - 1.0)
            .gap(2.0)
            .child(glyph)
            .child(
                text(def.label)
                    .font(k.ty.small)
                    .color(if def.highlight {
                        on_yellow()
                    } else if def.active {
                        c.bg_accent
                    } else {
                        c.text_muted
                    })
                    .a11y_hidden(),
            );
    } else {
        item = item
            .w(RAIL_WIDTH - 12.0)
            .h(frame.layout.target(40.0))
            .child(glyph);
        if def.active {
            item = item.child(
                el().pin(None, Some(0.0), Some(0.0), None)
                    .w(2.0)
                    .fill(c.bg_accent),
            );
        }
    }
    item.on_press(press)
}

fn items(s: &State) -> [Item; 5] {
    let view = s.model.view();
    let primary = s.model.primary() == Some(Primary::New);
    let attention = s.model.attention_waiting();
    [
        Item {
            key: "nav-sessions",
            label: "Sessions",
            description: "Sessions across projects",
            icon: &icons::CHAT,
            active: matches!(view, ActiveView::Session | ActiveView::Room),
            highlight: false,
            attention: false,
        },
        Item {
            key: "nav-overview",
            label: "Overview",
            description: "Avenor conversations, groups and workflows",
            icon: &icons::VISIBILITY,
            active: view == ActiveView::Overview,
            highlight: false,
            attention,
        },
        Item {
            key: "nav-work",
            label: "Work",
            description: "Project work",
            icon: &icons::WORK,
            active: view == ActiveView::Work,
            highlight: false,
            attention: false,
        },
        Item {
            key: "nav-nodes",
            label: "Nodes",
            description: "Nodes, places and appearance",
            icon: &icons::DNS,
            active: view == ActiveView::Nodes,
            highlight: false,
            attention: false,
        },
        Item {
            key: "nav-new",
            label: "New session",
            description: "Start a new session",
            icon: &icons::ADD_COMMENT,
            active: view == ActiveView::NewSession,
            highlight: view == ActiveView::NewSession || primary,
            attention: false,
        },
    ]
}

fn wire(frame: Frame, s: &State, compact: bool) -> Vec<El> {
    let [sessions, overview, work, nodes, new] = items(s);
    let mut out = Vec::with_capacity(5);
    for def in [sessions, overview, work, nodes] {
        let key = def.key;
        let item = match key {
            "nav-sessions" => button(frame, def, compact, move |s, tx| {
                if compact {
                    let on_sessions =
                        matches!(s.model.view(), ActiveView::Session | ActiveView::Room);
                    if on_sessions || !s.model.has_active_session_or_room() {
                        s.drawer = !s.drawer;
                        if s.drawer {
                            tx.focus_when_shown("close-sessions", true);
                        } else {
                            tx.focus_when_shown("open-sessions", true);
                        }
                        return;
                    }
                }
                s.perform(frame, Action::ShowSessions, tx);
            }),
            "nav-overview" => button(frame, def, compact, move |s, tx| {
                s.perform(frame, Action::OpenOverview, tx)
            }),
            "nav-work" => button(frame, def, compact, move |s, tx| {
                s.perform(frame, Action::ShowWork, tx)
            }),
            _ => button(frame, def, compact, move |s, tx| {
                s.perform(frame, Action::OpenNodes, tx)
            }),
        };
        out.push(item);
    }
    if !compact {
        out.push(el().grow(1.0));
    }
    out.push(button(frame, new, compact, move |s, tx| {
        s.perform(frame, Action::ShowNewSession, tx)
    }));
    out
}

pub fn rail(s: &State, frame: Frame) -> El {
    let k = frame.k;
    let mut bar = col()
        .key("nav-rail")
        .role("navigation")
        .label("Main navigation")
        .w(RAIL_WIDTH)
        .h_full()
        .fill(k.c.bg_deep)
        .px(6.0)
        .py(8.0)
        .gap(4.0);
    for item in wire(frame, s, false) {
        bar = bar.child(item);
    }
    bar
}

pub fn bottom_bar(s: &State, frame: Frame) -> El {
    let k = frame.k;
    col()
        .key("nav-bottom")
        .role("navigation")
        .label("Main navigation")
        .w_full()
        .h(BOTTOM_BAR_HEIGHT)
        .fill(k.c.bg_deep)
        .child(el().w_full().h(1.0).fill(k.c.border_base))
        .child(
            row()
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .children(wire(frame, s, true)),
        )
}
