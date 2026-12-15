use crate::{State, sidebar};
use derby_theme::{Layout, SIDEBAR_MIN};
use rune::{Cx, El, col, row, text};
use rune_kit_core::{
    Kit,
    shell::{SplitView, Toolbar},
};

#[derive(Clone, Copy)]
pub struct Frame {
    pub k: &'static Kit,
    pub layout: Layout,
    pub height: f32,
    pub touch: bool,
    insets: [f32; 4],
}

impl Frame {
    pub fn new(s: &State, cx: &Cx<State>) -> Self {
        let (width, height) = cx.window_size();
        let layout = Layout::for_width(width);
        let mut insets = cx.safe_area();
        insets[2] = insets[2].max(cx.keyboard_inset());
        Self {
            k: s.appearance.kit_for(cx.system_dark(), layout),
            layout,
            height: height - insets[0] - insets[2],
            touch: layout != Layout::Wide || cx.touch_controls(),
            insets,
        }
    }

    pub fn build(self, s: &State, main: El, layer: Vec<El>) -> El {
        let k = self.k;
        let split = match self.layout {
            Layout::Compact => main,
            Layout::Medium => row()
                .w_full()
                .child(sidebar::view(s, self).w(SIDEBAR_MIN))
                .child(main.grow(1.0).min_w(0.0).shrink()),
            Layout::Wide => SplitView::new(main)
                .toolbar(Toolbar::new().title("Derby"))
                .flat_main(true)
                .frame_inset(0.0)
                .sidebar_padding(0.0, 0.0)
                .sidebar(&s.pane, |s: &mut State| &mut s.pane, sidebar::view(s, self))
                .grip_tab_stop(true)
                .grip_labels("Resize sessions", "Resize inspector")
                .build(k),
        };
        let path = s
            .model
            .selected()
            .and_then(|session| s.model.project(session.project_id.as_deref()))
            .map_or("", |p| &p.path);
        let status = row()
            .role("status")
            .label("Workspace")
            .h(24.0)
            .w_full()
            .px(12.0)
            .center_y()
            .fill(k.c.bg_deep)
            .child(
                text(path)
                    .font(k.ty.mono)
                    .color(k.c.text_muted)
                    .grow(1.0)
                    .truncate(),
            )
            .child(text("Offline · local").font(k.ty.ui).color(k.c.text_muted));
        let [top, right, bottom, left] = self.insets;
        rune_kit_core::root(
            col()
                .w_full()
                .h_full()
                .fill(k.c.bg_deep)
                .pt(top)
                .pr(right)
                .pb(bottom)
                .pl(left)
                .child(split.grow(1.0).min_h(0.0))
                .child(status),
            layer,
        )
    }
}
