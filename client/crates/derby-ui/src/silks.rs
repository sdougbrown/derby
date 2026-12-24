use crate::{State, horse};
use derby_theme::{Accent, Appearance, Density, FontSize, Scheme};
use rune::{El, col, el, icon, row, text};
use rune_kit_core::{Kit, SegmentedControl};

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

pub fn section(s: &State, frame: crate::Frame) -> El {
    let k: &Kit = frame.k;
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
        .key("appearance")
        .w_full()
        .gap(12.0)
        .child(
            row()
                .center_y()
                .gap(6.0)
                .child(icon(&crate::icons::PALETTE, 16.0).color(k.c.text_muted))
                .child(
                    text("Appearance")
                        .font(k.text(derby_theme::HEADING))
                        .color(k.c.text_base),
                ),
        )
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
                .key("silks-error")
                .role("alert")
                .font(k.ty.ui)
                .color(k.c.danger.fg)
                .wrap(),
        );
    }
    body
}
