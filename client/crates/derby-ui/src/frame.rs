use crate::{State, sidebar};
use derby_theme::{Layout, SIDEBAR_MIN, TOUCH};
use rune::{Cx, El, col, el, row, text};
use rune_kit_core::{
    Kit,
    shell::{SidebarToggle, SplitView, Toolbar},
};

#[derive(Clone, Copy)]
pub struct Frame {
    pub k: &'static Kit,
    pub layout: Layout,
    pub height: f32,
    pub width: f32,
    pub touch: bool,
    titlebar_inset: f32,
    insets: [f32; 4],
}

impl Frame {
    pub fn new(s: &State, cx: &Cx<State>) -> Self {
        let (width, height) = cx.window_size();
        let layout = Layout::for_width(width);
        // The scene CLI accepts a viewport but no safe-area flags.
        let mut insets = s.capture_safe_area.unwrap_or_else(|| cx.safe_area());
        insets[2] = insets[2].max(cx.keyboard_inset());
        Self {
            k: s.appearance.kit_for(cx.system_dark(), layout),
            layout,
            height: height - insets[0] - insets[2],
            width: width - insets[1] - insets[3],
            touch: layout != Layout::Wide || cx.touch_controls(),
            titlebar_inset: cx.titlebar_inset(),
            insets,
        }
    }

    pub fn compact(self) -> bool {
        self.layout == Layout::Compact
    }

    pub fn target(self, desktop: f32) -> f32 {
        if self.touch {
            desktop.max(TOUCH)
        } else {
            desktop
        }
    }

    pub fn keyboard_hint(self, hint: &'static str) -> Option<&'static str> {
        (!self.touch).then_some(hint)
    }

    pub fn keyboard_description(self, description: &'static str) -> &'static str {
        self.keyboard_hint(description).unwrap_or("")
    }

    pub fn chips_in_header(self) -> bool {
        !self.compact() && self.height < 390.0
    }

    pub fn scrim(self) -> El {
        let [top, right, bottom, left] = self.insets;
        col()
            .absolute(0.0, 0.0)
            .w_full()
            .h_full()
            .fill(self.k.c.scrim)
            .pt(top)
            .pr(right)
            .pb(bottom)
            .pl(left)
    }

    pub fn drawer(self, s: &State) -> Option<El> {
        if !self.compact() || !s.drawer {
            return None;
        }
        let panel = sidebar::view(s, self)
            .key("drawer")
            .role("dialog")
            .label("Sessions")
            .modal(true, |s: &mut State| s.drawer = false)
            .focus_return("open-sessions")
            .w((self.width - TOUCH).min(328.0))
            .h_full();
        Some(self.scrim().child(panel))
    }

    pub fn build(self, s: &State, main: El, layer: Vec<El>) -> El {
        let k = self.k;
        let split = match self.layout {
            Layout::Compact => main,
            Layout::Medium => row()
                .w_full()
                .child(
                    sidebar::view(s, self)
                        .w(SIDEBAR_MIN)
                        .border_sides([0.0, 1.0, 0.0, 0.0], k.c.border_base),
                )
                .child(main.grow(1.0).min_w(0.0).shrink()),
            Layout::Wide => SplitView::new(main)
                .toolbar(Toolbar::new().title("Derby"))
                .titlebar_inset(self.titlebar_inset)
                .sidebar_toggle(SidebarToggle::new().past_lights(12.0))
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
            .work_project()
            .or_else(|| s.model.project(s.model.selected()?.project_id.as_deref()))
            .map_or("", |p| &p.path);
        let connection = s.model.status.as_deref().unwrap_or("Offline · local");
        let status = col()
            .w_full()
            .child(el().w_full().h(1.0).fill(k.c.border_base))
            .child(
                row()
                    .role("status")
                    .label("Workspace")
                    .h(24.0)
                    .w_full()
                    .px(12.0)
                    .center_y()
                    .gap(8.0)
                    .fill(k.c.bg_deep)
                    .child(
                        text(path)
                            .font(k.ty.mono)
                            .color(k.c.text_muted)
                            .grow(1.0)
                            .truncate(),
                    )
                    .child(
                        el().size(6.0, 6.0)
                            .radius(3.0)
                            .fill(crate::connection_color(k, connection))
                            .a11y_hidden(),
                    )
                    .child(text(connection).font(k.ty.ui).color(k.c.text_muted)),
            );
        let [top, right, bottom, left] = self.insets;
        let mut root = col()
            .w_full()
            .h_full()
            .fill(k.c.bg_deep)
            .pt(top)
            .pr(right)
            .pb(bottom)
            .pl(left);
        if self.compact() {
            root = root
                .child(split.grow(1.0).min_h(0.0).shrink())
                .child(status)
                .child(crate::nav::bottom_bar(s, self));
        } else {
            let content = row()
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .shrink()
                .child(split.grow(1.0).min_w(0.0).min_h(0.0).shrink())
                .child(el().w(1.0).h_full().fill(k.c.border_base))
                .child(crate::nav::rail(s, self));
            root = root.child(content).child(status);
        }
        rune_kit_core::root(root, layer)
    }
}
