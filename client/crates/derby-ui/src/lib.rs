//! Derby's Rune client.

mod chat_room;
mod completion;
mod composer;
mod conversation;
pub mod draft;
mod fixtures;
mod frame;
mod horse;
mod icons;
#[cfg(target_os = "ios")]
pub mod ios;
#[cfg(not(target_arch = "wasm32"))]
pub mod launch;
pub mod live;
mod mention;
mod menu;
pub mod model;
mod nav;
mod new_session;
mod nodes;
mod overview;
#[cfg(not(target_arch = "wasm32"))]
mod paste_file;
mod room;
mod room_target;
pub mod settings;
mod sidebar;
mod silks;
#[cfg(not(target_arch = "wasm32"))]
mod store;
mod tool_detail;
pub mod transcript;
mod tray;
mod usage;
pub mod work;
use derby_theme::{Appearance, FAMILIES, FONTS, HEADING};
pub use fixtures::{SCENES, harness_scene, room_scene};
#[cfg(all(not(target_arch = "wasm32"), target_os = "macos"))]
pub const ICON: &[u8] = include_bytes!("../assets/AppIcon-macOS.png");
#[cfg(all(not(target_arch = "wasm32"), not(target_os = "macos")))]
pub const ICON: &[u8] =
    include_bytes!("../../../../ios/DerbyApp/Assets.xcassets/AppIcon.appiconset/AppIcon.png");
use frame::Frame;
use model::{Action, ActiveView, Mode, Model};
use rune::{App, AppSpec, Cx, El, TextEdit, Tx, col, icon, row, text};
use rune_kit_core::glyphs;
use rune_kit_core::{Button, ButtonVariant, Dialog, shell::PaneState};
#[cfg(not(target_arch = "wasm32"))]
pub use store::AppearanceStore;

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
extern "C" {
    #[wasm_bindgen::prelude::wasm_bindgen(js_name = takeDerbyShare)]
    fn take_derby_share() -> Vec<wasm_bindgen::JsValue>;
}

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen(start)]
pub fn start() {
    let app = app();
    let handle = app.handle();
    app.init(move || {
        let mut state = State::new(live::LiveHost::boot(handle).unwrap_or_else(|reason| {
            let mut model = Model::load(vec![], vec![], Default::default());
            model.notice = Some(reason.into());
            model.status = Some("Offline".into());
            model
        }));
        state.shared_files = take_derby_share();
        state
    })
    .run();
}

pub struct State {
    #[cfg(target_arch = "wasm32")]
    shared_files: Vec<wasm_bindgen::JsValue>,
    #[cfg(not(target_arch = "wasm32"))]
    launch: Option<Box<launch::Launch>>,
    pub model: Model,
    pub previews: std::collections::BTreeMap<String, rune::Pixels>,
    drawer: bool,
    sidebar_anchor: Option<rune::ScrollAnchor>,
    capture_safe_area: Option<[f32; 4]>,
    pane: PaneState,
    filter: TextEdit,
    filter_open: bool,
    session_filter: model::SessionFilter,
    pub(crate) show_reasoning: bool,
    rename: TextEdit,
    menu_anchor: Option<String>,
    #[cfg(target_os = "ios")]
    pub(crate) attach_picker: Option<String>,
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
            #[cfg(target_arch = "wasm32")]
            shared_files: Vec::new(),
            #[cfg(not(target_arch = "wasm32"))]
            launch: None,
            model,
            previews: Default::default(),
            drawer: false,
            sidebar_anchor: None,
            capture_safe_area: None,
            pane: PaneState::new(288.0).range(derby_theme::SIDEBAR_MIN, 380.0),
            filter: TextEdit::default(),
            filter_open: false,
            session_filter: model::SessionFilter::default(),
            show_reasoning: true,
            rename: TextEdit::default(),
            menu_anchor: None,
            #[cfg(target_os = "ios")]
            attach_picker: None,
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
        if mode == Mode::Rename && self.model.selected_row().is_none() {
            self.clear_filter();
        }
        self.model.dispatch(Action::Begin(id.into(), mode));
        if mode == Mode::Rename && self.model.mode() == mode {
            self.rename = TextEdit::default();
            self.rename.text = self.model.selected().unwrap().title.clone();
            self.rename.focus = self.rename.text.len();
            self.rename.focused = true;
        }
    }

    fn perform(&mut self, frame: Frame, action: Action, tx: &mut Tx) {
        // Top-level tab switches keep the work editor mounted, so they never
        // prompt to discard its draft.
        let keeps_work = matches!(
            action,
            Action::OpenNodes
                | Action::ShowNewSession
                | Action::NewSessionIn(_)
                | Action::OpenOverview
                | Action::ShowWork
                | Action::ShowSessions
        );
        if !keeps_work
            && work::source::guard(self, work::source::Confirm::Leave(action.clone()), tx)
        {
            return;
        }
        let reveal = matches!(
            action,
            Action::BackToSessions
                | Action::Bind(..)
                | Action::Fork(_)
                | Action::Begin(_, Mode::Rename)
        );
        match action {
            Action::Begin(ref id, mode) => self.begin(id, mode),
            Action::BackToSessions => {
                self.clear_filter();
                self.model.dispatch(action);
            }
            Action::ShowNewSession => {
                self.model.dispatch(Action::ShowNewSession);
                self.drawer = false;
                tx.focus_when_shown("new-session-input", true);
                return;
            }
            Action::NewSessionIn(id) => {
                self.model.dispatch(Action::NewSessionIn(id));
                self.drawer = false;
                tx.focus_when_shown("new-session-input", true);
                return;
            }
            Action::OpenWork(ref id) => {
                let id = id.clone();
                self.model.dispatch(Action::SetNewProject(Some(id.clone())));
                self.model.dispatch(Action::OpenWork(id));
            }
            Action::OpenNodes => {
                #[cfg(all(not(target_arch = "wasm32"), not(target_os = "ios")))]
                crate::launch::check_local(self);
                self.model.dispatch(Action::OpenNodes);
            }
            Action::ToggleRoomAgents => {
                self.model.dispatch(Action::ToggleRoomAgents);
                self.drawer = false;
                if self.model.room_view.agents_open {
                    let focus = self
                        .model
                        .watched_room()
                        .and_then(|watched| watched.detail.heads.first())
                        .map(|head| format!("room-agent-open-{}", head.name))
                        .unwrap_or_else(|| "room-agents-popover".into());
                    tx.focus_when_shown(focus, true);
                    return;
                }
            }
            Action::ToggleRoomAddHead => {
                self.model.dispatch(Action::ToggleRoomAddHead);
                self.drawer = false;
                if self.model.room_view.add_open {
                    tx.focus_when_shown("room-add-head-name", true);
                    return;
                }
            }
            Action::ToggleSessionAddAgent => {
                self.model.dispatch(Action::ToggleSessionAddAgent);
                self.drawer = false;
                if self.model.session_promote.open {
                    tx.focus_when_shown("session-promote-name", true);
                    return;
                }
            }
            Action::BeginDeleteRoom(id) => {
                self.model.dispatch(Action::BeginDeleteRoom(id));
                self.drawer = false;
                tx.focus_when_shown("room-delete-cancel", true);
                return;
            }
            Action::ToggleReasoning => {
                self.show_reasoning = !self.show_reasoning;
            }
            Action::Share(ref id) => {
                let id = id.clone();
                let title = self
                    .model
                    .session(&id)
                    .map(|session| session.title.clone())
                    .unwrap_or_else(|| "Derby transcript".into());
                if let Some(text) = self.model.share_text(&id) {
                    tx.share(
                        rune::Share::new().title(title).text(text),
                        menu::TRIGGER,
                        |s: &mut State, result, _| {
                            if let Err(error) = result {
                                s.model.notice =
                                    Some(format!("Could not share transcript: {error}"));
                            }
                        },
                    );
                } else {
                    self.model.notice = Some("Nothing to share yet".into());
                }
            }
            Action::ShareRoom(ref id) => {
                let id = id.clone();
                let title = self
                    .model
                    .watched_room()
                    .filter(|watched| watched.detail.room_id.to_string() == id)
                    .map(|watched| watched.detail.name.clone())
                    .or_else(|| self.model.room_summary(&id).map(|room| room.name.clone()))
                    .unwrap_or_else(|| "Derby transcript".into());
                if let Some(text) = self.model.room_share_text(&id) {
                    tx.share(
                        rune::Share::new().title(title).text(text),
                        menu::ROOM_TRIGGER,
                        |s: &mut State, result, _| {
                            if let Err(error) = result {
                                s.model.notice =
                                    Some(format!("Could not share transcript: {error}"));
                            }
                        },
                    );
                } else {
                    self.model.notice = Some("Nothing to share yet".into());
                }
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
            && let Some(i) = self.selection_index()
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

pub(crate) fn local_host_name() -> Option<String> {
    if let Ok(name) = std::env::var("DERBY_HOST_NAME") {
        let name = name.trim();
        if !name.is_empty() {
            return Some(name.to_owned());
        }
    }
    derby_hosts::local_host_name()
}

pub(crate) fn connection_color(k: &rune_kit_core::Kit, status: &str) -> rune::Color {
    let status = status.to_ascii_lowercase();
    if status.starts_with("connected") {
        k.c.success.fg
    } else if status.starts_with("offline") || status.starts_with("refused") {
        k.c.danger.fg
    } else {
        k.c.warning.fg
    }
}

pub(crate) fn format_size(bytes: u64) -> String {
    const KB: u64 = 1024;
    const MB: u64 = KB * 1024;
    if bytes >= MB {
        let value = bytes as f64 / MB as f64;
        let text = format!("{value:.1}");
        let text = text.strip_suffix(".0").unwrap_or(&text);
        format!("{text} MB")
    } else if bytes == 0 {
        "0 KB".into()
    } else {
        format!("{} KB", bytes.div_ceil(KB))
    }
}

pub(crate) fn option_chip(
    frame: Frame,
    key: String,
    label: &str,
    accessible: String,
    active: bool,
    on_press: impl Fn(&mut State, &mut Tx) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    row()
        .key(key)
        .role("button")
        .label(&accessible)
        .a11y_selected(active)
        .focusable(true)
        .press_on_return()
        .h(frame.target(26.0))
        .px(8.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, if active { c.bg_accent } else { c.border_base })
        .hover_fill(c.hover)
        .fill(if active {
            c.layer_01
        } else {
            rune::Color::TRANSPARENT
        })
        .child(
            text(label)
                .font(if active { k.ty.ui_medium } else { k.ty.ui })
                .color(if active { c.text_base } else { c.text_muted }),
        )
        .on_press(on_press)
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
    #[cfg(target_os = "ios")]
    composer::picker_dialog(s, frame, layer);
    let k = frame.k;
    if frame.compact()
        && s.model.view() == ActiveView::Room
        && s.model.room_view.delete_confirm
        && let Some(room_id) = s.model.selected_room_id().map(str::to_owned)
    {
        let room_name = s
            .model
            .watched_room()
            .filter(|watched| watched.detail.room_id.to_string() == room_id)
            .map(|watched| watched.detail.name.clone())
            .or_else(|| s.model.room_summary(&room_id).map(|room| room.name.clone()))
            .unwrap_or_else(|| "Session".into());
        Dialog::new("room-delete-dialog", "Delete session?")
            .width(416.0f32.min(frame.width - 24.0))
            .fit()
            .open(true)
            .on_close_tx(move |s: &mut State, tx| s.perform(frame, Action::CancelDeleteRoom, tx))
            .child(
                col()
                    .px(16.0)
                    .pb(16.0)
                    .gap(12.0)
                    .child(
                        text(&room_name)
                            .font(k.ty.ui_medium)
                            .color(k.c.text_base)
                            .wrap(),
                    )
                    .child(
                        text("This permanently removes the multi-agent session.")
                            .font(k.ty.ui)
                            .color(k.c.text_muted)
                            .wrap(),
                    )
                    .child(
                        row()
                            .gap(8.0)
                            .child(button(
                                frame,
                                "room-delete-cancel",
                                "Cancel",
                                Action::CancelDeleteRoom,
                            ))
                            .child(button(
                                frame,
                                "room-delete-confirm",
                                "Delete",
                                Action::DeleteRoom(room_id),
                            )),
                    ),
            )
            .build(k, layer);
        return;
    }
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
    match s.model.view() {
        ActiveView::Overview => return overview::view(s, frame),
        ActiveView::Work => {
            return match s.model.work_project() {
                Some(project) => work::view(s, frame, project),
                None => work::empty(s, frame),
            };
        }
        ActiveView::Nodes => return nodes::view(s, frame),
        ActiveView::NewSession => return new_session::view(s, frame),
        ActiveView::Room => return room::view(s, frame),
        ActiveView::Session => {}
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
        let back_link = session
            .room_id
            .as_deref()
            .and_then(|room_id| {
                s.model
                    .room_summary(room_id)
                    .map(|room| (room_id.to_owned(), room.name.clone()))
            })
            .map(|(room_id, name)| {
                let label = format!("← {name}");
                let accessible = format!("Return to multi-agent session: {name}");
                row()
                    .key("back-to-room")
                    .role("button")
                    .label(&accessible)
                    .description("Return to multi-agent session")
                    .focusable(true)
                    .press_on_return()
                    .h(frame.target(28.0))
                    .px(8.0)
                    .center_y()
                    .radius(k.radius.md)
                    .border(1.0, k.c.border_base)
                    .hover_fill(k.c.hover)
                    .focus_ring(2.0, -1.0, k.c.bg_accent)
                    .child(
                        text(&label)
                            .font(k.ty.small_medium)
                            .color(k.c.text_muted)
                            .truncate(),
                    )
                    .on_press(move |s: &mut State, tx: &mut Tx| {
                        s.perform(frame, Action::SelectRoom(room_id.clone()), tx)
                    })
            });
        let add_agent =
            (s.model.room_capability().is_some() && session.room_id.is_none()).then(|| {
                let enabled = !s.model.working();
                let open = s.model.session_promote.open;
                let mut btn = row()
                    .key("session-add-agent")
                    .role("button")
                    .label("Add agent")
                    .description(if enabled {
                        "Add another agent to this session"
                    } else {
                        "Stop the current run before adding an agent"
                    })
                    .expanded(open)
                    .focusable(enabled)
                    .press_on_return()
                    .disabled(!enabled)
                    .h(frame.target(28.0))
                    .px(8.0)
                    .center_y()
                    .radius(k.radius.md)
                    .border(1.0, if open { k.c.bg_accent } else { k.c.border_base })
                    .child(
                        text("+ Add agent")
                            .font(k.ty.small_medium)
                            .color(if enabled {
                                k.c.text_base
                            } else {
                                k.c.text_muted
                            }),
                    );
                if enabled {
                    btn = btn
                        .hover_fill(k.c.hover)
                        .focus_ring(2.0, -1.0, k.c.bg_accent)
                        .on_press(move |s: &mut State, tx: &mut Tx| {
                            s.perform(frame, Action::ToggleSessionAddAgent, tx);
                        });
                }
                btn
            });
        let mut header = row()
            .key("session-header")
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
            );
        if let Some(link) = back_link {
            header = header.child(link);
        }
        if let Some(btn) = add_agent {
            header = header.child(btn);
        }
        let header = header
            .child(if frame.chips_in_header() {
                settings::chips(s, frame).max_w(296.0)
            } else {
                row()
                    .gap(6.0)
                    .center_y()
                    .max_w(152.0)
                    .px(8.0)
                    .radius(k.radius.md)
                    .border(1.0, k.c.border_base)
                    .child(
                        icon(&glyphs::FOLDER, 13.0).color(
                            session
                                .project_id
                                .as_deref()
                                .map_or(k.c.icon_muted, |id| derby_theme::project_color(k, id)),
                        ),
                    )
                    .child(
                        text(project.map_or("Isolated", |p| &p.name))
                            .font(k.ty.ui)
                            .color(k.c.text_muted)
                            .truncate(),
                    )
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
                    if reason == "Session closed" {
                        "Reopen"
                    } else {
                        "Retry"
                    },
                    Action::Select(session.id.clone()),
                )),
        );
    }
    let mut body = col()
        .h_full()
        .min_h(0.0)
        .w_full()
        .max_w(derby_theme::COLUMN)
        .gap(14.0);
    if s.model.session_promote.open && !s.model.working() && session.room_id.is_none() {
        body = body.child(room::promote_bar(s, frame));
    }
    body = match conversation::run_view(s, frame) {
        Some(inspector) => body.child(inspector),
        None => body
            .child(conversation::view(
                s,
                frame,
                &session.id,
                project.map_or("Isolated workspace", |p| &p.path),
            ))
            .child(composer::view(s, frame)),
    };
    main.child(
        row()
            .key("session-body")
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .center()
            .px(gutter)
            .pb(gutter)
            .child(body),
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
    layer.extend(new_session::popover(s, frame));
    layer.extend(room::popover(s, frame));
    layer.extend(completion::popover(s, frame));
    work::source::confirmation(s, frame, &mut layer);
    frame.build(s, main_pane(s, frame), layer)
}

/// Creates Derby's embedded iOS Rune view. The `derby-ios` static library exports
/// the C factory symbol for the Swift shell.
#[cfg(target_os = "ios")]
pub fn create_ios_view() -> *mut std::ffi::c_void {
    let app = app();
    let handle = app.handle();
    ios::set_wake({
        let handle = handle.clone();
        move || handle.wake()
    });
    let app = app.init(move || launch::boot(move || handle.wake()));
    rune::ios::view_app(app)
}

pub fn app() -> App<State> {
    let app = App::new(AppSpec {
        fonts: FONTS,
        families: FAMILIES,
        scenes: SCENES,
        poll: Some(|s, now, tx| {
            let visible = tx.window_visible();
            s.model.set_visible(visible);
            #[cfg(not(target_arch = "wasm32"))]
            launch::set_visible(s, visible);
            #[cfg(target_os = "ios")]
            let ios = ios::poll(s);
            let work = work::source::poll(s, now, tx);
            let overview = s.model.poll_overview(now, tx);
            #[cfg(not(target_arch = "wasm32"))]
            if launch::poll(s) {
                return true;
            }
            #[cfg(target_arch = "wasm32")]
            if s.model.poll(tx) {
                return true;
            }
            work || overview || {
                #[cfg(target_os = "ios")]
                {
                    ios
                }
                #[cfg(not(target_os = "ios"))]
                {
                    false
                }
            }
        }),
        ..AppSpec::new("Derby", (1280.0, 800.0), State::default, view)
    });
    let app = app.on_key_capture(|s: &mut State, ev: &rune::KeyEvent, tx: &mut Tx| {
        if !(ev.mods.ctrl || ev.mods.cmd) || ev.mods.shift || ev.mods.alt {
            return false;
        }
        let k = match &ev.key {
            rune::Key::Command(ch) => ch.eq_ignore_ascii_case(&'k'),
            rune::Key::Text(text) => text.eq_ignore_ascii_case("k"),
            _ => false,
        };
        if !k {
            return false;
        }
        #[cfg(not(target_arch = "wasm32"))]
        if launch::screen_showing(s) {
            return false;
        }
        s.open_filter(tx);
        true
    });
    #[cfg(not(target_arch = "wasm32"))]
    let app = app.titlebar(rune::Titlebar::new(48.0));
    app
}
