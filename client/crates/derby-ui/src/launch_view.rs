use super::{Launch, Page, launch};
#[cfg(not(target_os = "ios"))]
use super::{Task, service};
use crate::{Frame, State, horse};
use derby_hosts::HostId;
#[cfg(not(target_os = "ios"))]
use derby_hosts::LocalProbeReason;
use derby_theme::{PROJECT, PROSE, yellow};
use rune::{El, TextStyle, Tx, col, el, row, text};

pub(super) use crate::nodes::{action_button as action, warning};

#[cfg(not(target_os = "ios"))]
fn local(l: &Launch, f: Frame) -> El {
    let k = f.k;
    let mut body = col().gap(8.0).w_full().child(
        text(crate::local_host_name().unwrap_or_else(|| "This computer".into()))
            .font(k.text(PROJECT))
            .color(k.c.text_base),
    );
    if let Some(job) = &l.pending {
        let status = match job.task {
            Task::Check => "Checking…",
            Task::Ensure => "Starting Derby…",
            Task::Restart => "Restarting Derby…",
        };
        return body.child(
            text(status)
                .key("launch-busy")
                .role("status")
                .font(k.text(PROSE))
                .color(k.c.text_muted),
        );
    }
    let Some(local) = &l.local else {
        return body;
    };
    let p = &local.probe;
    let reason = p
        .reason
        .filter(|r| !matches!(r, LocalProbeReason::DiscoveryMissing));
    let status = if p.running {
        format!("Running · {}", p.version.as_deref().unwrap_or("Derby"))
    } else {
        "Not running".to_owned()
    };
    body = body.child(
        text(status)
            .key("local-status")
            .role("status")
            .font(k.text(PROSE))
            .color(k.c.text_base)
            .wrap(),
    );
    if p.running {
        let mut details = Vec::new();
        if let Some(pid) = p.pid {
            details.push(format!("PID {pid}"));
        }
        if let Some(socket) = p
            .endpoint
            .as_deref()
            .map(|endpoint| endpoint.strip_prefix("unix:").unwrap_or(endpoint))
        {
            details.push(socket.to_owned());
        }
        if !details.is_empty() {
            body = body.child(
                text(details.join(" · "))
                    .font(k.ty.mono)
                    .color(k.c.text_muted)
                    .truncate(),
            );
        }
    }
    if local.update_available {
        body = body.child(
            text(
                "This app includes a newer derbyd. Restarting replaces the running daemon and may interrupt active runs.",
            )
            .font(k.ty.ui)
            .color(k.c.text_muted)
            .wrap(),
        );
    }
    if let Some(r) = reason {
        body = body.child(warning(f, &r.to_string()));
    }
    if let Some(e) = &local.error {
        body = body.child(warning(f, e));
    }
    if local.missing_binary {
        body = body.child(warning(f, service::MISSING));
    }
    if p.running {
        let label = if local.update_available {
            "Restart to update"
        } else {
            "Restart local daemon"
        };
        body = body.child(
            action(
                f,
                "local-restart",
                label,
                local.update_available,
                move |s, _| {
                    let l = launch(s);
                    match l.default_host() {
                        Ok(host) => l.begin(Task::Restart, Some(host)),
                        Err(e) => l.message = Some(e),
                    }
                },
            )
            .w_full(),
        );
    } else {
        if !local.missing_binary && reason != Some(LocalProbeReason::Unsupported) {
            body = body.child(
                action(
                    f,
                    "local-action",
                    "Start local daemon",
                    true,
                    move |s, _| {
                        let l = launch(s);
                        match l.default_host() {
                            Ok(host) => l.begin(Task::Ensure, Some(host)),
                            Err(e) => l.message = Some(e),
                        }
                    },
                )
                .w_full(),
            );
        }
        let retry = if reason.is_some() || local.error.is_some() {
            "Retry"
        } else {
            "Check again"
        };
        body = body.child(
            action(f, "local-check", retry, false, |s, _| {
                launch(s).begin(Task::Check, None)
            })
            .w_full(),
        );
    }
    body
}

fn back(s: &mut State, tx: &mut Tx) {
    let l = launch(s);
    match &l.page {
        Page::Remove(id) => tx.focus_when_shown(format!("remove-{id}"), true),
        Page::Remote => tx.focus_when_shown("add-server", true),
        _ => return,
    }
    l.page = Page::Chooser;
    #[cfg(not(target_os = "ios"))]
    if l.local.is_none() {
        l.begin(Task::Check, None);
    }
}

fn saved(l: &Launch, f: Frame) -> El {
    let k = f.k;
    let mut list = col()
        .w_full()
        .gap(8.0)
        .child(el().h(1.0).w_full().fill(k.c.border_base));
    if !l.places.hosts().is_empty() {
        list = list.child(
            text("Saved places")
                .font(k.text(derby_theme::HEADING))
                .color(k.c.text_base),
        );
    }
    for host in l.places.hosts() {
        let id = host.id.clone();
        let kind = if host.kind == derby_hosts::HostKind::Local {
            "Local"
        } else {
            "Server"
        };
        let mut title = row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                text(&host.name)
                    .font(k.ty.ui_medium)
                    .color(k.c.text_base)
                    .grow(1.0)
                    .truncate(),
            )
            .child(
                text(kind)
                    .font(k.ty.small_medium)
                    .color(k.c.text_muted)
                    .px(6.0)
                    .py(3.0)
                    .radius(k.radius.md)
                    .border(1.0, k.c.border_base),
            );
        if l.places.active() == Some(&id) {
            title = title.child(text("Active").font(k.ty.ui_medium).color(k.c.text_base));
        }
        list = list.child(title).child(
            text(&host.endpoint)
                .label(&host.endpoint)
                .font(k.ty.mono)
                .color(k.c.text_muted)
                .truncate(),
        );
        if let Some(label) = &host.identity {
            list = list.child(text(label).font(k.ty.ui).color(k.c.text_muted).truncate());
        }
        let target = host.clone();
        let verb = if l.connected(&id) { "Open" } else { "Connect" };
        let open = action(f, &format!("connect-{id}"), verb, false, move |s, _| {
            super::switch_host(s, target.clone())
        })
        .label(if l.connected(&id) {
            format!("Open {}", host.name)
        } else {
            format!("Connect to {}", host.name)
        })
        .disabled(
            !l.connected(&id) && host.kind == derby_hosts::HostKind::Local && l.pending.is_some(),
        )
        .grow(1.0)
        .border(1.0, k.c.border_base);
        let remove = action(f, &format!("remove-{id}"), "Remove", false, move |s, tx| {
            let l = launch(s);
            if let Some(job) = &mut l.pending {
                job.connect = None;
            }
            l.page = Page::Remove(id.clone());
            tx.focus_when_shown("launch-back", true);
        })
        .label(format!("Remove {}", host.name));
        list = list.child(row().w_full().gap(8.0).child(open).child(remove));
    }
    list.child(
        action(f, "add-server", "Add a server", false, super::remote::add)
            .w_full()
            .border(1.0, k.c.border_base),
    )
}

fn remove_view(l: &Launch, f: Frame, id: &HostId) -> Option<El> {
    let host = l.places.get(id)?;
    let id = id.clone();
    Some(
        col()
            .w_full()
            .gap(12.0)
            .child(
                text(format!("Remove {} from saved places?", host.name))
                    .font(f.k.text(PROJECT))
                    .color(f.k.c.text_base)
                    .wrap(),
            )
            .child(
                text("Your sessions and drafts will be kept.")
                    .font(f.k.ty.ui)
                    .color(f.k.c.text_muted),
            )
            .child(
                action(
                    f,
                    "confirm-remove",
                    "Remove",
                    true,
                    move |s, tx| match super::remove(s, &id) {
                        Ok(()) => {
                            let l = launch(s);
                            l.message = None;
                            l.page = Page::Chooser;
                            tx.focus_when_shown("add-server", true);
                        }
                        Err(e) => launch(s).message = Some(e),
                    },
                )
                .w_full(),
            ),
    )
}

pub(crate) fn places(s: &State, f: Frame) -> Option<El> {
    let l = s.launch.as_deref()?;
    l.current.as_ref()?;
    let k = f.k;
    let mut body = col().key("places-panel").w_full().gap(12.0).child(
        row()
            .w_full()
            .center_y()
            .gap(8.0)
            .child(
                text("Places")
                    .font(k.text(derby_theme::HEADING))
                    .color(k.c.text_base)
                    .grow(1.0),
            )
            .children(super::trigger(s, f)),
    );
    if let Some(message) = &l.message {
        body = body.child(warning(f, message).key("places-error"));
    }
    body = match &l.page {
        Page::Remote => body
            .child(super::remote::view(l, f))
            .on_escape(back)
            .child(action(f, "launch-back", "Back", false, back).w_full()),
        Page::Remove(id) => body
            .child(remove_view(l, f, id)?)
            .on_escape(back)
            .child(action(f, "launch-back", "Back", false, back).w_full()),
        Page::Chooser => {
            #[cfg(not(target_os = "ios"))]
            let body = body.child(local(l, f));
            let close = move |s: &mut State, tx: &mut Tx| super::menu::dismiss(s, f, tx);
            body.child(saved(l, f))
                .on_escape(close)
                .child(action(f, "return-host", "Back to sessions", false, close).w_full())
        }
        Page::Sessions | Page::Menu => {
            #[cfg(not(target_os = "ios"))]
            let body = body.child(local(l, f));
            body.child(saved(l, f))
        }
    };
    Some(body)
}

pub(crate) fn screen_showing(s: &State) -> bool {
    s.launch
        .as_deref()
        .is_some_and(|l| l.current.is_none() && !matches!(l.page, Page::Sessions | Page::Menu))
}

pub(crate) fn screen(s: &State, f: Frame) -> Option<El> {
    if !screen_showing(s) {
        return None;
    }
    let l = s.launch.as_deref()?;
    let k = f.k;
    let pad = if f.compact() { 20.0 } else { 32.0 };
    let mut body = col()
        .key(match l.page {
            Page::Chooser => "choose",
            Page::Remote => "add",
            _ => "remove",
        })
        .w_full()
        .padding(pad)
        .gap(20.0)
        .child(
            row()
                .w_full()
                .center_y()
                .gap(16.0)
                .child(
                    text("Derby")
                        .font(k.text(TextStyle::new(32.0, 650.0).lh(40.0)))
                        .color(k.c.text_base)
                        .grow(1.0),
                )
                .child(horse::preview(k, true).a11y_hidden()),
        )
        .child(el().h(2.0).w_full().fill(yellow()));
    if let Some(message) = &l.message {
        body = body.child(warning(f, message).key("places-error"));
    }
    body = match &l.page {
        Page::Chooser => {
            let body = body.child(
                text("Where should this Derby look for sessions?")
                    .font(k.text(PROSE))
                    .color(k.c.text_muted)
                    .wrap(),
            );
            #[cfg(not(target_os = "ios"))]
            let body = body.child(local(l, f));
            let body = match crate::nodes::node_section(s, f) {
                Some(section) => body.child(section),
                None => body,
            };
            body.child(saved(l, f))
        }
        Page::Remote => body.child(super::remote::view(l, f)),
        Page::Remove(id) => body.child(remove_view(l, f, id)?),
        Page::Sessions | Page::Menu => return None,
    };
    if l.page != Page::Chooser {
        body = body
            .on_escape(back)
            .child(action(f, "launch-back", "Back", false, back).w_full());
    }
    let card = col()
        .key("launch-card")
        .role("main")
        .label("Derby")
        .w((f.width - 24.0).min(504.0))
        .max_h((f.height - 24.0).max(0.0))
        .radius(k.radius.lg)
        .border(1.0, k.c.border_base)
        .fill(k.c.surface_float)
        .scroll(Default::default())
        .child(body);
    Some(rune_kit_core::root(
        f.scrim().fill(k.c.bg_base).center().child(card),
        vec![],
    ))
}
