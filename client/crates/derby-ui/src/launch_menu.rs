#[cfg(not(target_os = "ios"))]
use super::Task;
use super::{Page, launch, remote, switch_host, view::action};
use crate::{Frame, State, horse};
use derby_theme::{HEADING, TOUCH};
use rune::{Align, Color, El, HasPopup, Side, Tx, col, el, icon, row, text};

const TRIGGER: &str = "host-trigger";

pub(crate) fn choose_host(s: &mut State, tx: &mut Tx) -> bool {
    if !s.multi_host() || s.model.selected().is_some() || s.model.work_project().is_some() {
        return false;
    }
    launch(s).page = Page::NewSession;
    s.drawer = false;
    tx.focus_when_shown(format!("new-on-{}", s.hosts().next().unwrap().0.id), true);
    true
}

pub(crate) fn trigger(s: &State, f: Frame) -> Option<El> {
    let l = s.launch.as_ref()?;
    let host = l.places.get(l.current.as_ref()?)?;
    let k = f.k;
    Some(
        row()
            .key(TRIGGER)
            .role("button")
            .label(format!("Switch host: {}", host.name))
            .has_popup(HasPopup::Menu)
            .expanded(l.page == Page::Menu)
            .focusable(true)
            .press_on_return()
            .radius(k.radius.md)
            .focus_ring(2.0, 1.0, k.c.bg_accent)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .h(TOUCH)
            .grow(1.0)
            .min_w(0.0)
            .shrink()
            .gap(8.0)
            .px(8.0)
            .center_y()
            .child(
                text(&host.name)
                    .font(k.text(HEADING))
                    .color(k.c.text_base)
                    .truncate()
                    .grow(1.0)
                    .min_w(0.0),
            )
            .child(icon(k.glyph.chevron_down, 16.0).color(k.c.text_muted))
            .on_press(|s: &mut State, tx: &mut Tx| {
                s.drawer = false;
                let l = launch(s);
                l.page = Page::Menu;
                let focus = l
                    .places
                    .hosts()
                    .iter()
                    .find(|h| Some(&h.id) != l.current.as_ref())
                    .map_or_else(
                        || {
                            if l.places.local().is_some() {
                                "host-add"
                            } else {
                                "host-local"
                            }
                            .into()
                        },
                        |h| format!("switch-{}", h.id),
                    );
                tx.focus_when_shown(focus, true);
            }),
    )
}

pub(super) fn dismiss(s: &mut State, f: Frame, tx: &mut Tx) {
    let l = launch(s);
    let trigger = if l.page == Page::NewSession {
        "new"
    } else {
        TRIGGER
    };
    l.page = Page::Sessions;
    l.message = None;
    if let Some(job) = &mut l.pending {
        job.connect = None;
    }
    s.drawer = f.compact();
    tx.focus_when_shown(trigger, true);
}

fn chooser(s: &mut State, tx: &mut Tx) {
    let l = launch(s);
    l.page = Page::Chooser;
    #[cfg(not(target_os = "ios"))]
    l.begin(Task::Check, None);
    tx.scroll_to_instant("launch-card", 0.0, 0.0);
}

pub(crate) fn menu(s: &State, f: Frame) -> Option<El> {
    let l = s.launch.as_ref()?;
    let (key, title, anchor) = match l.page {
        Page::NewSession => ("new-host-menu", "New session on", "new"),
        Page::Menu => ("host-menu", "Switch host", TRIGGER),
        _ => return None,
    };
    let current = l.places.get(l.current.as_ref()?)?;
    #[cfg(not(target_os = "ios"))]
    let config = l.local_config_path();
    let k = f.k;
    let status = s.model.status.as_deref().unwrap_or("Offline");
    let mut card = col()
        .key(key)
        .role("menu")
        .label(title)
        .modal_tx(true, move |s: &mut State, tx| dismiss(s, f, tx))
        .focus_return(anchor)
        .focus_group()
        .w(304.0)
        .max_h((f.height - 24.0).max(0.0))
        .scroll(Default::default())
        .px(8.0)
        .pb(8.0)
        .radius(k.radius.lg)
        .fill(k.c.surface_float)
        .border(1.0, k.c.border_base)
        .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
        .child(el().w_full().h(1.0).fill(Color::WHITE.alpha(0.12)))
        .child(
            row()
                .center_y()
                .h(36.0)
                .px(8.0)
                .gap(8.0)
                .a11y_hidden()
                .child(horse::mark(k))
                .child(
                    text(title.to_uppercase())
                        .font(k.ty.small_medium)
                        .color(k.c.text_muted),
                ),
        )
        .child(el().w_full().h(2.0).fill(derby_theme::yellow()));
    if l.page == Page::NewSession {
        for (host, model) in s.hosts() {
            let id = host.id.clone();
            let label = format!(
                "{} · {}",
                host.name,
                model.status.as_deref().unwrap_or("Connected")
            );
            card = card.child(
                action(f, &format!("new-on-{id}"), &label, false, move |s, tx| {
                    if s.activate_host(Some(&id)) {
                        launch(s).page = Page::Sessions;
                        s.perform(f, crate::Action::New, tx);
                    }
                })
                .description(&host.endpoint)
                .role("menuitem")
                .w_full(),
            );
        }
        card = card.child(
            action(f, "cancel-new", "Cancel", false, move |s, tx| {
                dismiss(s, f, tx)
            })
            .role("menuitem")
            .w_full(),
        );
    } else {
        card = card.child(
            text(format!("{} · {status} · Active", current.name))
                .font(k.ty.ui_medium)
                .color(k.c.text_base)
                .wrap()
                .padding(12.0),
        );
        for host in l.places.hosts().iter().filter(|h| h.id != current.id) {
            let target = host.clone();
            let label = host
                .identity
                .as_ref()
                .map_or_else(|| host.name.clone(), |id| format!("{} · {id}", host.name));
            let status = l
                .inactive
                .get(&host.id)
                .map_or("Connect", |m| m.status.as_deref().unwrap_or("Connected"));
            let label = format!("{label} · {status}");
            card = card.child(
                action(
                    f,
                    &format!("switch-{}", host.id),
                    &label,
                    false,
                    move |s, _| {
                        launch(s).page = Page::Chooser;
                        switch_host(s, target.clone());
                    },
                )
                .description(&host.endpoint)
                .role("menuitem")
                .w_full(),
            );
        }
        #[cfg(not(target_os = "ios"))]
        if current.kind == derby_hosts::HostKind::Local {
            let target = current.clone();
            let label = if l.local.as_ref().is_some_and(|local| local.update_available) {
                "Restart to update"
            } else {
                "Restart local daemon"
            };
            card = card.child(
                action(f, "host-restart", label, false, move |s, _| {
                    let l = launch(s);
                    l.page = Page::Chooser;
                    l.begin(Task::Restart, Some(target.clone()));
                })
                .role("menuitem")
                .w_full(),
            );
        }
        card = card.child(el().h(1.0).w_full().fill(k.c.border_base));
        #[cfg(not(target_os = "ios"))]
        if l.places.local().is_none() {
            card = card.child(
                action(
                    f,
                    "host-local",
                    &crate::local_host_name().unwrap_or_else(|| "This computer".into()),
                    false,
                    chooser,
                )
                .role("menuitem")
                .w_full(),
            );
        }
        card = card
            .child(
                action(f, "host-add", "Add a server…", false, remote::add)
                    .role("menuitem")
                    .w_full(),
            )
            .child(
                action(f, "host-places", "Manage places", false, chooser)
                    .role("menuitem")
                    .w_full(),
            );
        #[cfg(not(target_os = "ios"))]
        if let Some(path) = config {
            card = card.child(
                action(
                    f,
                    "host-config",
                    "Open Derby config…",
                    false,
                    move |s, tx| {
                        let opened = tx.open_path(&path);
                        dismiss(s, f, tx);
                        if opened.is_err() {
                            s.model.notice = Some("Cannot open Derby config file".into());
                        }
                    },
                )
                .role("menuitem")
                .w_full(),
            );
        }
        card = card.child(
            action(f, "host-close", "Close", false, move |s, tx| {
                dismiss(s, f, tx)
            })
            .role("menuitem")
            .w_full(),
        );
    }
    Some(if f.compact() {
        f.scrim()
            .justify_end()
            .child(col().padding(12.0).w_full().child(card.w_full()))
    } else {
        card.anchored(anchor, Side::Bottom, Align::Start, 4.0)
    })
}
