//! Shared Ettin-style chat primitives: roster strip, message cards, permission
//! cards and target-chip composer. Rooms and groups render the same pieces.
use crate::{Frame, State};
use derby_theme::TranscriptStyle;
use rune::{Align, Color, El, HasPopup, Key, Side, TextEdit, Tx, col, el, icon, row, text};
use rune_kit_core::{Markdown, Spinner, TextArea};
use std::collections::BTreeSet;
use std::rc::Rc;

type NamedHandler = Box<dyn Fn(&mut State, &str)>;
type StateHandler = Box<dyn Fn(&mut State)>;
type EditHandler = Box<dyn for<'a> Fn(&'a mut State) -> Option<&'a mut TextEdit>>;
type SharedSelect = Rc<dyn Fn(&mut State, &str)>;
type SharedNamed = Rc<NamedHandler>;
type SharedState = Rc<StateHandler>;
type SharedEdit = Rc<EditHandler>;

/// The semantic state one participant chip displays.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ParticipantStatus {
    Idle,
    Working,
    Waiting,
    Errored,
    Offline,
}

impl ParticipantStatus {
    fn label(self) -> &'static str {
        match self {
            Self::Idle => "Idle",
            Self::Working => "Working",
            Self::Waiting => "Waiting",
            Self::Errored => "Errored",
            Self::Offline => "Offline",
        }
    }
}

/// One participant shown in a roster strip or target-chip composer.
#[derive(Clone, Debug)]
pub struct ParticipantChip {
    pub id: String,
    pub name: String,
    pub harness: Option<String>,
    pub subtitle: Option<String>,
    pub role: Option<String>,
    pub status: ParticipantStatus,
    pub steer: bool,
    pub queued_count: u64,
    pub active_tool: Option<String>,
    pub clickable: bool,
}

/// A semantic participant status dot or spinner.
pub fn status_dot(frame: Frame, status: ParticipantStatus) -> El {
    let k = frame.k;
    let c = &k.c;
    if status == ParticipantStatus::Working {
        return Spinner::new()
            .size(12.0)
            .color(c.bg_accent)
            .build(k)
            .role("status")
            .label("Working");
    }
    let color = match status {
        ParticipantStatus::Waiting => c.warning.fg,
        ParticipantStatus::Errored => c.danger.fg,
        ParticipantStatus::Idle | ParticipantStatus::Offline => c.text_muted,
        ParticipantStatus::Working => unreachable!(),
    };
    el().size(7.0, 7.0)
        .radius(3.5)
        .fill(color)
        .role("status")
        .label(status.label())
}

/// A horizontal, wrapping strip of participant chips.
pub fn roster_strip(
    frame: Frame,
    participants: &[ParticipantChip],
    trailing: Option<El>,
    on_select: impl Fn(&mut State, &str) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let select: SharedSelect = Rc::new(on_select);
    let mut strip = row()
        .key("roster-strip")
        .role("group")
        .label("Participants")
        .w_full()
        .gap(6.0)
        .flex_wrap()
        .center_y();
    for (index, participant) in participants.iter().enumerate() {
        let accent = derby_theme::participant_color_at(k, index);
        let mut label = format!(
            "{}, {}",
            participant.name,
            participant.status.label().to_lowercase()
        );
        if let Some(role) = participant.role.as_deref().filter(|role| !role.is_empty()) {
            label.push_str(&format!(", {role}"));
        }
        if let Some(subtitle) = &participant.subtitle {
            label.push_str(&format!(", {subtitle}"));
        }
        let mut chip = row()
            .key(format!("roster-{}", participant.id))
            .role(if participant.clickable {
                "button"
            } else {
                "group"
            })
            .label(&label)
            .h(frame.layout.target(30.0))
            .px(8.0)
            .gap(6.0)
            .center_y()
            .radius(k.radius.md)
            .fill(c.layer_01)
            .border(1.0, c.border_base)
            .child(
                status_dot(frame, participant.status)
                    .key(format!("roster-{}-status", participant.id)),
            );
        if let Some(harness) = participant.harness.as_deref() {
            chip = chip.child(
                icon(crate::icons::harness_icon(harness), 14.0)
                    .color(c.text_muted)
                    .a11y_hidden(),
            );
        }
        chip = chip.child(
            text(&participant.name)
                .font(k.ty.ui_medium)
                .color(accent)
                .shrink(),
        );
        if let Some(role) = participant.role.as_deref().filter(|role| !role.is_empty()) {
            chip = chip.child(
                text(format!("· {role}"))
                    .font(k.ty.small)
                    .color(c.text_muted)
                    .truncate(),
            );
        }
        if let Some(subtitle) = participant.subtitle.as_deref() {
            chip = chip.child(
                text(subtitle)
                    .font(k.ty.small)
                    .color(c.text_muted)
                    .truncate(),
            );
        }
        if let Some(tool) = participant.active_tool.as_deref() {
            chip = chip.child(
                row()
                    .key(format!("roster-{}-tool", participant.id))
                    .role("status")
                    .label(format!("Tool: {tool}"))
                    .px(5.0)
                    .py(1.0)
                    .radius(k.radius.md)
                    .fill(c.bg_base)
                    .border(1.0, c.border_base)
                    .child(text(tool).font(k.ty.mono).color(c.text_muted).truncate()),
            );
        }
        if participant.clickable {
            let id = participant.id.clone();
            let select = Rc::clone(&select);
            chip = chip
                .focusable(true)
                .press_on_return()
                .focus_ring(2.0, -1.0, c.bg_accent)
                .hover_fill(c.hover)
                .press_fill(c.pressed)
                .on_press(move |s: &mut State, _: &mut Tx| select(s, &id));
        }
        strip = strip.child(chip);
    }
    if let Some(trailing) = trailing {
        strip = strip.child(trailing);
    }
    strip
}

/// Who wrote a message card.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum MessageAuthor {
    Human,
    Participant,
    System,
}

/// One durable or streaming chat message.
pub struct MessageCard<'a> {
    pub key: &'a str,
    pub author: &'a str,
    pub author_kind: MessageAuthor,
    pub author_harness: Option<&'a str>,
    pub targets: &'a [String],
    pub timestamp: Option<&'a str>,
    pub depth: u64,
    pub mode: Option<&'a str>,
    pub body: &'a str,
    pub streaming: bool,
    pub active_tool: Option<&'a str>,
    pub participants: &'a [String],
}

fn strip_room_tokens(body: &str) -> (String, Vec<String>) {
    let mut out = String::new();
    let mut tokens = Vec::new();
    let mut rest = body;
    while let Some(start) = rest.find("<|room:") {
        out.push_str(&rest[..start]);
        let after = &rest[start + "<|room:".len()..];
        let Some(end) = after.find("|>") else {
            out.push_str(&rest[start..]);
            rest = "";
            break;
        };
        let token = after[..end].trim();
        if !token.is_empty() {
            tokens.push(token.to_owned());
        }
        rest = &after[end + 2..];
        if out.ends_with(' ') && rest.starts_with(' ') {
            rest = &rest[1..];
        }
    }
    out.push_str(rest);
    (out.trim().to_owned(), tokens)
}

fn highlight_mentions(body: &str, names: &[String]) -> String {
    let spans = crate::room_target::find_mentions_for_names(body, names, &[], false);
    if spans.is_empty() {
        return body.to_owned();
    }
    let mut out = String::with_capacity(body.len() + spans.len() * 2);
    let mut cursor = 0usize;
    for span in spans {
        out.push_str(&body[cursor..span.start]);
        out.push('`');
        out.push_str(&body[span.start..span.end]);
        out.push('`');
        cursor = span.end;
    }
    out.push_str(&body[cursor..]);
    out
}

/// One message card with author badge, target/depth metadata and Markdown body.
pub fn message_card(frame: Frame, style: &TranscriptStyle, card: MessageCard<'_>) -> El {
    let k = frame.k;
    let c = &k.c;
    let (author_color, author_fill) = match card.author_kind {
        MessageAuthor::Human => (c.submit_fg, c.bg_accent),
        MessageAuthor::Participant => {
            let color = crate::room_target::roster_color(k, card.participants, card.author);
            (color, color.alpha(0.14))
        }
        MessageAuthor::System => (c.text_muted, c.pressed),
    };
    let border = if card.streaming {
        crate::room_target::roster_color(k, card.participants, card.author).alpha(0.5)
    } else {
        c.border_base
    };
    let mut author_badge = row()
        .key(format!("{}-author", card.key))
        .px(7.0)
        .py(2.0)
        .gap(5.0)
        .center_y()
        .radius(k.radius.md)
        .fill(author_fill);
    if let Some(harness) = card.author_harness {
        author_badge = author_badge.child(
            icon(crate::icons::harness_icon(harness), 12.0)
                .color(author_color)
                .a11y_hidden(),
        );
    }
    author_badge = author_badge.child(
        text(card.author)
            .font(k.ty.small_medium)
            .color(author_color)
            .truncate(),
    );
    let mut header = row().w_full().center_y().gap(6.0).child(author_badge);
    if !card.targets.is_empty() {
        let mut targets = row()
            .gap(4.0)
            .center_y()
            .child(text("→").font(k.ty.small).color(c.text_muted));
        for target in card.targets {
            let color = crate::room_target::roster_color(k, card.participants, target);
            targets = targets.child(
                row()
                    .key(format!("{}-target-{target}", card.key))
                    .px(6.0)
                    .py(1.0)
                    .radius(k.radius.md)
                    .fill(color.alpha(0.14))
                    .child(
                        text(format!("@{target}"))
                            .font(k.ty.small_medium)
                            .color(color)
                            .truncate(),
                    ),
            );
        }
        header = header.child(targets);
    }
    let depth_label = match (card.depth, card.mode) {
        (depth, Some(mode)) if depth > 0 => Some(format!("round {depth} · {mode}")),
        (depth, None) if depth > 0 => Some(format!("round {depth}")),
        (_, Some(mode)) => Some(mode.to_owned()),
        _ => None,
    };
    if let Some(label) = depth_label {
        header = header.child(
            text(label)
                .key(format!("{}-depth", card.key))
                .font(k.ty.small_medium)
                .color(c.text_muted)
                .px(6.0)
                .py(1.0)
                .radius(k.radius.md)
                .border(1.0, c.border_base),
        );
    }
    header = header.child(el().grow(1.0));
    if let Some(tool) = card.active_tool {
        header = header.child(
            row()
                .key(format!("{}-tool", card.key))
                .role("status")
                .label(format!("Tool: {tool}"))
                .px(6.0)
                .py(1.0)
                .radius(k.radius.md)
                .fill(c.bg_base)
                .border(1.0, c.border_base)
                .child(text(tool).font(k.ty.mono).color(c.text_muted).truncate()),
        );
    }
    if let Some(timestamp) = card.timestamp {
        header = header.child(
            text(timestamp)
                .font(k.ty.small)
                .color(c.text_muted)
                .shrink(),
        );
    }
    let mut message = col()
        .key(card.key)
        .role("article")
        .label(format!("{} message", card.author))
        .w_full()
        .gap(6.0)
        .px(12.0)
        .py(10.0)
        .radius(k.radius.md)
        .fill(c.layer_01)
        .border(1.0, border)
        .child(header);
    let (body, tokens) = strip_room_tokens(card.body);
    let parsed_user = (card.author_kind == MessageAuthor::Human)
        .then(|| crate::conversation::parse_user_message(&body));
    let display_body = parsed_user
        .as_ref()
        .map_or(body.as_str(), |parsed| parsed.body);
    if !tokens.is_empty() {
        let mut tokens_row = row()
            .key(format!("{}-tokens", card.key))
            .gap(4.0)
            .flex_wrap()
            .center_y();
        for (index, token) in tokens.iter().enumerate() {
            tokens_row = tokens_row.child(
                row()
                    .key(format!("{}-token-{index}", card.key))
                    .px(6.0)
                    .py(1.0)
                    .radius(k.radius.md)
                    .fill(c.bg_base)
                    .border(1.0, c.border_base)
                    .child(text(token).font(k.ty.small_medium).color(c.text_muted)),
            );
        }
        message = message.child(tokens_row);
    }
    if !display_body.is_empty() {
        let highlighted = highlight_mentions(display_body, card.participants);
        message = message.child(
            Markdown::borrowed()
                .style(style.markdown.clone())
                .scroll_wide(style.layout != derby_theme::Layout::Wide)
                .wrap_anywhere(true)
                .tasks_read_only()
                .selectable(true)
                .streaming_motion(false)
                .build_str(k, &highlighted)
                .key(format!("{}-body", card.key)),
        );
    }
    if let Some(parsed) = &parsed_user
        && !parsed.skills.is_empty()
    {
        message = message.child(crate::conversation::skill_chips(
            k,
            &format!("{}-skill", card.key),
            &parsed.skills,
        ));
    }
    if card.streaming {
        message = message.child(
            row()
                .key(format!("{}-working", card.key))
                .role("status")
                .label("Working")
                .gap(6.0)
                .center_y()
                .child(
                    Spinner::new()
                        .size(12.0)
                        .color(crate::room_target::roster_color(
                            k,
                            card.participants,
                            card.author,
                        ))
                        .build(k),
                )
                .child(text("Working").font(k.ty.ui).color(c.text_muted)),
        );
    }
    message
}

/// One pending permission ask shown inline in the room.
pub struct PermissionCard<'a> {
    pub key: &'a str,
    pub head: &'a str,
    pub tool: &'a str,
    pub summary: &'a str,
    pub participants: &'a [String],
}

/// An inline permission card with Allow and Deny actions.
pub fn permission_card(
    frame: Frame,
    style: &TranscriptStyle,
    card: PermissionCard<'_>,
    on_answer: impl Fn(&mut State, &str) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let answer: SharedSelect = Rc::new(on_answer);
    let accent = crate::room_target::roster_color(k, card.participants, card.head);
    let button = |key: String, label: &'static str, decision: &'static str| {
        let answer = Rc::clone(&answer);
        row()
            .key(key)
            .role("button")
            .label(label)
            .focusable(true)
            .press_on_return()
            .h(style.layout.target(32.0))
            .px(14.0)
            .center()
            .radius(k.radius.md)
            .on_press(move |s: &mut State, _: &mut Tx| answer(s, decision))
    };
    let allow_key = format!("{}-allow", card.key);
    let deny_key = format!("{}-deny", card.key);
    let allow = button(allow_key, "Allow", "allow")
        .fill(derby_theme::yellow())
        .hover(c.hover)
        .press(c.pressed)
        .child(
            text("Allow")
                .font(k.ty.ui_medium)
                .color(derby_theme::on_yellow()),
        );
    let deny = button(deny_key, "Deny", "deny")
        .border(1.0, c.border_base)
        .hover_fill(c.hover)
        .child(text("Deny").font(k.ty.ui_medium).color(c.text_base));
    col()
        .key(card.key)
        .role("group")
        .label(format!(
            "{} requests permission for {}",
            card.head, card.tool
        ))
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(k.radius.md)
        .fill(style.permission)
        .border(1.0, c.warning.fg.alpha(0.5))
        .child(
            row()
                .w_full()
                .center_y()
                .gap(8.0)
                .child(
                    row()
                        .key(format!("{}-head", card.key))
                        .px(7.0)
                        .py(2.0)
                        .radius(k.radius.md)
                        .fill(accent.alpha(0.14))
                        .child(
                            text(card.head)
                                .font(k.ty.small_medium)
                                .color(accent)
                                .truncate(),
                        ),
                )
                .child(
                    text("requests permission")
                        .font(k.ty.ui)
                        .color(c.text_muted)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                )
                .child(
                    row()
                        .key(format!("{}-tool", card.key))
                        .px(6.0)
                        .py(1.0)
                        .radius(k.radius.md)
                        .fill(c.bg_base)
                        .border(1.0, c.border_base)
                        .child(text(card.tool).font(k.ty.mono).color(c.text_muted)),
                ),
        )
        .child(
            text(card.summary)
                .key(format!("{}-summary", card.key))
                .font(k.ty.ui)
                .color(c.text_base)
                .wrap(),
        )
        .child(
            row()
                .w_full()
                .center_y()
                .gap(8.0)
                .child(el().grow(1.0))
                .child(deny)
                .child(allow),
        )
}

/// Props for the shared target-chip composer.
pub struct ComposerProps<'a> {
    pub key_prefix: &'a str,
    pub label: &'a str,
    pub placeholder: &'a str,
    pub hint: &'a str,
    pub edit: &'a TextEdit,
    pub participants: &'a [ParticipantChip],
    pub selected_targets: &'a BTreeSet<String>,
    pub send_enabled: bool,
    pub busy: bool,
    pub turn_active: bool,
    pub allow_stop: bool,
    pub read_only: bool,
    pub max_rows: usize,
}

/// State callbacks the shared composer invokes.
pub struct ComposerHandlers {
    pub on_edit_opt: EditHandler,
    pub toggle_target: NamedHandler,
    pub insert_mention: NamedHandler,
    pub send: StateHandler,
    pub stop: Option<StateHandler>,
}

fn mention_query(text: &str) -> Option<&str> {
    let token = text.rsplit(char::is_whitespace).next().unwrap_or("");
    let prefix = token.strip_prefix('@')?;
    (!prefix.contains('@')).then_some(prefix)
}

fn target_chip(
    frame: Frame,
    key: String,
    label: String,
    harness: Option<&str>,
    active: bool,
    accent: Color,
    enabled: bool,
    on_press: impl Fn(&mut State) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let mut chip = row()
        .key(key)
        .role("button")
        .label(label.clone())
        .a11y_selected(active)
        .focusable(enabled)
        .press_on_return()
        .disabled(!enabled)
        .h(frame.layout.target(26.0))
        .px(8.0)
        .gap(5.0)
        .center_y()
        .radius(k.radius.md)
        .border(1.0, if active { accent } else { c.border_base })
        .fill(if active {
            accent.alpha(0.14)
        } else {
            Color::TRANSPARENT
        });
    if let Some(harness) = harness {
        chip = chip.child(
            icon(crate::icons::harness_icon(harness), 13.0)
                .color(if active { accent } else { c.text_muted })
                .a11y_hidden(),
        );
    }
    chip = chip.child(
        text(label)
            .font(if active {
                k.ty.small_medium
            } else {
                k.ty.small
            })
            .color(if active { accent } else { c.text_muted }),
    );
    if enabled {
        chip = chip
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent)
            .on_press(move |s: &mut State, _: &mut Tx| on_press(s));
    }
    chip
}

/// Shared horizontal `All` + per-agent target chip strip driven by
/// [`crate::room_target::EffectiveTarget`], used by both the multi-agent room
/// composer and the multi-agent New Session composer.
pub(crate) fn agent_target_strip(
    frame: Frame,
    key_prefix: &str,
    participants: &[ParticipantChip],
    effective: &crate::room_target::EffectiveTarget,
    on_select_all: impl Fn(&mut State, &mut Tx) + 'static,
    on_select_agent: impl Fn(&mut State, &mut Tx, &ParticipantChip) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let chip_height = frame.target(28.0);
    let all_selected = matches!(effective, crate::room_target::EffectiveTarget::All);
    let select_agent = Rc::new(on_select_agent);
    let mut strip = row()
        .key(format!("{key_prefix}-targets"))
        .role("group")
        .label("Target agent")
        .w_full()
        .gap(4.0)
        .px(8.0)
        .pt(8.0)
        .center_y()
        .scroll_x()
        .child(
            row()
                .key(format!("{key_prefix}-target-all"))
                .role("button")
                .label("Target: All agents")
                .a11y_selected(all_selected)
                .focusable(true)
                .press_on_return()
                .h(chip_height)
                .px(9.0)
                .center_y()
                .shrink()
                .radius(k.radius.md)
                .border(
                    1.0,
                    if all_selected {
                        c.bg_accent
                    } else {
                        Color::TRANSPARENT
                    },
                )
                .fill(if all_selected {
                    c.bg_accent.alpha(0.14)
                } else {
                    Color::TRANSPARENT
                })
                .hover_fill(c.hover)
                .focus_ring(2.0, -1.0, c.bg_accent)
                .child(text("All").font(k.ty.ui_medium).color(if all_selected {
                    c.text_base
                } else {
                    c.text_muted
                }))
                .on_press(on_select_all),
        );
    for participant in participants {
        let selected = match effective {
            crate::room_target::EffectiveTarget::All => false,
            crate::room_target::EffectiveTarget::Agents(names) => names
                .iter()
                .any(|n| n.eq_ignore_ascii_case(&participant.name)),
        };
        let status_label = match participant.status {
            ParticipantStatus::Idle => "idle",
            ParticipantStatus::Working => "working",
            ParticipantStatus::Waiting => "waiting for permission",
            ParticipantStatus::Errored => "errored",
            ParticipantStatus::Offline => "offline",
        };
        let mut chip = row()
            .key(format!("{key_prefix}-target-{}", participant.id))
            .role("button")
            .label(format!("Target: {}, {status_label}", participant.name))
            .a11y_selected(selected)
            .focusable(true)
            .press_on_return()
            .h(chip_height)
            .px(8.0)
            .gap(6.0)
            .center_y()
            .shrink()
            .radius(k.radius.md)
            .border(
                1.0,
                if selected {
                    c.bg_accent
                } else {
                    Color::TRANSPARENT
                },
            )
            .fill(if selected {
                c.bg_accent.alpha(0.14)
            } else {
                Color::TRANSPARENT
            })
            .hover_fill(c.hover)
            .focus_ring(2.0, -1.0, c.bg_accent);
        if let Some(harness) = participant.harness.as_deref() {
            chip = chip.child(
                icon(crate::icons::harness_icon(harness), 14.0)
                    .color(if selected { c.text_base } else { c.text_muted })
                    .a11y_hidden(),
            );
        }
        let cloned = participant.clone();
        let on_agent = Rc::clone(&select_agent);
        chip = chip
            .child(
                text(&participant.name)
                    .font(k.ty.ui_medium)
                    .color(if selected { c.text_base } else { c.text_muted })
                    .shrink(),
            )
            .child(crate::room::status_slot(frame, participant.status))
            .on_press(move |s: &mut State, tx: &mut Tx| on_agent(s, tx, &cloned));
        strip = strip.child(chip);
    }
    strip
}

/// Returns true when multi-agent composers should replace the horizontal target
/// chip strip with a compact footer button and modal target picker.
pub(crate) fn compact_target_mode(frame: Frame, participant_count: usize) -> bool {
    participant_count > 1 && (frame.height < 320.0 || (frame.compact() && frame.height < 500.0))
}

pub(crate) struct CompactTargetSpec<'a> {
    pub key_prefix: &'a str,
    pub participants: &'a [ParticipantChip],
    pub effective: &'a crate::room_target::EffectiveTarget,
    pub show_status: bool,
}

/// Shared compact-height footer target button used by both the multi-agent room
/// composer and the multi-agent New Session composer.
pub(crate) fn compact_target_button(
    frame: Frame,
    spec: CompactTargetSpec<'_>,
    open: bool,
    on_toggle: impl Fn(&mut State, &mut Tx) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let any_waiting = spec.show_status
        && spec
            .participants
            .iter()
            .any(|p| p.status == ParticipantStatus::Waiting);
    let (label, harness, status) = match spec.effective {
        crate::room_target::EffectiveTarget::All => {
            ("All".to_owned(), None, ParticipantStatus::Idle)
        }
        crate::room_target::EffectiveTarget::Agents(names) if names.len() == 1 => {
            let p = spec
                .participants
                .iter()
                .find(|p| p.name.eq_ignore_ascii_case(&names[0]));
            (
                names[0].clone(),
                p.and_then(|p| p.harness.clone()),
                p.map_or(ParticipantStatus::Idle, |p| p.status),
            )
        }
        crate::room_target::EffectiveTarget::Agents(names) => (
            format!("{} agents", names.len()),
            None,
            ParticipantStatus::Idle,
        ),
    };
    let display_status = if any_waiting {
        ParticipantStatus::Waiting
    } else if spec.show_status {
        status
    } else {
        ParticipantStatus::Idle
    };
    let mut btn = row()
        .key(format!("{}-target-compact", spec.key_prefix))
        .role("button")
        .label(if any_waiting {
            format!("Target: {label}, waiting for permission")
        } else {
            format!("Target: {label}")
        })
        .has_popup(HasPopup::Dialog)
        .expanded(open)
        .focusable(true)
        .press_on_return()
        .h(frame.target(32.0))
        .px(8.0)
        .gap(6.0)
        .center_y()
        .shrink()
        .radius(k.radius.md)
        .border(1.0, if open { c.bg_accent } else { c.border_base })
        .hover_fill(c.hover)
        .focus_ring(2.0, -1.0, c.bg_accent);
    if let Some(harness) = harness.as_deref() {
        btn = btn.child(
            icon(crate::icons::harness_icon(harness), 14.0)
                .color(c.text_base)
                .a11y_hidden(),
        );
    }
    btn = btn.child(text(&label).font(k.ty.ui_medium).color(c.text_base));
    if display_status != ParticipantStatus::Idle {
        btn = btn.child(crate::room::status_slot(frame, display_status));
    }
    btn.child(icon(k.glyph.chevron_down, 13.0).color(c.icon_muted))
        .on_press(move |s: &mut State, tx: &mut Tx| on_toggle(s, tx))
}

/// Shared compact-height modal target picker popover used by both the multi-agent
/// room composer and the multi-agent New Session composer.
pub(crate) fn compact_target_popover(
    frame: Frame,
    spec: CompactTargetSpec<'_>,
    on_dismiss: impl Fn(&mut State) + 'static,
    on_select_all: impl Fn(&mut State, &mut Tx) + 'static,
    on_select_agent: impl Fn(&mut State, &mut Tx, &ParticipantChip) + 'static,
) -> El {
    let k = frame.k;
    let c = &k.c;
    let prefix = spec.key_prefix;
    let anchor = format!("{prefix}-target-compact");
    let all_selected = matches!(spec.effective, crate::room_target::EffectiveTarget::All);
    let select_agent = Rc::new(on_select_agent);
    let mut list = col()
        .role("listbox")
        .label("Target agent")
        .w_full()
        .gap(2.0)
        .min_h(0.0)
        .shrink()
        .scroll(Default::default())
        .child(
            row()
                .key(format!("{prefix}-compact-target-all"))
                .role("option")
                .label("All agents")
                .a11y_selected(all_selected)
                .focusable(true)
                .press_on_return()
                .w_full()
                .h(frame.target(36.0))
                .px(10.0)
                .center_y()
                .radius(k.radius.md)
                .fill(if all_selected {
                    c.bg_accent.alpha(0.14)
                } else {
                    Color::TRANSPARENT
                })
                .hover_fill(c.hover)
                .child(text("All").font(k.ty.ui_medium).color(c.text_base))
                .on_press(move |s: &mut State, tx: &mut Tx| on_select_all(s, tx)),
        );
    for participant in spec.participants {
        let selected = match spec.effective {
            crate::room_target::EffectiveTarget::All => false,
            crate::room_target::EffectiveTarget::Agents(names) => names
                .iter()
                .any(|n| n.eq_ignore_ascii_case(&participant.name)),
        };
        let cloned = participant.clone();
        let on_agent = Rc::clone(&select_agent);
        let mut item = row()
            .key(format!("{prefix}-compact-target-{}", participant.id))
            .role("option")
            .label(&participant.name)
            .a11y_selected(selected)
            .focusable(true)
            .press_on_return()
            .w_full()
            .h(frame.target(36.0))
            .px(10.0)
            .gap(8.0)
            .center_y()
            .radius(k.radius.md)
            .fill(if selected {
                c.bg_accent.alpha(0.14)
            } else {
                Color::TRANSPARENT
            })
            .hover_fill(c.hover);
        if let Some(harness) = participant.harness.as_deref() {
            item = item.child(
                icon(crate::icons::harness_icon(harness), 14.0)
                    .color(c.text_muted)
                    .a11y_hidden(),
            );
        }
        item = item.child(
            text(&participant.name)
                .font(k.ty.ui_medium)
                .color(c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        );
        if spec.show_status {
            item = item.child(crate::room::status_slot(frame, participant.status));
        }
        list =
            list.child(item.on_press(move |s: &mut State, tx: &mut Tx| on_agent(s, tx, &cloned)));
    }
    col()
        .key(format!("{prefix}-compact-targets-popover"))
        .role("dialog")
        .label("Choose target agent")
        .modal(true, on_dismiss)
        .focus_return(anchor.clone())
        .w((frame.width - 24.0).min(260.0))
        .max_h(frame.height * 0.55)
        .anchored_fit(anchor, Side::Top, Align::Start, 4.0)
        .anchored_in("main")
        .radius(k.radius.lg)
        .fill(c.surface_float)
        .border(1.0, c.border_base)
        .shadow(2.0, 8.0, Color::BLACK.alpha(0.24))
        .padding(6.0)
        .child(list)
}

/// Shared composer footer hint label that collapses to a spacer when empty.
pub(crate) fn composer_footer_hint(frame: Frame, hint: Option<&str>, key: Option<&str>) -> El {
    match hint.filter(|text| !text.is_empty()) {
        Some(hint_text) => {
            let mut label = text(hint_text)
                .font(frame.k.ty.small)
                .color(frame.k.c.text_muted)
                .grow(1.0)
                .min_w(0.0)
                .truncate();
            if let Some(key) = key {
                label = label.key(key);
            }
            label
        }
        None => el().grow(1.0),
    }
}

/// The shared target-chip composer with `@mention` suggestions and Stop.
pub fn composer(frame: Frame, props: ComposerProps<'_>, handlers: ComposerHandlers) -> El {
    let k = frame.k;
    let c = &k.c;
    let style = derby_theme::ComposerStyle::new(k, frame.touch);
    let on_edit: SharedEdit = Rc::new(handlers.on_edit_opt);
    let toggle_target: SharedNamed = Rc::new(handlers.toggle_target);
    let insert_mention: SharedNamed = Rc::new(handlers.insert_mention);
    let send: SharedState = Rc::new(handlers.send);
    let stop: Option<SharedState> = handlers.stop.map(Rc::new);
    let prefix = props.key_prefix;
    let read_only = props.read_only;

    let mut targets = row()
        .key(format!("{prefix}-targets"))
        .role("group")
        .label("Message targets")
        .w_full()
        .gap(4.0)
        .flex_wrap()
        .center_y()
        .px(8.0)
        .pt(8.0);
    let all_toggle = Rc::clone(&toggle_target);
    targets = targets.child(target_chip(
        frame,
        format!("{prefix}-target-all"),
        "All".into(),
        None,
        props.selected_targets.is_empty(),
        c.bg_accent,
        !read_only,
        move |s| all_toggle(s, ""),
    ));
    for (index, participant) in props.participants.iter().enumerate() {
        if participant.name.trim().is_empty() {
            continue;
        }
        let name = participant.name.clone();
        let active = props.selected_targets.contains(&name);
        let accent = derby_theme::participant_color_at(k, index);
        let toggle = Rc::clone(&toggle_target);
        targets = targets.child(target_chip(
            frame,
            format!("{prefix}-target-{}", participant.id),
            format!("@{name}"),
            participant.harness.as_deref(),
            active,
            accent,
            !read_only,
            move |s| toggle(s, &name),
        ));
    }

    let mut suggestions: Option<El> = None;
    if !read_only
        && props.edit.focused
        && let Some(query) = mention_query(&props.edit.text)
    {
        let query_lower = query.to_lowercase();
        let matches: Vec<(usize, &ParticipantChip)> = props
            .participants
            .iter()
            .enumerate()
            .filter(|(_, participant)| {
                !participant.name.trim().is_empty()
                    && participant.name.to_lowercase().starts_with(&query_lower)
            })
            .collect();
        if !matches.is_empty() {
            let mut suggestions_row = row()
                .key(format!("{prefix}-mentions"))
                .role("group")
                .label("Mention suggestions")
                .w_full()
                .gap(4.0)
                .flex_wrap()
                .center_y()
                .px(8.0)
                .pt(4.0);
            for (index, participant) in matches {
                let name = participant.name.clone();
                let insert = Rc::clone(&insert_mention);
                let accent = derby_theme::participant_color_at(k, index);
                let mut mention = row()
                    .key(format!("{prefix}-mention-{}", participant.id))
                    .role("button")
                    .label(format!("Mention @{name}"))
                    .focusable(true)
                    .press_on_return()
                    .h(frame.layout.target(24.0))
                    .px(7.0)
                    .gap(5.0)
                    .center_y()
                    .radius(k.radius.md)
                    .border(1.0, c.border_base)
                    .fill(c.layer_01)
                    .hover_fill(c.hover);
                if let Some(harness) = participant.harness.as_deref() {
                    mention = mention.child(
                        icon(crate::icons::harness_icon(harness), 12.0)
                            .color(c.text_muted)
                            .a11y_hidden(),
                    );
                }
                suggestions_row = suggestions_row.child(
                    mention
                        .child(
                            text(format!("@{name}"))
                                .font(k.ty.small_medium)
                                .color(accent),
                        )
                        .on_press(move |s: &mut State, _: &mut Tx| insert(s, &name)),
                );
            }
            suggestions = Some(suggestions_row);
        }
    }

    let edit_for_field = Rc::clone(&on_edit);
    let edit_for_key = Rc::clone(&on_edit);
    let send_for_field = Rc::clone(&send);
    let mut field_kit = k.clone();
    field_kit.c.text_faint = c.text_muted;
    let field = TextArea::new(props.edit)
        .plain()
        .label(props.label)
        .description(props.hint)
        .read_only(read_only)
        .on_key_preview(move |s: &mut State, event, _| {
            if read_only || !(event.mods.ctrl || event.mods.cmd) {
                return false;
            }
            let j = match &event.key {
                Key::Command(ch) => ch.eq_ignore_ascii_case(&'j'),
                Key::Text(t) => t.eq_ignore_ascii_case("j") || t == "\n",
                _ => false,
            };
            if j && let Some(edit) = edit_for_key(s) {
                edit.insert("\n");
                return true;
            }
            false
        })
        .placeholder(props.placeholder)
        .width(None)
        .auto_grow(1, props.max_rows)
        .wrap_anywhere()
        .on_edit_opt(move |s: &mut State| edit_for_field(s))
        .on_submit(move |s: &mut State, _| {
            if !read_only {
                send_for_field(s);
            }
        })
        .build(&field_kit)
        .min_h(style.target)
        .key(format!("{prefix}-input"));

    let mut tail = row()
        .w_full()
        .px(8.0)
        .pb(8.0)
        .gap(8.0)
        .center_y()
        .child(composer_footer_hint(frame, Some(props.hint), None));
    if props.turn_active
        && props.allow_stop
        && let Some(stop) = stop
    {
        tail = tail.child(
            row()
                .key(format!("{prefix}-stop"))
                .role("button")
                .label("Stop")
                .description("Stop the active turn")
                .focusable(true)
                .press_on_return()
                .h(style.target)
                .px(10.0)
                .center()
                .gap(6.0)
                .radius(k.radius.md)
                .fill(c.danger.bg)
                .border(1.0, c.danger.border)
                .focus_ring(2.0, -1.0, c.bg_accent)
                .hover(c.hover)
                .press(c.pressed)
                .child(icon(&crate::icons::STOP, 14.0).color(c.danger.fg))
                .child(text("Stop").font(k.ty.ui_medium).color(c.danger.fg))
                .on_press(move |s: &mut State, _: &mut Tx| stop(s)),
        );
    }
    let send_button = if props.busy {
        row()
            .key(format!("{prefix}-send"))
            .role("status")
            .label("Sending")
            .busy(true)
            .size(style.target, style.target)
            .center()
            .radius(k.radius.md)
            .fill(derby_theme::yellow())
            .child(
                Spinner::new()
                    .size(16.0)
                    .color(derby_theme::on_yellow())
                    .build(k),
            )
    } else {
        let enabled = props.send_enabled && !read_only;
        let send = Rc::clone(&send);
        let mut button = row()
            .key(format!("{prefix}-send"))
            .role("button")
            .label("Send")
            .description("Send this message")
            .focusable(enabled)
            .press_on_return()
            .disabled(!enabled)
            .min_w(style.target)
            .h(style.target)
            .px(12.0)
            .center()
            .gap(6.0)
            .radius(k.radius.md)
            .focus_ring(2.0, -1.0, c.bg_accent)
            .child(icon(&crate::icons::ARROW_UPWARD, 16.0).color(if enabled {
                derby_theme::on_yellow()
            } else {
                c.text_muted
            }))
            .child(text("Send").font(k.ty.ui_medium).color(if enabled {
                derby_theme::on_yellow()
            } else {
                c.text_muted
            }));
        if enabled {
            button = button
                .fill(derby_theme::yellow())
                .hover(c.hover)
                .press(c.pressed)
                .on_press(move |s: &mut State, _: &mut Tx| send(s));
        } else {
            button = button.border(1.0, style.border);
        }
        button
    };
    tail = tail.child(send_button);

    let mut panel = col()
        .key(format!("{prefix}-composer"))
        .role("group")
        .label("Composer")
        .w_full()
        .fill(style.field)
        .radius(k.radius.lg)
        .border(
            1.0,
            if props.edit.focused {
                style.focus
            } else {
                style.border
            },
        )
        .child(targets);
    if let Some(suggestions) = suggestions {
        panel = panel.child(suggestions);
    }
    panel.child(field).child(tail)
}
