use crate::{State, model::Action, tool_detail, transcript::*};
use derby_theme::{CODE, Layout, TranscriptStyle};
use rune::{Color, El, ScrollSpec, SurfaceFit, Tx, col, el, icon, row, text};
use rune_kit_core::{Kit, Markdown, Spinner};
use std::collections::BTreeMap;

pub(super) fn scroll_key(session: &str) -> String {
    format!("messages-{session}")
}

pub fn view(s: &State, frame: crate::Frame, session: &str, path: &str) -> El {
    let k = frame.k;
    let style = TranscriptStyle::new(k, s.appearance.density, frame.layout);
    let pane = col()
        .key("transcript")
        .role("region")
        .label("Transcript")
        .focusable(true)
        .tab_index(-1)
        .grow(1.0)
        .min_h(0.0)
        .w_full();
    let Some(t) = s
        .model
        .transcript(session)
        .filter(|t| !t.entries.is_empty() || t.ask().is_some())
    else {
        return pane
            .center()
            .gap(8.0)
            .child(
                text(path)
                    .font(k.text(CODE))
                    .color(k.c.text_muted)
                    .truncate(),
            )
            .child(
                text("Type a message to start")
                    .font(style.prose)
                    .color(k.c.text_base),
            );
    };
    let scroll_key = scroll_key(session);
    // Rune keys scroll state by tree path, which changes when the split view mounts.
    let last_position = t.scroll.clone();
    let restore = last_position.get();
    let target = scroll_key.clone();
    let id = session.to_owned();
    let mut scroll = col()
        .key(&scroll_key)
        .grow(1.0)
        .min_h(0.0)
        .w_full()
        .scroll(ScrollSpec::stick_bottom())
        .scroll_anchor()
        .selection_group(true)
        .on_scroll_offset(move |at| last_position.set(at))
        .on_mount(move |_: &mut State, tx| {
            if restore.max[1] - restore.offset[1] > 1.0 {
                tx.scroll_to_instant(target.clone(), 0.0, restore.offset[1]);
            } else {
                tx.live_only();
            }
        })
        .on_scroll_tail_gap_if(1.0, move |s: &mut State, above| {
            let Some(t) = s.model.transcript_mut(&id) else {
                return false;
            };
            std::mem::replace(&mut t.above_tail, above) != above
        })
        .py(20.0)
        .gap(8.0 + style.gap);
    let related = t.ask().and_then(|ask| t.related_call(ask));
    let last_message = t
        .entries
        .iter()
        .rposition(|entry| matches!(entry, Entry::Message { .. }));
    let copy = last_message.and_then(|index| match &t.entries[index] {
        Entry::Message {
            source,
            streaming: false,
        } => {
            let mut end = index;
            while matches!(t.entries.get(end + 1), Some(Entry::Attachment(_))) {
                end += 1;
            }
            Some((end, source.as_str().to_owned()))
        }
        _ => None,
    });
    for (i, entry) in t.entries.iter().enumerate() {
        // The ask presents this call. It isn't running while awaiting permission.
        if related.is_some_and(|(index, _)| i == index) {
            continue;
        }
        if matches!(entry, Entry::Reasoning { .. }) && !s.show_reasoning {
            continue;
        }
        let card = Card {
            k,
            style: &style,
            session,
            index: i,
        };
        scroll = scroll.child(card.entry(s, entry).key(format!("entry-{i}")));
        if let Some((end, source)) = &copy
            && *end == i
        {
            scroll = scroll.child(copy_button(source.clone(), k, &style));
        }
    }
    if t.runs_truncated {
        scroll = scroll.child(
            text("Some runs were omitted (limit reached).")
                .key("runs-truncated")
                .font(k.ty.small)
                .color(k.c.text_muted)
                .w_full()
                .wrap(),
        );
    }
    if let Some(ask) = t.ask() {
        let card = Card {
            k,
            style: &style,
            session,
            index: t.entries.len(),
        };
        scroll = scroll.child(
            card.permission(t, ask, related.map(|(_, args)| args), s.model.primary())
                .key("permission"),
        );
    }
    let mut pane = pane.child(scroll);
    if t.above_tail {
        let label = match t.ask() {
            Some(a) if t.answer().is_none() => format!("Review permission · {}", a.tool),
            _ => "Jump to latest".into(),
        };
        let side = frame.layout.target(36.0);
        pane = pane.child(
            row()
                .key("latest")
                .role("button")
                .label(&label)
                .description("Jump to latest")
                .focusable(true)
                .press_on_return()
                .focus_ring(2.0, 1.0, k.c.bg_accent)
                .pin(None, None, Some(6.0), Some(6.0))
                .size(side, side)
                .center()
                .radius(side / 2.0)
                .fill(k.c.surface_float)
                .border(1.0, k.c.border_base)
                .hover(k.c.hover)
                .press(k.c.pressed)
                .shadow(2.0, 6.0, Color::BLACK.alpha(0.24))
                .child(icon(&crate::icons::ARROW_DOWNWARD, 18.0).color(k.c.text_base))
                .on_press(move |_: &mut State, tx: &mut Tx| {
                    tx.scroll_to_bottom_instant(scroll_key.clone())
                }),
        );
    }
    pane
}

fn copy_button(copied: String, k: &Kit, style: &TranscriptStyle) -> El {
    let side = style.layout.target(28.0);
    row().w_full().child(
        row()
            .key("copy-response")
            .role("button")
            .label("Copy response")
            .description("Copy response")
            .focusable(true)
            .press_on_return()
            .focus_ring(1.0, -1.0, k.c.bg_accent)
            .size(side, side)
            .center()
            .radius(k.radius.md)
            .hover(k.c.hover)
            .press(k.c.pressed)
            .child(icon(k.glyph.copy, 14.0).color(k.c.text_muted))
            .on_press(move |_: &mut State, tx: &mut Tx| tx.copy(copied.clone())),
    )
}

fn status(k: &Kit, label: &str, color: Color, active: bool) -> El {
    let mut line = row().gap(8.0).center_y().role("status").label(label);
    if active {
        line = line.child(Spinner::new().size(14.0).color(color).build(k));
    }
    line.child(text(label).font(k.ty.ui).color(color))
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum UserSkillKind {
    Invoked,
    Mentioned,
}

#[derive(Debug, PartialEq, Eq)]
struct UserSkill {
    kind: UserSkillKind,
    name: String,
}

#[derive(Debug, PartialEq, Eq)]
struct UserMessage<'a> {
    body: &'a str,
    skills: Vec<UserSkill>,
}

/// Extract trailing `<skill name="..." location="...">...</skill>` and
/// `<mentioned_skills>...</mentioned_skills>` blocks emitted by Poo so the
/// transcript shows compact skill chips instead of the expanded SKILL.md text.
fn parse_user_message(raw: &str) -> UserMessage<'_> {
    let mut rest = raw.trim_end();
    let mut mentioned = Vec::new();
    let mut invoked = Vec::new();

    if let Some(before_close) = rest.strip_suffix("</mentioned_skills>")
        && let Some((prefix, body)) = split_trailing_mentioned_block(before_close)
    {
        for line in body.lines() {
            if let Some(after_bullet) = line.trim().strip_prefix("- [")
                && let Some((name, _)) = after_bullet.split_once("](")
                && !name.is_empty()
            {
                mentioned.push(UserSkill {
                    kind: UserSkillKind::Mentioned,
                    name: name.to_owned(),
                });
            }
        }
        rest = prefix.trim_end();
    }

    while let Some(before_close) = rest.strip_suffix("</skill>") {
        let Some((prefix, name)) = split_trailing_skill_block(before_close) else {
            break;
        };
        invoked.push(UserSkill {
            kind: UserSkillKind::Invoked,
            name,
        });
        rest = prefix.trim_end();
    }
    invoked.reverse();
    invoked.extend(mentioned);

    if invoked.is_empty() {
        UserMessage {
            body: raw,
            skills: Vec::new(),
        }
    } else {
        UserMessage {
            body: rest,
            skills: invoked,
        }
    }
}

fn split_trailing_mentioned_block(text: &str) -> Option<(&str, &str)> {
    for opener in ["<mentioned_skills>\n", "<mentioned_skills>\r\n"] {
        if let Some(body) = text.strip_prefix(opener) {
            return Some(("", body));
        }
    }
    let mut best: Option<(usize, usize)> = None;
    for sep in [
        "\n\n<mentioned_skills>\n",
        "\r\n\r\n<mentioned_skills>\r\n",
        "\n\n<mentioned_skills>\r\n",
        "\r\n\r\n<mentioned_skills>\n",
    ] {
        if let Some(idx) = text.rfind(sep)
            && best.is_none_or(|(best_idx, _)| idx > best_idx)
        {
            best = Some((idx, idx + sep.len()));
        }
    }
    let (prefix_end, body_start) = best?;
    Some((&text[..prefix_end], &text[body_start..]))
}

/// Match the trailing `</skill>` against its balanced `<skill name="..." location="...">`
/// opener from right to left so multiple trailing skills and quoted `<skill>` examples in
/// user prose or inside a skill body stay intact.
fn split_trailing_skill_block(text: &str) -> Option<(&str, String)> {
    enum Token {
        Open { prefix_end: usize, name: String },
        Close,
    }
    let mut tokens: Vec<(usize, Token)> = Vec::new();
    let mut pos = 0;
    while pos < text.len() {
        let rest = &text[pos..];
        let at_block_boundary =
            pos == 0 || text[..pos].ends_with("\n\n") || text[..pos].ends_with("\r\n\r\n");
        if at_block_boundary
            && rest.starts_with("<skill ")
            && let Some(name) = parse_skill_opener(rest)
        {
            let prefix_end = if pos == 0 {
                0
            } else if text[..pos].ends_with("\r\n\r\n") {
                pos - 4
            } else {
                pos - 2
            };
            tokens.push((pos, Token::Open { prefix_end, name }));
            pos += "<skill ".len();
            continue;
        }
        if rest.starts_with("</skill>") {
            tokens.push((pos, Token::Close));
            pos += "</skill>".len();
            continue;
        }
        let skip = rest.chars().next().map_or(0, char::len_utf8);
        if skip == 0 {
            break;
        }
        let next_open = rest[skip..].find("<skill ").map(|i| pos + skip + i);
        let next_close = rest[skip..].find("</skill>").map(|i| pos + skip + i);
        match (next_open, next_close) {
            (Some(a), Some(b)) => pos = a.min(b),
            (Some(a), None) => pos = a,
            (None, Some(b)) => pos = b,
            (None, None) => break,
        }
    }
    let mut depth = 1usize;
    for (_, token) in tokens.into_iter().rev() {
        match token {
            Token::Close => depth += 1,
            Token::Open { prefix_end, name } => {
                depth -= 1;
                if depth == 0 {
                    return Some((&text[..prefix_end], name));
                }
            }
        }
    }
    None
}

fn parse_skill_opener(from_tag: &str) -> Option<String> {
    let line = match from_tag.find('\n') {
        Some(newline) => from_tag[..newline].trim_end_matches('\r'),
        None => from_tag.trim_end_matches('\r'),
    };
    let attrs = line.strip_prefix("<skill ")?.strip_suffix('>')?;
    let name = parse_quoted_attr(attrs, "name")?;
    let _location = parse_quoted_attr(attrs, "location")?;
    (!name.is_empty()).then_some(name)
}

fn parse_quoted_attr(attrs: &str, key: &str) -> Option<String> {
    let mut rest = attrs;
    while !rest.is_empty() {
        rest = rest.trim_start();
        let eq = rest.find('=')?;
        let attr_key = &rest[..eq];
        let after_eq = rest.get(eq + 1..)?;
        let mut chars = after_eq.char_indices();
        if chars.next()?.1 != '"' {
            return None;
        }
        let mut value = String::new();
        let mut escaped = false;
        let mut end = None;
        for (idx, ch) in chars {
            if escaped {
                match ch {
                    '\\' => value.push('\\'),
                    '"' => value.push('"'),
                    'n' => value.push('\n'),
                    't' => value.push('\t'),
                    other => value.push(other),
                }
                escaped = false;
            } else if ch == '\\' {
                escaped = true;
            } else if ch == '"' {
                end = Some(idx + 1);
                break;
            } else {
                value.push(ch);
            }
        }
        let end = end?;
        if attr_key == key {
            return Some(value);
        }
        rest = &after_eq[end..];
    }
    None
}

fn run_pill(k: &Kit, state: RunState) -> El {
    let c = &k.c;
    let mut pill = row()
        .center_y()
        .h(22.0)
        .px(8.0)
        .radius(11.0)
        .role("status")
        .label(state.label())
        .shrink();
    pill = if state == RunState::Permission {
        pill.fill(derby_theme::yellow())
    } else {
        pill.border(1.0, c.border_base)
    };
    let color = match state {
        RunState::Working => c.text_muted,
        RunState::Waiting => c.warning.fg,
        RunState::Permission => derby_theme::on_yellow(),
        RunState::Done => c.success.fg,
        RunState::Failed => c.danger.fg,
        RunState::Cancelled => c.text_muted,
    };
    pill.child(text(state.label()).font(k.ty.small_medium).color(color))
}

struct Card<'a> {
    k: &'a Kit,
    style: &'a TranscriptStyle,
    session: &'a str,
    index: usize,
}

impl Card<'_> {
    fn entry(&self, s: &State, entry: &Entry) -> El {
        let k = self.k;
        let c = &k.c;
        let quiet = |line: String| text(line).font(k.ty.ui).color(c.text_muted).truncate();
        match entry {
            Entry::User(message) => {
                let parsed = parse_user_message(message);
                let mut content = col().grow(1.0).min_w(0.0).gap(6.0);
                if !parsed.body.is_empty() || parsed.skills.is_empty() {
                    content = content.child(
                        text(parsed.body)
                            .font(self.style.prose)
                            .color(self.style.user_marker)
                            .wrap_anywhere()
                            .selectable(true),
                    );
                }
                if !parsed.skills.is_empty() {
                    let mut chips = row().w_full().gap(6.0).scroll_x();
                    for (idx, skill) in parsed.skills.iter().enumerate() {
                        let prefix = match skill.kind {
                            UserSkillKind::Invoked => "skill:",
                            UserSkillKind::Mentioned => "mentioned:",
                        };
                        chips = chips.child(
                            row()
                                .key(format!("user-skill-{}-{idx}", self.index))
                                .role("status")
                                .label(format!("{prefix} {}", skill.name))
                                .h(22.0)
                                .px(8.0)
                                .radius(k.radius.md)
                                .fill(c.layer_01)
                                .border(1.0, c.border_base)
                                .center_y()
                                .gap(4.0)
                                .shrink()
                                .child(text(prefix).font(k.ty.small).color(c.text_muted))
                                .child(
                                    text(&skill.name).font(k.ty.small_medium).color(c.text_base),
                                ),
                        );
                    }
                    content = content.child(chips);
                }
                row()
                    .w_full()
                    .gap(8.0)
                    .py(4.0)
                    .child(
                        row().h(24.0).center_y().child(
                            icon(&rune_kit_core::glyphs::CHEVRON_RIGHT, 16.0)
                                .color(self.style.user_marker)
                                .a11y_hidden(),
                        ),
                    )
                    .child(content)
            }
            Entry::Message { source, streaming } => {
                let markdown = if *streaming {
                    Markdown::for_stream(source.stream_key())
                } else {
                    Markdown::borrowed()
                };
                col().w_full().gap(8.0).child(
                    markdown
                        .style(self.style.markdown.clone())
                        .scroll_wide(self.style.layout != Layout::Wide)
                        .wrap_anywhere(true)
                        .tasks_read_only()
                        .selectable(true)
                        .streaming_motion(false)
                        .build_str(k, source.as_str()),
                )
            }
            Entry::Reasoning {
                source,
                streaming,
                disclosure,
            } => {
                let markdown = if *streaming {
                    Markdown::for_stream(source.stream_key())
                } else {
                    Markdown::borrowed()
                };
                let header = row()
                    .key(format!("reasoning-{}", self.index))
                    .role("button")
                    .label("Reasoning")
                    .expanded(disclosure.expanded)
                    .w_full()
                    .gap(6.0)
                    .py(2.0)
                    .center_y()
                    .radius(k.radius.md)
                    .hover_fill(k.c.hover)
                    .child(
                        icon(
                            if disclosure.expanded {
                                k.glyph.chevron_down
                            } else {
                                k.glyph.caret_right
                            },
                            12.0,
                        )
                        .color(k.c.icon_muted),
                    )
                    .child(
                        text("Reasoning")
                            .font(k.ty.small_medium)
                            .color(c.text_muted),
                    );
                let mut body = col().w_full().gap(6.0).child(self.toggle(header, false));
                if disclosure.expanded {
                    body = body.child(
                        markdown
                            .style(self.style.reasoning.clone())
                            .scroll_wide(self.style.layout != Layout::Wide)
                            .wrap_anywhere(true)
                            .tasks_read_only()
                            .selectable(true)
                            .streaming_motion(false)
                            .build_str(k, source.as_str()),
                    );
                }
                body
            }
            Entry::Attachment(meta) => match meta {
                AttachmentMetadata::Pending => {
                    status(k, "Loading attachment details", c.text_muted, true)
                }
                AttachmentMetadata::Expired => {
                    status(k, "Attachment details expired", c.text_muted, false)
                }
                AttachmentMetadata::Complete {
                    hash,
                    media_type,
                    size,
                } => {
                    let label = format!("{media_type} · {}", crate::format_size(*size));
                    let mut attachment = col().gap(4.0).w_full();
                    if let Some(pixels) = s.previews.get(hash) {
                        attachment = attachment.child(
                            el().role("image")
                                .label(&label)
                                .w_full()
                                .max_w(384.0)
                                .h(132.0)
                                .pixels_fit(pixels, SurfaceFit::Fit),
                        );
                    }
                    attachment.child(quiet(label))
                }
            },
            Entry::Tool(call) => {
                let (marker, output) = match &call.result {
                    None => (status(k, "Running", c.text_muted, true), None),
                    Some(Ok(output)) => (status(k, "OK", c.success.fg, false), Some(output)),
                    Some(Err(output)) => (status(k, "Failed", c.danger.fg, false), Some(output)),
                };
                let mut fields = tool_detail::arguments(&call.tool, &call.summary, &call.arguments);
                if let Some(output) = output {
                    fields.push(tool_detail::Field {
                        label: Some("Result".into()),
                        text: output.clone(),
                        kind: tool_detail::FieldKind::Text,
                    });
                }
                self.panel(self.style.tool)
                    .child(
                        self.summary(&call.tool, &call.summary, &call.disclosure)
                            .child(marker),
                    )
                    .children(self.details(&call.disclosure, None, &fields))
            }
            Entry::Retired { tool, resolution } => {
                let outcome = match resolution {
                    Resolution::Allowed => "Allowed",
                    Resolution::Denied => "Denied",
                    Resolution::Expired => "Expired",
                };
                quiet(format!("{tool} · {outcome}"))
            }
            Entry::Child {
                label,
                agent,
                backend,
                model,
                status: raw_status,
                phase,
                state,
                ..
            } => {
                let name = text(label).font(k.ty.ui_medium).color(c.text_base);
                let identity = format_run_detail(agent, model, backend);
                let pill = run_pill(k, *state);
                let descriptive_status = (!raw_status.is_empty()
                    && !matches!(
                        raw_status.as_str(),
                        "running"
                            | "working"
                            | "waiting"
                            | "done"
                            | "ended"
                            | "failed"
                            | "killed"
                            | "cancelled"
                            | "blocked"
                            | "unavailable"
                    ))
                .then_some(raw_status.as_str());
                let subline = descriptive_status.or_else(|| {
                    (!phase.is_empty() && !phase.eq_ignore_ascii_case(state.label()))
                        .then_some(phase.as_str())
                });
                let top = if self.style.layout == Layout::Compact {
                    col().w_full().gap(4.0).child(name.wrap_anywhere()).child(
                        row()
                            .w_full()
                            .center_y()
                            .gap(8.0)
                            .child(quiet(identity).grow(1.0).min_w(0.0).shrink())
                            .child(pill),
                    )
                } else {
                    row()
                        .w_full()
                        .gap(8.0)
                        .center_y()
                        .child(name.grow(1.0).min_w(0.0).truncate())
                        .children((!identity.is_empty()).then(|| {
                            text(identity)
                                .font(k.ty.small)
                                .color(c.text_muted)
                                .shrink()
                                .truncate()
                        }))
                        .child(pill)
                };
                let mut body = col().w_full().gap(3.0).child(top);
                if let Some(detail) = subline {
                    body = body.child(text(detail).font(k.ty.small).color(c.text_muted).truncate());
                }
                self.panel(self.style.tool)
                    .child(body.px(12.0).py(self.style.gap))
            }
            Entry::Counts { running, waiting } => {
                quiet(format!("Children · {running} running · {waiting} waiting"))
            }
            Entry::Run(run) => self.run_row(run),
            Entry::RunGroup {
                parent,
                rows,
                disclosure,
            } => {
                let k = self.k;
                let header = row()
                    .key(format!("run-group-{parent}"))
                    .expanded(disclosure.expanded)
                    .label(format!("{} finished", rows.len()))
                    .w_full()
                    .gap(6.0)
                    .center_y()
                    .radius(k.radius.md)
                    .hover_fill(k.c.hover)
                    .child(
                        icon(
                            if disclosure.expanded {
                                k.glyph.chevron_down
                            } else {
                                k.glyph.caret_right
                            },
                            12.0,
                        )
                        .color(k.c.icon_muted),
                    )
                    .child(
                        text(format!("{} finished", rows.len()))
                            .font(k.ty.small_medium)
                            .color(k.c.text_muted),
                    );
                let mut body = col().w_full().gap(4.0).child(self.toggle(header, false));
                if disclosure.expanded {
                    body = body.children(rows.iter().map(|run| self.run_row(run)));
                }
                body
            }
            Entry::Compaction(n) | Entry::Handoff(n) => {
                let label = if matches!(entry, Entry::Compaction(_)) {
                    "Compaction"
                } else {
                    "Handoff"
                };
                let mut panel =
                    self.panel(c.bg_base)
                        .child(self.summary(label, &n.summary, &n.disclosure));
                if n.disclosure.expanded {
                    panel = panel.child(
                        text(bounded(&n.detail, false).0)
                            .font(self.style.prose)
                            .color(c.text_base)
                            .wrap_anywhere()
                            .px(12.0)
                            .pb(12.0),
                    );
                }
                panel
            }
            Entry::Generated(raw) => col()
                .gap(4.0)
                .w_full()
                .child(quiet("Saved output".into()))
                .child(
                    text(&raw.0)
                        .font(k.ty.ui)
                        .color(c.text_base)
                        .wrap_anywhere()
                        .selectable(true),
                ),
            Entry::Unknown(kind) => quiet(format!("Session event · {kind}")),
        }
    }

    fn run_row(&self, run: &RunRow) -> El {
        let k = self.k;
        let c = &k.c;
        let detail = if run.model.is_empty() {
            run.agent.clone()
        } else {
            format!("{} · {}", run.agent, run.model)
        };
        let label = format!("{}, {}, {}", run.label, detail, run.state.label());
        let mut body = col().w_full().gap(3.0).child(
            row()
                .w_full()
                .center_y()
                .gap(8.0)
                .child(
                    text(&run.label)
                        .font(k.ty.ui_medium)
                        .color(c.text_base)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .child(
                    text(detail)
                        .font(k.ty.small)
                        .color(c.text_muted)
                        .shrink()
                        .truncate(),
                )
                .child(run_pill(k, run.state)),
        );
        if let Some(tool) = &run.current_tool {
            body = body.child(text(tool).font(k.ty.small).color(c.text_muted).truncate());
        }
        let session = self.session.to_owned();
        let runtime_id = run.runtime_id.clone();
        self.panel(self.style.tool)
            .key(format!("run-{}-{}", self.session, run.runtime_id))
            .role("button")
            .label(label)
            .focusable(true)
            .press_on_return()
            .focus_ring(1.0, -1.0, c.bg_accent)
            .hover_fill(c.hover)
            .on_press(move |s: &mut State, tx: &mut Tx| {
                s.model
                    .dispatch(Action::OpenRun(session.clone(), runtime_id.clone()));
                tx.focus_when_shown("run-back", true);
            })
            .child(
                body.px(12.0)
                    .py(self.style.gap)
                    .pl(12.0 + run.depth as f32 * 14.0),
            )
    }

    fn panel(&self, fill: Color) -> El {
        col()
            .w_full()
            .fill(fill)
            .border(1.0, self.k.c.border_base)
            .radius(self.k.radius.lg)
    }

    fn toggle(&self, control: El, more: bool) -> El {
        let id = self.session.to_owned();
        let i = self.index;
        control
            .min_h(self.style.layout.target(0.0))
            .role("button")
            .focusable(true)
            .press_on_return()
            .on_press(move |s: &mut State| {
                if let Some(d) = s.model.transcript_mut(&id).and_then(|t| t.disclosure(i)) {
                    if more {
                        d.more = !d.more;
                    } else {
                        d.expanded = !d.expanded;
                    }
                }
            })
    }

    fn summary(&self, label: &str, summary: &str, d: &Disclosure) -> El {
        let k = self.k;
        let header = row()
            .key(format!("expand-{}", self.index))
            .expanded(d.expanded)
            .label(format!("{label}: {summary}"))
            .center_y()
            .gap(8.0)
            .px(12.0)
            .py(self.style.gap)
            .w_full()
            .radius(k.radius.lg)
            .hover_fill(k.c.hover)
            .child(
                icon(
                    if d.expanded {
                        k.glyph.chevron_down
                    } else {
                        k.glyph.caret_right
                    },
                    12.0,
                )
                .color(k.c.icon_muted),
            )
            .child(
                text(label)
                    .font(k.ty.ui_medium)
                    .color(k.c.text_base)
                    .shrink()
                    .truncate(),
            )
            .child(
                text(summary)
                    .font(k.ty.ui)
                    .color(k.c.text_muted)
                    .grow(1.0)
                    .shrink()
                    .truncate(),
            );
        self.toggle(header, false)
    }

    fn details(
        &self,
        d: &Disclosure,
        heading: Option<&str>,
        fields: &[tool_detail::Field],
    ) -> Option<El> {
        if !d.expanded {
            return None;
        }
        let k = self.k;
        let mut content = col().w_full().px(12.0).pb(12.0).gap(6.0);
        if let Some(heading) = heading {
            content = content.child(text(heading).font(k.ty.ui).color(k.c.text_muted).pt(4.0));
        }
        let mut large = false;
        for (i, field) in fields.iter().enumerate() {
            let (plain, truncated) = bounded(&field.text, d.more);
            large |= truncated;
            if let Some(label) = &field.label {
                content = content.child(text(label).font(k.ty.ui).color(k.c.text_muted).pt(4.0));
            }
            content = match field.kind {
                tool_detail::FieldKind::Code(language) => {
                    let source = tool_detail::fence(&plain, language);
                    content.child(
                        Markdown::borrowed()
                            .style(self.style.tool_code.clone())
                            .scroll_wide(self.style.layout != Layout::Wide)
                            .wrap_anywhere(true)
                            .tasks_read_only()
                            .selectable(true)
                            .streaming_motion(false)
                            .highlight(tool_detail::highlight)
                            .key(format!("tool-code-{}-{i}", self.index))
                            .build_str(k, &source),
                    )
                }
                tool_detail::FieldKind::Text => content.child(
                    text(plain)
                        .font(k.text(CODE))
                        .color(k.c.text_base)
                        .wrap_anywhere()
                        .selectable(true),
                ),
            };
        }
        if large || d.more {
            let label = if d.more { "Show less" } else { "Show more" };
            let button = row()
                .key(format!("more-{}", self.index))
                .label(label)
                .expanded(d.more)
                .child(text(label).font(k.ty.ui_medium).color(k.c.bg_accent));
            content = content.child(self.toggle(button, true));
        }
        Some(content)
    }

    fn permission(
        &self,
        t: &Transcript,
        ask: &Ask,
        arguments: Option<&str>,
        primary: Option<crate::model::Primary>,
    ) -> El {
        let k = self.k;
        let c = &k.c;
        let mut panel = self.panel(self.style.permission);
        if t.answer().is_some() {
            return panel
                .child(status(k, "Waiting for confirmation", c.text_muted, true).padding(12.0));
        }
        panel = panel.child(
            text("Waiting for your permission")
                .font(k.text(derby_theme::HEADING))
                .color(c.text_base)
                .px(12.0)
                .pt(12.0),
        );
        if let Some(args) = arguments {
            let fields = tool_detail::arguments(&ask.tool, &ask.summary, args);
            panel = panel
                .child(self.summary(&ask.tool, &ask.summary, &ask.disclosure))
                .children(self.details(&ask.disclosure, Some("Related call arguments"), &fields));
        } else {
            panel = panel.child(
                text(format!("{} · {}", ask.tool, ask.summary))
                    .font(k.ty.ui)
                    .color(c.text_base)
                    .truncate()
                    .padding(12.0),
            );
        }
        let decision = |label: &str, decision| {
            let answer = Answer {
                session_id: self.session.into(),
                ask_id: ask.ask_id.clone(),
                decision,
            };
            let button = row()
                .key(label.to_lowercase())
                .role("button")
                .label(label)
                .focusable(true)
                .press_on_return()
                .h(self.style.layout.target(32.0))
                .px(16.0)
                .center()
                .radius(k.radius.md)
                .on_press(move |s: &mut State| s.model.dispatch(Action::Answer(answer.clone())));
            let title = text(label).font(k.ty.ui_medium);
            match decision {
                Decision::Allow if primary == Some(crate::model::Primary::Allow) => button
                    .fill(derby_theme::yellow())
                    .child(title.color(derby_theme::on_yellow())),
                _ => button
                    .border(1.0, c.border_base)
                    .hover_fill(c.hover)
                    .child(title.color(c.text_base)),
            }
        };
        let actions = if self.style.layout == Layout::Compact {
            col()
        } else {
            row().center_y()
        };
        panel.child(
            actions
                .w_full()
                .gap(8.0)
                .px(12.0)
                .pb(12.0)
                .child(
                    text("You can also answer on another client.")
                        .font(k.ty.ui)
                        .color(c.text_muted)
                        .grow(1.0)
                        .wrap_anywhere(),
                )
                .child(decision("Deny", Decision::Deny))
                .child(decision("Allow", Decision::Allow)),
        )
    }
}

/// The run inspector: one supervisor runtime's events and terminal output. It
/// replaces the conversation pane, so a phone shows it full width.
pub fn run_view(s: &State, frame: crate::Frame) -> Option<El> {
    let runs = s.model.inspecting()?;
    let run = runs.row()?;
    let k = frame.k;
    let c = &k.c;
    let style = TranscriptStyle::new(k, s.appearance.density, frame.layout);
    let gutter = frame.layout.gutter();
    let back = row()
        .key("run-back")
        .role("button")
        .label("Back")
        .description("Close the run")
        .focusable(true)
        .press_on_return()
        .focus_ring(2.0, 1.0, c.bg_accent)
        .h(32.0)
        .px(12.0)
        .center()
        .radius(k.radius.md)
        .border(1.0, c.border_base)
        .hover_fill(c.hover)
        .child(text("Back").font(k.ty.ui_medium).color(c.text_base))
        .on_press(|s: &mut State, _: &mut Tx| s.model.dispatch(Action::CloseRun))
        .on_key(|s: &mut State, ev: &rune::KeyEvent, _: &mut Tx| {
            if ev.key != rune::Key::Escape {
                return false;
            }
            s.model.dispatch(Action::CloseRun);
            true
        });
    let detail = if run.model.is_empty() {
        run.agent.clone()
    } else {
        format!("{} · {}", run.agent, run.model)
    };
    let mut header = col()
        .w_full()
        .gap(6.0)
        .child(
            row()
                .w_full()
                .center_y()
                .gap(8.0)
                .child(back)
                .child(
                    text(&run.label)
                        .font(k.text(derby_theme::HEADING))
                        .color(c.text_base)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .child(run_pill(k, run.state)),
        )
        .child(text(detail).font(k.ty.small).color(c.text_muted).truncate());
    if let Some(usage) = run.usage {
        header = header.child(
            text(format!(
                "{} in · {} out · {} total tokens",
                usage.input, usage.output, usage.total
            ))
            .font(k.ty.small)
            .color(c.text_muted)
            .wrap(),
        );
    }
    let mut body = col()
        .w_full()
        .gap(6.0)
        .child(header)
        .child(el().w_full().h(1.0).fill(c.border_base));
    if let Some(error) = runs.error() {
        body = body.child(
            text(error)
                .role("alert")
                .font(k.ty.ui)
                .color(c.danger.fg)
                .wrap(),
        );
    }
    let events = runs.events();
    if runs.window_full() {
        body = body.child(
            text("Showing the latest 200 events. Earlier events are not available.")
                .font(k.ty.small)
                .color(c.text_muted)
                .wrap(),
        );
    }
    let mut titles: BTreeMap<&str, &str> = BTreeMap::new();
    for event in events {
        body = body.child(run_event(k, &style, event, &titles));
        if matches!(event.event.as_str(), "tool.call" | "avenor.tool.start")
            && let Some(id) = event.tool_call_id.as_deref()
        {
            titles.insert(id, event.summary.as_str());
        }
    }
    if events.is_empty() {
        body = body.child(
            text("No events yet.")
                .font(k.ty.ui)
                .color(c.text_muted)
                .wrap(),
        );
    }
    if let Some(output) = runs.output().filter(|output| !output.trim().is_empty()) {
        body = body
            .child(el().w_full().h(1.0).fill(c.border_base))
            .child(text("Final output").font(k.ty.ui_medium).color(c.text_base))
            .child(
                Markdown::borrowed()
                    .style(style.markdown.clone())
                    .scroll_wide(frame.layout != Layout::Wide)
                    .wrap_anywhere(true)
                    .tasks_read_only()
                    .selectable(true)
                    .build_str(k, output),
            );
        if runs.truncated_output() {
            body = body.child(
                text("The final output was truncated.")
                    .font(k.ty.small)
                    .color(c.text_muted),
            );
        }
    }
    Some(
        col()
            .key("run-inspector")
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .gap(8.0)
            .on_key(|s: &mut State, ev: &rune::KeyEvent, _: &mut Tx| {
                if ev.key != rune::Key::Escape {
                    return false;
                }
                s.model.dispatch(Action::CloseRun);
                true
            })
            .child(
                col()
                    .key("run-inspector-body")
                    .w_full()
                    .grow(1.0)
                    .min_h(0.0)
                    .scroll(Default::default())
                    .px(gutter)
                    .py(12.0)
                    .child(body),
            ),
    )
}

fn run_event_text(
    event: &derby_wire::derby::AvenorRunEvent,
    titles: &BTreeMap<&str, &str>,
) -> String {
    let raw = event.summary.as_str();
    let mut summary = raw.to_owned();
    if let Some(id) = event.tool_call_id.as_deref()
        && let Some(title) = titles.get(id)
        && let Some(rest) = raw.strip_prefix(id)
    {
        summary = format!("{title}{rest}");
    }
    let status = event.status.as_deref().unwrap_or_default();
    if status.is_empty() || summary == status || summary.ends_with(&format!("· {status}")) {
        summary
    } else {
        format!("{summary} · {status}")
    }
}

fn run_event(
    k: &Kit,
    style: &TranscriptStyle,
    event: &derby_wire::derby::AvenorRunEvent,
    titles: &BTreeMap<&str, &str>,
) -> El {
    let c = &k.c;
    let name = event.event.as_str();
    if matches!(name, "agent.message_chunk" | "avenor.message.delta") {
        return text(event.summary.as_str())
            .font(style.prose)
            .color(c.text_base)
            .wrap_anywhere()
            .selectable(true);
    }
    let (label, color) = match name {
        "agent.thought_chunk" => ("reasoning", c.text_muted),
        "permission.request" => ("permission", c.warning.fg),
        "tool.call" | "avenor.tool.start" => ("tool", c.text_base),
        "tool.call_update" | "avenor.tool.update" | "avenor.tool.end" => ("tool", c.text_muted),
        "session.end" => ("end", c.text_muted),
        "agent.status" => ("status", c.text_muted),
        _ => (name, c.text_muted),
    };
    row()
        .w_full()
        .gap(8.0)
        .child(
            text(label)
                .font(k.ty.small)
                .color(c.icon_muted)
                .w(84.0)
                .shrink()
                .truncate(),
        )
        .child(
            text(run_event_text(event, titles))
                .font(k.ty.small)
                .color(color)
                .grow(1.0)
                .min_w(0.0)
                .wrap_anywhere(),
        )
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn event(value: serde_json::Value) -> derby_wire::derby::AvenorRunEvent {
        serde_json::from_value(value).unwrap()
    }

    #[test]
    fn run_event_resolves_tool_titles_and_dedupes_status() {
        let mut titles = BTreeMap::new();
        titles.insert("call-1", "Inspect the route cache");
        let update = event(json!({
            "seq": 4,
            "ts": 1,
            "event": "tool.call_update",
            "summary": "call-1 · completed",
            "tool_call_id": "call-1",
            "status": "completed"
        }));
        assert_eq!(
            run_event_text(&update, &titles),
            "Inspect the route cache · completed"
        );
        let bare = event(json!({
            "seq": 5,
            "ts": 1,
            "event": "tool.call_update",
            "summary": "call-1",
            "tool_call_id": "call-1",
            "status": "completed"
        }));
        assert_eq!(
            run_event_text(&bare, &titles),
            "Inspect the route cache · completed"
        );
        let titled = event(json!({
            "seq": 6,
            "ts": 1,
            "event": "avenor.tool.start",
            "summary": "Run the cache restart test",
            "tool_call_id": "call-2",
            "status": "running"
        }));
        assert_eq!(
            run_event_text(&titled, &titles),
            "Run the cache restart test · running"
        );
        let already = event(json!({
            "seq": 7,
            "ts": 1,
            "event": "tool.call_update",
            "summary": "call-2 · completed",
            "tool_call_id": "call-2",
            "status": "completed"
        }));
        titles.insert("call-2", "Run the cache restart test");
        assert_eq!(
            run_event_text(&already, &titles),
            "Run the cache restart test · completed"
        );
        let same = event(json!({
            "seq": 8,
            "ts": 1,
            "event": "tool.call_update",
            "summary": "completed",
            "status": "completed"
        }));
        assert_eq!(run_event_text(&same, &titles), "completed");
        let suffix = event(json!({
            "seq": 9,
            "ts": 1,
            "event": "tool.call_update",
            "summary": "ran the tests · completed",
            "status": "completed"
        }));
        assert_eq!(
            run_event_text(&suffix, &titles),
            "ran the tests · completed"
        );
    }

    #[test]
    fn omitted_runs_render_a_muted_notice() {
        let mut s = crate::State::default();
        let (_, load) = crate::SCENES
            .iter()
            .find(|(name, _)| *name == "transcript-avenor-runs")
            .unwrap();
        load(&mut s);
        s.model.transcript_mut("b").unwrap().runs_truncated = true;
        let mut rt = crate::app()
            .with_state(s)
            .headless_runtime((1280.0, 800.0), rune::Env::new(true, 1.0));
        rt.frame(0.0);
        let tree = rt.accessibility_json().to_string();
        assert!(
            tree.contains("Some runs were omitted (limit reached)."),
            "{tree}"
        );
    }

    #[test]
    fn parses_invoked_and_mentioned_poo_skill_blocks() {
        let invoked = "/saddle-up check the diff\n\n<skill name=\"saddle-up\" location=\"/Users/douglasbrown/.agents/skills/saddle-up/SKILL.md\">\nThe person invoked this skill by name for the request above.\n\n# Saddle Up\nLong instructions here.\n</skill>";
        assert_eq!(
            parse_user_message(invoked),
            UserMessage {
                body: "/saddle-up check the diff",
                skills: vec![UserSkill {
                    kind: UserSkillKind::Invoked,
                    name: "saddle-up".into(),
                }],
            }
        );

        let with_mentioned = format!(
            "{invoked}\n\n<mentioned_skills>\nThe person's message above names these skills.\n- [design-lint](/Users/douglasbrown/.agents/skills/design-lint/SKILL.md)\n</mentioned_skills>"
        );
        assert_eq!(
            parse_user_message(&with_mentioned),
            UserMessage {
                body: "/saddle-up check the diff",
                skills: vec![
                    UserSkill {
                        kind: UserSkillKind::Invoked,
                        name: "saddle-up".into(),
                    },
                    UserSkill {
                        kind: UserSkillKind::Mentioned,
                        name: "design-lint".into(),
                    },
                ],
            }
        );

        let skill_only = "<skill name=\"saddle-up\" location=\"/tmp/SKILL.md\">\nBody\n</skill>";
        assert_eq!(
            parse_user_message(skill_only),
            UserMessage {
                body: "",
                skills: vec![UserSkill {
                    kind: UserSkillKind::Invoked,
                    name: "saddle-up".into(),
                }],
            }
        );

        let plain_prose = "please explain how <skill> tags work in poo";
        assert_eq!(
            parse_user_message(plain_prose),
            UserMessage {
                body: plain_prose,
                skills: vec![],
            }
        );

        let multiple = "/a /b\n\n<skill name=\"a\" location=\"/a\">\nA\n</skill>\n\n<skill name=\"b\" location=\"/b\">\nB\n</skill>";
        assert_eq!(
            parse_user_message(multiple),
            UserMessage {
                body: "/a /b",
                skills: vec![
                    UserSkill {
                        kind: UserSkillKind::Invoked,
                        name: "a".into(),
                    },
                    UserSkill {
                        kind: UserSkillKind::Invoked,
                        name: "b".into(),
                    },
                ],
            }
        );

        let prose_with_example = "Example:\n\n<skill name=\"demo\" location=\"/x\">\nfoo\n</skill>\n\nNow review this.\n\n<skill name=\"review\" location=\"/y\">\nbar\n</skill>";
        assert_eq!(
            parse_user_message(prose_with_example),
            UserMessage {
                body: "Example:\n\n<skill name=\"demo\" location=\"/x\">\nfoo\n</skill>\n\nNow review this.",
                skills: vec![UserSkill {
                    kind: UserSkillKind::Invoked,
                    name: "review".into(),
                }],
            }
        );

        let crlf = "/saddle-up\r\n\r\n<skill name=\"saddle-up\" location=\"/a\">\r\nBody\r\n</skill>\r\n\r\n<mentioned_skills>\r\n- [commit](/b)\r\n</mentioned_skills>";
        assert_eq!(
            parse_user_message(crlf),
            UserMessage {
                body: "/saddle-up",
                skills: vec![
                    UserSkill {
                        kind: UserSkillKind::Invoked,
                        name: "saddle-up".into(),
                    },
                    UserSkill {
                        kind: UserSkillKind::Mentioned,
                        name: "commit".into(),
                    },
                ],
            }
        );

        let empty_body = "<skill name=\"empty\" location=\"/e\"></skill>";
        assert_eq!(
            parse_user_message(empty_body),
            UserMessage {
                body: "",
                skills: vec![UserSkill {
                    kind: UserSkillKind::Invoked,
                    name: "empty".into(),
                }],
            }
        );

        let leading_multibyte =
            "👋 do the thing\n\n<skill name=\"saddle-up\" location=\"/a\">\nBody\n</skill>";
        assert_eq!(
            parse_user_message(leading_multibyte),
            UserMessage {
                body: "👋 do the thing",
                skills: vec![UserSkill {
                    kind: UserSkillKind::Invoked,
                    name: "saddle-up".into(),
                }],
            }
        );

        let cjk_and_quotes =
            "“日本語” で確認して\n\n<skill name=\"review\" location=\"/b\">\nBody\n</skill>";
        assert_eq!(
            parse_user_message(cjk_and_quotes),
            UserMessage {
                body: "“日本語” で確認して",
                skills: vec![UserSkill {
                    kind: UserSkillKind::Invoked,
                    name: "review".into(),
                }],
            }
        );
    }

    #[test]
    fn invoked_skill_renders_as_compact_chip_without_body() {
        let mut s = crate::State::default();
        let (_, load) = crate::SCENES
            .iter()
            .find(|(name, _)| *name == "sidebar-selected")
            .unwrap();
        load(&mut s);
        s.model
            .transcript_mut("b")
            .unwrap()
            .entries
            .push(Entry::User(
                "/saddle-up review this\n\n<skill name=\"saddle-up\" location=\"/Users/douglasbrown/.agents/skills/saddle-up/SKILL.md\">\nThe person invoked this skill by name.\n\nSECRET SKILL BODY TEXT\n</skill>".into(),
            ));
        let mut rt = crate::app()
            .with_state(s)
            .headless_runtime((1280.0, 800.0), rune::Env::new(true, 1.0));
        rt.frame(0.0);
        let tree = rt.accessibility_json().to_string();
        assert!(tree.contains("/saddle-up review this"), "{tree}");
        assert!(tree.contains("skill: saddle-up"), "{tree}");
        assert!(!tree.contains("SECRET SKILL BODY TEXT"), "{tree}");
        assert!(!tree.contains("location="), "{tree}");
    }
}
