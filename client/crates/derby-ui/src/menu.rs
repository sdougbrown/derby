use crate::{
    State, horse,
    model::{Action, Mode},
};
use rune::{Align, Color, El, HasPopup, Side, Tx, col, el, row, text};
use rune_kit_core::Kit;

const TRIGGER: &str = "session-actions";
const LABEL: &str = "Session actions";

pub fn trigger(s: &State, k: &Kit) -> El {
    row()
        .key(TRIGGER)
        .role("button")
        .label(LABEL)
        .has_popup(HasPopup::Menu)
        .expanded(s.menu_anchor.as_deref() == Some(TRIGGER))
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, 1.0, k.c.bg_accent)
        .size(32.0, 28.0)
        .center()
        .gap(3.0)
        .radius(k.radius.md)
        .hover(k.c.hover)
        .press(k.c.pressed)
        .children((0..3).map(|_| el().size(3.0, 3.0).radius(1.5).fill(k.c.text_base)))
        .on_press(|s: &mut State, tx: &mut Tx| open(s, TRIGGER.into(), tx))
}

pub fn open(s: &mut State, anchor: String, tx: &mut Tx) {
    s.menu_anchor = Some(anchor);
    tx.focus_when_shown("start-rename", true);
}

fn card(k: &Kit, anchor: &str, label: &str, items: impl IntoIterator<Item = El>) -> El {
    let c = &k.c;
    col()
        .key("actions-menu")
        .role("menu")
        .label(label)
        .anchored(anchor, Side::Bottom, Align::End, 4.0)
        .modal_tx(true, |s: &mut State, _| s.menu_anchor = None)
        .focus_return(anchor)
        .focus_group()
        .w(204.0)
        .px(6.0)
        .pb(6.0)
        .pt(1.0)
        .radius(k.radius.lg)
        .fill(c.surface_float)
        .border(1.0, c.border_base)
        .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
        .child(el().w_full().h(1.0).fill(Color::WHITE.alpha(0.12)))
        .child(
            row()
                .center_y()
                .h(34.0)
                .px(8.0)
                .gap(8.0)
                .a11y_hidden()
                .child(horse::mark(k))
                .child(
                    text(label.to_uppercase())
                        .font(k.ty.small_medium)
                        .color(c.text_muted),
                ),
        )
        .child(el().w_full().h(2.0).fill(derby_theme::yellow()))
        .child(
            col()
                .w_full()
                .pt(4.0)
                .gap(2.0)
                .children(items.into_iter().map(|item| {
                    // Leave the shadow on the backing so the pressed tag covers its lower edge.
                    el().radius(k.radius.md)
                        .shadow(1.0, 2.0, Color::BLACK.alpha(0.08))
                        .child(item)
                })),
        )
}

fn item(k: &Kit, key: &str, label: &str, action: Action) -> El {
    let fg = if matches!(action, Action::Begin(_, Mode::Delete)) {
        k.c.danger.fg
    } else {
        k.c.text_base
    };
    row()
        .key(key)
        .role("menuitem")
        .label(label)
        .focusable(true)
        .press_on_return()
        .focus_ring(1.0, -1.0, k.c.bg_accent)
        .center_y()
        .h(32.0)
        .w_full()
        .px(10.0)
        .radius(k.radius.md)
        .fill(k.c.surface_float)
        .hover(k.c.hover)
        .press(k.c.pressed)
        .press_offset(0.0, 1.0)
        .child(text(label).font(k.ty.ui).color(fg))
        .on_press(move |s: &mut State, tx: &mut Tx| {
            s.menu_anchor = None;
            s.perform(action.clone(), tx);
        })
}

pub fn session(s: &State, k: &Kit) -> Option<El> {
    let anchor = s.menu_anchor.as_deref()?;
    let session = s.model.selected()?;
    let id = &session.id;
    Some(card(
        k,
        anchor,
        LABEL,
        [
            item(
                k,
                "start-rename",
                "Rename",
                Action::Begin(id.clone(), Mode::Rename),
            ),
            item(k, "bind", "Bind", Action::Begin(id.clone(), Mode::Bind)),
            item(k, "fork", "Fork", Action::Fork(id.clone())).disabled(!session.can_fork),
            item(
                k,
                "delete",
                "Delete",
                Action::Begin(id.clone(), Mode::Delete),
            ),
        ],
    ))
}
