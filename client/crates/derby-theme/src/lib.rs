//! Derby's shared Rune theme.

use rune::{Anim, Color, Curve, Easing, Spring, TextStyle};
use rune_kit_core::{
    ButtonMetrics, Kit, MarkdownStyle, PaletteFocus, PaletteSeed, Radius, StateColors,
};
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
pub const PROSE: TextStyle = TextStyle::new(15.0, 400.0).lh(24.0);
pub const CODE: TextStyle = TextStyle::new(13.0, 400.0).mono().lh(21.0);
pub const COLUMN: f32 = 736.0;
pub const SIDEBAR_MIN: f32 = 220.0;
pub const TOUCH: f32 = 44.0;
pub const MEDIUM: f32 = 720.0;
pub const WIDE: f32 = 1024.0;

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Layout {
    Compact,
    Medium,
    Wide,
}

impl Layout {
    pub fn for_width(width: f32) -> Self {
        if width < MEDIUM {
            Self::Compact
        } else if width < WIDE {
            Self::Medium
        } else {
            Self::Wide
        }
    }

    /// Silks density always controls gaps. Only wide windows may reduce hit areas.
    pub fn target(self, desktop: f32) -> f32 {
        if self == Self::Wide {
            desktop
        } else {
            desktop.max(TOUCH)
        }
    }

    pub fn gutter(self) -> f32 {
        if self == Self::Compact { 16.0 } else { 20.0 }
    }
}

#[derive(Clone, Copy)]
pub struct WorkStyle {
    pub surface: Color,
    pub rule: Color,
    pub header: Color,
    pub cell: TextStyle,
    pub row_height: f32,
    pub done: Color,
    pub waiting: Color,
    pub failed: Color,
}

impl WorkStyle {
    pub fn new(k: &Kit, density: Density, layout: Layout) -> Self {
        Self {
            surface: k.c.bg_base,
            rule: k.c.border_base,
            header: k.c.text_muted,
            cell: k.text(TextStyle::new(13.0, 400.0).lh(20.0)),
            row_height: layout.target(match density {
                Density::Comfortable => 32.0,
                Density::Compact => 30.0,
            }),
            done: k.c.success.fg,
            waiting: k.c.warning.fg,
            failed: k.c.danger.fg,
        }
    }
}

#[derive(Clone, Copy)]
pub struct GitStyle {
    pub code: TextStyle,
    pub addition: Color,
    pub removal: Color,
    pub file_header: Color,
    pub hunk_header: Color,
    pub status: Color,
    pub dirty: Color,
    pub clean: Color,
    pub current: Color,
    pub metadata: Color,
}

impl GitStyle {
    pub fn new(k: &Kit, work: WorkStyle) -> Self {
        Self {
            code: k.text(CODE),
            addition: work.surface.mix(work.done, 0.14),
            removal: work.surface.mix(work.failed, 0.14),
            file_header: k.c.layer_01,
            hunk_header: work.header,
            status: k.c.text_base,
            dirty: work.waiting,
            clean: work.done,
            current: work.done,
            metadata: work.header,
        }
    }
}

pub struct SourceStyle {
    pub row_height: f32,
    pub selected: Color,
    pub matched: Color,
    pub dirty: Color,
    pub saved: Color,
    pub read_only: Color,
    pub stale: Color,
    pub code: TextStyle,
}

impl SourceStyle {
    pub fn new(k: &Kit, work: WorkStyle) -> Self {
        Self {
            row_height: work.row_height,
            selected: work.surface.mix(k.c.bg_accent, 0.08),
            matched: work.surface.mix(k.c.bg_accent, 0.32),
            dirty: work.waiting,
            saved: work.done,
            read_only: work.header,
            stale: work.surface.mix(work.waiting, 0.09),
            code: k.text(CODE),
        }
    }

    pub fn editor_kit(&self, k: &Kit) -> Kit {
        let mut editor = k.clone();
        // Rune's line-number gutter uses text_faint on layer_01.
        editor.c.text_faint = self.read_only;
        editor
    }
}

pub struct PickerStyle {
    pub selected: Color,
    pub target: f32,
}

impl PickerStyle {
    pub fn new(k: &Kit, layout: Layout) -> Self {
        Self {
            selected: k.c.surface_float.mix(k.c.bg_accent, 0.10),
            target: layout.target(36.0),
        }
    }
}

pub struct ComposerStyle {
    pub field: Color,
    pub border: Color,
    pub focus: Color,
    pub chip: Color,
    pub busy: Color,
    pub ready: Color,
    pub warning: Color,
    pub refusal: Color,
    pub target: f32,
}

impl ComposerStyle {
    pub fn new(k: &Kit, touch: bool) -> Self {
        let c = &k.c;
        Self {
            field: c.layer_01,
            border: c.border_base,
            focus: c.bg_accent,
            chip: c.surface_raised,
            busy: c.text_muted,
            ready: c.success.fg,
            warning: c.warning.fg,
            refusal: c.danger.fg,
            target: if touch { TOUCH } else { 32.0 },
        }
    }
}

pub struct TranscriptStyle {
    pub layout: Layout,
    pub prose: TextStyle,
    pub markdown: MarkdownStyle,
    pub reasoning: MarkdownStyle,
    pub tool_code: MarkdownStyle,
    pub tool: Color,
    pub permission: Color,
    pub user_marker: Color,
    pub gap: f32,
}

impl TranscriptStyle {
    pub fn new(k: &Kit, density: Density, layout: Layout) -> Self {
        let c = &k.c;
        let gap = density.gap();
        let prose = match layout {
            Layout::Compact if k.text(PROSE).size > PROSE.size => {
                TextStyle::new(16.0, 400.0).lh(26.0)
            }
            Layout::Compact => PROSE,
            _ => k.text(PROSE),
        };
        let markdown = MarkdownStyle::from_kit(k)
            .body_font(prose)
            .heading_font(1, k.text(TextStyle::new(21.0, 600.0).lh(28.0)))
            .heading_font(2, k.text(PROJECT))
            .heading_font(3, k.text(TextStyle::new(16.0, 600.0).lh(24.0)))
            .paragraph_margin(0.0, 8.0 + gap / 2.0)
            .list(20.0, gap / 2.0)
            .quote(c.text_muted, 2.0, 12.0, c.text_base)
            .inline_code_font(CODE.size / PROSE.size, CODE.weight)
            .inline_code_text(c.text_base)
            .inline_code_bg(c.pressed)
            .code_block_font(k.text(CODE))
            .code_block(c.layer_01, c.border_base)
            .code_block_radius(k.radius.lg)
            .syntax_highlight(true);
        let reasoning = markdown
            .clone()
            .text(c.text_muted)
            .muted(c.text_muted)
            .heading_color(c.text_muted)
            .strong_color(c.text_muted)
            .inline_code_text(c.text_muted)
            .code_block_text(c.text_muted)
            .plain_code_text(c.text_muted)
            .paragraph_margin(0.0, 4.0 + gap / 2.0);
        let tool_code = markdown
            .clone()
            .paragraph_margin(0.0, 0.0)
            .code_block_font(k.text(CODE))
            .code_block(c.layer_01, c.border_base)
            .code_block_padding(8.0, 8.0)
            .code_block_radius(k.radius.md)
            .code_margin(0.0, 0.0);
        Self {
            layout,
            prose,
            markdown,
            reasoning,
            tool_code,
            tool: c.layer_01,
            permission: c.surface_raised,
            user_marker: c.bg_accent,
            gap,
        }
    }
}

/// A stable per-project colour from the current palette.
pub fn project_color(k: &Kit, id: &str) -> Color {
    let hash = id.bytes().fold(0usize, |hash, byte| {
        hash.wrapping_mul(31).wrapping_add(usize::from(byte))
    });
    match hash % 4 {
        0 => k.c.bg_accent,
        1 => k.c.success.fg,
        2 => k.c.warning.fg,
        _ => k.c.danger.fg,
    }
}

/// The number of distinct participant accent colors.
pub const PARTICIPANT_PALETTE: usize = 6;

/// A participant accent color chosen by position from the six-color palette.
/// Every entry meets WCAG AA on the base, layer and floating chat surfaces.
pub fn participant_color_at(k: &Kit, index: usize) -> Color {
    let dark = k.c.bg_base.luminance() < 0.2;
    let palette = if dark {
        [
            Accent::Oxide.color(true),
            Accent::RaceGreen.color(true),
            Accent::Cobalt.color(true),
            Accent::Crimson.color(true),
            k.c.success.fg,
            k.c.warning.fg,
        ]
    } else {
        [
            Accent::Oxide.color(false),
            Accent::RaceGreen.color(false),
            Accent::Cobalt.color(false),
            Accent::Crimson.color(false),
            k.c.success.fg,
            k.c.warning.fg,
        ]
    };
    palette[index % palette.len()]
}

/// A stable per-participant accent color.
pub fn participant_color(k: &Kit, name: &str) -> Color {
    let hash = name.bytes().fold(0usize, |hash, byte| {
        hash.wrapping_mul(31).wrapping_add(usize::from(byte))
    });
    participant_color_at(k, hash % PARTICIPANT_PALETTE)
}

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

/// Convert a Rune color to lowercase `#rrggbb` sRGB hex for inline text marks.
pub fn color_hex(color: Color) -> String {
    let channel = |v: f32| (v.clamp(0.0, 1.0) * 255.0).round() as u8;
    format!(
        "#{:02x}{:02x}{:02x}",
        channel(color.r),
        channel(color.g),
        channel(color.b)
    )
}

/// Default highlight hex for matched inline skill mentions before a frame
/// resolves the active theme accent.
pub fn default_skill_highlight_hex() -> String {
    color_hex(Accent::default().color(true))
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
    Oxide,
    RaceGreen,
    #[default]
    Cobalt,
    Crimson,
}

impl Accent {
    pub const ALL: [Self; 4] = [Self::Oxide, Self::RaceGreen, Self::Cobalt, Self::Crimson];

    pub fn color(self, dark: bool) -> Color {
        let (day, night) = match self {
            Self::Oxide => (0xa84d28, 0xe28c5a),
            Self::RaceGreen => (0x146b51, 0x62bf99),
            Self::Cobalt => (0x005fb8, 0x5fafff),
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
        self.kit_for(system_dark, Layout::Wide)
    }

    pub fn kit_for(self, system_dark: bool, layout: Layout) -> &'static Kit {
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
        type Accents = [Sizes; Accent::ALL.len()];
        static KITS: [[Accents; 2]; 2] = [const {
            [const { [const { [const { OnceLock::new() }; 3] }; Accent::ALL.len()] }; 2]
        }; 2];
        let touch = layout != Layout::Wide;
        KITS[touch as usize][dark as usize][self.accent as usize][self.font_size as usize]
            .get_or_init(|| {
                let mut k = build(dark, self.accent).with_text_scale(size as f32 / 14.0);
                if touch {
                    k.metrics.button.as_mut().unwrap().regular.height = TOUCH;
                    let mut icons = rune_kit_core::IconButtonMetrics::kit(&k);
                    icons.regular.size = TOUCH;
                    k.metrics.icon_button = Some(icons);
                    k.metrics.segmented = Some(rune_kit_core::SegmentedMetrics {
                        height: TOUCH,
                        padding_x: 4.0,
                        ..rune_kit_core::SegmentedMetrics::kit(&k)
                    });
                }
                k
            })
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
    main: 0x121220,
    sidebar: 0x0d0d18,
    raised: 0x1c1c2e,
    text: 0xe8e8f0,
    muted: 0x9a9ab0,
    enamel: 0x26263a,
    success: 0x87d787,
    warning: 0xffd75e,
    danger: 0xff6b6b,
};
const LIGHT: Ink = Ink {
    main: 0xf5f5fa,
    sidebar: 0xebebf4,
    raised: 0xfcfcff,
    text: 0x171724,
    muted: 0x56566e,
    enamel: 0xffffff,
    success: 0x1f7a4d,
    warning: 0x8a5a00,
    danger: 0xb3261e,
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
    k.metrics.text_area = Some(rune_kit_core::TextAreaMetrics {
        style: PROSE,
        padding: 11.0,
    });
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
fn settings_and_work_contrast_meet_aa_at_every_scale() {
    for dark in [true, false] {
        for accent in Accent::ALL {
            for font_size in [FontSize::Small, FontSize::Default, FontSize::Large] {
                for layout in [Layout::Compact, Layout::Medium, Layout::Wide] {
                    let k = Appearance {
                        accent,
                        font_size,
                        ..Appearance::default()
                    }
                    .kit_for(dark, layout);
                    let style = WorkStyle::new(k, Density::Compact, layout);
                    let git = GitStyle::new(k, style);
                    let source = SourceStyle::new(k, style);
                    let editor = source.editor_kit(k);
                    let picker = PickerStyle::new(k, layout);
                    for (fg, bg) in [
                        (k.c.text_base, picker.selected),
                        (k.c.text_base, k.c.surface_float),
                        (k.c.text_muted, k.c.surface_float),
                        (k.c.danger.fg, k.c.surface_float),
                        (k.c.text_muted, k.c.bg_base),
                        (k.c.danger.fg, k.c.bg_base),
                        (k.c.text_base, git.addition),
                        (k.c.text_base, git.removal),
                        (k.c.text_base, git.file_header),
                        (git.hunk_header, style.surface),
                        (git.metadata, style.surface),
                        (git.status, style.surface),
                        (git.dirty, style.surface),
                        (git.clean, style.surface),
                        (git.current, style.surface),
                        (source.dirty, style.surface),
                        (source.saved, style.surface),
                        (source.read_only, style.surface),
                        (k.c.text_base, source.selected),
                        (k.c.text_base, source.matched),
                        (k.c.text_base, source.stale),
                        (editor.c.text_faint, editor.c.layer_01),
                    ] {
                        let a = fg.luminance() + 0.05;
                        let b = bg.luminance() + 0.05;
                        assert!(a.max(b) / a.min(b) >= 4.5, "{} on {}", fg.hex(), bg.hex());
                    }
                    for fg in [
                        k.c.text_base,
                        k.c.bg_accent,
                        style.header,
                        style.done,
                        style.waiting,
                        style.failed,
                    ] {
                        let a = fg.luminance() + 0.05;
                        let b = style.surface.luminance() + 0.05;
                        assert!(
                            a.max(b) / a.min(b) >= 4.5,
                            "{} on {}",
                            fg.hex(),
                            style.surface.hex()
                        );
                    }
                }
            }
        }
    }
}

#[test]
fn composer_text_and_focus_contrast_at_every_scale() {
    for dark in [true, false] {
        for accent in Accent::ALL {
            for font_size in [FontSize::Small, FontSize::Default, FontSize::Large] {
                let k = Appearance {
                    accent,
                    font_size,
                    ..Appearance::default()
                }
                .kit(dark);
                let style = ComposerStyle::new(k, true);
                for bg in [style.field, style.chip, k.c.bg_base] {
                    for fg in [
                        k.c.text_base,
                        style.busy,
                        style.ready,
                        style.warning,
                        style.refusal,
                        style.focus,
                    ] {
                        let a = fg.luminance() + 0.05;
                        let b = bg.luminance() + 0.05;
                        assert!(a.max(b) / a.min(b) >= 4.5, "{} on {}", fg.hex(), bg.hex());
                    }
                }
            }
        }
    }
}

#[test]
fn transcript_contrast_meets_aa_at_every_scale() {
    use rune_kit_core::syntax::{Syntax::*, SyntaxTheme};
    for dark in [true, false] {
        for font_size in [FontSize::Small, FontSize::Default, FontSize::Large] {
            let k = Appearance {
                font_size,
                ..Appearance::default()
            }
            .kit(dark);
            let style = TranscriptStyle::new(k, Density::Comfortable, Layout::Wide);
            let c = &k.c;
            let check = |fg: Color, bg: Color| {
                let a = fg.luminance() + 0.05;
                let b = bg.luminance() + 0.05;
                assert!(a.max(b) / a.min(b) >= 4.5, "{} on {}", fg.hex(), bg.hex());
            };
            for bg in [c.bg_base, style.tool, style.permission] {
                for fg in [
                    c.text_base,
                    c.text_muted,
                    c.success.fg,
                    c.warning.fg,
                    c.danger.fg,
                ] {
                    check(fg, bg);
                }
            }
            check(c.text_base, rune_kit_core::over(c.pressed, c.bg_base));
            let syntax = SyntaxTheme::from_kit(k);
            for kind in [
                Keyword,
                String,
                Number,
                Comment,
                Type,
                Function,
                Property,
                Punctuation,
                Inserted,
                Deleted,
                Parameter,
                Heading,
                Link,
                Operator,
                Regex,
                Attribute,
                Variable,
            ] {
                check(syntax.color(kind), c.layer_01);
            }
        }
    }
}

#[test]
fn participant_palette_meets_aa_on_chat_surfaces() {
    for dark in [true, false] {
        for accent in Accent::ALL {
            let k = Appearance {
                accent,
                ..Appearance::default()
            }
            .kit(dark);
            for bg in [k.c.bg_base, k.c.layer_01, k.c.surface_float] {
                for index in 0..PARTICIPANT_PALETTE {
                    let fg = participant_color_at(k, index);
                    let a = fg.luminance() + 0.05;
                    let b = bg.luminance() + 0.05;
                    let ratio = a.max(b) / a.min(b);
                    assert!(
                        ratio >= 4.5,
                        "participant {index} {} on {}: {ratio}",
                        fg.hex(),
                        bg.hex()
                    );
                }
                for name in ["alpha", "beta", "gamma", "delta", "reviewer", "room"] {
                    let fg = participant_color(k, name);
                    let a = fg.luminance() + 0.05;
                    let b = bg.luminance() + 0.05;
                    let ratio = a.max(b) / a.min(b);
                    assert!(
                        ratio >= 4.5,
                        "participant {name} {} on {}: {ratio}",
                        fg.hex(),
                        bg.hex()
                    );
                }
            }
        }
    }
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
