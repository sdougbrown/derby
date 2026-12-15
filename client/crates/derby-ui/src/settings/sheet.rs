use super::{Field, FormField, Settings, SettingsError, Unavailable};
use crate::{
    Frame, State, menu,
    model::{Action, Mode},
};
use derby_theme::{Layout, PROJECT, SIDEBAR_MIN, SettingsStyle};
use rune::{El, TextEdit, Tx, col, el, icon, row, text};
use rune_kit_core::{
    Button, ButtonVariant, ControlSize, Kit, Select, SelectAppearance, SelectOption, TextInput,
};

fn current(s: &mut State) -> Option<&mut Settings> {
    if s.model.mode() != Mode::Settings {
        return None;
    }
    let id = s.model.selected()?.id.clone();
    s.model.settings_mut(&id)
}

fn close(s: &mut State, _: &mut Tx) {
    if let Some(form) = current(s) {
        form.reset();
    }
    s.model.dispatch(Action::Cancel);
}

struct Sheet<'a> {
    form: &'a Settings,
    style: SettingsStyle,
    k: Kit,
}

impl Sheet<'_> {
    fn error(&self, field: Field) -> Option<&str> {
        match &self.form.error {
            Some(SettingsError::Field {
                field: invalid,
                message,
            }) if *invalid == field => Some(self.form.message(message)),
            _ => None,
        }
    }

    fn select(&self, f: &FormField, field: Field, layer: &mut Vec<El>) -> El {
        let value = self.form.value(field);
        Select::options(
            &f.name,
            f.options
                .iter()
                .map(|v| SelectOption::new(v, f.display(Some(v)))),
        )
        .label(&f.label)
        .current(value)
        .current_label(value.map(|v| f.display(Some(v))))
        .placeholder("Not set")
        .disabled(self.form.locked())
        .invalid(self.error(field).is_some())
        .appearance(SelectAppearance::Field)
        .control_size(ControlSize::Regular)
        .fill()
        .open(self.form.open == Some(field))
        .on_toggle(move |s: &mut State| {
            if let Some(form) = current(s) {
                form.open = (form.open != Some(field)).then_some(field);
            }
        })
        .on_close(|s: &mut State| {
            if let Some(form) = current(s) {
                form.open = None;
            }
        })
        .on_choose(move |s: &mut State, value, _| {
            if let Some(form) = current(s) {
                form.edit(field, value);
            }
        })
        .build(&self.k, layer)
        .press_on_return()
        .invalid(self.error(field).is_some())
        .description(self.error(field).unwrap_or_default())
        .focus_ring(2.0, 1.0, self.style.draft)
    }

    fn input(&self, f: &FormField, field: Field) -> El {
        let initial = TextEdit::new(self.form.effective.get(field).unwrap_or_default());
        let edit = self.form.edits.get(&field).unwrap_or(&initial);
        let mut input = TextInput::new(edit)
            .label(&f.label)
            .disabled(self.form.locked())
            .invalid(self.error(field).is_some())
            .description(self.error(field).unwrap_or_default())
            .on_change(|s: &mut State, _| {
                if let Some(form) = current(s) {
                    form.changed();
                }
            })
            .width(None)
            .height(self.style.target)
            .on_edit_opt(move |s: &mut State| {
                let form = current(s)?;
                Some(form.edits.entry(field).or_insert_with(|| {
                    TextEdit::new(form.effective.get(field).unwrap_or_default())
                }))
            });
        if f.masked {
            input = input.secure();
        }
        input.build(&self.k).key(&f.name)
    }

    fn field(&self, f: &FormField, layer: &mut Vec<El>) -> El {
        let k = &self.k;
        let style = &self.style;
        let mut group = col().w_full().gap(6.0).child(
            text(&f.label)
                .font(k.ty.ui_medium)
                .color(k.c.text_base)
                .wrap(),
        );
        let value = f.field().and_then(|field| self.form.value(field));
        if let Some(reason) = f.reason() {
            return group
                .child(
                    row()
                        .key(&f.name)
                        .label(&f.label)
                        .role("textbox")
                        .disabled(true)
                        .description(reason)
                        .w_full()
                        .h(style.target)
                        .center_y()
                        .px(8.0)
                        .fill(style.control)
                        .radius(k.radius.md)
                        .child(
                            text(f.display(value))
                                .font(k.ty.ui)
                                .color(style.current)
                                .truncate(),
                        ),
                )
                .child(text(reason).font(k.ty.ui).color(style.current).wrap());
        }
        let field = f.field().unwrap();
        let control = if f.kind == "select" && !f.masked {
            self.select(f, field, layer)
        } else {
            self.input(f, field)
        };
        group = group.child(control);
        if let Some(message) = self.error(field) {
            group = group.child(
                text(message)
                    .role("alert")
                    .font(k.ty.ui)
                    .color(style.invalid)
                    .wrap(),
            );
        }
        let effective = self.form.effective.get(field);
        if value != effective {
            group = group
                .child(
                    text(format!("Current: {}", f.display(effective)))
                        .font(k.ty.ui)
                        .color(style.current)
                        .wrap(),
                )
                .child(
                    text(format!("Draft: {}", f.display(value)))
                        .font(k.ty.ui)
                        .color(style.draft)
                        .wrap(),
                );
        }
        group
    }

    fn actions(&self, frame: Frame, id: &str) -> El {
        let k = &self.k;
        let form = self.form;
        let reason = form.reason().map(|message| form.message(message));
        let compact = frame.compact();
        let cancel = Button::new("Cancel")
            .variant(ButtonVariant::Ghost)
            .on_press(close)
            .build(k)
            .key("settings-cancel")
            .press_on_return();
        let session_id = id.to_owned();
        let (bg, fg) = if reason.is_none() {
            (derby_theme::yellow(), derby_theme::on_yellow())
        } else {
            (self.style.control, self.style.current)
        };
        let apply = row()
            .key("settings-apply")
            .role("button")
            .label("Apply")
            .description(reason.unwrap_or_default())
            .disabled(reason.is_some())
            .focusable(true)
            .press_on_return()
            .focus_ring(2.0, 1.0, self.style.draft)
            .radius(k.radius.md)
            .fill(bg)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .center()
            .h(self.style.target)
            .min_w(96.0)
            .child(text("Apply").font(k.ty.ui_medium).color(fg).a11y_hidden())
            .on_press(move |s: &mut State, _: &mut Tx| {
                if let Some(form) = current(s) {
                    form.apply(session_id.clone());
                }
            });
        let mut actions = if compact { col() } else { row().center_y() };
        actions = actions
            .key("settings-actions")
            .w_full()
            .px(frame.layout.gutter())
            .py(12.0)
            .gap(8.0);
        let mut status = col().gap(4.0).min_w(0.0);
        if let Some(SettingsError::RequiresFork { message, .. }) = &form.error {
            status = status.child(
                text(form.message(message))
                    .role("alert")
                    .font(k.ty.ui)
                    .color(self.style.unavailable)
                    .wrap(),
            );
        }
        let invalid = matches!(
            form.error,
            Some(
                SettingsError::Field { .. }
                    | SettingsError::InvalidForm { .. }
                    | SettingsError::Wire(_)
            )
        );
        let warning = matches!(form.error, Some(SettingsError::RequiresFork { .. }))
            || matches!(
                form.unavailable,
                Some(
                    Unavailable::Disconnected
                        | Unavailable::Uncertain(_)
                        | Unavailable::ForkUnverified
                        | Unavailable::Table(_)
                )
            );
        let color = if invalid {
            self.style.invalid
        } else if warning {
            self.style.unavailable
        } else {
            self.style.current
        };
        status = status.child(
            text(reason.unwrap_or("Unsaved changes"))
                .role(if invalid { "alert" } else { "status" })
                .font(k.ty.ui)
                .color(color)
                .wrap(),
        );
        if let Some(SettingsError::Wire(message)) = &form.error
            && form.unavailable.is_some()
        {
            status = status.child(
                text(form.message(message))
                    .role("alert")
                    .font(k.ty.ui)
                    .color(self.style.invalid)
                    .wrap(),
            );
        }
        let status = col()
            .key("settings-status")
            .max_h((frame.height * 0.25).min(132.0))
            .scroll(Default::default())
            .child(status.w_full());
        actions = actions.child(if compact {
            status.w_full()
        } else {
            status.grow(1.0).shrink()
        });
        if let Some(SettingsError::Wire(_)) = &form.error {
            let id = id.to_owned();
            actions = actions.child(
                Button::new("Retry")
                    .variant(ButtonVariant::Neutral)
                    .on_press(move |s: &mut State, _: &mut Tx| {
                        if let Some(form) = current(s) {
                            form.retry(id.clone());
                        }
                    })
                    .build(k)
                    .key("settings-retry")
                    .press_on_return(),
            );
        }
        if compact {
            actions.child(apply.w_full()).child(cancel.w_full())
        } else {
            actions.child(cancel).child(apply)
        }
    }
}

pub(crate) fn sheet(s: &State, frame: Frame, layer: &mut Vec<El>) {
    if s.model.mode() != Mode::Settings {
        return;
    }
    let (Some(form), Some(session)) = (s.model.settings(), s.model.selected()) else {
        return;
    };
    let style = SettingsStyle::new(frame.k, frame.layout);
    let sheet = Sheet {
        form,
        k: style.field_kit(frame.k),
        style,
    };
    let k = &sheet.k;
    let style = &sheet.style;
    let compact = frame.compact();
    let gutter = frame.layout.gutter();
    let sidebar = match frame.layout {
        Layout::Wide => s.pane.shown_width(),
        Layout::Medium => SIDEBAR_MIN,
        Layout::Compact => 0.0,
    };
    let width = (frame.width - sidebar - if compact { 16.0 } else { 32.0 }).min(512.0);
    let project = s
        .model
        .project(session.project_id.as_deref())
        .map_or("Unbound", |p| &p.name);
    let title = "Session settings";
    let header = row()
        .w_full()
        .px(gutter)
        .center_y()
        .h(64.0)
        .child(
            text(title)
                .font(k.text(PROJECT))
                .color(k.c.text_base)
                .grow(1.0),
        )
        .child(
            row()
                .role("button")
                .key("settings-close")
                .label("Close settings")
                .size(style.target, style.target)
                .radius(k.radius.md)
                .center()
                .hover_fill(k.c.hover)
                .focusable(true)
                .press_on_return()
                .focus_ring(2.0, 1.0, style.draft)
                .child(icon(k.glyph.close, 18.0).color(k.c.text_base))
                .on_press(close),
        );
    let mut popups = vec![];
    let body = col()
        .w_full()
        .px(gutter)
        .pb(gutter)
        .gap(12.0 + s.appearance.density.gap())
        .child(
            col()
                .gap(2.0)
                .w_full()
                .child(
                    text(&session.title)
                        .font(k.ty.ui_medium)
                        .color(k.c.text_base)
                        .wrap(),
                )
                .child(text(project).font(k.ty.ui).color(style.current).wrap()),
        )
        .children(form.fields.iter().map(|f| sheet.field(f, &mut popups)));
    let actions = sheet.actions(frame, &session.id);
    let return_to = if compact {
        menu::TRIGGER
    } else {
        &form.return_to
    };
    let panel = col()
        .key("settings")
        .role("dialog")
        .label(title)
        .modal_tx(false, close)
        .on_escape(close)
        .focus_return(return_to)
        .w(width)
        .h(if compact {
            frame.height - 16.0
        } else {
            (frame.height - 32.0).min(480.0)
        })
        .radius(k.radius.lg)
        .fill(style.sheet)
        .border(1.0, k.c.border_base)
        .child(header)
        .child(
            col()
                .key("settings-body")
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .shrink()
                .scroll(Default::default())
                .child(body),
        )
        .child(el().w_full().h(1.0).fill(k.c.border_base))
        .child(actions);
    layer.push(
        frame
            .scrim()
            .child(col().w_full().h_full().pl(sidebar).center().child(panel)),
    );
    layer.extend(popups);
}
