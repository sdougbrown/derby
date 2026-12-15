//! Derby's Rune client.

mod composer;
mod conversation;
pub mod draft;
mod fixtures;
mod horse;
mod menu;
pub mod model;
mod sidebar;
mod silks;
mod store;
pub mod transcript;
mod tray;
use derby_theme::{Appearance, FAMILIES, FONTS, HEADING};
pub use fixtures::SCENES;
use model::{Action, Mode, Model};
use rune::{App, AppSpec, Cx, El, TextEdit, Tx, col, row, text};
use rune_kit_core::{
    Button, ButtonVariant, Dialog, Kit, SheetState,
    shell::{PaneState, SplitView, Toolbar},
};
pub use store::AppearanceStore;

pub struct State {
    pub model: Model,
    pub previews: std::collections::BTreeMap<String, rune::Pixels>,
    pane: PaneState,
    filter: TextEdit,
    rename: TextEdit,
    menu_anchor: Option<String>,
    silks: SheetState,
    appearance: Appearance,
    store: Option<AppearanceStore>,
    save_failed: bool,
}

impl Default for State {
    fn default() -> Self {
        Self {
            model: fixtures::projects(),
            previews: Default::default(),
            pane: PaneState::new(288.0).range(220.0, 380.0),
            filter: TextEdit::default(),
            rename: TextEdit::default(),
            menu_anchor: None,
            silks: SheetState::default(),
            appearance: Appearance::default(),
            store: None,
            save_failed: false,
        }
    }
}

impl State {
    pub fn with_store(store: AppearanceStore) -> Self {
        Self {
            appearance: store.load(),
            store: Some(store),
            ..Self::default()
        }
    }

    pub fn appearance(&self) -> Appearance {
        self.appearance
    }

    fn begin(&mut self, id: &str, mode: Mode) {
        let hidden_row = self.model.selected_row().is_none();
        self.model.dispatch(Action::Begin(id.into(), mode));
        if mode == Mode::Rename && self.model.mode() == mode {
            if hidden_row {
                self.filter = TextEdit::default();
            }
            self.rename = TextEdit::default();
            self.rename.text = self.model.selected().unwrap().title.clone();
            self.rename.focus = self.rename.text.len();
            self.rename.focused = true;
        }
    }

    fn perform(&mut self, action: Action, tx: &mut Tx) {
        let reveal = matches!(
            action,
            Action::New | Action::Bind(..) | Action::Fork(_) | Action::Begin(_, Mode::Rename)
        );
        match action {
            Action::Begin(ref id, mode) => self.begin(id, mode),
            Action::New => {
                self.filter = TextEdit::default();
                self.model.dispatch(action);
            }
            _ => self.model.dispatch(action),
        }
        if reveal && let Some(i) = self.model.selected_row() {
            tx.scroll_to_instant(
                "sidebar-scroll",
                0.0,
                i.saturating_sub(4) as f32 * self.appearance.density.row_height(),
            );
        }
        match self.model.mode() {
            Mode::Browse => self.focus_selection(tx),
            Mode::Rename => {
                self.pane.set_open(true);
                tx.focus_when_shown("rename", true);
            }
            Mode::Delete | Mode::Bind => tx.focus_when_shown("cancel", true),
        }
    }
}

fn button(k: &Kit, key: &str, label: &str, action: Action) -> El {
    Button::new(label)
        .variant(ButtonVariant::Ghost)
        .on_press(move |s: &mut State, tx: &mut Tx| s.perform(action.clone(), tx))
        .build(k)
        .key(key)
        .press_on_return()
}

fn overlay(s: &State, k: &Kit, layer: &mut Vec<El>) {
    let Some(session) = s.model.selected() else {
        return;
    };
    let cancel = button(k, "cancel", "Cancel", Action::Cancel);
    let (title, body) = match s.model.mode() {
        Mode::Delete => (
            "Delete session?",
            col()
                .gap(16.0)
                .child(
                    text("This hides the session in Derby. Its history is kept.")
                        .font(k.ty.ui)
                        .color(k.c.text_muted)
                        .wrap(),
                )
                .child(row().gap(8.0).child(cancel).child(button(
                    k,
                    "confirm-delete",
                    "Delete",
                    Action::ConfirmDelete(session.id.clone()),
                ))),
        ),
        Mode::Bind => (
            "Bind to project",
            col()
                .gap(4.0)
                .children(s.model.projects().map(|p| {
                    button(
                        k,
                        &format!("bind-{}", p.id),
                        &p.name,
                        Action::Bind(session.id.clone(), p.id.clone()),
                    )
                }))
                .child(cancel),
        ),
        _ => return,
    };
    Dialog::new("session-dialog", title)
        .width(416.0)
        .fit()
        .open(true)
        .on_close_tx(|s: &mut State, tx| s.perform(Action::Cancel, tx))
        .child(
            col()
                .px(16.0)
                .pb(16.0)
                .gap(12.0)
                .child(
                    text(&session.title)
                        .font(k.ty.ui_medium)
                        .color(k.c.text_base)
                        .wrap(),
                )
                .child(body),
        )
        .build(k, layer);
}

fn main_pane(s: &State, k: &Kit, cx: &Cx<State>) -> El {
    let main = col()
        .key("main")
        .label("Session")
        .w_full()
        .h_full()
        .fill(k.c.bg_base);
    let Some(session) = s.model.selected() else {
        let hint = text(if s.model.is_empty() {
            "No session open"
        } else {
            "Select a session"
        })
        .font(k.ty.ui)
        .color(k.c.text_muted);
        if s.model.is_empty() && s.model.projects().next().is_some() {
            return main
                .center()
                .px(20.0)
                .pb(20.0)
                .child(col().grow(1.0).center().child(hint))
                .child(composer::view(s, k, cx).max_w(derby_theme::COLUMN));
        }
        return main.center().child(hint);
    };
    let project = s.model.project(session.project_id.as_deref());
    let header = row()
        .h(52.0)
        .w_full()
        .px(20.0)
        .gap(8.0)
        .center_y()
        .child(
            text(&session.title)
                .font(k.text(HEADING))
                .color(k.c.text_base)
                .truncate()
                .grow(1.0),
        )
        .child(
            text(project.map_or("Unbound", |p| &p.name))
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .max_w(152.0)
                .truncate()
                .px(8.0)
                .radius(k.radius.md)
                .border(1.0, k.c.border_base),
        )
        .child(menu::trigger(s, k));
    let transcript = conversation::view(s, k, &session.id, project.map_or("Unbound", |p| &p.path));
    let composer = composer::view(s, k, cx);
    main.child(header).child(
        row().w_full().grow(1.0).center().px(20.0).pb(20.0).child(
            col()
                .h_full()
                .w_full()
                .max_w(derby_theme::COLUMN)
                .child(transcript)
                .child(composer),
        ),
    )
}

fn view(s: &State, cx: &mut Cx<State>) -> El {
    let k = s.appearance.kit(cx.system_dark());
    let mut layer = vec![];
    layer.extend(menu::session(s, k));
    overlay(s, k, &mut layer);
    silks::sheet(s, k, cx, &mut layer);
    let split = SplitView::new(main_pane(s, k, cx))
        .toolbar(Toolbar::new().title("Derby"))
        .flat_main(true)
        .frame_inset(0.0)
        .sidebar_padding(0.0, 0.0)
        .sidebar(&s.pane, |s: &mut State| &mut s.pane, sidebar::view(s, k))
        .grip_tab_stop(true)
        .grip_labels("Resize sessions", "Resize inspector")
        .build(k);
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
    let [top, right, bottom, left] = cx.safe_area();
    rune_kit_core::root(
        col()
            .w_full()
            .h_full()
            .pt(top)
            .pr(right)
            .pb(bottom.max(cx.keyboard_inset()))
            .pl(left)
            .child(split.grow(1.0).min_h(0.0))
            .child(status),
        layer,
    )
}

pub fn app() -> App<State> {
    App::new(AppSpec {
        fonts: FONTS,
        families: FAMILIES,
        scenes: SCENES,
        ..AppSpec::new("Derby", (1280.0, 800.0), State::default, view)
    })
}
