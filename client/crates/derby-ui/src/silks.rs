use crate::{State, horse};
use derby_theme::{Accent, Appearance, Density, FontSize, Scheme};
use rune::{Cx, El, HasPopup, col, el, icon, row, text};
use rune_kit_core::{Button, Kit, SegmentedControl, Sheet, SheetConfig, SheetDetent, SheetState};

pub fn state() -> SheetState {
    SheetState::with_config(
        SheetConfig::default()
            .desktop_breakpoint(derby_theme::MEDIUM)
            .detents(&[SheetDetent::Large]),
    )
}

pub fn trigger(k: &Kit, size: f32) -> El {
    row()
        .key("appearance")
        .role("button")
        .label("Appearance")
        .description("Appearance")
        .has_popup(HasPopup::Dialog)
        .focusable(true)
        .press_on_return()
        .size(size, size)
        .center()
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, k.c.bg_accent)
        .hover(k.c.hover)
        .press(k.c.pressed)
        .child(icon(&crate::icons::PALETTE, 18.0).color(k.c.text_muted))
        .on_press(|s: &mut State| {
            s.drawer = false;
            drop(s.silks.open())
        })
}

fn choices<T: Copy + Eq + 'static, const N: usize>(
    names: [&str; N],
    values: [T; N],
    current: T,
    apply: fn(&mut Appearance, T),
) -> SegmentedControl {
    SegmentedControl::new(&names, values.iter().position(|&value| value == current))
        .width(None)
        .on_pick(move |s: &mut State, i, _| {
            apply(&mut s.appearance, values[i]);
            #[cfg(not(target_arch = "wasm32"))]
            {
                s.save_failed = s
                    .store
                    .as_ref()
                    .is_some_and(|store| store.save(s.appearance).is_err());
            }
        })
}

pub fn sheet(s: &State, frame: crate::Frame, cx: &Cx<State>, layer: &mut Vec<El>) {
    if !s.silks.is_open() {
        return;
    }
    let k = frame.k;
    let compact = frame.compact();
    let a = s.appearance;
    let scheme = choices(
        ["System", "Dark", "Light"],
        [Scheme::System, Scheme::Dark, Scheme::Light],
        a.scheme,
        |a, v| a.scheme = v,
    );
    let mut accent = choices(
        [
            "Oxide",
            if compact { "Green" } else { "Race green" },
            "Cobalt",
            "Crimson",
        ],
        Accent::ALL,
        a.accent,
        |a, v| a.accent = v,
    );
    if !compact {
        for (i, value) in Accent::ALL.iter().enumerate() {
            accent = accent.trailing(
                i,
                el().size(10.0, 10.0)
                    .radius(5.0)
                    .fill(value.color(k.dark))
                    .a11y_hidden(),
            );
        }
    }
    let density = choices(
        ["Comfortable", "Compact"],
        [Density::Comfortable, Density::Compact],
        a.density,
        |a, v| a.density = v,
    );
    let size = choices(
        ["Small", "Default", "Large"],
        [FontSize::Small, FontSize::Default, FontSize::Large],
        a.font_size,
        |a, v| a.font_size = v,
    );
    let mut body = col()
        .w_full()
        .gap(16.0)
        .child(row().w_full().center().child(horse::preview(k, compact)));
    for (label, control) in [
        ("Color scheme", scheme),
        ("Accent", accent),
        ("Density", density),
        ("Font size", size),
    ] {
        body = body.child(
            col()
                .gap(4.0)
                .w_full()
                .child(text(label).font(k.ty.ui_medium).color(k.c.text_base))
                .child(control.label(label).build(k).key(label)),
        );
    }
    if s.save_failed {
        body = body.child(
            text("Could not save appearance. Check folder permissions.")
                .role("alert")
                .font(k.ty.ui)
                .color(k.c.danger.fg)
                .wrap(),
        );
    }
    let done = Button::new("Done")
        .on_press(|s: &mut State| drop(s.silks.close()))
        .build(k)
        .key("done")
        .press_on_return();
    Sheet::new("silks", &s.silks)
        .title("Silks")
        .description("Appearance")
        .dialog_width(544.0)
        .close_button(compact)
        .grabber(!compact)
        .focus_return(if compact {
            "open-sessions"
        } else {
            "appearance"
        })
        .child(body)
        .footer(row().child(el().grow(1.0)).child(done))
        .bind(|s: &mut State| &mut s.silks)
        .build(k, cx, layer);
}
