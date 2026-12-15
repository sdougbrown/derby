use derby_theme::yellow;
use rune::{El, LineCap, Shape, canvas};
use rune_kit_core::Kit;

// A 3:2 woodcut. The outline is solid so the gallop still reads at 24 points;
// only the larger print gets the fine cuts in the mane, face and legs.
const HORSE: &str = "M36 41 C26 32 16 49 2 39 Q11 39 18 33 Q28 24 41 34
    C54 24 62 37 81 31 Q88 29 96 19 L82 23 Q88 13 108 12 L105 4 L114 10
    L120 3 L120 12 Q126 14 128 20 L141 30 Q143 36 135 39 L118 32 L111 32
    C103 44 104 53 92 59 L107 61 L119 77 L117 82 L111 79 L103 68 L83 67
    Q78 66 77 60 Q65 61 54 55 L40 67 L23 68 L10 81 L4 81 L6 75 L20 60
    L34 57 Q30 50 36 41 Z
    M38 49 L54 51 L40 73 L50 86 L49 92 L43 89 L31 74 Z
    M85 48 L97 47 L114 49 L131 43 L138 46 L135 50 L115 57 L89 56 Z";
const CLOTH: &str = "M55 31 Q71 35 84 31 L80 52 Q66 56 51 49 Z";

fn print(k: &Kit, width: f32) -> El {
    let mut shape = Shape::new()
        .view_box(144.0, 96.0)
        .fill_svg(HORSE, k.c.text_base)
        .fill_svg(CLOTH, k.c.bg_accent)
        .fill_svg("M51 49 L52 45 Q66 52 81 48 L80 52 Q66 56 51 49 Z", yellow());
    if width > 24.0 {
        shape = shape
            .stroke_svg(
                "M117 20 l1 0 M135 33 l1 0 M127 27 l-4 7 M106 20 Q98 25 94 33
                M39 48 Q42 39 48 39 M53 54 L45 60 M97 48 Q95 55 90 58",
                2.5,
                LineCap::Round,
                k.c.surface_float,
            )
            .fill_svg("M67 35 L72 41 L66 46 L61 40 Z", yellow());
    }
    canvas(shape).size(width, width * 2.0 / 3.0)
}

pub fn mark(k: &Kit) -> El {
    print(k, 24.0).a11y_hidden()
}

pub fn preview(k: &Kit, compact: bool) -> El {
    print(k, if compact { 108.0 } else { 156.0 })
        .role("img")
        .label("Derby")
}
