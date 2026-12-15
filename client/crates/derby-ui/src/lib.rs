//! Derby's Rune client.

mod composer;
mod conversation;
pub mod draft;
mod fixtures;
mod frame;
mod horse;
#[cfg(not(target_arch = "wasm32"))]
pub mod launch;
pub mod live;
mod menu;
pub mod model;
pub mod settings;
mod sidebar;
mod silks;
#[cfg(not(target_arch = "wasm32"))]
mod store;
pub mod transcript;
mod tray;
pub mod work;
use derby_theme::{Appearance, FAMILIES, FONTS, HEADING};
pub use fixtures::SCENES;
use frame::Frame;
use model::{Action, Mode, Model};
use rune::{App, AppSpec, Cx, El, TextEdit, Tx, col, row, text};
use rune_kit_core::{Button, ButtonVariant, Dialog, SheetState, shell::PaneState};
#[cfg(not(target_arch = "wasm32"))]
pub use store::AppearanceStore;

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen(start)]
pub fn start() {
    let app = app();
    let handle = app.handle();
    app.init(move || {
        State::new(live::LiveHost::boot(handle).unwrap_or_else(|reason| {
            let mut model = Model::load(vec![], vec![], Default::default());
            model.notice = Some(reason.into());
            model.status = Some("Offline".into());
            model
        }))
    })
    .run();
}

pub struct State {
    #[cfg(not(target_arch = "wasm32"))]
    launch: Option<Box<launch::Launch>>,
    pub model: Model,
    pub previews: std::collections::BTreeMap<String, rune::Pixels>,
    drawer: bool,
    sidebar_anchor: Option<rune::ScrollAnchor>,
    capture_safe_area: Option<[f32; 4]>,
    pane: PaneState,
    filter: TextEdit,
    rename: TextEdit,
    menu_anchor: Option<String>,
    silks: SheetState,
    appearance: Appearance,
    #[cfg(not(target_arch = "wasm32"))]
    store: Option<AppearanceStore>,
    save_failed: bool,
}

impl Default for State {
    fn default() -> Self {
        Self::new(fixtures::projects())
    }
}

impl State {
    fn new(model: Model) -> Self {
        Self {
            #[cfg(not(target_arch = "wasm32"))]
            launch: None,
            model,
            previews: Default::default(),
            drawer: false,
            sidebar_anchor: None,
            capture_safe_area: None,
            pane: PaneState::new(288.0).range(derby_theme::SIDEBAR_MIN, 380.0),
            filter: TextEdit::default(),
            rename: TextEdit::default(),
            menu_anchor: None,
            silks: silks::state(),
            appearance: Appearance::default(),
            #[cfg(not(target_arch = "wasm32"))]
            store: None,
            save_failed: false,
        }
    }

    #[cfg(not(target_arch = "wasm32"))]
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

    fn perform(&mut self, frame: Frame, action: Action, tx: &mut Tx) {
        if work::source::guard(self, work::source::Confirm::Leave(action.clone()), tx) {
            return;
        }
        let reveal = matches!(
            action,
            Action::New
                | Action::NewIn(_)
                | Action::BackToSessions
                | Action::Bind(..)
                | Action::Fork(_)
                | Action::Begin(_, Mode::Rename)
        );
        match action {
            Action::Begin(ref id, mode) => self.begin(id, mode),
            Action::New | Action::NewIn(_) | Action::BackToSessions => {
                self.filter = TextEdit::default();
                self.model.dispatch(action);
            }
            _ => self.model.dispatch(action),
        }
        self.drawer = false;
        if let Some(project) = self.model.work_project() {
            let key = project.work.tab.key();
            tx.focus_when_shown(key.clone(), true);
            tx.scroll_into_view(key);
            return;
        }
        if reveal
            && !frame.compact()
            && let Some(i) = self.model.selected_row()
        {
            tx.scroll_to_instant(
                "sidebar-scroll",
                0.0,
                i.saturating_sub(4) as f32
                    * frame.layout.target(self.appearance.density.row_height()),
            );
        }
        match self.model.mode() {
            Mode::Browse if frame.compact() => tx.focus_when_shown("open-sessions", true),
            Mode::Browse => self.focus_selection(tx),
            Mode::Rename => {
                self.pane.set_open(true);
                tx.focus_when_shown("rename", true);
            }
            Mode::Delete | Mode::Bind => tx.focus_when_shown("cancel", true),
        }
    }
}

fn button(frame: Frame, key: &str, label: &str, action: Action) -> El {
    Button::new(label)
        .variant(ButtonVariant::Ghost)
        .on_press(move |s: &mut State, tx: &mut Tx| s.perform(frame, action.clone(), tx))
        .build(frame.k)
        .key(key)
        .press_on_return()
}

fn overlay(s: &State, frame: Frame, layer: &mut Vec<El>) {
    let k = frame.k;
    let Some(session) = s.model.selected() else {
        return;
    };
    let cancel = button(frame, "cancel", "Cancel", Action::Cancel);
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
                    frame,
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
                        frame,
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
        .width(416.0f32.min(frame.width - 24.0))
        .fit()
        .open(true)
        .on_close_tx(move |s: &mut State, tx| s.perform(frame, Action::Cancel, tx))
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

fn main_pane(s: &State, frame: Frame) -> El {
    if let Some(project) = s.model.work_project() {
        return work::view(s, frame, project);
    }
    let k = frame.k;
    let gutter = frame.layout.gutter();
    let main = col()
        .key("main")
        .label("Session")
        .w_full()
        .h_full()
        .fill(k.c.bg_base);
    let main = if frame.compact() {
        main.child(sidebar::header(s, frame))
    } else {
        main
    };
    let mut main = main;
    if let Some(message) = &s.model.notice {
        main = main.child(
            text(message)
                .key("host-notice")
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .wrap(),
        );
    }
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
                .px(gutter)
                .pb(gutter)
                .child(col().grow(1.0).center().child(hint))
                .child(composer::view(s, frame).max_w(derby_theme::COLUMN));
        }
        if frame.compact() {
            return main.child(col().center().grow(1.0).child(hint));
        }
        return main.center().child(hint);
    };
    let project = s.model.project(session.project_id.as_deref());
    let mut main = if frame.compact() {
        main
    } else {
        let header = row()
            .h(52.0)
            .w_full()
            .px(gutter)
            .gap(8.0)
            .center_y()
            .child(
                text(&session.title)
                    .font(k.text(HEADING))
                    .color(k.c.text_base)
                    .truncate()
                    .grow(1.0),
            )
            .child(if frame.chips_in_header() {
                settings::chips(s, frame).max_w(296.0)
            } else {
                text(project.map_or("Unbound", |p| &p.name))
                    .font(k.ty.ui)
                    .color(k.c.text_muted)
                    .max_w(152.0)
                    .truncate()
                    .px(8.0)
                    .radius(k.radius.md)
                    .border(1.0, k.c.border_base)
            })
            .child(menu::trigger(s, frame));
        main.child(header)
    };
    if let Some(reason) = s.model.blocked {
        main = main.child(
            row()
                .key("attachment-state")
                .center_y()
                .child(text(reason).font(k.ty.ui).color(k.c.text_muted))
                .child(button(
                    frame,
                    "retry-load",
                    "Retry",
                    Action::Select(session.id.clone()),
                )),
        );
    }
    let transcript = conversation::view(
        s,
        frame,
        &session.id,
        project.map_or("Unbound", |p| &p.path),
    );
    let composer = composer::view(s, frame);
    main.child(
        row()
            .w_full()
            .grow(1.0)
            .center()
            .px(gutter)
            .pb(gutter)
            .child(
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
    let frame = Frame::new(s, cx);
    #[cfg(not(target_arch = "wasm32"))]
    if let Some(screen) = launch::screen(s, frame) {
        return screen;
    }
    let mut layer = vec![];
    layer.extend(frame.drawer(s));
    layer.extend(menu::view(s, frame));
    #[cfg(not(target_arch = "wasm32"))]
    layer.extend(launch::menu(s, frame));
    overlay(s, frame, &mut layer);
    layer.extend(settings::popover(s, frame));
    work::source::confirmation(s, frame, &mut layer);
    silks::sheet(s, frame, cx, &mut layer);
    frame.build(s, main_pane(s, frame), layer)
}

pub fn app() -> App<State> {
    App::new(AppSpec {
        fonts: FONTS,
        families: FAMILIES,
        scenes: SCENES,
        poll: Some(|s, now, tx| {
            let work = work::source::poll(s, now, tx);
            #[cfg(not(target_arch = "wasm32"))]
            if launch::poll(s) || s.model.poll() {
                return true;
            }
            #[cfg(target_arch = "wasm32")]
            if s.model.poll(tx) {
                return true;
            }
            work
        }),
        ..AppSpec::new("Derby", (1280.0, 800.0), State::default, view)
    })
}
