use crate::{
    Frame, State, horse,
    model::{Action, Mode},
    sidebar::qualify,
};
use derby_hosts::HostId;
use rune::{Align, Color, El, HasPopup, Side, Tx, col, el, row, text};

pub(crate) const TRIGGER: &str = "session-actions";
const LABEL: &str = "Session actions";
const PROJECT: &str = "project-actions-";

pub fn project_trigger(s: &State, frame: Frame, host: Option<&HostId>, id: &str) -> El {
    let anchor = qualify(host, format!("{PROJECT}{id}"));
    let owner = host.cloned();
    overflow(s, frame, &anchor)
        .label("Project actions")
        .on_press(move |s: &mut State, tx: &mut Tx| {
            if !s.activate_host(owner.as_ref()) {
                return;
            }
            s.drawer = false;
            s.menu_anchor = Some(anchor.clone());
            tx.focus_when_shown("open-work", true);
        })
}

fn dismiss(s: &mut State, frame: Frame, tx: &mut Tx) {
    if let Some(anchor) = s.menu_anchor.take()
        && anchor.starts_with(&qualify(s.active_host(), PROJECT.into()))
    {
        s.drawer = frame.compact();
        tx.focus_when_shown(anchor, true);
    }
}

pub fn trigger(s: &State, frame: Frame) -> El {
    overflow(s, frame, TRIGGER).on_press(|s: &mut State, tx: &mut Tx| open(s, TRIGGER.into(), tx))
}

pub fn row_trigger(s: &State, frame: Frame, host: Option<&HostId>, id: &str) -> El {
    let anchor = qualify(host, format!("session-{id}"));
    let owner = host.cloned();
    let id = id.to_owned();
    overflow(s, frame, &anchor)
        .key(qualify(host, format!("actions-{id}")))
        .on_press(move |s: &mut State, tx: &mut Tx| {
            if !s.activate_host(owner.as_ref()) {
                return;
            }
            open_row(s, &id, anchor.clone(), tx);
        })
}

fn overflow(s: &State, frame: Frame, anchor: &str) -> El {
    let k = frame.k;
    row()
        .key(anchor)
        .role("button")
        .label(LABEL)
        .has_popup(HasPopup::Menu)
        .expanded(s.menu_anchor.as_deref() == Some(anchor))
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, 1.0, k.c.bg_accent)
        .size(frame.layout.target(32.0), frame.layout.target(28.0))
        .center()
        .gap(3.0)
        .radius(k.radius.md)
        .hover(k.c.hover)
        .press(k.c.pressed)
        .children((0..3).map(|_| el().size(3.0, 3.0).radius(1.5).fill(k.c.text_base)))
}

pub fn open_row(s: &mut State, id: &str, anchor: String, tx: &mut Tx) {
    use crate::work::source::{Confirm, guard};
    if guard(s, Confirm::Menu(id.into(), anchor.clone()), tx) {
        return;
    }
    s.model.dispatch(Action::Select(id.into()));
    open(s, anchor, tx);
}

pub fn open(s: &mut State, anchor: String, tx: &mut Tx) {
    s.drawer = false;
    s.menu_anchor = Some(anchor);
    tx.focus_when_shown("start-rename", true);
}

fn card(frame: Frame, anchor: &str, label: &str, items: impl IntoIterator<Item = El>) -> El {
    let k = frame.k;
    let c = &k.c;
    col()
        .key("actions-menu")
        .role("menu")
        .label(label)
        .modal_tx(true, move |s: &mut State, tx| dismiss(s, frame, tx))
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

fn item(frame: Frame, key: &str, label: &str, action: Action) -> El {
    let k = frame.k;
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
        .h(frame.layout.target(32.0))
        .w_full()
        .px(10.0)
        .radius(k.radius.md)
        .fill(k.c.surface_float)
        .hover(k.c.hover)
        .press(k.c.pressed)
        .press_offset(0.0, 1.0)
        .child(text(label).font(k.ty.ui).color(fg))
        .on_press(move |s: &mut State, tx: &mut Tx| {
            if matches!(action, Action::Toggle(_)) {
                s.model.dispatch(action.clone());
                dismiss(s, frame, tx);
            } else {
                s.menu_anchor = None;
                s.perform(frame, action.clone(), tx);
            }
        })
}

pub fn view(s: &State, frame: Frame) -> Option<El> {
    let anchor = s.menu_anchor.as_deref()?;
    let (anchor, card) = if let Some(id) =
        anchor.strip_prefix(&qualify(s.active_host(), PROJECT.into()))
    {
        let project = Some(id.to_owned());
        let label = if s.model.collapsed(&project) {
            "Expand"
        } else {
            "Collapse"
        };
        (
            anchor,
            card(
                frame,
                anchor,
                "Project actions",
                [
                    item(frame, "open-work", "Open work", Action::OpenWork(id.into())),
                    item(frame, "toggle-project", label, Action::Toggle(project)),
                    item(
                        frame,
                        "new-in-project",
                        "New session",
                        Action::NewIn(id.into()),
                    ),
                ],
            ),
        )
    } else {
        let session = s.model.selected()?;
        let id = &session.id;
        let anchor = if frame.compact() { TRIGGER } else { anchor };
        let card = card(
            frame,
            anchor,
            LABEL,
            [
                item(
                    frame,
                    "start-rename",
                    "Rename",
                    Action::Begin(id.clone(), Mode::Rename),
                ),
                if s.model.status.is_some() {
                    item(
                        frame,
                        "bind",
                        "Bind at creation only",
                        Action::Begin(id.clone(), Mode::Bind),
                    )
                    .description("Projects are chosen when a session is created.")
                    .disabled(true)
                } else {
                    item(frame, "bind", "Bind", Action::Begin(id.clone(), Mode::Bind))
                },
                item(frame, "fork", "Fork", Action::Fork(id.clone())).disabled(!session.can_fork),
                item(
                    frame,
                    "delete",
                    "Delete",
                    Action::Begin(id.clone(), Mode::Delete),
                ),
            ],
        );
        (anchor, card)
    };
    Some(if frame.compact() {
        frame.scrim().justify_end().child(
            col().padding(12.0).w_full().child(
                card.w_full()
                    .max_h((frame.height - 24.0).max(0.0))
                    .scroll(Default::default()),
            ),
        )
    } else {
        card.anchored(anchor, Side::Bottom, Align::End, 4.0)
    })
}
