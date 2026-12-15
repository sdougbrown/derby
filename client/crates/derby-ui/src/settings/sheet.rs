use super::{Field, FormField, Settings};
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
        .focus_ring(2.0, 1.0, self.style.draft)
    }

    fn input(&self, f: &FormField, field: Field) -> El {
        let initial = TextEdit::new(self.form.effective.get(field).unwrap_or_default());
        let edit = self.form.edits.get(&field).unwrap_or(&initial);
        let mut input = TextInput::new(edit)
            .label(&f.label)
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
    let cancel = Button::new("Cancel")
        .variant(ButtonVariant::Ghost)
        .on_press(close)
        .build(k)
        .key("settings-cancel")
        .press_on_return();
    let dirty = form.draft().is_some();
    let actions = row()
        .w_full()
        .gap(8.0)
        .center_y()
        .padding(gutter)
        .child(
            text(if dirty {
                "Unsaved changes"
            } else {
                "No changes"
            })
            .font(k.ty.ui)
            .color(style.current)
            .grow(1.0),
        )
        .child(cancel);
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
