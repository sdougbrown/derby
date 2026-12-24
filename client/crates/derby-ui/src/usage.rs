//! Compact agy quota usage bars shared by the new-session screen and Nodes.
use crate::{Frame, State};
use rune::{El, col, el, row, text};

pub(crate) struct Keys {
    pub container: &'static str,
    pub refresh: &'static str,
    pub label: &'static str,
}

pub(crate) fn section(s: &State, frame: Frame, keys: Keys, compact: bool) -> Option<El> {
    let state = s.model.harness_usage()?;
    if matches!(state, derby_state::HarnessUsageState::Idle) {
        return None;
    }
    let k = frame.k;
    let c = &k.c;
    let target = frame.layout.target(if compact { 26.0 } else { 28.0 });
    let refresh = row()
        .key(keys.refresh)
        .role("button")
        .label("Refresh usage")
        .focusable(true)
        .press_on_return()
        .min_w(target)
        .h(target)
        .px(8.0)
        .center()
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, c.bg_accent)
        .border(1.0, c.border_base)
        .hover_fill(c.hover)
        .press_fill(c.pressed)
        .child(text("Refresh").font(k.ty.ui).color(c.text_muted))
        .on_press(|s: &mut State| s.model.refresh_harness_usage(true));
    let heading = row()
        .w_full()
        .center_y()
        .gap(8.0)
        .child(
            text(keys.label)
                .font(k.ty.small_medium)
                .color(c.text_muted)
                .grow(1.0),
        )
        .child(refresh);
    let mut body = col().key(keys.container).w_full().gap(6.0).child(heading);
    match state {
        derby_state::HarnessUsageState::Idle => return None,
        derby_state::HarnessUsageState::Loading => {
            body = body.child(
                text("Loading usage…")
                    .font(k.ty.ui)
                    .color(c.text_muted)
                    .role("status")
                    .label("Loading usage"),
            );
        }
        derby_state::HarnessUsageState::Failed(message) => {
            body = body.child(
                text(message.as_str())
                    .font(k.ty.ui)
                    .color(c.danger.fg)
                    .wrap(),
            );
        }
        derby_state::HarnessUsageState::Ready(result) => {
            if let Some(error) = &result.error {
                body = body.child(
                    text(error.as_str())
                        .key(format!("{}-error", keys.container))
                        .font(k.ty.ui)
                        .color(c.danger.fg)
                        .wrap(),
                );
            }
            if result.groups.is_empty() {
                if result.error.is_none() {
                    body = body.child(text("No usage data.").font(k.ty.ui).color(c.text_muted));
                }
            } else {
                for group in &result.groups {
                    body = body.child(group_view(frame, group, keys.container, compact));
                }
            }
        }
    }
    Some(body)
}

fn group_view(
    frame: Frame,
    group: &derby_wire::derby::HarnessUsageGroup,
    container: &str,
    compact: bool,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let mut view = col().w_full().gap(6.0).child(
        text(group.name.as_str())
            .font(k.ty.ui_medium)
            .color(c.text_base)
            .truncate(),
    );
    for bucket in &group.buckets {
        let fraction = bucket.remaining_fraction.clamp(0.0, 1.0);
        let percent = (fraction * 100.0).round() as i32;
        let color = if percent >= 50 {
            c.success.fg
        } else if percent >= 20 {
            c.warning.fg
        } else {
            c.danger.fg
        };
        let bar_height = if compact { 4.0 } else { 6.0 };
        let filled = (fraction as f32).max(0.0001);
        let rest = ((1.0 - fraction) as f32).max(0.0001);
        let bar = row()
            .w_full()
            .h(bar_height)
            .radius(bar_height / 2.0)
            .fill(c.border_base)
            .child(el().grow(filled).h_full().fill(color))
            .child(el().grow(rest).h_full());
        let hint = match &bucket.reset_time {
            Some(reset) => format!("Resets {}", reset.0),
            None => bucket
                .description
                .as_ref()
                .map(|description| description.to_string())
                .unwrap_or_else(|| bucket.name.to_string()),
        };
        view = view.child(
            col()
                .key(format!("{container}-bucket-{}", bucket.id.as_str()))
                .w_full()
                .gap(3.0)
                .child(
                    row()
                        .w_full()
                        .center_y()
                        .gap(8.0)
                        .child(
                            text(bucket.window.as_str())
                                .font(k.ty.ui)
                                .color(c.text_base)
                                .grow(1.0),
                        )
                        .child(
                            text(format!("{percent}%"))
                                .font(k.ty.ui_medium)
                                .color(color),
                        ),
                )
                .child(bar)
                .child(text(hint).font(k.ty.small).color(c.text_muted).wrap()),
        );
    }
    view
}
