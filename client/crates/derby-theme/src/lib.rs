//! Derby's shared Rune theme.

use rune::{Anim, Color, Curve, Easing, Spring, TextStyle};
use rune_kit_core::{ButtonMetrics, Kit, PaletteFocus, PaletteSeed, Radius, StateColors};
use serde::{Deserialize, Serialize};
use std::sync::OnceLock;

// SIL OFL 1.1, unmodified from themes/opencode/assets/fonts at the workspace Rune pin.
pub const FONTS: &[&[u8]] = &[
    include_bytes!("../assets/fonts/InterVariable.ttf"),
    include_bytes!("../assets/fonts/IBMPlexMono-Regular.ttf"),
];
pub const FAMILIES: (&str, &str) = ("Inter", "IBM Plex Mono");
pub const HEADING: TextStyle = TextStyle::new(15.0, 600.0).lh(20.0);
pub const PROJECT: TextStyle = TextStyle::new(18.0, 600.0).lh(24.0);

/// Derby yellow, the brand fill for the one primary action per view.
pub const YELLOW: u32 = 0xf4c430;
/// Ink text that sits on Derby yellow.
pub const ON_YELLOW: u32 = 0x1b1e22;

pub fn yellow() -> Color {
    Color::srgb(YELLOW)
}

pub fn on_yellow() -> Color {
    Color::srgb(ON_YELLOW)
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Scheme {
    #[default]
    System,
    Dark,
    Light,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Accent {
    #[default]
    Oxide,
    RaceGreen,
    Cobalt,
    Crimson,
}

impl Accent {
    pub const ALL: [Self; 4] = [Self::Oxide, Self::RaceGreen, Self::Cobalt, Self::Crimson];

    pub fn color(self, dark: bool) -> Color {
        let (day, night) = match self {
            Self::Oxide => (0xa84d28, 0xe28c5a),
            Self::RaceGreen => (0x146b51, 0x62bf99),
            Self::Cobalt => (0x305ab4, 0x89acff),
            Self::Crimson => (0xab324d, 0xfa8192),
        };
        Color::srgb(if dark { night } else { day })
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Density {
    #[default]
    Comfortable,
    Compact,
}

impl Density {
    pub fn row_height(self) -> f32 {
        match self {
            Self::Comfortable => 28.0,
            Self::Compact => 24.0,
        }
    }

    pub fn gap(self) -> f32 {
        match self {
            Self::Comfortable => 8.0,
            Self::Compact => 4.0,
        }
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum FontSize {
    Small,
    #[default]
    Default,
    Large,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct Appearance {
    pub scheme: Scheme,
    pub accent: Accent,
    pub density: Density,
    pub font_size: FontSize,
}

impl Appearance {
    pub fn kit(self, system_dark: bool) -> &'static Kit {
        let dark = match self.scheme {
            Scheme::System => system_dark,
            Scheme::Dark => true,
            Scheme::Light => false,
        };
        let size = match self.font_size {
            FontSize::Small => 13,
            FontSize::Default => 14,
            FontSize::Large => 15,
        };
        // Virtual rows keep a static reference to their Kit. Share by resolved palette and scale.
        type Sizes = [OnceLock<Kit>; 3];
        static KITS: [[Sizes; Accent::ALL.len()]; 2] =
            [const { [const { [const { OnceLock::new() }; 3] }; Accent::ALL.len()] }; 2];
        KITS[dark as usize][self.accent as usize][self.font_size as usize]
            .get_or_init(|| build(dark, self.accent).with_text_scale(size as f32 / 14.0))
    }
}

struct Ink {
    main: u32,
    sidebar: u32,
    raised: u32,
    text: u32,
    muted: u32,
    enamel: u32,
    success: u32,
    warning: u32,
    danger: u32,
}
const DARK: Ink = Ink {
    main: 0x131517,
    sidebar: 0x0f1113,
    raised: 0x1a1d21,
    text: 0xe8eaed,
    muted: 0x9097a0,
    enamel: 0x21252a,
    success: 0x5db58a,
    warning: 0xd9a657,
    danger: 0xe07a72,
};
const LIGHT: Ink = Ink {
    main: 0xf4f3ef,
    sidebar: 0xecebe6,
    raised: 0xfbfbf9,
    text: 0x1b1e22,
    muted: 0x5f6670,
    enamel: 0xffffff,
    success: 0x2f7d5b,
    warning: 0x8a5a10,
    danger: 0xb3392e,
};

pub fn kit(dark: bool) -> &'static Kit {
    Appearance::default().kit(dark)
}

fn status(rgb: u32) -> StateColors {
    let fg = Color::srgb(rgb);
    StateColors {
        bg: fg.alpha(0.10),
        fg,
        icon: fg,
        border: fg.alpha(0.32),
    }
}

fn build(dark: bool, accent: Accent) -> Kit {
    let p = if dark { DARK } else { LIGHT };
    let seed = PaletteSeed {
        bg: Color::srgb(p.main),
        fg: Color::srgb(p.text),
        accent: accent.color(dark),
    };
    let mut k = Kit::from_palette_focus(seed, PaletteFocus::Accent);
    let c = &mut k.c;
    c.bg_deep = Color::srgb(p.sidebar);
    c.layer_01 = Color::srgb(p.raised);
    c.surface_raised = c.layer_01;
    c.surface_raised_base = c.layer_01;
    c.surface_float = Color::srgb(p.enamel);
    c.text_muted = Color::srgb(p.muted);
    c.text_weak = c.text_muted;
    c.icon_muted = c.text_muted;
    c.submit_fg = if dark { c.bg_base } else { Color::WHITE };
    let ink = if dark { Color::WHITE } else { Color::BLACK };
    c.hover = ink.alpha(0.03);
    c.pressed = ink.alpha(0.06);
    c.border_base = ink.alpha(if dark { 0.09 } else { 0.10 });
    c.success = status(p.success);
    c.warning = status(p.warning);
    c.danger = status(p.danger);
    k.ty.ui = TextStyle::new(14.0, 400.0).lh(20.0);
    k.ty.ui_medium = TextStyle::new(14.0, 500.0).lh(20.0);
    k.ty.body = TextStyle::new(14.0, 400.0).lh(24.0);
    k.ty.mono = TextStyle::new(12.5, 400.0).mono().lh(20.0);
    k.radius = Radius {
        xs: 2.0,
        sm: 4.0,
        md: 6.0,
        lg: 8.0,
        xl: 8.0,
    };
    let ease = Anim::new(Curve::tween(0.14, Easing::EASE_OUT));
    k.motion.hover = Some((ease, ease));
    k.motion.press = Some((ease, ease));
    k.motion.control = Spring::new(0.14, 0.0);
    k.motion.disclosure = Spring::new(0.16, 0.0);
    k.motion.overlay = Spring::new(0.18, 0.04);
    let mut buttons = ButtonMetrics::kit(&k);
    buttons.regular.height = 28.0;
    buttons.regular.radius = k.radius.md;
    k.metrics.button = Some(buttons);
    k
}

#[test]
fn text_meets_wcag_aa_on_each_surface() {
    for dark in [true, false] {
        for accent in Accent::ALL {
            let c = &Appearance {
                accent,
                ..Appearance::default()
            }
            .kit(dark)
            .c;
            let a = c.submit_fg.luminance() + 0.05;
            let b = c.bg_accent.luminance() + 0.05;
            assert!(a.max(b) / a.min(b) >= 4.5);
            let y = yellow().luminance() + 0.05;
            let ink = on_yellow().luminance() + 0.05;
            assert!(y.max(ink) / y.min(ink) >= 4.5, "ink on Derby yellow");
            for bg in [c.bg_base, c.bg_deep, c.layer_01, c.surface_float] {
                for fg in [c.text_base, c.text_muted, c.bg_accent, c.danger.fg] {
                    let a = bg.luminance() + 0.05;
                    let b = fg.luminance() + 0.05;
                    let ratio = a.max(b) / a.min(b);
                    assert!(ratio >= 4.5, "{} on {}: {ratio}", fg.hex(), bg.hex());
                }
            }
        }
    }
}
