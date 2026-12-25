//! Slash and inline skill completion for the composer.
use crate::draft::Draft;
use crate::{Frame, State, mention};
use derby_theme::PickerStyle;
use rune::{Align, Color, El, HasPopup, Key, KeyEvent, Side, Tx, col, row, text};

const ROWS: usize = 11;

#[derive(Clone, Debug, Default, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub struct Skill {
    pub name: String,
    pub description: String,
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub(crate) struct Completion {
    pub(crate) start: usize,
    pub(crate) word: String,
    pub(crate) selected: usize,
    pub(crate) dismissed: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Word {
    pub(crate) prefix: String,
    pub(crate) start: usize,
    pub(crate) end: usize,
    pub(crate) inline: bool,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Entry {
    pub(crate) name: String,
    pub(crate) usage: String,
    pub(crate) help: String,
}

#[derive(Clone, Debug)]
pub(crate) struct Current {
    pub(crate) word: Word,
    pub(crate) entries: Vec<Entry>,
    pub(crate) selected: usize,
}

fn back_char(text: &str, at: usize) -> Option<(usize, char)> {
    text[..at].char_indices().next_back()
}

pub(crate) fn word(draft: &Draft) -> Option<Word> {
    word_for_edit(&draft.edit)
}

pub(crate) fn word_for_edit(edit: &rune::TextEdit) -> Option<Word> {
    let text = &edit.text;
    let mut cursor = edit.focus.min(text.len());
    while cursor > 0 && !text.is_char_boundary(cursor) {
        cursor -= 1;
    }
    let mut start = cursor;
    while let Some((at, c)) = back_char(text, start) {
        if !mention::is_word(c) {
            break;
        }
        start = at;
    }
    let mut found = None;
    if start > 0
        && let Some(at) = mention::word_start(text, start)
        && at < start
        && text[at..].starts_with('/')
    {
        let mut end = cursor;
        while let Some((at, c)) = text[end..].char_indices().next() {
            if !mention::is_word(c) {
                break;
            }
            end += at + c.len_utf8();
        }
        found = Some(Word {
            prefix: text[at..cursor].to_owned(),
            start: at,
            end,
            inline: at != 0,
        });
    }
    let word = found.or_else(|| {
        if text.starts_with('/') {
            let end = text.find(char::is_whitespace).unwrap_or(text.len());
            Some(Word {
                prefix: text[..end].to_owned(),
                start: 0,
                end,
                inline: false,
            })
        } else {
            None
        }
    })?;
    if word.prefix.is_empty() {
        return None;
    }
    for (range, _) in edit.pills() {
        if (range.start < cursor && cursor < range.end)
            || (range.start < word.end && word.start < range.end)
        {
            return None;
        }
    }
    Some(word)
}

fn entries(skills: &[Skill]) -> Vec<Entry> {
    skills
        .iter()
        .filter(|skill| !skill.name.is_empty())
        .map(|skill| Entry {
            name: format!("/{}", skill.name),
            usage: format!("/{}", skill.name),
            help: skill.description.clone(),
        })
        .collect()
}

pub(crate) fn current(draft: &Draft, skills: &[Skill]) -> Option<Current> {
    current_for_edit(&draft.edit, &draft.completion, skills)
}

pub(crate) fn current_for_edit(
    edit: &rune::TextEdit,
    state: &Completion,
    skills: &[Skill],
) -> Option<Current> {
    let word = word_for_edit(edit)?;
    if (word.inline && word.prefix.chars().count() < 3)
        || (state.dismissed && state.start == word.start)
    {
        return None;
    }
    let mut matched = Vec::new();
    for entry in entries(skills) {
        if entry.name.starts_with(&word.prefix) {
            if !word.inline && entry.name == word.prefix && edit.text != word.prefix {
                return None;
            }
            matched.push(entry);
        }
    }
    if matched.is_empty() {
        return None;
    }
    let selected = if state.start != word.start || state.word != word.prefix {
        0
    } else {
        state.selected.min(matched.len() - 1)
    };
    Some(Current {
        word,
        entries: matched,
        selected,
    })
}

/// Reset dismissal and selection once the draft leaves the slash word it served.
pub(crate) fn sync(draft: &mut Draft) {
    sync_edit(&draft.edit, &mut draft.completion);
}

pub(crate) fn sync_edit(edit: &rune::TextEdit, completion: &mut Completion) {
    if *completion != Completion::default() {
        let keep = word_for_edit(edit)
            .is_some_and(|word| !word.prefix.is_empty() && word.start == completion.start);
        if !keep {
            *completion = Completion::default();
        }
    }
}

pub(crate) fn accept(draft: &mut Draft, word: &Word, name: &str, dismiss: bool) -> bool {
    accept_edit(&mut draft.edit, &mut draft.completion, word, name, dismiss)
}

pub(crate) fn accept_edit(
    edit: &mut rune::TextEdit,
    completion: &mut Completion,
    word: &Word,
    name: &str,
    dismiss: bool,
) -> bool {
    if word.start == 0 && word.end == 0 {
        return false;
    }
    edit.set_selection(word.start, word.end);
    edit.insert(name);
    *completion = if dismiss {
        Completion {
            start: word.start,
            word: word.prefix.clone(),
            selected: 0,
            dismissed: true,
        }
    } else {
        Completion::default()
    };
    true
}

pub(crate) fn option_key(name: &str) -> String {
    format!("completion-option-{name}")
}

fn accept_for(state: &mut State, name: &str, dismiss: bool) -> bool {
    let Some(id) = state.model.selected().map(|session| session.id.clone()) else {
        return false;
    };
    let skills = state.model.skills().to_vec();
    let Some(word) = state.model.draft().and_then(word) else {
        return false;
    };
    let Some(draft) = state.model.draft_mut(&id) else {
        return false;
    };
    if !current(draft, &skills).is_some_and(|cur| cur.entries.iter().any(|e| e.name == name)) {
        return false;
    }
    let ok = accept(draft, &word, name, dismiss);
    if ok {
        state.model.edit();
    }
    ok
}

pub(crate) fn key(s: &mut State, event: &KeyEvent, tx: &mut Tx) -> bool {
    if event.mods.shift || event.mods.cmd || event.mods.ctrl || event.mods.alt {
        return false;
    }
    let Some(cur) = s
        .model
        .draft()
        .and_then(|draft| current(draft, s.model.skills()))
    else {
        return false;
    };
    let Some(id) = s.model.selected().map(|session| session.id.clone()) else {
        return false;
    };
    match event.key {
        Key::Up | Key::Down => {
            let len = cur.entries.len();
            let selected = if event.key == Key::Up {
                (cur.selected + len - 1) % len
            } else {
                (cur.selected + 1) % len
            };
            if let Some(draft) = s.model.draft_mut(&id) {
                draft.completion = Completion {
                    start: cur.word.start,
                    word: cur.word.prefix.clone(),
                    selected,
                    dismissed: false,
                };
            }
            tx.scroll_into_view(option_key(&cur.entries[selected].name));
            true
        }
        Key::Escape => {
            if let Some(draft) = s.model.draft_mut(&id) {
                draft.completion = Completion {
                    start: cur.word.start,
                    word: cur.word.prefix.clone(),
                    selected: cur.selected,
                    dismissed: true,
                };
            }
            true
        }
        Key::Tab => accept_for(s, &cur.entries[cur.selected].name, true),
        Key::Enter if !cur.word.inline && cur.entries[cur.selected].name != cur.word.prefix => {
            accept_for(s, &cur.entries[cur.selected].name, false)
        }
        _ => false,
    }
}

fn accept_for_new_session(state: &mut State, name: &str, dismiss: bool) -> bool {
    let skills = state.model.new_session_skills().to_vec();
    let Some(word) = word_for_edit(&state.model.new_draft.prompt) else {
        return false;
    };
    if !current_for_edit(
        &state.model.new_draft.prompt,
        &state.model.new_draft.completion,
        &skills,
    )
    .is_some_and(|cur| cur.entries.iter().any(|e| e.name == name))
    {
        return false;
    }
    let ok = accept_edit(
        &mut state.model.new_draft.prompt,
        &mut state.model.new_draft.completion,
        &word,
        name,
        dismiss,
    );
    if ok {
        state.model.refresh_new_session_prompt();
    }
    ok
}

pub(crate) fn new_session_key(s: &mut State, event: &KeyEvent, tx: &mut Tx) -> bool {
    if event.mods.shift
        || event.mods.cmd
        || event.mods.ctrl
        || event.mods.alt
        || s.model.mode() != crate::model::Mode::Browse
        || s.menu_anchor.is_some()
        || s.drawer
        || s.model.new_draft.picker_open
        || s.model.new_draft.creating
    {
        return false;
    }
    let cur = current_for_edit(
        &s.model.new_draft.prompt,
        &s.model.new_draft.completion,
        s.model.new_session_skills(),
    );
    let Some(cur) = cur else {
        return false;
    };
    match event.key {
        Key::Up | Key::Down => {
            let len = cur.entries.len();
            let selected = if event.key == Key::Up {
                (cur.selected + len - 1) % len
            } else {
                (cur.selected + 1) % len
            };
            s.model.new_draft.completion = Completion {
                start: cur.word.start,
                word: cur.word.prefix.clone(),
                selected,
                dismissed: false,
            };
            tx.scroll_into_view(option_key(&cur.entries[selected].name));
            true
        }
        Key::Escape => {
            s.model.new_draft.completion = Completion {
                start: cur.word.start,
                word: cur.word.prefix.clone(),
                selected: cur.selected,
                dismissed: true,
            };
            true
        }
        Key::Tab => accept_for_new_session(s, &cur.entries[cur.selected].name, true),
        Key::Enter if !cur.word.inline && cur.entries[cur.selected].name != cur.word.prefix => {
            accept_for_new_session(s, &cur.entries[cur.selected].name, false)
        }
        _ => false,
    }
}

pub(crate) fn popover(s: &State, frame: Frame) -> Option<El> {
    if s.model.mode() != crate::model::Mode::Browse || s.menu_anchor.is_some() || s.drawer {
        return None;
    }
    let new_session = s.model.view() == crate::model::ActiveView::NewSession;
    let (cur, anchor) = if new_session {
        if s.model.new_draft.picker_open || s.model.new_draft.creating {
            return None;
        }
        let cur = current_for_edit(
            &s.model.new_draft.prompt,
            &s.model.new_draft.completion,
            s.model.new_session_skills(),
        )?;
        (cur, "new-session-input")
    } else {
        if s.model
            .settings()
            .is_some_and(crate::settings::Settings::picker_open)
        {
            return None;
        }
        let draft = s.model.draft()?;
        if !draft.editable() {
            return None;
        }
        (current(draft, s.model.skills())?, "message")
    };
    let k = frame.k;
    let style = PickerStyle::new(k, frame.layout);
    let label = "Skills";
    let mut list = col()
        .key("completion-list")
        .role("listbox")
        .label(label)
        .max_h(style.target * 8.0)
        .min_h(0.0)
        .shrink()
        .scroll(Default::default());
    let first = cur.selected.saturating_sub(ROWS - 1);
    for (i, entry) in cur.entries.iter().enumerate().skip(first).take(ROWS) {
        let selected = i == cur.selected;
        let accessible = if entry.help.is_empty() {
            entry.name.clone()
        } else {
            format!("{} — {}", entry.name, entry.help)
        };
        let mut item = row()
            .key(option_key(&entry.name))
            .role("option")
            .label(&accessible)
            .a11y_selected(selected)
            .w_full()
            .h(style.target)
            .center_y()
            .gap(10.0)
            .px(10.0)
            .radius(k.radius.md)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .press_offset(0.0, 1.0)
            .child(
                text(&entry.usage)
                    .font(k.ty.ui_medium)
                    .color(k.c.text_base)
                    .shrink(),
            )
            .child(
                text(&entry.help)
                    .font(k.ty.ui)
                    .color(k.c.text_muted)
                    .truncate()
                    .grow(1.0)
                    .min_w(0.0),
            );
        if selected {
            item = item.fill(style.selected).border(1.0, k.c.bg_accent);
        }
        let name = entry.name.clone();
        item = item.on_press(move |s: &mut State, tx: &mut Tx| {
            let ok = if new_session {
                accept_for_new_session(s, &name, true)
            } else {
                accept_for(s, &name, true)
            };
            if ok {
                tx.focus(anchor, true);
            }
        });
        list = list.child(item);
    }
    Some(
        col()
            .key("completion")
            .role("dialog")
            .label(label)
            .has_popup(HasPopup::Listbox)
            .w((frame.width - 32.0).min(420.0))
            .max_h(frame.height * 0.5)
            .anchored_fit(anchor, Side::Top, Align::Start, 4.0)
            .anchored_in("main")
            .radius(k.radius.lg)
            .fill(k.c.surface_float)
            .border(1.0, k.c.border_base)
            .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
            .px(6.0)
            .pb(6.0)
            .pt(6.0)
            .gap(2.0)
            .child(list),
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use rune::TextEdit;

    fn draft(text: &str) -> Draft {
        let mut d = Draft::default();
        d.edit = TextEdit::new(text);
        d
    }

    fn skills() -> Vec<Skill> {
        vec![
            Skill {
                name: "release-checklist".into(),
                description: "Run the release checklist.".into(),
            },
            Skill {
                name: "force-tags".into(),
                description: "Rewrite the release tags.".into(),
            },
        ]
    }

    #[test]
    fn draft_start_and_inline_words_complete_skills() {
        let d = draft("/rel");
        let cur = current(&d, &skills()).unwrap();
        assert!(!cur.word.inline);
        assert_eq!(cur.entries.len(), 1);
        assert_eq!(cur.entries[0].name, "/release-checklist");

        let d = draft("ask /re");
        let cur = current(&d, &skills()).unwrap();
        assert!(cur.word.inline);
        assert_eq!(cur.word.start, 4);
        assert_eq!(cur.entries.len(), 1);

        assert!(current(&draft("ask /r"), &skills()).is_none());
        let d = draft("ask /r");
        assert!(current(&d, &skills()).is_none());
        let d = draft("ask /rel");
        assert!(current(&d, &skills()).is_some());
    }

    #[test]
    fn exact_name_closes_when_arguments_follow_and_esc_stays_dismissed() {
        let d = draft("/release-checklist fix");
        assert!(current(&d, &skills()).is_none());
        let mut d = draft("/");
        assert!(current(&d, &skills()).is_some());
        d.completion = Completion {
            start: 0,
            word: "/".into(),
            selected: 0,
            dismissed: true,
        };
        assert!(current(&d, &skills()).is_none());
    }

    #[test]
    fn new_session_composer_completes_and_highlights_recognized_skills() {
        let mut s = crate::State::default();
        let (_, load) = crate::SCENES
            .iter()
            .find(|(name, _)| *name == "composer-completion")
            .unwrap();
        load(&mut s);
        s.model.host_skills = vec![Skill {
            name: "saddle-up".into(),
            description: "Prepare the branch for riding.".into(),
        }];
        s.model.dispatch(crate::model::Action::ShowNewSession);
        let mut rt = crate::app()
            .with_state(s)
            .headless_runtime((1280.0, 800.0), rune::Env::new(true, 1.0));
        rt.frame(0.3);
        let (x, y) = rt.find("new-session-input").expect("new-session-input");
        rt.pointer_down(x, y);
        rt.pointer_up(x, y);
        rt.frame(0.3);
        rt.key(KeyEvent::from(Key::Text("/saddle-".into())));
        rt.frame(0.3);
        let tree = rt.accessibility_json().to_string();
        assert!(tree.contains("/saddle-up"), "{tree}");
        assert!(tree.contains("Prepare the branch for riding."), "{tree}");
        rt.key(KeyEvent::from(Key::Tab));
        rt.frame(0.3);
        assert_eq!(rt.state.model.new_draft.prompt.text, "/saddle-up");
        let marks = rt.state.model.new_draft.prompt.marks();
        assert!(
            marks
                .iter()
                .any(|m| m.mark == rune::Mark::Bold && m.start == 0 && m.end == 10),
            "{marks:?}"
        );
        assert!(
            marks
                .iter()
                .any(|m| matches!(m.mark, rune::Mark::Color(_)) && m.start == 0 && m.end == 10),
            "{marks:?}"
        );
    }
}
