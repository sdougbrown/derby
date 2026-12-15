use super::{Launch, Page, Task, launch, service};
use crate::{Frame, State, horse};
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

fn local(l: &Launch, f: Frame) -> El {
    let k = f.k;
    let mut body = col().gap(8.0).w_full().child(
        text("This computer")
            .font(k.text(PROJECT))
            .color(k.c.text_base),
    );
    if let Some(job) = &l.pending {
        let status = match job.task {
            Task::Check => "Checking…",
            Task::Start => "Starting Derby…",
            Task::Install => "Installing Derby on this computer…",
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
    let (status, label, task) = if p.running {
        (
            format!("Running · {}", p.version.as_deref().unwrap_or("Derby")),
            "Connect",
            Task::Check,
        )
    } else if p.installed {
        ("Installed, not running".into(), "Start Derby", Task::Start)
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
    let missing = local.error.as_deref() == Some(service::MISSING);
    if !missing && reason != Some(LocalProbeReason::Unsupported) {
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
    if !p.running || local.error.is_some() {
        let retry = if reason.is_some() || (!missing && local.error.is_some()) {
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

pub(crate) fn screen(s: &State, f: Frame) -> Option<El> {
    let l = s.launch.as_deref()?;
    if l.page == Page::Sessions {
        return None;
    }
    let k = f.k;
    let pad = if f.compact() { 20.0 } else { 32.0 };
    let mut body = col()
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
    body = body
        .child(
            text("Where should this Derby look for sessions?")
                .font(k.text(PROSE))
                .color(k.c.text_muted)
                .wrap(),
        )
        .child(local(l, f));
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
