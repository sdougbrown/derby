#[cfg(not(target_os = "ios"))]
use super::service;
use super::{Launch, Page, Task, launch};
use crate::{Frame, State, horse};
#[cfg(not(target_os = "ios"))]
use derby_hosts::LocalProbeReason;
use derby_theme::{PROJECT, PROSE, TOUCH, on_yellow, yellow};
use rune::{El, TextStyle, Tx, col, el, row, text};

pub(super) fn action(
    f: Frame,
    key: &str,
    label: &str,
    primary: bool,
    press: impl Fn(&mut State, &mut Tx) + 'static,
) -> El {
    let k = f.k;
    let button = row()
        .key(key)
        .role("button")
        .label(label)
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, 1.0, k.c.bg_accent)
        .center()
        .min_h(TOUCH)
        .min_w(TOUCH)
        .px(12.0)
        .radius(k.radius.md)
        .press_offset(0.0, 1.0)
        .child(
            text(label)
                .font(k.ty.ui_medium)
                .color(if primary { on_yellow() } else { k.c.text_base })
                .wrap(),
        )
        .on_press(press);
    if primary {
        button.fill(yellow())
    } else {
        button.hover(k.c.hover).press(k.c.pressed)
    }
}

pub(super) fn warning(f: Frame, message: &str) -> El {
    text(message)
        .role("alert")
        .font(f.k.ty.ui)
        .color(f.k.c.danger.fg)
        .wrap()
}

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
            Task::Start => "Starting Derby…",
            Task::Install => "Installing Derby on this computer…",
            Task::Update => "Updating Derby on this computer…",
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
    let (status, label, task) = if p.running && local.update_available {
        (
            format!(
                "Update available · Running · {}",
                p.version.as_deref().unwrap_or("Derby")
            ),
            "Update and connect",
            Task::Update,
        )
    } else if p.running {
        (
            format!("Running · {}", p.version.as_deref().unwrap_or("Derby")),
            "Connect",
            Task::Check,
        )
    } else if p.installed {
        (
            "Installed, not running".into(),
            if local.update_available {
                "Update and start Derby"
            } else {
                "Start Derby"
            },
            Task::Start,
        )
    } else {
        (
            "Not installed".into(),
            "Install Derby on this computer",
            Task::Install,
        )
    };
    body = body.child(
        text(status)
            .key("local-status")
            .role("status")
            .font(k.text(PROSE))
            .color(k.c.text_base)
            .wrap(),
    );
    if let Some(root) = p.state_root.as_ref() {
        body = body.child(
            text(root.display().to_string())
                .font(k.ty.mono)
                .color(k.c.text_muted)
                .truncate(),
        );
    }
    if task == Task::Install {
        body = body.child(
            text("Adds a service for your account using your existing poo settings and sessions.")
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .wrap(),
        );
    } else if local.update_available {
        body = body.child(
            text(
                "This app includes a newer derbyd. Updating replaces the local service and restarts it, which may interrupt active runs.",
            )
            .font(k.ty.ui)
            .color(k.c.text_muted)
            .wrap(),
        );
    }
    let reason = p
        .reason
        .filter(|r| !matches!(r, LocalProbeReason::DiscoveryMissing));
    if let Some(r) = reason {
        body = body.child(warning(f, &r.to_string()));
    }
    if let Some(e) = &local.error {
        body = body.child(warning(f, e));
    }
    if local.missing_binary {
        body = body.child(warning(f, service::MISSING));
    } else if reason != Some(LocalProbeReason::Unsupported) {
        body = body.child(
            action(f, "local-action", label, true, move |s, _| {
                let l = launch(s);
                match l.default_host() {
                    Ok(host) => l.begin(task, Some(host)),
                    Err(e) => l.message = Some(e),
                }
            })
            .w_full(),
        );
    }
    if p.running && local.update_available && local.error.is_none() {
        body = body.child(
            action(
                f,
                "local-connect",
                "Connect without updating",
                false,
                |s, _| {
                    let host = launch(s).default_host();
                    match host {
                        Ok(host) => super::connect(s, host),
                        Err(e) => launch(s).message = Some(e),
                    }
                },
            )
            .w_full(),
        );
    }
    if !p.running || local.error.is_some() {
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

fn tool_line(name: &str, tool: &derby_wire::derby::NodeTool) -> (String, bool) {
    if !tool.detected {
        return (format!("{name} not detected"), false);
    }
    match &tool.version {
        Some(version) => (format!("{name} {version}"), true),
        None => (format!("{name} detected"), true),
    }
}

fn node_section(s: &State, f: Frame) -> Option<El> {
    s.model.node?;
    let state = s.model.node_info()?;
    let k = f.k;
    let heading = row()
        .w_full()
        .center_y()
        .gap(8.0)
        .child(
            text("This node")
                .font(k.text(derby_theme::HEADING))
                .color(k.c.text_base)
                .grow(1.0),
        )
        .child(action(f, "node-refresh", "Refresh", false, |s, _| {
            s.model.refresh_node();
        }));
    let mut list = col()
        .key("node-info")
        .w_full()
        .gap(8.0)
        .child(el().h(1.0).w_full().fill(k.c.border_base))
        .child(heading);
    let info = match state {
        derby_state::NodeInfoState::Loading => {
            return Some(
                list.child(
                    text("Loading node info…")
                        .key("node-loading")
                        .font(k.ty.ui)
                        .color(k.c.text_muted)
                        .wrap(),
                ),
            );
        }
        derby_state::NodeInfoState::Failed(message) => {
            return Some(list.child(warning(f, message).key("node-error")));
        }
        derby_state::NodeInfoState::Ready(info) => info,
    };
    list = list
        .child(
            text(format!(
                "{} · {} {}",
                info.node.hostname, info.node.os, info.node.arch
            ))
            .font(k.ty.ui)
            .color(k.c.text_muted)
            .wrap(),
        )
        .child(
            text(format!("Derby {}", info.node.derbyd_version))
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .truncate(),
        );
    for harness in &info.harnesses {
        let is_poo = harness.id.as_str() == "poo";
        if !harness.supported && !harness.detected && !is_poo {
            continue;
        }
        let mut label = harness.id.as_str().to_owned();
        if let Some(version) = &harness.version {
            label.push_str(" · ");
            label.push_str(version);
        }
        if !harness.detected || !harness.supported {
            let reason = harness
                .reason
                .as_ref()
                .map(|reason| reason.as_str())
                .unwrap_or(if harness.detected {
                    "not yet supported"
                } else {
                    "not detected"
                });
            label.push_str(" · ");
            label.push_str(reason);
        }
        list = list.child(
            text(label)
                .key(format!("node-harness-{}", harness.id.as_str()))
                .font(if harness.supported {
                    k.ty.ui_medium
                } else {
                    k.ty.ui
                })
                .color(if harness.supported && harness.detected {
                    k.c.text_base
                } else {
                    k.c.text_muted
                })
                .truncate(),
        );
    }
    let (avenor, avenor_on) = tool_line("Avenor", &info.avenor);
    list = list.child(
        text(avenor)
            .key("node-avenor")
            .font(k.ty.ui)
            .color(if avenor_on {
                k.c.text_base
            } else {
                k.c.text_muted
            })
            .truncate(),
    );
    let (paddock, paddock_on) = tool_line("Paddock", &info.paddock);
    list = list.child(
        text(paddock)
            .key("node-paddock")
            .font(k.ty.ui)
            .color(if paddock_on {
                k.c.text_base
            } else {
                k.c.text_muted
            })
            .truncate(),
    );
    if !info.placements.is_empty() {
        list = list.child(
            text("Placements")
                .font(k.ty.small_medium)
                .color(k.c.text_muted),
        );
        for placement in &info.placements {
            let id = placement.id.as_str();
            let label = if placement.description.is_empty() {
                id.to_owned()
            } else {
                format!("{id} · {}", placement.description)
            };
            let placement_row = row()
                .key(format!("node-placement-{id}"))
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text(label)
                        .font(k.ty.ui)
                        .color(k.c.text_base)
                        .grow(1.0)
                        .truncate(),
                );
            list = list.child(if placement.paddock {
                placement_row.child(
                    text("Paddock")
                        .font(k.ty.small_medium)
                        .color(k.c.text_muted)
                        .px(6.0)
                        .py(3.0)
                        .radius(k.radius.md)
                        .border(1.0, k.c.border_base),
                )
            } else {
                placement_row
            });
        }
    }
    if let Some(error) = &info.placements_error {
        list = list.child(
            text(error.as_str())
                .key("node-placements-error")
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .wrap(),
        );
    }
    Some(list)
}

pub(crate) fn screen(s: &State, f: Frame) -> Option<El> {
    let l = s.launch.as_deref()?;
    if matches!(l.page, Page::Sessions | Page::Menu | Page::NewSession) {
        return None;
    }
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
            let body = match node_section(s, f) {
                Some(section) => body.child(section),
                None => body,
            };
            body.child(saved(l, f))
        }
        Page::Remote => body.child(super::remote::view(l, f)),
        Page::Remove(id) => {
            let host = l.places.get(id)?;
            let id = id.clone();
            body.child(
                text(format!("Remove {} from saved places?", host.name))
                    .font(k.text(PROJECT))
                    .color(k.c.text_base)
                    .wrap(),
            )
            .child(
                text("Your sessions and drafts will be kept.")
                    .font(k.ty.ui)
                    .color(k.c.text_muted),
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
            )
        }
        Page::Sessions | Page::Menu | Page::NewSession => return None,
    };
    if l.page != Page::Chooser {
        body = body
            .on_escape(back)
            .child(action(f, "launch-back", "Back", false, back).w_full());
    } else if l.current.is_some() {
        let close = move |s: &mut State, tx: &mut Tx| super::menu::dismiss(s, f, tx);
        body = body
            .on_escape(close)
            .child(action(f, "return-host", "Back to sessions", false, close).w_full());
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
