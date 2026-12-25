#[cfg(target_os = "ios")]
use crate::Frame;
use crate::{
    State,
    draft::{AttachmentAction, MessageMode, Recovery, Refusal, Resolution, Status},
    model::{Action, Primary},
};
use derby_theme::ComposerStyle;
use rune::{El, Key, Tx, col, el, icon, row, text};
#[cfg(target_os = "ios")]
use rune_kit_core::{Button, ButtonVariant, Dialog};
use rune_kit_core::{Kit, SegmentedControl, Spinner, TextArea};

#[cfg(target_arch = "wasm32")]
pub(crate) mod web;

impl MessageMode {
    const MODES: [Self; 3] = [Self::Steer, Self::FollowUp, Self::Interrupt];

    fn label(self) -> &'static str {
        match self {
            Self::Steer => "Steer",
            Self::FollowUp => "Follow-up",
            Self::Interrupt => "Interrupt",
        }
    }

    fn description(self) -> &'static str {
        match self {
            Self::Steer => "Guide the current run",
            Self::FollowUp => "Queue a message after this run",
            Self::Interrupt => "Stop the current run and send this message",
        }
    }
}

fn modes(k: &Kit, id: String, mode: MessageMode, target: f32, stacked: bool) -> El {
    let choices = MessageMode::MODES;
    let mut control = SegmentedControl::new(
        &choices.map(MessageMode::label),
        choices.iter().position(|m| *m == mode),
    )
    .label("Message mode")
    .segment_size(100.0, target)
    .on_pick(move |s: &mut State, i, _| {
        if let Some(draft) = s.model.draft_mut(&id)
            && draft.editable()
        {
            draft.mode = choices[i];
        }
    });
    if stacked {
        control = control.width(None);
    }
    for (i, m) in choices.iter().enumerate() {
        control = control.description(i, m.description());
    }
    control.build(k).key("message-mode")
}

pub(super) fn control(
    k: &Kit,
    style: &ComposerStyle,
    key: &str,
    label: &str,
    action: Action,
) -> El {
    row()
        .key(key)
        .role("button")
        .label(label)
        .focusable(true)
        .press_on_return()
        .h(style.target)
        .min_w(style.target)
        .px(8.0)
        .center()
        .radius(k.radius.md)
        .hover_fill(k.c.hover)
        .border(1.0, style.border)
        .child(text(label).font(k.ty.ui_medium).color(k.c.text_base))
        .on_press(move |s: &mut State, tx: &mut Tx| {
            s.model.dispatch(action.clone());
            let _ = tx;
        })
}

struct IconButtonSpec<'a> {
    key: &'a str,
    label: &'a str,
    description: Option<&'a str>,
    glyph: &'static rune::Icon,
    fill: Option<rune::Color>,
    border: bool,
    color: rune::Color,
    enabled: bool,
}

fn icon_control(
    k: &Kit,
    style: &ComposerStyle,
    spec: IconButtonSpec<'_>,
    press: impl Fn(&mut State, &mut Tx) + 'static,
) -> El {
    let mut button = row()
        .key(spec.key)
        .role("button")
        .label(spec.label)
        .focusable(spec.enabled)
        .press_on_return()
        .disabled(!spec.enabled)
        .size(style.target, style.target)
        .center()
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, k.c.bg_accent)
        .child(icon(spec.glyph, 18.0).color(spec.color));
    if let Some(description) = spec.description {
        button = button.description(description);
    }
    if let Some(color) = spec.fill {
        button = button.fill(color);
    } else {
        button = button.hover_fill(k.c.hover);
    }
    if spec.border {
        button = button.border(1.0, style.border);
    }
    if spec.enabled {
        button = button.on_press(press);
    }
    button
}

fn pick_attachment(s: &mut State, tx: &mut Tx, id: String) {
    if s.model.status.is_none() {
        s.model
            .dispatch(Action::Attachment(id, AttachmentAction::Add));
        return;
    }
    #[cfg(target_os = "ios")]
    {
        s.attach_picker = Some(id);
        tx.focus_when_shown("attach-photos", true);
    }
    #[cfg(target_arch = "wasm32")]
    return web::pick(tx, id);
    #[cfg(all(not(target_arch = "wasm32"), not(target_os = "ios")))]
    {
        let host = s.active_host().cloned();
        let options = rune::FileDialogOptions::default()
            .filter("Images", &["png", "jpg", "jpeg", "webp", "gif"]);
        tx.open_files(options, move |s: &mut State, result, _| {
            let Some(model) = s.host_model_mut(host.as_ref()) else {
                return;
            };
            match result {
                Ok(Some(files)) => model.attach(id, files),
                Err(_) => model.notice = Some("Cannot open file picker".into()),
                _ => {}
            }
        });
    }
}

fn paste(s: &mut State, id: &str, content: &rune::ClipboardContent) -> bool {
    if s.model.caps().attachments {
        #[cfg(target_arch = "wasm32")]
        if s.model.status.is_some() && !content.web_files().is_empty() {
            return web::paste(s, id, content);
        }
        #[cfg(not(target_arch = "wasm32"))]
        if s.model.local_files()
            && let Some(source) = crate::paste_file::candidate(content.text())
                .and_then(|c| crate::paste_file::confirm(&c).map(|path| (c, path)))
            && let Some(working_dir) = s
                .model
                .selected()
                .map(|session| std::path::PathBuf::from(&session.working_dir))
            && s.model.draft().is_some_and(|draft| draft.editable())
        {
            match crate::paste_file::land(&working_dir, &source.1) {
                Ok(path) => {
                    let label = crate::paste_file::label(&source.1);
                    let handled = s
                        .model
                        .draft_mut(id)
                        .filter(|draft| draft.editable())
                        .is_some_and(|draft| {
                            draft.attach_file(&label, &path);
                            true
                        });
                    if handled {
                        s.model.edit();
                    }
                    return handled;
                }
                Err(error) => {
                    s.model.notice = Some(format!(
                        "Pasted file was not attached, so the draft keeps its path as text: {error}"
                    ));
                    return false;
                }
            }
        }
    }
    let handled = s
        .model
        .draft_mut(id)
        .filter(|draft| draft.editable())
        .is_some_and(|draft| draft.paste(content.text()));
    if handled {
        s.model.edit();
    }
    handled
}

fn copy(s: &mut State, id: &str) -> Option<rune::ClipboardContent> {
    let draft = s.model.draft_mut(id)?;
    let (start, end) = draft.edit.range();
    if start == end {
        return None;
    }
    Some(rune::ClipboardContent::new(draft.selected_text()))
}

#[cfg(target_os = "ios")]
fn pick_photos(tx: &mut Tx, host: Option<crate::live::HostId>, id: String) {
    let options = rune::PhotoPickerOptions::new()
        .filter(rune::PhotoFilter::Images)
        .selection_limit(std::num::NonZeroUsize::new(10));
    tx.pick_photos(options, move |s: &mut State, result, _| {
        let Some(model) = s.host_model_mut(host.as_ref()) else {
            return;
        };
        match result {
            Ok(Some(handles)) => model.attach(
                id,
                handles
                    .into_iter()
                    .map(crate::live::PickedFile::picked)
                    .collect(),
            ),
            Err(rune::PhotoPickerError::Unsupported) => {
                model.notice = Some("Photo library is unavailable here".into())
            }
            Err(rune::PhotoPickerError::Failed(_)) => {
                model.notice = Some("Cannot open photo library".into())
            }
            Ok(None) => {}
        }
    });
}

#[cfg(target_os = "ios")]
fn pick_files(tx: &mut Tx, host: Option<crate::live::HostId>, id: String) {
    let options =
        rune::FileDialogOptions::default().filter("Images", &["png", "jpg", "jpeg", "webp", "gif"]);
    tx.pick_files(options, move |s: &mut State, result, _| {
        let Some(model) = s.host_model_mut(host.as_ref()) else {
            return;
        };
        match result {
            Ok(Some(handles)) => model.attach(
                id,
                handles
                    .into_iter()
                    .map(crate::live::PickedFile::picked)
                    .collect(),
            ),
            Err(_) => model.notice = Some("Cannot open file picker".into()),
            _ => {}
        }
    });
}

#[cfg(target_os = "ios")]
fn source_button(
    k: &Kit,
    key: &'static str,
    label: &str,
    enabled: bool,
    press: impl Fn(&mut State, &mut Tx) + 'static,
) -> El {
    let button = Button::new(label)
        .variant(ButtonVariant::Ghost)
        .on_press(move |s: &mut State, tx: &mut Tx| press(s, tx))
        .build(k)
        .key(key)
        .press_on_return();
    if enabled {
        button
    } else {
        button.disabled(true)
    }
}

#[cfg(target_os = "ios")]
pub(crate) fn picker_dialog(s: &State, frame: Frame, layer: &mut Vec<El>) {
    let Some(id) = s.attach_picker.clone() else {
        return;
    };
    let k = frame.k;
    let host = s.active_host().cloned();
    let (photo_host, file_host) = (host.clone(), host.clone());
    let (photo_id, file_id) = (id.clone(), id.clone());
    let files = source_button(k, "attach-files", "Files", true, move |s, tx| {
        s.attach_picker = None;
        pick_files(tx, file_host.clone(), file_id.clone());
    });
    let photos = source_button(k, "attach-photos", "Photo library", true, move |s, tx| {
        s.attach_picker = None;
        pick_photos(tx, photo_host.clone(), photo_id.clone());
    });
    let camera_available = crate::ios::available(crate::ios::SourceKind::Camera);
    let camera = source_button(k, "attach-camera", "Camera", camera_available, {
        let id = id.clone();
        move |s, _| {
            s.attach_picker = None;
            if let Err(reason) = crate::ios::request(s, id.clone(), crate::ios::SourceKind::Camera)
            {
                s.model.notice = Some(reason.into());
            }
        }
    });
    let scanner_available = crate::ios::available(crate::ios::SourceKind::Scanner);
    let scanner = source_button(k, "attach-scanner", "Scan document", scanner_available, {
        let id = id.clone();
        move |s, _| {
            s.attach_picker = None;
            if let Err(reason) = crate::ios::request(s, id.clone(), crate::ios::SourceKind::Scanner)
            {
                s.model.notice = Some(reason.into());
            }
        }
    });
    let body = col()
        .key("attach-options")
        .px(16.0)
        .pb(16.0)
        .gap(8.0)
        .child(
            text("Add an image or document to this message.")
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .wrap(),
        )
        .child(photos)
        .child(files)
        .child(camera)
        .child(scanner);
    Dialog::new("attach-dialog", "Add attachment")
        .width(416.0f32.min(frame.width - 24.0))
        .fit()
        .open(true)
        .on_close_tx(move |s: &mut State, tx| {
            s.attach_picker = None;
            tx.focus_when_shown("attach", true);
        })
        .child(body)
        .build(k, layer);
}

fn refusal(reason: &Refusal) -> String {
    match reason {
        Refusal::UnsupportedAttachment => {
            "This model doesn't accept images. Remove them or change model.".into()
        }
        Refusal::SubmissionConflict => {
            "Submission conflict. Check the transcript before sending again.".into()
        }
        Refusal::InvalidParams => "Invalid message. Check the text and attachments.".into(),
        Refusal::Server { code: Some(code) } => match code.as_str() {
            "busy" => "The session is busy. Try again.".into(),
            "session_closed" => "The session is closed.".into(),
            "session_not_found" => "The session no longer exists.".into(),
            _ => format!("Send refused ({code}). Try again."),
        },
        Refusal::Server { code: None } => "Send refused. Try again.".into(),
    }
}

fn navigate(s: &mut State, event: &rune::KeyEvent, tx: &mut Tx, max_rows: usize) -> bool {
    let top = match event.key {
        Key::Up | Key::PageUp => true,
        Key::Down | Key::PageDown => false,
        _ => return false,
    };
    let Some(session) = s.model.selected() else {
        return false;
    };
    let Some(edge) = tx.input_at_visual_edge("input", top) else {
        return false;
    };
    let page = matches!(event.key, Key::PageUp | Key::PageDown);
    if !edge {
        // Rune pages another viewport when the entire draft fits in the editor.
        if page
            && tx
                .input_visual_line("input")
                .is_some_and(|(_, total)| total <= max_rows)
        {
            let id = session.id.clone();
            if let Some(draft) = s.model.draft_mut(&id).filter(|d| d.editable()) {
                draft
                    .edit
                    .set_caret(if top { 0 } else { draft.edit.text.len() });
                return true;
            }
        }
        return false;
    }
    let Some(t) = s.model.transcript(&session.id) else {
        return false;
    };
    let at = t.scroll.get();
    if at.max[1] <= 0.0 {
        return false;
    }
    let key = crate::conversation::scroll_key(&session.id);
    let direction = if top { -1 } else { 1 };
    if page {
        tx.scroll_page(key, direction);
    } else {
        tx.scroll_to_y(key, at.offset[1] + direction as f32 * 40.0);
    }
    true
}

pub fn view(s: &State, frame: crate::Frame) -> El {
    let k = frame.k;
    let stacked = frame.layout != derby_theme::Layout::Wide;
    let style = ComposerStyle::new(k, frame.touch);
    let empty = Default::default();
    let draft = s.model.draft().unwrap_or(&empty);
    let caps = s.model.caps();
    let id = s.model.selected().map_or("", |session| &session.id);
    let send = Action::Send(id.to_owned());
    let submit = send.clone();
    let editor = id.to_owned();
    let mut field_kit = k.clone();
    field_kit.c.text_faint = k.c.text_muted;
    let touch = frame.touch;
    let max_rows = if frame.height < 320.0 {
        1
    } else if frame.height < 500.0 {
        2
    } else {
        6
    };
    let field = TextArea::new(&draft.edit)
        .plain()
        .spans(crate::draft::skill_highlight_spans(
            &draft.edit,
            k.c.bg_accent,
        ))
        .label("Message")
        .description("Shift+Enter or Ctrl+J adds a line. Shift+Tab cycles reasoning while idle.")
        .on_key_preview(|s: &mut State, event, _| {
            if event.mods.ctrl || event.mods.cmd {
                let j = match &event.key {
                    Key::Command(c) => c.eq_ignore_ascii_case(&'j'),
                    Key::Text(text) => text.eq_ignore_ascii_case("j") || text == "\n",
                    _ => false,
                };
                if j {
                    if let Some(id) = s.model.selected().map(|session| session.id.clone()) {
                        if let Some(draft) = s.model.draft_mut(&id)
                            && draft.editable()
                        {
                            draft.edit.insert("\n");
                        }
                        s.model.edit();
                    }
                    return true;
                }
            }
            if event.key != Key::Tab || !event.mods.shift {
                return false;
            }
            crate::settings::cycle(s);
            true
        })
        .placeholder("Message")
        .width(None)
        .auto_grow(1, max_rows)
        .wrap_anywhere()
        .read_only(!draft.editable() || id.is_empty())
        .on_edit_opt(move |s: &mut State| {
            s.model
                .draft_mut(&editor)
                .filter(|d| d.editable())
                .map(|draft| &mut draft.edit)
        })
        .on_change(|s: &mut State, _| s.model.edit())
        .on_submit(move |s: &mut State, _| s.model.dispatch(submit.clone()))
        .on_input_paste({
            let id = id.to_owned();
            move |s: &mut State, content, _| paste(s, &id, content)
        })
        .on_input_copy({
            let id = id.to_owned();
            move |s: &mut State, _, _| copy(s, &id)
        });
    let field = field.build(&field_kit).min_h(style.target).key("message");
    let working = s.model.working();
    let stop = working && !draft.sendable() && !id.is_empty() && caps.interrupt;
    let mode = (working && caps.steer).then_some(draft.mode);
    let primary = s.model.primary() == Some(Primary::Send);
    let label = mode.map_or("Send", MessageMode::label);
    let enabled = draft.sendable();
    let (send_fill, send_border, send_icon) = if primary && enabled {
        match mode {
            None => (Some(derby_theme::yellow()), false, derby_theme::on_yellow()),
            Some(MessageMode::Steer) => (Some(k.c.bg_accent), false, k.c.submit_fg),
            Some(MessageMode::FollowUp | MessageMode::Interrupt) => {
                (Some(k.c.bg_base), true, k.c.text_base)
            }
        }
    } else if enabled {
        (Some(k.c.bg_base), true, k.c.text_base)
    } else {
        (Some(k.c.bg_base), true, k.c.text_muted)
    };
    let button = if stop {
        let stop = Action::Stop(id.to_owned());
        icon_control(
            k,
            &style,
            IconButtonSpec {
                key: "stop",
                label: "Stop",
                description: Some("Stop the current run"),
                glyph: &crate::icons::STOP,
                fill: Some(k.c.bg_base),
                border: true,
                color: k.c.text_base,
                enabled: true,
            },
            move |s, _| s.model.dispatch(stop.clone()),
        )
    } else {
        icon_control(
            k,
            &style,
            IconButtonSpec {
                key: "send",
                label,
                description: Some(mode.map_or("Send a new prompt", MessageMode::description)),
                glyph: &crate::icons::ARROW_UPWARD,
                fill: send_fill,
                border: send_border,
                color: send_icon,
                enabled,
            },
            move |s, _| s.model.dispatch(send.clone()),
        )
    };
    let mut composer = col().w_full();
    if frame.height >= 320.0
        && s.model.blocked.is_none()
        && let Some(label) = s.model.working_label()
    {
        composer = composer.child(
            row()
                .key("composer-working")
                .role("status")
                .label(label)
                .w_full()
                .center_y()
                .gap(6.0)
                .px(8.0)
                .pb(6.0)
                .child(Spinner::new().size(12.0).color(k.c.text_muted).build(k))
                .child(text(label).font(k.ty.ui).color(k.c.text_muted)),
        );
    }
    if let Some(notice) = crate::settings::notice(s, frame) {
        composer = composer.child(notice);
    }
    if !draft.attachments.is_empty() {
        composer = composer.child(crate::tray::view(s, k, &style, id, draft));
    }
    let mut panel = col()
        .key("composer")
        .role("group")
        .label("Composer")
        .w_full()
        .on_key_preview(move |s: &mut State, event, tx: &mut Tx| {
            if crate::completion::key(s, event, tx) {
                return true;
            }
            if !touch && event.mods == rune::Mods::NONE && navigate(s, event, tx, max_rows) {
                return true;
            }
            if event.key != Key::Escape {
                return false;
            }
            if s.model.working()
                && let Some(id) = s.model.selected().map(|session| session.id.clone())
            {
                s.model.dispatch(Action::Stop(id));
                return true;
            }
            tx.focus("transcript", true);
            true
        })
        .fill(style.field)
        .radius(k.radius.lg)
        .border(
            1.0,
            if draft.edit.focused {
                style.focus
            } else {
                style.border
            },
        );
    let banner = |msg: &str, color| {
        text(msg)
            .role("status")
            .label(msg)
            .font(k.ty.ui_medium)
            .wrap()
            .color(color)
            .px(12.0)
            .pt(8.0)
    };
    let mut actions = row().w_full().px(8.0).pb(8.0).gap(8.0).center_y();
    if let Status::Uncertain {
        submission_id,
        resolution,
    } = draft.status()
    {
        let resolve = |key, label, choice| {
            control(
                k,
                &style,
                key,
                label,
                Action::Recover(id.into(), submission_id.clone(), choice),
            )
        };
        let mut actions = actions.child(el().grow(1.0));
        let message = if draft.confirming {
            actions = actions
                .child(resolve("cancel-discard", "Cancel", Recovery::Cancel))
                .child(resolve(
                    "confirm-discard",
                    "Confirm discard",
                    Recovery::Confirm,
                ));
            "Discard this draft? A delivered message won’t be withdrawn."
        } else {
            actions = actions.child(resolve("discard", "Discard", Recovery::Discard));
            match resolution {
                Resolution::Unknown if draft.ready() => {
                    actions = actions.child(resolve("resend", "Resend", Recovery::Resend));
                    "Delivery unknown. Resending may send the message twice."
                }
                Resolution::Unknown => "Delivery unknown. Attachments are unavailable.",
                Resolution::Unconfirmed => "Delivery unknown. Checking delivery.",
                Resolution::SessionMissing => "Delivery unknown. Session not found.",
            }
        };
        return composer.child(
            panel
                .child(banner(message, style.warning))
                .child(field)
                .child(actions),
        );
    }
    if let Status::Refused(reason) = draft.status() {
        panel = panel.child(banner(&refusal(reason), style.refusal));
    }
    #[cfg(target_arch = "wasm32")]
    if let Some(reason) = &draft.attachment_refusal {
        panel = panel.child(banner(reason.message(), style.refusal));
    }
    #[cfg(target_arch = "wasm32")]
    if draft.pending_files > 0 {
        panel = panel.child(banner("Uploading files…", style.busy));
    }
    #[cfg(target_arch = "wasm32")]
    if draft.editable() && !id.is_empty() && !s.shared_files.is_empty() {
        let session = id.to_owned();
        panel = panel.child(
            rune_kit_core::Button::new("Attach shared files")
                .on_press(move |s: &mut State| web::share(s, &session))
                .build(k)
                .key("attach-shared"),
        );
    }
    let has_draft = !draft.edit.text.trim().is_empty() || !draft.attachments.is_empty();
    if let Some(reason) = &draft.disabled
        && !reason.is_empty()
        && draft.editable()
        && has_draft
        && s.model.blocked.is_none()
    {
        panel = panel.child(banner(reason, k.c.text_muted));
    }
    panel = panel.child(field);
    if matches!(draft.status(), Status::Sending) {
        actions = actions.child(
            text("Sending")
                .font(k.ty.ui)
                .color(style.busy)
                .role("status")
                .label("Sending")
                .busy(true),
        );
    } else if !id.is_empty() && caps.attachments {
        let attach_id = id.to_owned();
        actions = actions.child(icon_control(
            k,
            &style,
            IconButtonSpec {
                key: "attach",
                label: "Add attachment",
                description: None,
                glyph: &crate::icons::ATTACH_FILE,
                fill: None,
                border: false,
                color: k.c.text_muted,
                enabled: true,
            },
            move |s, tx| pick_attachment(s, tx, attach_id.clone()),
        ));
    }
    if !id.is_empty() && !frame.chips_in_header() && caps.configure_model {
        actions = actions.child(
            row()
                .shrink()
                .min_w(0.0)
                .gap(4.0)
                .center_y()
                .child(crate::settings::chips(s, frame)),
        );
    }
    let mut picker = None;
    if let Some(mode) = mode
        && draft.editable()
    {
        let built = modes(k, id.into(), mode, style.target, stacked);
        if stacked {
            panel = panel.child(row().w_full().px(8.0).pb(8.0).child(built));
        } else {
            picker = Some(built);
        }
    }
    let mut tail = actions.child(el().grow(1.0));
    if let Some(picker) = picker {
        tail = tail.child(picker);
    }
    let composer = composer.child(panel.child(tail.child(button)));
    #[cfg(target_arch = "wasm32")]
    if s.model.status.is_some() && draft.editable() && !id.is_empty() && caps.attachments {
        let id = id.to_owned();
        return composer
            .on_drop_file_handles(move |s: &mut State, files, _| web::attach(s, &id, files));
    }
    composer
}
