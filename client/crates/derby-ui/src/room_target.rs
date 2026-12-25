//! Target resolution, `@mention` auto-retargeting, keyboard cycling, delivery
//! previews, and inline highlight spans for multi-agent sessions.

use crate::chat_room::{ParticipantChip, ParticipantStatus};
use crate::completion::Skill;
use rune::{Color, Mark, MarkRange, Span, TextEdit};
use rune_kit_core::Kit;
use std::collections::BTreeSet;
use std::ops::Range;

/// Persisted target choice from clicking a chip or cycling with `Alt+Up/Down`.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub enum RoomTarget {
    #[default]
    All,
    Agent(String),
}

/// What a matched `@mention` token in the draft points to.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum MentionKind {
    All,
    Agent { index: usize, name: String },
}

/// One recognized `@mention` byte span in a draft.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct MentionSpan {
    pub start: usize,
    pub end: usize,
    pub key: String,
    pub kind: MentionKind,
}

/// The computed recipient set for the current draft (never mutates the persisted target).
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum EffectiveTarget {
    All,
    Agents(Vec<String>),
}

/// Per-agent delivery outcome when sending into a multi-agent session.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum DeliveryKind {
    Start,
    Steer,
    FollowUp,
}

/// Adaptive primary composer button verb.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ActionVerb {
    Send,
    Steer,
    FollowUp,
    Stop,
    StopAll,
}

impl ActionVerb {
    pub fn label(self) -> &'static str {
        match self {
            Self::Send => "Send",
            Self::Steer => "Steer",
            Self::FollowUp => "Follow-up",
            Self::Stop => "Stop",
            Self::StopAll => "Stop all",
        }
    }

    /// Resolve `(fill, bordered, foreground)` for the primary submit button so
    /// single-agent and multi-agent composers share one color mapping.
    pub fn button_style(
        self,
        k: &Kit,
        enabled: bool,
        primary_is_send: bool,
    ) -> (Option<Color>, bool, Color) {
        if !enabled {
            (Some(k.c.bg_base), true, k.c.text_muted)
        } else if primary_is_send && self == Self::Send {
            (Some(derby_theme::yellow()), false, derby_theme::on_yellow())
        } else if primary_is_send && self == Self::Steer {
            (Some(k.c.bg_accent), false, k.c.submit_fg)
        } else {
            (Some(k.c.bg_base), true, k.c.text_base)
        }
    }
}

/// Composer button, placeholder, and footer hint state.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ComposerPresentation {
    pub effective: EffectiveTarget,
    pub verb: ActionVerb,
    pub placeholder: String,
    pub footer_hint: Option<String>,
    /// Explicit recipient names to pass to `derby/room.send`.
    pub explicit_targets: Vec<String>,
    /// When `verb` is `Stop`, the single agent to abort; `None` means abort all.
    pub stop_head: Option<String>,
    /// Whether the draft has real content beyond bare active `@mentions`.
    pub has_content: bool,
}

/// Pick a unique harness-based agent name (`codex`, `codex-2`, `poo`, ...).
pub fn unique_agent_name(existing: &[String], harness: &str) -> String {
    let base = harness.trim();
    let base = if base.is_empty() { "agent" } else { base };
    let used = |candidate: &str| {
        existing
            .iter()
            .any(|name| name.trim().eq_ignore_ascii_case(candidate))
    };
    if !used(base) {
        return base.to_owned();
    }
    let mut n = 2usize;
    while used(&format!("{base}-{n}")) {
        n += 1;
    }
    format!("{base}-{n}")
}

/// Whether `current` looks like a default name generated for `harness` (`harness` or `harness-N`).
pub fn is_default_harness_name(current: &str, harness: &str) -> bool {
    let trimmed = current.trim();
    if trimmed.is_empty() {
        return true;
    }
    if trimmed.eq_ignore_ascii_case(harness) {
        return true;
    }
    let prefix = format!("{harness}-");
    trimmed
        .strip_prefix(&prefix)
        .or_else(|| {
            trimmed
                .to_ascii_lowercase()
                .strip_prefix(&prefix.to_ascii_lowercase())
                .map(|rest| &trimmed[trimmed.len() - rest.len()..])
        })
        .is_some_and(|suffix| !suffix.is_empty() && suffix.bytes().all(|b| b.is_ascii_digit()))
}

/// Normalize a persisted target against the current roster. When a previously
/// targeted agent disappears, fall back to the first remaining agent, never `All`.
pub fn reconcile_target(target: &RoomTarget, agent_names: &[String]) -> RoomTarget {
    match target {
        RoomTarget::All => RoomTarget::All,
        RoomTarget::Agent(name) => {
            if let Some(found) = agent_names
                .iter()
                .find(|candidate| candidate.eq_ignore_ascii_case(name))
            {
                RoomTarget::Agent(found.clone())
            } else if let Some(first) = agent_names.first() {
                RoomTarget::Agent(first.clone())
            } else {
                RoomTarget::All
            }
        }
    }
}

/// Cycle the persisted target across `All` -> each agent in visual order.
pub fn cycle_target(current: &RoomTarget, agent_names: &[String], forward: bool) -> RoomTarget {
    if agent_names.len() <= 1 {
        return agent_names
            .first()
            .cloned()
            .map(RoomTarget::Agent)
            .unwrap_or(RoomTarget::All);
    }
    let total = agent_names.len() + 1;
    let index = match current {
        RoomTarget::All => 0,
        RoomTarget::Agent(name) => agent_names
            .iter()
            .position(|candidate| candidate.eq_ignore_ascii_case(name))
            .map_or(0, |pos| pos + 1),
    };
    let next = if forward {
        (index + 1) % total
    } else {
        (index + total - 1) % total
    };
    if next == 0 {
        RoomTarget::All
    } else {
        RoomTarget::Agent(agent_names[next - 1].clone())
    }
}

/// Whether a character is valid inside an `@mention` token.
pub(crate) fn is_mention_char(c: char) -> bool {
    c.is_ascii_alphanumeric() || c == '_' || c == '-'
}

/// Whether a line is a fenced code block delimiter (starts with 3+ backticks
/// with no matching closing run on the same line).
pub(crate) fn is_fence_delimiter(line: &str) -> bool {
    let trimmed = line.trim_start();
    let ticks = trimmed.bytes().take_while(|&b| b == b'`').count();
    if ticks < 3 {
        return false;
    }
    let rest = &trimmed[ticks..];
    !rest.contains('`')
}

struct CodeSpan {
    range: Range<usize>,
    is_fence: bool,
    open_at_end: bool,
}

struct CodeSpans {
    ranges: Vec<CodeSpan>,
    ends_in_fence: bool,
}

fn scan_code_spans(text: &str) -> CodeSpans {
    let mut ranges = Vec::new();
    let mut in_fence = false;
    let mut offset = 0usize;
    for line in text.split_inclusive('\n') {
        let line_end = offset + line.len();
        if is_fence_delimiter(line) {
            in_fence = !in_fence;
            ranges.push(CodeSpan {
                range: offset..line_end,
                is_fence: true,
                open_at_end: in_fence,
            });
            offset = line_end;
            continue;
        }
        if in_fence {
            ranges.push(CodeSpan {
                range: offset..line_end,
                is_fence: true,
                open_at_end: true,
            });
            offset = line_end;
            continue;
        }
        let bytes = line.as_bytes();
        let mut i = 0usize;
        let mut open: Option<(usize, usize)> = None;
        while i < bytes.len() {
            if bytes[i] == b'`' {
                let mut j = i;
                while j < bytes.len() && bytes[j] == b'`' {
                    j += 1;
                }
                let run = j - i;
                match open {
                    None => open = Some((i, run)),
                    Some((start, open_run)) if open_run == run => {
                        ranges.push(CodeSpan {
                            range: (offset + start)..(offset + j),
                            is_fence: false,
                            open_at_end: false,
                        });
                        open = None;
                    }
                    Some(_) => {}
                }
                i = j;
            } else {
                i += 1;
            }
        }
        if let Some((start, _)) = open {
            let end = if line.ends_with('\n') {
                line_end - 1
            } else {
                line_end
            };
            ranges.push(CodeSpan {
                range: (offset + start)..end,
                is_fence: false,
                open_at_end: true,
            });
        }
        offset = line_end;
    }
    CodeSpans {
        ranges,
        ends_in_fence: in_fence,
    }
}

/// Whether byte position `pos` falls inside a fenced code block or inline code
/// span, using the same scanner as [`find_mentions`].
pub(crate) fn in_code_span_or_fence(text: &str, pos: usize) -> bool {
    let spans = scan_code_spans(text);
    if pos == text.len() && spans.ends_in_fence {
        return true;
    }
    spans.ranges.iter().any(|span| {
        if span.is_fence {
            (span.range.start <= pos && pos < span.range.end)
                || (span.open_at_end && pos == span.range.end)
        } else {
            span.range.start < pos
                && (pos < span.range.end || (span.open_at_end && pos == span.range.end))
        }
    })
}

/// Parse complete `@name` mentions (and optionally `@all`) outside fenced code
/// blocks, inline backtick spans, and pill ranges.
pub(crate) fn find_mentions_for_names(
    text: &str,
    names: &[String],
    pills: &[Range<usize>],
    include_all: bool,
) -> Vec<MentionSpan> {
    if names.is_empty() || text.is_empty() {
        return Vec::new();
    }
    let spans = scan_code_spans(text);
    let mut out = Vec::new();
    let bytes = text.as_bytes();
    let mut i = 0usize;
    while i < bytes.len() {
        if bytes[i] == b'@' {
            let in_code = spans
                .ranges
                .iter()
                .any(|span| span.range.start <= i && i < span.range.end);
            let prev_ok = i == 0 || !bytes[i - 1].is_ascii_alphanumeric();
            if !in_code && prev_ok {
                let mut j = i + 1;
                while j < bytes.len() && is_mention_char(bytes[j] as char) {
                    j += 1;
                }
                if j > i + 1 {
                    let start = i;
                    let end = j;
                    let overlaps_pill = pills
                        .iter()
                        .any(|pill| pill.start < end && start < pill.end);
                    let overlaps_code = spans
                        .ranges
                        .iter()
                        .any(|span| span.range.start < end && start < span.range.end);
                    if !overlaps_pill && !overlaps_code {
                        let token = &text[i + 1..j];
                        let key = token.to_ascii_lowercase();
                        if include_all && key == "all" {
                            out.push(MentionSpan {
                                start,
                                end,
                                key,
                                kind: MentionKind::All,
                            });
                        } else if let Some((index, name)) = names
                            .iter()
                            .enumerate()
                            .find(|(_, candidate)| candidate.eq_ignore_ascii_case(token))
                        {
                            out.push(MentionSpan {
                                start,
                                end,
                                key,
                                kind: MentionKind::Agent {
                                    index,
                                    name: name.clone(),
                                },
                            });
                        }
                    }
                    i = j;
                    continue;
                }
            }
        }
        i += 1;
    }
    out
}

/// Parse complete `@agent` and `@all` mentions outside fenced code blocks,
/// inline backtick spans (of any run length), and pill ranges.
pub fn find_mentions(
    text: &str,
    agent_names: &[String],
    pills: &[Range<usize>],
) -> Vec<MentionSpan> {
    if agent_names.len() <= 1 {
        return Vec::new();
    }
    find_mentions_for_names(text, agent_names, pills, true)
}

/// Remove entries from `skipped_mentions` that are no longer present in the draft.
pub fn prune_skipped_mentions(
    text: &str,
    agent_names: &[String],
    pills: &[Range<usize>],
    skipped: &mut BTreeSet<String>,
) {
    if skipped.is_empty() {
        return;
    }
    let present: BTreeSet<String> = find_mentions(text, agent_names, pills)
        .into_iter()
        .map(|span| span.key)
        .collect();
    skipped.retain(|key| present.contains(key));
}

/// Mark every `@mention` in the draft as skipped so an explicit chip click or
/// `Alt+Up/Down` overrides typed mentions.
pub fn skip_current_mentions(
    text: &str,
    agent_names: &[String],
    pills: &[Range<usize>],
    skipped: &mut BTreeSet<String>,
) {
    skipped.clear();
    for span in find_mentions(text, agent_names, pills) {
        skipped.insert(span.key);
    }
}

/// Return active (non-skipped) `@mention` spans in `text`.
pub fn active_mentions(
    text: &str,
    agent_names: &[String],
    pills: &[Range<usize>],
    skipped: &BTreeSet<String>,
) -> Vec<MentionSpan> {
    find_mentions(text, agent_names, pills)
        .into_iter()
        .filter(|span| !skipped.contains(&span.key))
        .collect()
}

/// Compute effective targets without mutating the persisted target selection.
pub fn effective_target(
    text: &str,
    agent_names: &[String],
    pills: &[Range<usize>],
    persisted: &RoomTarget,
    skipped: &BTreeSet<String>,
) -> EffectiveTarget {
    if agent_names.len() <= 1 {
        return match agent_names.first() {
            Some(name) => EffectiveTarget::Agents(vec![name.clone()]),
            None => EffectiveTarget::All,
        };
    }
    let mentions = active_mentions(text, agent_names, pills, skipped);
    if !mentions.is_empty() {
        if mentions.iter().any(|span| span.kind == MentionKind::All) {
            return EffectiveTarget::All;
        }
        let mut names = Vec::new();
        for span in mentions {
            if let MentionKind::Agent { name, .. } = span.kind
                && !names.contains(&name)
            {
                names.push(name);
            }
        }
        if !names.is_empty() {
            return EffectiveTarget::Agents(names);
        }
    }
    match reconcile_target(persisted, agent_names) {
        RoomTarget::All => EffectiveTarget::All,
        RoomTarget::Agent(name) => EffectiveTarget::Agents(vec![name]),
    }
}

/// Whether the draft has non-empty content after stripping active `@mentions`.
pub fn has_message_content(
    text: &str,
    agent_names: &[String],
    pills: &[Range<usize>],
    skipped: &BTreeSet<String>,
) -> bool {
    let trimmed = text.trim();
    if trimmed.is_empty() {
        return false;
    }
    if agent_names.len() <= 1 {
        return true;
    }
    let mentions = active_mentions(text, agent_names, pills, skipped);
    if mentions.is_empty() {
        return true;
    }
    let mut remainder = String::with_capacity(text.len());
    let mut cursor = 0usize;
    for span in mentions {
        if span.start > cursor {
            remainder.push_str(&text[cursor..span.start]);
        }
        cursor = span.end.max(cursor);
    }
    if cursor < text.len() {
        remainder.push_str(&text[cursor..]);
    }
    !remainder.trim().is_empty()
}

/// Apply theme-neutral bold marks to recognized `/skill` mentions and active
/// `@agent` mentions in `edit`, preserving inline pills.
pub fn apply_room_marks(
    edit: &mut TextEdit,
    skills: &[Skill],
    agent_names: &[String],
    skipped: &BTreeSet<String>,
) {
    let pills: Vec<(Range<usize>, String)> = edit
        .pills()
        .map(|(range, id)| (range, id.to_owned()))
        .collect();
    let pill_ranges: Vec<Range<usize>> = pills.iter().map(|(r, _)| r.clone()).collect();
    let mut marks: Vec<MarkRange> = pills
        .iter()
        .map(|(range, id)| MarkRange::new(range.clone(), Mark::Pill(id.clone())))
        .collect();
    let skill_names: Vec<String> = skills
        .iter()
        .filter(|skill| !skill.name.is_empty())
        .map(|skill| skill.name.clone())
        .collect();
    for (start, end) in crate::mention::find(&edit.text, &skill_names) {
        if !pill_ranges
            .iter()
            .any(|pill| pill.start < end && start < pill.end)
        {
            marks.push(MarkRange::new(start..end, Mark::Bold));
        }
    }
    for span in active_mentions(&edit.text, agent_names, &pill_ranges, skipped) {
        if !marks
            .iter()
            .any(|existing| existing.start < span.end && span.start < existing.end)
        {
            marks.push(MarkRange::new(span.start..span.end, Mark::Bold));
        }
    }
    marks.sort_by_key(|m| (m.start, m.end));
    if edit.marks() != marks.as_slice() {
        edit.set_marks(marks);
    }
}

/// Build paint-only color spans for recognized `/skill` mentions and active
/// `@agent` mentions (using roster-position accent colors).
pub fn highlight_spans(
    edit: &TextEdit,
    k: &Kit,
    skills: &[Skill],
    agent_names: &[String],
    skipped: &BTreeSet<String>,
) -> Vec<Span> {
    let pill_ranges: Vec<Range<usize>> = edit.pills().map(|(r, _)| r).collect();
    let mut spans = Vec::new();
    let skill_names: Vec<String> = skills
        .iter()
        .filter(|skill| !skill.name.is_empty())
        .map(|skill| skill.name.clone())
        .collect();
    for (start, end) in crate::mention::find(&edit.text, &skill_names) {
        if !pill_ranges
            .iter()
            .any(|pill| pill.start < end && start < pill.end)
        {
            spans.push((start, end, k.c.bg_accent));
        }
    }
    for mention in active_mentions(&edit.text, agent_names, &pill_ranges, skipped) {
        if spans
            .iter()
            .any(|(s, e, _)| *s < mention.end && mention.start < *e)
        {
            continue;
        }
        let color = match mention.kind {
            MentionKind::All => k.c.bg_accent,
            MentionKind::Agent { index, .. } => derby_theme::participant_color_at(k, index),
        };
        spans.push((mention.start, mention.end, color));
    }
    spans.sort_by_key(|(start, end, _)| (*start, *end));
    spans
        .into_iter()
        .map(|(start, end, color)| Span::new(start, end).color(color))
        .collect()
}

fn delivery_for(participant: &ParticipantChip) -> DeliveryKind {
    match participant.status {
        ParticipantStatus::Working | ParticipantStatus::Waiting => {
            if participant.steer {
                DeliveryKind::Steer
            } else {
                DeliveryKind::FollowUp
            }
        }
        ParticipantStatus::Idle | ParticipantStatus::Errored | ParticipantStatus::Offline => {
            DeliveryKind::Start
        }
    }
}

/// Compute the adaptive composer button verb, placeholder, footer hint, and
/// explicit targets for a multi-agent session.
pub fn present_composer(
    edit: &TextEdit,
    participants: &[ParticipantChip],
    persisted: &RoomTarget,
    skipped: &BTreeSet<String>,
    allow_stop: bool,
) -> ComposerPresentation {
    let agent_names: Vec<String> = participants.iter().map(|p| p.name.clone()).collect();
    let pills: Vec<Range<usize>> = edit.pills().map(|(r, _)| r).collect();
    let target = effective_target(&edit.text, &agent_names, &pills, persisted, skipped);
    let has_content = has_message_content(&edit.text, &agent_names, &pills, skipped);

    let (targeted, is_all): (Vec<&ParticipantChip>, bool) = match &target {
        EffectiveTarget::All => (participants.iter().collect(), true),
        EffectiveTarget::Agents(names) => {
            let list: Vec<&ParticipantChip> = names
                .iter()
                .filter_map(|name| {
                    participants
                        .iter()
                        .find(|p| p.name.eq_ignore_ascii_case(name))
                })
                .collect();
            (list, false)
        }
    };

    let explicit_targets: Vec<String> = targeted.iter().map(|p| p.name.clone()).collect();

    let mut starts = Vec::new();
    let mut steers = Vec::new();
    let mut queues = Vec::new();
    for p in &targeted {
        match delivery_for(p) {
            DeliveryKind::Start => starts.push(*p),
            DeliveryKind::Steer => steers.push(*p),
            DeliveryKind::FollowUp => queues.push(*p),
        }
    }

    let any_active = !steers.is_empty() || !queues.is_empty();

    let placeholder = if participants.len() <= 1 {
        match targeted.first() {
            Some(p) if matches!(delivery_for(p), DeliveryKind::Steer) => {
                format!("Steer {}", p.name)
            }
            Some(p) if matches!(delivery_for(p), DeliveryKind::FollowUp) => {
                format!("Follow up with {}", p.name)
            }
            _ => "Message".into(),
        }
    } else if is_all {
        "Message everyone".into()
    } else if targeted.len() == 1 {
        let p = targeted[0];
        match delivery_for(p) {
            DeliveryKind::Start => format!("Message {}", p.name),
            DeliveryKind::Steer => format!("Steer {}", p.name),
            DeliveryKind::FollowUp => format!("Follow up with {}", p.name),
        }
    } else {
        let names = targeted
            .iter()
            .map(|p| p.name.as_str())
            .collect::<Vec<_>>()
            .join(", ");
        format!("Message {names}")
    };

    let draft_empty = edit.text.trim().is_empty() && pills.is_empty();
    let (verb, stop_head) = if draft_empty && allow_stop && any_active {
        if targeted.len() == 1 {
            (ActionVerb::Stop, Some(targeted[0].name.clone()))
        } else {
            (ActionVerb::StopAll, None)
        }
    } else if !starts.is_empty() || targeted.is_empty() {
        (ActionVerb::Send, None)
    } else if !steers.is_empty() {
        (ActionVerb::Steer, None)
    } else {
        (ActionVerb::FollowUp, None)
    };

    let footer_hint = if targeted.len() > 1 && any_active {
        let mut parts = Vec::new();
        if !steers.is_empty() {
            let names = steers
                .iter()
                .map(|p| p.name.as_str())
                .collect::<Vec<_>>()
                .join(", ");
            parts.push(format!("Steers {names}."));
        }
        if !queues.is_empty() {
            let names = queues
                .iter()
                .map(|p| p.name.as_str())
                .collect::<Vec<_>>()
                .join(", ");
            parts.push(format!("Queues for {names}."));
        }
        if !starts.is_empty() {
            let names = starts
                .iter()
                .map(|p| p.name.as_str())
                .collect::<Vec<_>>()
                .join(", ");
            parts.push(format!("Starts {names}."));
        }
        Some(parts.join(" "))
    } else if targeted.len() == 1 && targeted[0].queued_count > 0 {
        let p = targeted[0];
        Some(format!("{} queued for {}.", p.queued_count, p.name))
    } else {
        None
    };

    ComposerPresentation {
        effective: target,
        verb,
        placeholder,
        footer_hint,
        explicit_targets,
        stop_head,
        has_content,
    }
}

/// Resolve a roster-position color for an agent name, falling back to name hash
/// when the agent is not in the provided roster.
pub fn roster_color(k: &Kit, roster: &[String], name: &str) -> Color {
    if let Some(index) = roster
        .iter()
        .position(|candidate| candidate.eq_ignore_ascii_case(name))
    {
        derby_theme::participant_color_at(k, index)
    } else {
        derby_theme::participant_color(k, name)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn agent(name: &str, status: ParticipantStatus, steer: bool) -> ParticipantChip {
        ParticipantChip {
            id: name.into(),
            name: name.into(),
            harness: Some(name.into()),
            subtitle: None,
            role: None,
            status,
            steer,
            queued_count: 0,
            active_tool: None,
            clickable: false,
        }
    }

    #[test]
    fn unique_names_use_harness_and_suffix_collisions() {
        assert_eq!(unique_agent_name(&[], "codex"), "codex");
        assert_eq!(unique_agent_name(&["codex".into()], "codex"), "codex-2");
        assert_eq!(
            unique_agent_name(&["codex".into(), "codex-2".into()], "codex"),
            "codex-3"
        );
        assert!(is_default_harness_name("codex", "codex"));
        assert!(is_default_harness_name("codex-2", "codex"));
        assert!(!is_default_harness_name("reviewer", "codex"));
    }

    #[test]
    fn alt_cycle_wraps_all_and_agents_in_order() {
        let names = vec!["poo".into(), "codex".into(), "claude".into()];
        let t = cycle_target(&RoomTarget::All, &names, true);
        assert_eq!(t, RoomTarget::Agent("poo".into()));
        let t = cycle_target(&t, &names, true);
        assert_eq!(t, RoomTarget::Agent("codex".into()));
        let t = cycle_target(&t, &names, true);
        assert_eq!(t, RoomTarget::Agent("claude".into()));
        let t = cycle_target(&t, &names, true);
        assert_eq!(t, RoomTarget::All);
        let t = cycle_target(&t, &names, false);
        assert_eq!(t, RoomTarget::Agent("claude".into()));
    }

    #[test]
    fn removed_targeted_agent_falls_back_to_first_agent_never_all() {
        let remaining = vec!["codex".into(), "claude".into()];
        assert_eq!(
            reconcile_target(&RoomTarget::Agent("poo".into()), &remaining),
            RoomTarget::Agent("codex".into())
        );
        assert_eq!(
            reconcile_target(&RoomTarget::All, &remaining),
            RoomTarget::All
        );
    }

    #[test]
    fn mention_auto_retargets_and_explicit_chip_click_wins_via_skipped_mentions() {
        let names = vec!["poo".into(), "codex".into()];
        let mut skipped = BTreeSet::new();
        let persisted = RoomTarget::Agent("poo".into());

        // Typed @codex retargets without mutating persisted target.
        let eff = effective_target("check @codex output", &names, &[], &persisted, &skipped);
        assert_eq!(eff, EffectiveTarget::Agents(vec!["codex".into()]));

        // Backspacing @codex restores persisted poo.
        let eff = effective_target("check output", &names, &[], &persisted, &skipped);
        assert_eq!(eff, EffectiveTarget::Agents(vec!["poo".into()]));

        // Inline code spans (single, double, and single-line triple backticks) do not retarget,
        // and single-line triple-backtick spans do not suppress mentions on later lines.
        let eff = effective_target("run `@codex` please", &names, &[], &persisted, &skipped);
        assert_eq!(eff, EffectiveTarget::Agents(vec!["poo".into()]));
        let eff = effective_target("run ``@codex`` please", &names, &[], &persisted, &skipped);
        assert_eq!(eff, EffectiveTarget::Agents(vec!["poo".into()]));
        let eff = effective_target(
            "```@codex```\nnow ask @codex",
            &names,
            &[],
            &persisted,
            &skipped,
        );
        assert_eq!(eff, EffectiveTarget::Agents(vec!["codex".into()]));

        // Explicit chip click skips present @codex so message goes to poo.
        skip_current_mentions("check what @codex said", &names, &[], &mut skipped);
        let eff = effective_target("check what @codex said", &names, &[], &persisted, &skipped);
        assert_eq!(eff, EffectiveTarget::Agents(vec!["poo".into()]));

        // Mentions alone do not count as sendable content.
        let empty_skip = BTreeSet::new();
        assert!(!has_message_content("@codex", &names, &[], &empty_skip));
        assert!(has_message_content("@codex hi", &names, &[], &empty_skip));
    }

    #[test]
    fn presentation_picks_send_steer_followup_stop_and_mixed_hint() {
        let participants = vec![
            agent("poo", ParticipantStatus::Working, true),
            agent("codex", ParticipantStatus::Idle, false),
            agent("claude", ParticipantStatus::Working, false),
        ];
        let skipped = BTreeSet::new();

        // Single working steerable agent, empty draft -> Stop poo.
        let empty = TextEdit::default();
        let p = present_composer(
            &empty,
            &participants,
            &RoomTarget::Agent("poo".into()),
            &skipped,
            true,
        );
        assert_eq!(p.verb, ActionVerb::Stop);
        assert_eq!(p.stop_head.as_deref(), Some("poo"));
        assert_eq!(p.placeholder, "Steer poo");

        // Single working steerable agent, non-empty draft -> Steer.
        let draft = TextEdit::new("skip migration");
        let p = present_composer(
            &draft,
            &participants,
            &RoomTarget::Agent("poo".into()),
            &skipped,
            true,
        );
        assert_eq!(p.verb, ActionVerb::Steer);
        assert_eq!(p.explicit_targets, vec!["poo"]);

        // Single working non-steerable agent -> Follow-up.
        let p = present_composer(
            &draft,
            &participants,
            &RoomTarget::Agent("claude".into()),
            &skipped,
            true,
        );
        assert_eq!(p.verb, ActionVerb::FollowUp);
        assert_eq!(p.placeholder, "Follow up with claude");

        // All with mixed states, non-empty draft -> Send + mixed hint.
        let p = present_composer(&draft, &participants, &RoomTarget::All, &skipped, true);
        assert_eq!(p.verb, ActionVerb::Send);
        assert_eq!(
            p.footer_hint.as_deref(),
            Some("Steers poo. Queues for claude. Starts codex.")
        );

        // All with some working, empty draft -> Stop all.
        let p = present_composer(&empty, &participants, &RoomTarget::All, &skipped, true);
        assert_eq!(p.verb, ActionVerb::StopAll);
        assert_eq!(p.stop_head, None);

        // Bare `@poo ` with working poo must NOT flip to Stop (stays disabled Steer).
        let bare = TextEdit::new("@poo ");
        let p = present_composer(
            &bare,
            &participants,
            &RoomTarget::Agent("codex".into()),
            &skipped,
            true,
        );
        assert_eq!(p.verb, ActionVerb::Steer);
        assert!(!p.has_content);
        assert_eq!(p.stop_head, None);
    }

    #[test]
    fn in_code_span_or_fence_handles_inline_and_fence_boundaries() {
        // Cursor right before opening backtick is outside; inside is true; right after is false.
        let inline = "Ask @cl`code`";
        assert!(!in_code_span_or_fence(inline, 7));
        assert!(in_code_span_or_fence(inline, 8));
        assert!(!in_code_span_or_fence(inline, inline.len()));

        // Unclosed inline backtick does not bleed onto column 0 of the next line.
        let unclosed_nl = "foo `bar\n@lead";
        assert!(!in_code_span_or_fence(unclosed_nl, 4));
        assert!(in_code_span_or_fence(unclosed_nl, 5));
        assert!(in_code_span_or_fence(unclosed_nl, 8));
        assert!(!in_code_span_or_fence(unclosed_nl, 9));

        // Open fence stays active at EOF; closed fence ends on the closing delimiter.
        let open_fence = "```\n@lead";
        assert!(in_code_span_or_fence(open_fence, 4));
        assert!(in_code_span_or_fence(open_fence, open_fence.len()));
        let closed_fence = "```\ncode\n```\n@lead";
        assert!(!in_code_span_or_fence(closed_fence, 13));
        assert!(!in_code_span_or_fence(closed_fence, closed_fence.len()));
    }
}
