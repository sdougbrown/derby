use super::{Field, Picker, Settings, SettingsError, Unavailable};
use crate::{Frame, State};
use derby_theme::PickerStyle;
use rune::Icon;
use rune::{
    Align, AutoComplete, Color, El, HasPopup, Key, KeyEvent, Side, TextEdit, Tx, col, el, icon,
    row, text,
};
use rune_kit_core::TextInput;

const SEARCH: &str = "model-search";
const LIST: &str = "setting-options";

impl Field {
    fn chip(self) -> &'static str {
        match self {
            Self::ChatModel => "model-chip",
            Self::Reasoning => "effort-chip",
        }
    }

    fn display(self, value: &str) -> String {
        let mut label = value.to_owned();
        if self == Self::Reasoning
            && !label.eq_ignore_ascii_case("default")
            && let Some(first) = label.get_mut(..1)
        {
            first.make_ascii_uppercase();
        }
        if self == Self::Reasoning && label.eq_ignore_ascii_case("default") {
            return "Default".into();
        }
        label
    }

    fn icon(self) -> &'static Icon {
        match self {
            Self::ChatModel => &crate::icons::SMART_TOY,
            Self::Reasoning => &crate::icons::PSYCHOLOGY,
        }
    }
}

fn current(s: &mut State) -> Option<&mut Settings> {
    let id = s.model.selected()?.id.clone();
    s.model.settings_mut(&id)
}

fn choose(s: &mut State, field: Field, value: &str) {
    if field == Field::Reasoning && s.model.working() {
        return;
    }
    if let Some(id) = s.model.selected().map(|session| session.id.clone())
        && let Some(form) = s.model.settings_mut(&id)
    {
        form.choose(id.clone(), field, value);
        s.model.submit_settings(&id);
    }
}

pub(crate) fn cycle(s: &mut State) {
    if s.model.working() || !s.model.caps().configure_model {
        return;
    }
    let Some(form) = s.model.settings() else {
        return;
    };
    let levels = form.options(Field::Reasoning);
    if levels.is_empty() {
        return;
    }
    let next = levels
        .iter()
        .position(|v| Some(v.as_str()) == form.effective.reasoning.as_deref())
        .map_or(0, |i| (i + 1) % levels.len());
    let level = levels[next].clone();
    choose(s, Field::Reasoning, &level);
}

// The first contiguous hit beats any scattered one. Break ties by start,
// then span, then catalog name, independent of catalog enumeration order.
pub(crate) fn rank(value: &str, query: &str) -> Option<(bool, usize, usize)> {
    let name = value.to_lowercase();
    if let Some(start) = name.find(query) {
        return Some((false, start, query.len()));
    }
    let mut chars = name.char_indices();
    let mut start = None;
    let mut end = 0;
    for needle in query.chars() {
        (end, _) = chars.find(|&(_, c)| c == needle)?;
        start.get_or_insert(end);
    }
    let start = start?;
    Some((true, start, end - start))
}

impl Picker {
    fn results(&self, form: &Settings) -> Vec<String> {
        let options = form.options(self.field);
        if self.field == Field::Reasoning {
            return options;
        }
        let query = self.search.text.to_lowercase();
        let mut hits = options
            .iter()
            .filter_map(|v| Some((rank(v, &query)?, v.as_str())))
            .collect::<Vec<_>>();
        hits.sort_unstable();
        hits.into_iter().map(|(_, v)| v.to_owned()).collect()
    }
}

fn option(value: &str) -> String {
    format!("setting-option-{value}")
}

fn navigate(s: &mut State, event: &KeyEvent, tx: &mut Tx) -> bool {
    let Some(form) = current(s) else {
        return false;
    };
    let Some(picker) = &form.picker else {
        return false;
    };
    let results = picker.results(form);
    let last = results.len().saturating_sub(1);
    let index = match event.key {
        Key::Up => picker.active.saturating_sub(1),
        Key::Down => (picker.active + 1).min(last),
        Key::Home => 0,
        Key::End => last,
        Key::Enter => {
            if let Some(value) = results.get(picker.active) {
                let field = picker.field;
                choose(s, field, value);
            }
            return true;
        }
        _ => return false,
    };
    if let Some(value) = results.get(index) {
        tx.scroll_into_view(option(value));
        form.picker.as_mut().unwrap().active = index;
    }
    true
}

fn action(frame: Frame, key: &str, label: &str) -> El {
    let k = frame.k;
    let target = frame.layout.target(32.0);
    row()
        .key(key)
        .role("button")
        .label(label)
        .focusable(true)
        .press_on_return()
        .min_w(target)
        .h(target)
        .center()
        .px(8.0)
        .radius(k.radius.md)
        .focus_ring(2.0, -1.0, k.c.bg_accent)
        .hover(k.c.hover)
        .press(k.c.pressed)
        .child(
            text(label)
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .truncate()
                .shrink()
                .min_w(0.0),
        )
}

fn invalid(form: &Settings, field: Field) -> bool {
    matches!(form.error, Some(SettingsError::Field { field: f, .. }) if f == field)
}

fn notice_form(frame: Frame, form: &Settings, working: bool) -> Option<El> {
    let k = frame.k;
    let mut messages = Vec::new();
    if let Some((field, value)) = &form.draft
        && form.field(*field).is_some_and(|f| !f.masked)
    {
        messages.push(format!("Draft: {}", field.display(value)));
    }
    if let Some(reason) = &form.unavailable {
        messages.push(reason.reason().to_owned());
    } else if !working {
        for field in &form.fields {
            if field.field().is_some()
                && let Some(reason) = field.reason()
            {
                messages.push(format!("{}: {reason}", field.label));
            }
        }
        if form.field(Field::Reasoning).is_none() {
            messages.push("Reasoning isn’t available for this session.".into());
        }
    }
    match &form.error {
        Some(SettingsError::RequiresFork { message, reason }) => {
            messages.push(format!("{message} {}", reason.reason()))
        }
        Some(
            SettingsError::Field { message, .. }
            | SettingsError::InvalidForm { message }
            | SettingsError::Wire(message),
        ) => messages.push(message.clone()),
        None => (),
    }
    if messages.is_empty() {
        return None;
    }
    let message = messages.join(" · ");
    let mut line = row()
        .key("settings-notice")
        .w_full()
        .center_y()
        .px(8.0)
        .child(
            col()
                .grow(1.0)
                .min_w(0.0)
                .shrink()
                .max_h(frame.height * 0.15)
                .scroll(Default::default())
                .child(
                    text(&message)
                        .font(k.ty.ui)
                        .color(if form.error.is_some() {
                            k.c.danger.fg
                        } else {
                            k.c.text_muted
                        })
                        .wrap()
                        .role("status")
                        .label(message),
                ),
        );
    if matches!(form.error, Some(SettingsError::Wire(_))) {
        line = line.child(
            action(frame, "settings-retry", "Retry").on_press(|s: &mut State| {
                if let Some(id) = s.model.selected().map(|session| session.id.clone())
                    && let Some(form) = s.model.settings_mut(&id)
                {
                    form.retry(id.clone());
                    s.model.submit_settings(&id);
                }
            }),
        );
    }
    Some(line)
}

fn reasoning_color(k: &rune_kit_core::Kit, value: Option<&str>) -> Color {
    match value.unwrap_or("default").to_ascii_lowercase().as_str() {
        "minimal" | "low" => k.c.bg_accent,
        "medium" | "persistent" => k.c.success.fg,
        "high" => k.c.warning.fg,
        "xhigh" | "max" => k.c.danger.fg,
        _ => k.c.text_muted,
    }
}

pub(crate) fn notice(s: &State, frame: Frame) -> Option<El> {
    let form = s.model.settings()?;
    if !s.model.caps().configure_model
        || s.model.blocked == Some("Session closed")
        || form.picker.is_some()
    {
        return None;
    }
    notice_form(frame, form, s.model.working())
}

pub(crate) fn chips(s: &State, frame: Frame) -> El {
    if !s.model.caps().configure_model {
        return row();
    }
    let form = s.model.settings();
    let working = s.model.working();
    let k = frame.k;
    let target = frame.layout.target(32.0);
    let mut chips = row().gap(4.0).center_y();
    for field in [Field::ChatModel, Field::Reasoning] {
        let reason = match form {
            None => Some(Unavailable::NoSelection.reason().to_owned()),
            Some(_) if field == Field::Reasoning && working => {
                Some("Wait for the run to finish.".to_owned())
            }
            Some(f) => f.reason(field).map(str::to_owned),
        };
        let value = form
            .filter(|f| f.field(field).is_some_and(|def| !def.masked))
            .and_then(|f| f.effective.get(field))
            .filter(|v| !v.is_empty());
        let label = match field {
            Field::ChatModel => value.unwrap_or("Model").to_owned(),
            Field::Reasoning => field.display(value.unwrap_or("default")),
        };
        let accessible = match field {
            Field::ChatModel => format!("Chat model: {label}"),
            Field::Reasoning => format!("Reasoning: {label}"),
        };
        let tint = match field {
            Field::ChatModel => k.c.bg_accent,
            Field::Reasoning => reasoning_color(k, value),
        };
        let mut chip = row()
            .key(field.chip())
            .role("button")
            .label(&accessible)
            .focusable(true)
            .press_on_return()
            .min_w(target)
            .h(target)
            .center()
            .gap(6.0)
            .px(8.0)
            .radius(k.radius.md)
            .focus_ring(2.0, -1.0, k.c.bg_accent)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .child(icon(field.icon(), 14.0).color(tint))
            .child(
                text(&label)
                    .font(k.ty.ui)
                    .color(k.c.text_muted)
                    .truncate()
                    .shrink()
                    .min_w(0.0),
            );
        chip = if let Some(reason) = reason {
            chip.disabled(true).focusable(false).description(reason)
        } else {
            chip.has_popup(HasPopup::Dialog)
                .expanded(
                    form.and_then(|f| f.picker.as_ref())
                        .is_some_and(|p| p.field == field),
                )
                .invalid(form.is_some_and(|f| invalid(f, field)))
                .on_press(move |s: &mut State, tx: &mut Tx| {
                    if field == Field::ChatModel {
                        s.model.refresh_models();
                    }
                    if let Some(form) = current(s) {
                        form.open(field, "");
                        tx.focus_when_shown(
                            if field == Field::ChatModel {
                                SEARCH
                            } else {
                                LIST
                            },
                            true,
                        );
                    }
                })
        };
        chips = chips.child(chip);
    }
    chips
}

fn search(frame: Frame, picker: &Picker, form: &Settings, active: Option<String>) -> El {
    let mut k = frame.k.clone();
    k.c.text_faint = k.c.text_muted;
    k.c.border_focus = k.c.bg_accent;
    let input = TextInput::new(&picker.search)
        .label("Search models")
        .placeholder("Search models")
        .auto_complete(AutoComplete::List)
        .active_descendant(active)
        .invalid(invalid(form, picker.field))
        .width(None)
        .height(frame.layout.target(36.0))
        .text_style(k.ty.ui)
        .on_edit_opt(|s: &mut State| Some(&mut current(s)?.picker.as_mut()?.search))
        .on_change(|s: &mut State, tx| {
            if let Some(picker) = current(s).and_then(|f| f.picker.as_mut()) {
                picker.active = 0;
            }
            tx.scroll_to_instant(LIST, 0.0, 0.0);
        })
        .build(&k)
        .key(SEARCH)
        .role("combobox")
        .label("Search models")
        .controls(LIST)
        .expanded(true)
        .on_key_preview(navigate)
        .grow(1.0)
        .shrink()
        .min_w(0.0);
    let clear = action(frame, "clear-search", "Clear")
        .label("Clear search")
        .on_press(|s: &mut State, tx: &mut Tx| {
            if let Some(picker) = current(s).and_then(|f| f.picker.as_mut()) {
                picker.search = TextEdit::default();
                picker.active = 0;
                tx.scroll_to_instant(LIST, 0.0, 0.0);
                tx.focus(SEARCH, true);
            }
        });
    row().w_full().center_y().gap(4.0).child(input).child(clear)
}

pub(crate) fn popover(s: &State, frame: Frame) -> Option<El> {
    if !s.model.caps().configure_model {
        return None;
    }
    let form = s.model.settings()?;
    let picker = form.picker.as_ref()?;
    let field = picker.field;
    let anchor = field.chip();
    let k = frame.k;
    let style = PickerStyle::new(k, frame.layout);
    let models = field == Field::ChatModel;
    let label = form.field(field).map_or("Options", |f| &f.label);
    let results = picker.results(form);
    let active = results.get(picker.active).map(|value| option(value));
    let mut panel = col()
        .key("setting-picker")
        .role("dialog")
        .label(label)
        .modal(true, |s: &mut State| {
            if let Some(form) = current(s) {
                form.picker = None;
            }
        })
        .focus_return(anchor)
        .w(if models { 360.0 } else { 212.0 })
        .max_h(frame.height * 0.6)
        .anchored_fit(anchor, Side::Top, Align::Start, 4.0)
        .anchored_in("main")
        .radius(k.radius.lg)
        .fill(k.c.surface_float)
        .border(1.0, k.c.border_base)
        .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
        .px(6.0)
        .pb(6.0)
        .pt(1.0)
        .gap(4.0)
        .child(el().w_full().h(1.0).fill(Color::WHITE.alpha(0.12)));
    let mut list = col()
        .key(LIST)
        .w_full()
        .role("listbox")
        .label(label)
        .max_h(style.target * 10.0)
        .min_h(0.0)
        .shrink()
        .scroll(Default::default());
    if models {
        panel = panel.child(search(frame, picker, form, active));
    } else {
        list = list
            .focusable(true)
            .focus_ring(2.0, 1.0, k.c.bg_accent)
            .on_key_preview(navigate);
        if let Some(key) = active {
            list = list.active_descendant(key);
        }
    }
    if results.is_empty() {
        list = list.child(
            text("No matching models")
                .padding(8.0)
                .font(k.ty.ui)
                .color(k.c.text_muted)
                .role("status")
                .label("No matching models"),
        );
    }
    let blocked = form.reason(field).is_some() || (!models && s.model.working());
    for (i, value) in results.into_iter().enumerate() {
        let mut label = field.display(&value);
        if form.effective.get(field) == Some(value.as_str()) {
            label.push_str(" (current)");
        }
        let mut item = row()
            .key(option(&value))
            .role("option")
            .label(&label)
            .a11y_selected(i == picker.active)
            .w_full()
            .h(style.target)
            .center_y()
            .px(10.0)
            .radius(k.radius.md)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .press_offset(0.0, 1.0)
            .child(text(label).font(k.ty.ui).color(k.c.text_base).truncate());
        if i == picker.active {
            item = item.fill(style.selected).border(1.0, k.c.bg_accent);
        }
        let value = value.to_owned();
        if !blocked {
            item = item.on_press(move |s: &mut State| {
                if let Some(picker) = current(s).and_then(|form| form.picker.as_mut()) {
                    picker.active = i;
                    choose(s, field, &value);
                }
            });
        }
        list = list.child(item.disabled(blocked));
    }
    Some(
        panel
            .children(notice_form(frame, form, s.model.working()))
            .child(list),
    )
}
