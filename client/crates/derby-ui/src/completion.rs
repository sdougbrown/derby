//! Slash skill and `@mention` completion for single-agent, new-session, and
//! multi-agent composers.
use crate::draft::Draft;
use crate::{Frame, State, mention};
use derby_theme::PickerStyle;
use rune::{Align, Color, El, HasPopup, Key, KeyEvent, Side, Tx, col, icon, row, text};

const ROWS: usize = 11;

#[derive(Clone, Debug, Default, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub struct Skill {
    pub name: String,
    pub description: String,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct AgentOption {
    pub(crate) name: String,
    pub(crate) harness: Option<String>,
    pub(crate) detail: String,
    pub(crate) index: usize,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Trigger {
    Skill,
    Mention,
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
    pub(crate) trigger: Trigger,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct Entry {
    pub(crate) name: String,
    pub(crate) usage: String,
    pub(crate) help: String,
    pub(crate) insert: String,
    pub(crate) harness: Option<String>,
    pub(crate) accent_index: Option<usize>,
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

fn is_mention_char(c: char) -> bool {
    c.is_ascii_alphanumeric() || c == '_' || c == '-'
}

fn inside_inline_code(text: &str, pos: usize) -> bool {
    let mut in_fence = false;
    let mut offset = 0usize;
    for line in text.split_inclusive('\n') {
        let line_end = offset + line.len();
        if crate::room_target::is_fence_delimiter(line) {
            in_fence = !in_fence;
            if pos < line_end {
                return true;
            }
            offset = line_end;
            continue;
        }
        if pos <= line_end {
            if in_fence {
                return true;
            }
            let bytes = line[..pos.saturating_sub(offset).min(line.len())].as_bytes();
            let mut i = 0usize;
            let mut code_ticks: Option<usize> = None;
            while i < bytes.len() {
                if bytes[i] == b'`' {
                    let mut j = i;
                    while j < bytes.len() && bytes[j] == b'`' {
                        j += 1;
                    }
                    let run = j - i;
                    match code_ticks {
                        None => code_ticks = Some(run),
                        Some(open) if open == run => code_ticks = None,
                        Some(_) => {}
                    }
                    i = j;
                } else {
                    i += 1;
                }
            }
            return code_ticks.is_some();
        }
        offset = line_end;
    }
    in_fence
}

pub(crate) fn mention_word_for_edit(edit: &rune::TextEdit) -> Option<Word> {
    let text = &edit.text;
    let mut cursor = edit.focus.min(text.len());
    while cursor > 0 && !text.is_char_boundary(cursor) {
        cursor -= 1;
    }
    if inside_inline_code(text, cursor) {
        return None;
    }
    let mut start = cursor;
    while let Some((at, c)) = back_char(text, start) {
        if !is_mention_char(c) {
            break;
        }
        start = at;
    }
    let (at, ch) = back_char(text, start)?;
    if ch != '@' {
        return None;
    }
    if at > 0
        && let Some((_, prev)) = back_char(text, at)
        && prev.is_ascii_alphanumeric()
    {
        return None;
    }
    let mut end = cursor;
    while let Some((_, c)) = text[end..].char_indices().next() {
        if !is_mention_char(c) {
            break;
        }
        end += c.len_utf8();
    }
    for (range, _) in edit.pills() {
        if (range.start < cursor && cursor < range.end) || (range.start < end && at < range.end) {
            return None;
        }
    }
    Some(Word {
        prefix: text[at..cursor].to_owned(),
        start: at,
        end,
        inline: at != 0,
        trigger: Trigger::Mention,
    })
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
            trigger: Trigger::Skill,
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
                trigger: Trigger::Skill,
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

fn skill_entries(skills: &[Skill]) -> Vec<Entry> {
    skills
        .iter()
        .filter(|skill| !skill.name.is_empty())
        .map(|skill| Entry {
            name: format!("/{}", skill.name),
            usage: format!("/{}", skill.name),
            help: skill.description.clone(),
            insert: format!("/{}", skill.name),
            harness: None,
            accent_index: None,
        })
        .collect()
}

fn mention_entries(agents: &[AgentOption]) -> Vec<Entry> {
    let mut out: Vec<Entry> = agents
        .iter()
        .filter(|agent| !agent.name.trim().is_empty())
        .map(|agent| Entry {
            name: format!("@{}", agent.name),
            usage: format!("@{}", agent.name),
            help: agent.detail.clone(),
            insert: format!("@{} ", agent.name),
            harness: agent.harness.clone(),
            accent_index: Some(agent.index),
        })
        .collect();
    if agents.len() > 1 {
        out.push(Entry {
            name: "@all".into(),
            usage: "@all".into(),
            help: "Send to every agent".into(),
            insert: "@all ".into(),
            harness: None,
            accent_index: None,
        });
    }
    out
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
    for entry in skill_entries(skills) {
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

pub(crate) fn current_for_multi_agent(
    edit: &rune::TextEdit,
    state: &Completion,
    skills: &[Skill],
    agents: &[AgentOption],
) -> Option<Current> {
    if agents.len() > 1
        && let Some(word) = mention_word_for_edit(edit)
    {
        if state.dismissed && state.start == word.start {
            return None;
        }
        let query = word.prefix[1..].to_ascii_lowercase();
        let matched: Vec<Entry> = mention_entries(agents)
            .into_iter()
            .filter(|entry| {
                let name = entry.name[1..].to_ascii_lowercase();
                name.starts_with(&query)
            })
            .collect();
        if !matched.is_empty() {
            // Once an exact mention is followed by trailing text/space, close.
            if matched.len() == 1
                && matched[0].name.eq_ignore_ascii_case(&word.prefix)
                && word.end < edit.text.len()
            {
                return None;
            }
            let selected = if state.start != word.start || state.word != word.prefix {
                0
            } else {
                state.selected.min(matched.len() - 1)
            };
            return Some(Current {
                word,
                entries: matched,
                selected,
            });
        }
    }
    current_for_edit(edit, state, skills)
}

/// Reset dismissal and selection once the draft leaves the trigger word it served.
pub(crate) fn sync(draft: &mut Draft) {
    sync_edit(&draft.edit, &mut draft.completion);
}

pub(crate) fn sync_edit(edit: &rune::TextEdit, completion: &mut Completion) {
    if *completion != Completion::default() {
        let keep = mention_word_for_edit(edit)
            .or_else(|| word_for_edit(edit))
            .is_some_and(|word| !word.prefix.is_empty() && word.start == completion.start);
        if !keep {
            *completion = Completion::default();
        }
    }
}

pub(crate) fn accept(draft: &mut Draft, word: &Word, insert: &str, dismiss: bool) -> bool {
    accept_edit(
        &mut draft.edit,
        &mut draft.completion,
        word,
        insert,
        dismiss,
    )
}

pub(crate) fn accept_edit(
    edit: &mut rune::TextEdit,
    completion: &mut Completion,
    word: &Word,
    insert: &str,
    dismiss: bool,
) -> bool {
    if word.start == 0 && word.end == 0 {
        return false;
    }
    edit.set_selection(word.start, word.end);
    edit.insert(insert);
    *completion = if dismiss && word.trigger == Trigger::Skill {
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
    let Some(insert) = current(draft, &skills)
        .and_then(|cur| cur.entries.into_iter().find(|e| e.name == name))
        .map(|entry| entry.insert)
    else {
        return false;
    };
    let ok = accept(draft, &word, &insert, dismiss);
    if ok {
        state.model.edit();
    }
    ok
}

fn new_session_agents(s: &State) -> Vec<AgentOption> {
    if !s.model.new_session_is_multi_agent() {
        return Vec::new();
    }
    s.model
        .new_draft
        .room
        .heads
        .iter()
        .enumerate()
        .filter_map(|(index, head)| {
            let name = head.name.text.trim();
            if name.is_empty() {
                return None;
            }
            let detail = match head.model.as_deref().filter(|m| !m.is_empty()) {
                Some(model) => format!("{} · {model}", head.harness),
                None => head.harness.clone(),
            };
            Some(AgentOption {
                name: name.to_owned(),
                harness: Some(head.harness.clone()),
                detail,
                index,
            })
        })
        .collect()
}

fn watched_room_agents(s: &State) -> Vec<AgentOption> {
    let Some(watched) = s.model.watched_room() else {
        return Vec::new();
    };
    watched
        .detail
        .heads
        .iter()
        .enumerate()
        .map(|(index, head)| {
            let status = match head.status {
                derby_wire::derby::RoomHeadStatus::Idle => "idle",
                derby_wire::derby::RoomHeadStatus::Working => "working",
                derby_wire::derby::RoomHeadStatus::Waiting => "waiting",
                derby_wire::derby::RoomHeadStatus::Errored => "errored",
            };
            let detail = match head.model.as_deref().filter(|m| !m.is_empty()) {
                Some(model) => format!("{model} · {status}"),
                None => format!("{} · {status}", head.harness),
            };
            AgentOption {
                name: head.name.to_string(),
                harness: Some(head.harness.to_string()),
                detail,
                index,
            }
        })
        .collect()
}

fn dispatch_key(
    s: &mut State,
    event: &KeyEvent,
    cur: &Current,
    tx: &mut Tx,
    set_completion: impl FnOnce(&mut State, Completion),
    accept: impl FnOnce(&mut State, &str, bool) -> bool,
) -> bool {
    match event.key {
        Key::Up | Key::Down => {
            let len = cur.entries.len();
            let selected = if event.key == Key::Up {
                (cur.selected + len - 1) % len
            } else {
                (cur.selected + 1) % len
            };
            set_completion(
                s,
                Completion {
                    start: cur.word.start,
                    word: cur.word.prefix.clone(),
                    selected,
                    dismissed: false,
                },
            );
            tx.scroll_into_view(option_key(&cur.entries[selected].name));
            true
        }
        Key::Escape => {
            set_completion(
                s,
                Completion {
                    start: cur.word.start,
                    word: cur.word.prefix.clone(),
                    selected: cur.selected,
                    dismissed: true,
                },
            );
            true
        }
        Key::Tab => accept(s, &cur.entries[cur.selected].name, true),
        Key::Enter
            if cur.word.trigger == Trigger::Mention
                && !cur.entries[cur.selected]
                    .name
                    .eq_ignore_ascii_case(&cur.word.prefix) =>
        {
            accept(s, &cur.entries[cur.selected].name, false)
        }
        Key::Enter
            if cur.word.trigger == Trigger::Skill
                && !cur.word.inline
                && cur.entries[cur.selected].name != cur.word.prefix =>
        {
            accept(s, &cur.entries[cur.selected].name, false)
        }
        _ => false,
    }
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
    dispatch_key(
        s,
        event,
        &cur,
        tx,
        move |s, completion| {
            if let Some(draft) = s.model.draft_mut(&id) {
                draft.completion = completion;
            }
        },
        accept_for,
    )
}

fn accept_for_new_session(state: &mut State, name: &str, dismiss: bool) -> bool {
    let skills = state.model.new_session_skills().to_vec();
    let agents = new_session_agents(state);
    let Some(cur) = current_for_multi_agent(
        &state.model.new_draft.prompt,
        &state.model.new_draft.completion,
        &skills,
        &agents,
    ) else {
        return false;
    };
    let Some(entry) = cur.entries.iter().find(|e| e.name == name) else {
        return false;
    };
    let ok = accept_edit(
        &mut state.model.new_draft.prompt,
        &mut state.model.new_draft.completion,
        &cur.word,
        &entry.insert,
        dismiss,
    );
    if ok {
        if cur.word.trigger == Trigger::Mention {
            state
                .model
                .new_draft
                .room
                .skipped_mentions
                .remove(&entry.name[1..].to_ascii_lowercase());
        }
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
    let agents = new_session_agents(s);
    let Some(cur) = current_for_multi_agent(
        &s.model.new_draft.prompt,
        &s.model.new_draft.completion,
        s.model.new_session_skills(),
        &agents,
    ) else {
        return false;
    };
    dispatch_key(
        s,
        event,
        &cur,
        tx,
        |s, completion| s.model.new_draft.completion = completion,
        accept_for_new_session,
    )
}

fn accept_for_room(state: &mut State, name: &str, dismiss: bool) -> bool {
    let Some(room_id) = state.model.selected_room_id().map(str::to_owned) else {
        return false;
    };
    let skills = state.model.room_skills().to_vec();
    let agents = watched_room_agents(state);
    let cur = {
        let Some(entry) = state.model.room_draft(&room_id) else {
            return false;
        };
        current_for_multi_agent(&entry.draft.edit, &entry.draft.completion, &skills, &agents)
    };
    let Some(cur) = cur else {
        return false;
    };
    let Some(option) = cur.entries.iter().find(|e| e.name == name) else {
        return false;
    };
    let ok = {
        let entry = state.model.room_draft_mut(&room_id);
        let accepted = accept(&mut entry.draft, &cur.word, &option.insert, dismiss);
        if accepted && cur.word.trigger == Trigger::Mention {
            entry
                .skipped_mentions
                .remove(&option.name[1..].to_ascii_lowercase());
        }
        accepted
    };
    if ok {
        state.model.refresh_room_draft(&room_id);
    }
    ok
}

pub(crate) fn room_key(s: &mut State, event: &KeyEvent, tx: &mut Tx) -> bool {
    if event.mods.shift
        || event.mods.cmd
        || event.mods.ctrl
        || event.mods.alt
        || s.model.mode() != crate::model::Mode::Browse
        || s.menu_anchor.is_some()
        || s.drawer
        || s.model.new_draft.picker_open
        || s.model.room_view.agents_open
        || s.model.room_view.compact_targets_open
    {
        return false;
    }
    let Some(room_id) = s.model.selected_room_id().map(str::to_owned) else {
        return false;
    };
    let agents = watched_room_agents(s);
    let Some(cur) = s.model.room_draft(&room_id).and_then(|entry| {
        if entry.sending {
            return None;
        }
        current_for_multi_agent(
            &entry.draft.edit,
            &entry.draft.completion,
            s.model.room_skills(),
            &agents,
        )
    }) else {
        return false;
    };
    dispatch_key(
        s,
        event,
        &cur,
        tx,
        move |s, completion| {
            s.model.room_draft_mut(&room_id).draft.completion = completion;
        },
        accept_for_room,
    )
}

#[derive(Clone, Copy)]
enum PopoverTarget {
    Session,
    NewSession,
    Room,
}

pub(crate) fn popover(s: &State, frame: Frame) -> Option<El> {
    if s.model.mode() != crate::model::Mode::Browse || s.menu_anchor.is_some() || s.drawer {
        return None;
    }
    let (cur, anchor, target) = match s.model.view() {
        crate::model::ActiveView::NewSession => {
            if s.model.new_draft.picker_open
                || s.model.new_draft.creating
                || !s.model.new_draft.prompt.focused
            {
                return None;
            }
            let agents = new_session_agents(s);
            let cur = current_for_multi_agent(
                &s.model.new_draft.prompt,
                &s.model.new_draft.completion,
                s.model.new_session_skills(),
                &agents,
            )?;
            (cur, "new-session-input", PopoverTarget::NewSession)
        }
        crate::model::ActiveView::Room => {
            if s.model.new_draft.picker_open
                || s.model.room_view.add_open
                || s.model.room_view.agents_open
                || s.model.room_view.compact_targets_open
            {
                return None;
            }
            let room_id = s.model.selected_room_id()?;
            let entry = s.model.room_draft(room_id)?;
            if entry.sending || !entry.draft.edit.focused {
                return None;
            }
            let agents = watched_room_agents(s);
            let cur = current_for_multi_agent(
                &entry.draft.edit,
                &entry.draft.completion,
                s.model.room_skills(),
                &agents,
            )?;
            (cur, "room-input", PopoverTarget::Room)
        }
        crate::model::ActiveView::Session => {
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
            (
                current(draft, s.model.skills())?,
                "message",
                PopoverTarget::Session,
            )
        }
        _ => return None,
    };
    let k = frame.k;
    let style = PickerStyle::new(k, frame.layout);
    let label = match cur.word.trigger {
        Trigger::Skill => "Skills",
        Trigger::Mention => "Agents",
    };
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
        let usage_color = match entry.accent_index {
            Some(idx) => derby_theme::participant_color_at(k, idx),
            None => k.c.text_base,
        };
        let mut item = row()
            .key(option_key(&entry.name))
            .role("option")
            .label(&accessible)
            .a11y_selected(selected)
            .w_full()
            .h(style.target)
            .center_y()
            .gap(8.0)
            .px(10.0)
            .radius(k.radius.md)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .press_offset(0.0, 1.0);
        if let Some(harness) = entry.harness.as_deref() {
            item = item.child(
                icon(crate::icons::harness_icon(harness), 14.0)
                    .color(if selected {
                        k.c.text_base
                    } else {
                        k.c.text_muted
                    })
                    .a11y_hidden(),
            );
        }
        item = item
            .child(
                text(&entry.usage)
                    .font(k.ty.ui_medium)
                    .color(usage_color)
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
            let ok = match target {
                PopoverTarget::NewSession => accept_for_new_session(s, &name, true),
                PopoverTarget::Room => accept_for_room(s, &name, true),
                PopoverTarget::Session => accept_for(s, &name, true),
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
        let d = draft("ask /rel");
        assert!(current(&d, &skills()).is_some());
    }

    #[test]
    fn bare_at_completes_multi_agent_mentions() {
        let agents = vec![
            AgentOption {
                name: "poo".into(),
                harness: Some("poo".into()),
                detail: "poo · idle".into(),
                index: 0,
            },
            AgentOption {
                name: "codex".into(),
                harness: Some("codex".into()),
                detail: "codex · working".into(),
                index: 1,
            },
        ];
        let edit = TextEdit::new("@");
        let cur = current_for_multi_agent(&edit, &Completion::default(), &skills(), &agents)
            .expect("bare @ should open mention completion");
        assert_eq!(cur.word.trigger, Trigger::Mention);
        assert_eq!(cur.entries.len(), 3); // @poo, @codex, @all

        let edit = TextEdit::new("ask @co");
        let cur = current_for_multi_agent(&edit, &Completion::default(), &skills(), &agents)
            .expect("@co should match @codex");
        assert_eq!(cur.entries.len(), 1);
        assert_eq!(cur.entries[0].name, "@codex");
        assert_eq!(cur.entries[0].insert, "@codex ");

        // Inside inline code, @ does not trigger completion.
        let code = TextEdit::new("run `@co");
        assert!(
            current_for_multi_agent(&code, &Completion::default(), &skills(), &agents).is_none()
        );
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
        assert_eq!(marks, &[rune::MarkRange::new(0..10, rune::Mark::Bold)]);
        let accent = derby_theme::Accent::Cobalt.color(true);
        let spans = crate::draft::skill_highlight_spans(&rt.state.model.new_draft.prompt, accent);
        assert_eq!(spans, vec![rune::Span::new(0, 10).color(accent)]);
    }
}
