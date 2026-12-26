use super::attention;
use super::*;
use crate::chat_room::{
    self, ComposerHandlers, ComposerProps, MessageAuthor, MessageCard, ParticipantChip,
    ParticipantStatus,
};
use derby_theme::{HEADING, Layout, TranscriptStyle};
use derby_wire::derby;
use rune::{TextEdit, icon};
use rune_kit_core::{Button, ButtonVariant, Markdown, TextArea};
use std::collections::BTreeSet;

/// The read-only explanation a host without an operator credential carries.
const READ_ONLY: &str = "Group writes need an Avenor operator token in Derby's config";

/// The groups board. The list is one hub page; a detail holds the pinned
/// summary, the roster and the post log for one group.
#[derive(Default)]
pub struct Groups {
    pub include_closed: bool,
    pub items: Vec<derby::AvenorGroupSummary>,
    pub next_cursor: Option<String>,
    /// The cursor the next read continues from; set by Load more.
    pub cursor: Option<String>,
    pub load: Load,
    pub detail: Option<GroupDetail>,
}

pub struct GroupDetail {
    pub name: String,
    pub read: Option<derby::AvenorGroupRead>,
    /// Every post this panel has seen, oldest first.
    pub posts: Vec<derby::AvenorGroupPost>,
    /// The highest post sequence read so far; the next read asks after it.
    pub latest: u64,
    pub load: Load,
    /// Whether the pinned summary header shows the full Markdown body.
    pub summary_expanded: bool,
    /// The summary draft while the pinned summary is being edited.
    pub editing: Option<TextEdit>,
    pub conflict: Option<Conflict>,
    pub composer: TextEdit,
    pub notify_members: bool,
    pub notify_targets: BTreeSet<String>,
    pub closing: bool,
    pub close_reason: TextEdit,
    /// A write the composer, Save or Close asked for; the poller takes it.
    pub queued: Option<Write>,
    pub notice: Option<String>,
}

impl GroupDetail {
    pub(crate) fn new(name: String) -> Self {
        Self {
            name,
            read: None,
            posts: vec![],
            latest: 0,
            load: Load::Idle,
            summary_expanded: false,
            editing: None,
            conflict: None,
            composer: Default::default(),
            notify_members: false,
            notify_targets: BTreeSet::new(),
            closing: false,
            close_reason: Default::default(),
            queued: None,
            notice: None,
        }
    }

    pub(crate) fn summary(&self) -> Option<&str> {
        self.read.as_ref()?.summary.as_deref().map(String::as_str)
    }

    pub(crate) fn version(&self) -> u64 {
        self.read.as_ref().map_or(0, |read| read.summary_version)
    }

    /// Start editing the pinned summary from its current text.
    pub(crate) fn begin_edit(&mut self) {
        self.editing = Some(TextEdit::new(self.summary().unwrap_or_default()));
        self.summary_expanded = true;
        self.conflict = None;
    }

    /// Send the draft against the version this panel last saw.
    pub(crate) fn save(&mut self) {
        let Some(draft) = self.editing.as_ref() else {
            return;
        };
        let summary = draft.text.trim();
        if summary.is_empty() {
            return;
        }
        self.queued = Some(Write::Update {
            summary: summary.to_owned(),
            expected_version: self.version(),
        });
    }

    pub(crate) fn post(&mut self) {
        let message = self.composer.text.trim().to_owned();
        if message.is_empty() {
            return;
        }
        let notify: Vec<String> = self.notify_targets.iter().cloned().collect();
        let notify_members = notify.is_empty() && self.notify_members;
        self.queued = Some(Write::Post {
            message,
            notify,
            notify_members,
        });
        self.composer = TextEdit::default();
        self.notify_targets.clear();
    }

    pub(crate) fn close(&mut self) {
        let reason = self.close_reason.text.trim();
        self.queued = Some(Write::Close {
            reason: (!reason.is_empty()).then(|| reason.to_owned()),
        });
    }

    /// "Use theirs": drop the draft and show the other summary.
    pub(crate) fn use_theirs(&mut self) {
        let Some(conflict) = self.conflict.take() else {
            return;
        };
        if let Some(read) = &mut self.read {
            read.summary = derby::AvenorGroupReadSummary::try_from(conflict.summary).ok();
            read.summary_version = conflict.version;
        }
        self.editing = None;
    }

    /// "Overwrite": keep the draft and send it again against the new version.
    pub(crate) fn overwrite(&mut self) {
        let Some(conflict) = self.conflict.take() else {
            return;
        };
        let Some(draft) = self.editing.as_ref().map(|edit| edit.text.clone()) else {
            return;
        };
        self.queued = Some(Write::Update {
            summary: draft,
            expected_version: conflict.version,
        });
    }
}

/// The other side of a `version_conflict`: the hub's current summary and the
/// version the next write must name.
pub struct Conflict {
    pub summary: String,
    pub version: u64,
}

#[derive(Clone)]
pub enum Write {
    Post {
        message: String,
        notify: Vec<String>,
        notify_members: bool,
    },
    Update {
        summary: String,
        expected_version: u64,
    },
    Close {
        reason: Option<String>,
    },
}

pub(crate) fn time(seconds: u64) -> String {
    chrono::DateTime::<chrono::Utc>::from_timestamp(seconds as i64, 0)
        .map(|at| at.format("%-d %b %Y, %H:%M UTC").to_string())
        .unwrap_or_default()
}

pub(super) fn view(s: &State, frame: Frame, groups: &Groups, style: WorkStyle) -> El {
    let body = match &groups.detail {
        Some(detail) => detail_view(s, frame, detail, style),
        None => list(frame, groups, style),
    };
    col().w_full().key("groups-tab").child(body)
}

fn list(frame: Frame, groups: &Groups, style: WorkStyle) -> El {
    let k = frame.k;
    let mut body = col().w_full().key("group-list").gap(8.0);
    if let Some(message) = groups.load.message() {
        body = body.child(failure(style, message));
    }
    let showing = groups.include_closed;
    body = body.child(
        row()
            .key("groups-include-closed")
            .role("switch")
            .label("Show closed groups")
            .role("switch")
            .checked(showing)
            .focusable(true)
            .press_on_return()
            .h(style.row_height)
            .gap(8.0)
            .px(8.0)
            .radius(k.radius.md)
            .focus_ring(1.0, -1.0, k.c.bg_accent)
            .hover_fill(k.c.hover)
            .child(
                el().size(14.0, 14.0)
                    .radius(3.0)
                    .border(
                        1.0,
                        if showing {
                            k.c.bg_accent
                        } else {
                            k.c.border_base
                        },
                    )
                    .fill(if showing {
                        k.c.bg_accent
                    } else {
                        rune::Color::TRANSPARENT
                    })
                    .a11y_hidden(),
            )
            .child(text("Show closed").font(style.cell).color(k.c.text_base))
            .on_press(|s: &mut State| {
                if let Some(groups) = s.model.overview_mut().map(|o| &mut o.groups) {
                    groups.include_closed = !groups.include_closed;
                    groups.cursor = None;
                    groups.load = Load::Refresh;
                }
            }),
    );
    if groups.items.is_empty() {
        if groups.load == Load::Ready {
            body = body.child(muted(style, "No groups on the hub."));
        }
    } else {
        body = body.child(
            row()
                .w_full()
                .h(style.row_height)
                .center_y()
                .gap(8.0)
                .px(8.0)
                .child(muted(style, "Name").grow(1.0))
                .child(muted(style, "Members").w(88.0))
                .child(muted(style, "Latest activity").w(184.0)),
        );
        body = body.child(rule(style));
        body = body.children(
            groups
                .items
                .iter()
                .map(|group| group_row(frame, group, style)),
        );
    }
    if groups.next_cursor.is_some() {
        body = body.child(
            Button::new("Load more")
                .variant(ButtonVariant::Ghost)
                .on_press(|s: &mut State| {
                    if let Some(groups) = s.model.overview_mut().map(|o| &mut o.groups) {
                        groups.cursor.clone_from(&groups.next_cursor);
                        groups.load = Load::Refresh;
                    }
                })
                .build(k)
                .key("groups-load-more")
                .press_on_return(),
        );
    }
    body
}

fn group_row(frame: Frame, group: &derby::AvenorGroupSummary, style: WorkStyle) -> El {
    let k = frame.k;
    let name = group.name.to_string();
    let preview = group
        .summary_preview
        .as_deref()
        .map(String::as_str)
        .filter(|preview| !preview.is_empty())
        .unwrap_or("No summary yet");
    let labels: Vec<&str> = group
        .member_labels
        .iter()
        .take(3)
        .map(String::as_str)
        .collect();
    let members = if labels.is_empty() {
        group.member_count.to_string()
    } else {
        format!("{} · {}", group.member_count, labels.join(", "))
    };
    let updated = time(group.updated_at);
    let closed = group.closed_at;
    let target = name.clone();
    let mut line = row()
        .w_full()
        .key(format!("group-{name}"))
        .role("button")
        .label(format!("{name}, {members}, updated {updated}"))
        .focusable(true)
        .press_on_return()
        .min_h(style.row_height)
        .gap(8.0)
        .px(8.0)
        .py(6.0)
        .radius(k.radius.md)
        .focus_ring(1.0, -1.0, k.c.bg_accent)
        .hover_fill(k.c.hover)
        .child(
            col()
                .grow(1.0)
                .min_w(0.0)
                .gap(2.0)
                .child(
                    row()
                        .gap(8.0)
                        .center_y()
                        .child(
                            text(&name)
                                .font(k.ty.ui_medium)
                                .color(k.c.text_base)
                                .shrink(),
                        )
                        .child(
                            text(format!("#{}", group.latest_seq))
                                .font(style.cell)
                                .color(style.header),
                        )
                        .children(closed.map(|closed| {
                            text(format!("closed {}", time(closed)))
                                .font(style.cell)
                                .color(style.header)
                        })),
                )
                .child(
                    text(preview)
                        .font(style.cell)
                        .color(k.c.text_muted)
                        .truncate(),
                ),
        )
        .child(muted(style, &members).w(88.0).min_w(0.0).truncate())
        .child(muted(style, &updated).w(184.0));
    line = line.on_press(move |s: &mut State| {
        if let Some(groups) = s.model.overview_mut().map(|o| &mut o.groups) {
            groups.detail = Some(GroupDetail::new(target.clone()));
        }
    });
    line
}

fn detail_view(s: &State, frame: Frame, detail: &GroupDetail, style: WorkStyle) -> El {
    let k = frame.k;
    let operator = s
        .model
        .avenor()
        .is_some_and(|capability| capability.operator);
    let transcript = TranscriptStyle::new(k, s.appearance.density, frame.layout);
    let closed = detail.read.as_ref().and_then(|read| read.closed_at);
    let scope = detail
        .read
        .as_ref()
        .map(|read| read.scope.to_string())
        .unwrap_or_else(|| "hub".into());
    let mut body = col().w_full().key("group-detail").gap(12.0);
    body = body.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                Button::new("Back")
                    .variant(ButtonVariant::Ghost)
                    .on_press(|s: &mut State| {
                        if let Some(groups) = s.model.overview_mut().map(|o| &mut o.groups) {
                            groups.detail = None;
                        }
                    })
                    .build(k)
                    .key("group-back")
                    .press_on_return(),
            )
            .child(
                text(&detail.name)
                    .font(k.text(HEADING))
                    .color(k.c.text_base)
                    .truncate()
                    .grow(1.0)
                    .min_w(0.0),
            )
            .child(muted(style, &scope))
            .children(closed.map(|closed| muted(style, &format!("closed {}", time(closed))))),
    );
    if let Some(message) = detail.load.message() {
        body = body.child(failure(style, message));
    }
    if let Some(message) = detail.notice.as_deref() {
        body = body.child(failure(style, message));
    }
    if !operator {
        body = body.child(
            text(READ_ONLY)
                .key("group-readonly")
                .font(style.cell)
                .color(style.header)
                .px(8.0)
                .py(6.0)
                .radius(k.radius.md)
                .fill(k.c.layer_01)
                .wrap(),
        );
    }
    let participants = member_participants(s, detail);
    body = body.child(summary(frame, detail, operator, &transcript, style));
    if let Some(conflict) = &detail.conflict {
        body = body.child(conflict_banner(frame, conflict, &transcript, style));
    }
    body = body.child(rule(style));
    body = body.child(roster(frame, &participants, style));
    body = body.child(rule(style));
    body = body.child(posts(frame, detail, &participants, &transcript, style));
    body = body.child(composer(frame, detail, &participants, operator, style));
    body.child(close_control(frame, detail, operator, style))
}

fn markdown(frame: Frame, transcript: &TranscriptStyle, source: &str) -> El {
    // Peer-authored text: the renderer has no image resolver and no on_link
    // handler here, so nothing loads or navigates.
    Markdown::borrowed()
        .style(transcript.markdown.clone())
        .scroll_wide(frame.layout != Layout::Wide)
        .wrap_anywhere(true)
        .tasks_read_only()
        .selectable(true)
        .build_str(frame.k, source)
}

fn summary_preview(source: &str) -> String {
    let mut fallback = None;
    let mut raw = None;
    let mut in_fence = false;
    for line in source.lines() {
        let trimmed = line.trim();
        if trimmed.starts_with("```") {
            in_fence = !in_fence;
            continue;
        }
        if in_fence || trimmed.is_empty() {
            continue;
        }
        raw.get_or_insert_with(|| trimmed.to_owned());
        if trimmed.starts_with('#') {
            let heading = trimmed.trim_start_matches('#').trim();
            if !heading.is_empty() {
                fallback.get_or_insert_with(|| heading.to_owned());
            }
            continue;
        }
        let content = trimmed.trim_start_matches(['-', '*', '+']).trim();
        if !content.is_empty() {
            return content.to_owned();
        }
    }
    fallback.or(raw).unwrap_or_else(|| "No summary yet.".into())
}

fn summary(
    frame: Frame,
    detail: &GroupDetail,
    operator: bool,
    transcript: &TranscriptStyle,
    style: WorkStyle,
) -> El {
    let k = frame.k;
    let editing = detail.editing.is_some();
    let conflict = detail.conflict.is_some();
    let expanded = detail.summary_expanded || editing || conflict;
    let source = detail.summary().unwrap_or("No summary yet.");
    let preview = summary_preview(source);
    let mut header = row()
        .w_full()
        .gap(8.0)
        .center_y()
        .child(
            row()
                .key("group-summary-toggle")
                .role("button")
                .label("Pinned summary")
                .expanded(expanded)
                .focusable(true)
                .press_on_return()
                .h(style.row_height)
                .gap(6.0)
                .px(6.0)
                .center_y()
                .radius(k.radius.md)
                .focus_ring(1.0, -1.0, k.c.bg_accent)
                .hover_fill(k.c.hover)
                .child(
                    icon(
                        if expanded {
                            k.glyph.chevron_down
                        } else {
                            k.glyph.caret_right
                        },
                        12.0,
                    )
                    .color(k.c.icon_muted),
                )
                .child(section(style, "Pinned summary"))
                .on_press(|s: &mut State| {
                    if let Some(detail) = s.model.group_detail_mut()
                        && detail.editing.is_none()
                        && detail.conflict.is_none()
                    {
                        detail.summary_expanded = !detail.summary_expanded;
                    }
                }),
        )
        .children(
            detail
                .read
                .as_ref()
                .map(|read| muted(style, &format!("version {}", read.summary_version))),
        );
    if expanded {
        header = header.child(el().grow(1.0));
    } else {
        header = header.child(
            text(preview)
                .key("group-summary-preview")
                .font(style.cell)
                .color(k.c.text_muted)
                .grow(1.0)
                .min_w(0.0)
                .truncate(),
        );
    }
    if !editing && !conflict {
        header = header.child(
            Button::new("Edit")
                .variant(ButtonVariant::Ghost)
                .disabled(!operator)
                .on_press(|s: &mut State| {
                    if let Some(detail) = s.model.group_detail_mut() {
                        detail.begin_edit();
                    }
                })
                .build(k)
                .key("group-edit")
                .press_on_return(),
        );
    }
    let mut block = col().w_full().gap(8.0).child(header);
    if editing {
        let draft = detail.editing.as_ref().expect("editing draft");
        block = block.child(
            TextArea::new(draft)
                .plain()
                .label("Pinned summary")
                .auto_grow(4, 14)
                .wrap_anywhere()
                .width(None)
                .on_edit_opt(|s: &mut State| {
                    s.model
                        .overview_mut()?
                        .groups
                        .detail
                        .as_mut()?
                        .editing
                        .as_mut()
                })
                .build(k)
                .key("group-summary"),
        );
        block = block.child(
            row()
                .gap(8.0)
                .child(
                    Button::new("Save")
                        .variant(ButtonVariant::Submit)
                        .disabled(!operator)
                        .on_press(|s: &mut State| {
                            if let Some(detail) = s.model.group_detail_mut() {
                                detail.save();
                            }
                        })
                        .build(k)
                        .key("group-save")
                        .press_on_return(),
                )
                .child(
                    Button::new("Cancel")
                        .variant(ButtonVariant::Ghost)
                        .on_press(|s: &mut State| {
                            if let Some(detail) = s.model.group_detail_mut() {
                                detail.editing = None;
                            }
                        })
                        .build(k)
                        .key("group-cancel-edit")
                        .press_on_return(),
                ),
        );
    } else if expanded {
        block = block.child(markdown(frame, transcript, source).key("group-summary-body"));
    }
    block
}

fn conflict_banner(
    frame: Frame,
    conflict: &Conflict,
    transcript: &TranscriptStyle,
    style: WorkStyle,
) -> El {
    let k = frame.k;
    col()
        .w_full()
        .gap(8.0)
        .padding(12.0)
        .radius(k.radius.md)
        .border(1.0, style.waiting)
        .fill(k.c.layer_01)
        .child(
            text("Someone else saved a new summary. Your draft is still here.")
                .key("group-conflict")
                .role("alert")
                .font(style.cell)
                .color(k.c.text_base)
                .wrap(),
        )
        .child(markdown(frame, transcript, &conflict.summary))
        .child(
            row()
                .gap(8.0)
                .child(
                    Button::new("Use theirs")
                        .variant(ButtonVariant::Ghost)
                        .on_press(|s: &mut State| {
                            if let Some(detail) = s.model.group_detail_mut() {
                                detail.use_theirs();
                            }
                        })
                        .build(k)
                        .key("group-conflict-use-theirs")
                        .press_on_return(),
                )
                .child(
                    Button::new("Overwrite")
                        .variant(ButtonVariant::Ghost)
                        .on_press(|s: &mut State| {
                            if let Some(detail) = s.model.group_detail_mut() {
                                detail.overwrite();
                            }
                        })
                        .build(k)
                        .key("group-conflict-overwrite")
                        .press_on_return(),
                ),
        )
}

fn member_label(member: &derby::AvenorGroupMember) -> String {
    member
        .label
        .as_deref()
        .filter(|label| !label.trim().is_empty())
        .unwrap_or("unnamed")
        .to_owned()
}

fn member_subtitle(member: &derby::AvenorGroupMember) -> Option<String> {
    let node = member
        .node
        .as_deref()
        .map(str::trim)
        .filter(|node| !node.is_empty());
    let model = member
        .model
        .as_deref()
        .map(str::trim)
        .filter(|model| !model.is_empty());
    match (node, model) {
        (Some(node), Some(model)) => Some(format!("{node} · {model}")),
        (Some(node), None) => Some(node.to_owned()),
        (None, Some(model)) => Some(model.to_owned()),
        (None, None) => None,
    }
}

fn member_status(member: &derby::AvenorGroupMember) -> ParticipantStatus {
    if member.pending_permission {
        return ParticipantStatus::Waiting;
    }
    let status = member
        .status
        .as_deref()
        .unwrap_or("")
        .trim()
        .to_ascii_lowercase();
    if matches!(status.as_str(), "errored" | "failed") {
        return ParticipantStatus::Errored;
    }
    if !member.live {
        return ParticipantStatus::Offline;
    }
    match status.as_str() {
        "running" | "working" | "active" => ParticipantStatus::Working,
        "ended" => ParticipantStatus::Offline,
        _ => ParticipantStatus::Idle,
    }
}

fn truncate_tool(text: &str, max: usize) -> String {
    if text.chars().count() <= max {
        return text.to_owned();
    }
    let mut out: String = text.chars().take(max.saturating_sub(1)).collect();
    out.push('…');
    out
}

fn node_compatible(member: Option<&str>, row: Option<&str>) -> bool {
    match (member, row) {
        (Some(member), Some(row)) => member == row,
        _ => true,
    }
}

fn member_session(s: &State, member: &derby::AvenorGroupMember) -> Option<String> {
    let label = member
        .label
        .as_deref()
        .filter(|label| !label.trim().is_empty())?;
    let node = member.node.as_deref();
    let rows = &s.model.overview()?.attention.rows;
    let exists = |session: &str| attention::has_session(s, session);
    for row in rows {
        if row.label == label
            && row.node.as_deref().map(String::as_str) == node
            && let Some(session) = attention::opens_session(row, &exists)
        {
            return Some(session);
        }
    }
    let labeled: Vec<&derby::AvenorConversation> =
        rows.iter().filter(|row| row.label == label).collect();
    if labeled.len() == 1 && node_compatible(node, labeled[0].node.as_deref().map(String::as_str)) {
        return attention::opens_session(labeled[0], &exists);
    }
    None
}

fn find_member<'a>(detail: &'a GroupDetail, id: &str) -> Option<&'a derby::AvenorGroupMember> {
    detail
        .read
        .as_ref()?
        .members
        .iter()
        .find(|member| member_label(member) == id)
}

fn member_participants(s: &State, detail: &GroupDetail) -> Vec<ParticipantChip> {
    let Some(read) = &detail.read else {
        return Vec::new();
    };
    read.members
        .iter()
        .map(|member| {
            let name = member_label(member);
            let role = member
                .role
                .as_deref()
                .filter(|role| !role.trim().is_empty())
                .unwrap_or("member");
            let active_tool = member
                .working_on
                .as_deref()
                .map(String::as_str)
                .map(str::trim)
                .filter(|work| !work.is_empty())
                .map(|work| truncate_tool(work, 48));
            ParticipantChip {
                id: name.clone(),
                name,
                harness: None,
                subtitle: member_subtitle(member),
                role: Some(role.to_owned()),
                status: member_status(member),
                steer: false,
                queued_count: 0,
                active_tool,
                clickable: member_session(s, member).is_some(),
            }
        })
        .collect()
}

fn roster(frame: Frame, participants: &[ParticipantChip], style: WorkStyle) -> El {
    let block = col().w_full().gap(4.0).child(section(style, "Roster"));
    if participants.is_empty() {
        return block;
    }
    block.child(chat_room::roster_strip(
        frame,
        participants,
        None,
        |state, id| {
            let session = {
                let detail = state
                    .model
                    .overview()
                    .and_then(|overview| overview.groups.detail.as_ref());
                let member = detail.and_then(|detail| find_member(detail, id));
                member.and_then(|member| member_session(state, member))
            };
            let Some(session) = session else {
                return;
            };
            let owner = if state.model.session(&session).is_some() {
                state.active_host().cloned()
            } else {
                attention::host_with_session(state, &session)
            };
            if state.activate_host(owner.as_ref()) {
                state.model.dispatch(Action::Select(session));
            }
        },
    ))
}

fn posts(
    frame: Frame,
    detail: &GroupDetail,
    participants: &[ParticipantChip],
    transcript: &TranscriptStyle,
    style: WorkStyle,
) -> El {
    let mut block = col().w_full().gap(8.0);
    block = block.child(section(style, "Post log"));
    if detail.posts.is_empty() {
        return block.child(muted(style, "No posts yet."));
    }
    let names: Vec<String> = participants
        .iter()
        .map(|participant| participant.name.clone())
        .collect();
    for post in &detail.posts {
        let key = format!("group-post-{}", post.seq);
        let from = post.from_label.as_deref().unwrap_or("unknown");
        let author_kind = match post.from_label.as_deref() {
            Some("operator") | Some("human") => MessageAuthor::Human,
            _ => MessageAuthor::Participant,
        };
        let at = time(post.at);
        let timestamp = match post.from_node.as_deref().filter(|node| !node.is_empty()) {
            Some(node) => format!("{node} · #{} · {at}", post.seq),
            None => format!("#{} · {at}", post.seq),
        };
        let card = MessageCard {
            key: &key,
            author: from,
            author_kind,
            author_harness: None,
            targets: &[],
            timestamp: Some(&timestamp),
            depth: 0,
            mode: None,
            body: post.body.as_str(),
            streaming: false,
            active_tool: None,
            participants: &names,
        };
        block = block.child(chat_room::message_card(frame, transcript, card));
    }
    block
}

fn composer(
    frame: Frame,
    detail: &GroupDetail,
    participants: &[ParticipantChip],
    operator: bool,
    style: WorkStyle,
) -> El {
    let k = frame.k;
    let mut block = col().w_full().gap(8.0);
    let mut toggle = row()
        .key("group-notify-members")
        .role("switch")
        .label("Notify all members")
        .checked(detail.notify_members)
        .focusable(operator)
        .disabled(!operator)
        .press_on_return()
        .h(style.row_height)
        .gap(8.0)
        .radius(k.radius.md)
        .focus_ring(1.0, -1.0, k.c.bg_accent)
        .hover_fill(k.c.hover)
        .child(
            el().size(14.0, 14.0)
                .radius(3.0)
                .border(
                    1.0,
                    if detail.notify_members {
                        k.c.bg_accent
                    } else {
                        k.c.border_base
                    },
                )
                .fill(if detail.notify_members {
                    k.c.bg_accent
                } else {
                    rune::Color::TRANSPARENT
                })
                .a11y_hidden(),
        )
        .child(
            text("Notify all members")
                .font(style.cell)
                .color(k.c.text_base),
        );
    if operator {
        toggle = toggle.on_press(|s: &mut State| {
            if let Some(detail) = s.model.group_detail_mut() {
                detail.notify_members = !detail.notify_members;
                if detail.notify_members {
                    detail.notify_targets.clear();
                }
            }
        });
    }
    block = block.child(
        row()
            .w_full()
            .center_y()
            .gap(8.0)
            .child(section(style, "Post to the group").grow(1.0))
            .child(toggle),
    );
    let read_only = !operator;
    block.child(chat_room::composer(
        frame,
        ComposerProps {
            key_prefix: "group",
            label: "Post to the group",
            placeholder: "Post to the group…",
            hint: if frame.touch {
                ""
            } else {
                "Enter to send · Shift+Enter for a new line"
            },
            edit: &detail.composer,
            participants,
            selected_targets: &detail.notify_targets,
            send_enabled: operator && !detail.composer.text.trim().is_empty(),
            busy: false,
            turn_active: false,
            allow_stop: false,
            read_only,
            max_rows: 8,
        },
        ComposerHandlers {
            on_edit_opt: Box::new(|s| {
                s.model
                    .overview_mut()?
                    .groups
                    .detail
                    .as_mut()
                    .map(|detail| &mut detail.composer)
            }),
            toggle_target: Box::new(|s, name| {
                if let Some(detail) = s.model.group_detail_mut() {
                    if name.is_empty() {
                        detail.notify_targets.clear();
                    } else if !detail.notify_targets.remove(name) {
                        detail.notify_targets.insert(name.to_owned());
                    }
                    if !name.is_empty() {
                        detail.notify_members = false;
                    }
                }
            }),
            insert_mention: Box::new(|s, name| {
                if let Some(detail) = s.model.group_detail_mut() {
                    detail.composer.insert(&format!("@{name} "));
                }
            }),
            send: Box::new(|s| {
                if !s.model.avenor().is_some_and(|avenor| avenor.operator) {
                    return;
                }
                if let Some(detail) = s.model.group_detail_mut() {
                    detail.post();
                }
            }),
            stop: None,
        },
    ))
}

fn close_control(frame: Frame, detail: &GroupDetail, operator: bool, style: WorkStyle) -> El {
    let k = frame.k;
    let closed = detail
        .read
        .as_ref()
        .is_some_and(|read| read.closed_at.is_some());
    if closed {
        return col().w_full().child(muted(style, "This group is closed."));
    }
    let mut block = col().w_full().gap(8.0);
    if detail.closing {
        block = block.child(
            col()
                .w_full()
                .gap(8.0)
                .padding(12.0)
                .radius(k.radius.md)
                .border(1.0, k.c.border_base)
                .child(
                    text("Close this group?")
                        .font(style.cell)
                        .color(k.c.text_base),
                )
                .child(
                    TextArea::new(&detail.close_reason)
                        .plain()
                        .label("Reason")
                        .auto_grow(1, 3)
                        .wrap_anywhere()
                        .width(None)
                        .on_edit_opt(|s: &mut State| {
                            s.model
                                .overview_mut()?
                                .groups
                                .detail
                                .as_mut()
                                .map(|detail| &mut detail.close_reason)
                        })
                        .build(k)
                        .key("group-close-reason"),
                )
                .child(
                    row()
                        .gap(8.0)
                        .child(
                            Button::new("Close group")
                                .variant(ButtonVariant::Submit)
                                .disabled(!operator)
                                .on_press(|s: &mut State| {
                                    if let Some(detail) = s.model.group_detail_mut() {
                                        detail.close();
                                    }
                                })
                                .build(k)
                                .key("group-close-confirm")
                                .press_on_return(),
                        )
                        .child(
                            Button::new("Cancel")
                                .variant(ButtonVariant::Ghost)
                                .on_press(|s: &mut State| {
                                    if let Some(detail) = s.model.group_detail_mut() {
                                        detail.closing = false;
                                    }
                                })
                                .build(k)
                                .key("group-close-cancel")
                                .press_on_return(),
                        ),
                ),
        );
        return block;
    }
    block.child(
        Button::new("Close group")
            .variant(ButtonVariant::Ghost)
            .disabled(!operator)
            .on_press(|s: &mut State| {
                if let Some(detail) = s.model.group_detail_mut() {
                    detail.closing = true;
                }
            })
            .build(k)
            .key("group-close")
            .press_on_return(),
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::{ActiveView, Session};
    use derby_hosts::HostId;
    use rune::{Env, Runtime};
    use serde_json::Value;
    use serde_json::json;

    type Ui = Runtime<State>;

    fn scene(name: &str) -> State {
        let mut state = State::default();
        crate::SCENES
            .iter()
            .find(|(scene, _)| *scene == name)
            .unwrap_or_else(|| panic!("missing scene {name}"))
            .1(&mut state);
        state
    }

    fn runtime(state: State) -> Ui {
        let mut rt = crate::app()
            .with_state(state)
            .headless_runtime((1280.0, 1600.0), Env::new(true, 1.0));
        rt.frame(0.0);
        rt
    }

    fn click(rt: &mut Ui, key: &str) {
        let (x, y) = rt.find(key).unwrap_or_else(|| panic!("missing {key}"));
        rt.pointer_down(x, y);
        rt.pointer_up(x, y);
        rt.frame(0.3);
    }

    fn contains(rt: &Ui, needle: &str) -> bool {
        rt.accessibility_json().to_string().contains(needle)
    }

    fn node<'a>(value: &'a Value, key: &str) -> Option<&'a Value> {
        if value["key"].as_str() == Some(key) {
            return Some(value);
        }
        value
            .get("children")?
            .as_array()?
            .iter()
            .find_map(|child| node(child, key))
    }

    fn chip_label(rt: &Ui, key: &str) -> String {
        node(&rt.accessibility_json(), key)
            .and_then(|node| node["name"].as_str())
            .unwrap_or_else(|| panic!("missing chip label {key}"))
            .to_owned()
    }

    fn selected(rt: &Ui, key: &str) -> bool {
        node(&rt.accessibility_json(), key)
            .and_then(|node| node["states"].as_array())
            .is_some_and(|states| {
                states
                    .iter()
                    .any(|state| state.as_str() == Some("selected"))
            })
    }

    fn group_read(members: Value) -> Value {
        json!({
            "name": "derby-build",
            "scope": "hub",
            "summary": "## Derby build\n\nWire the Avenor surface into `derbyd`.",
            "summary_version": 4,
            "created_at": 1766300000,
            "updated_at": 1766350000,
            "earliest_seq": 1,
            "latest_seq": 1,
            "members": members,
            "posts": [
                {"seq": 1, "at": 1766350000, "from_label": "horse", "from_node": "rocky", "body": "Reading the supervisor sockets."}
            ],
            "next_seq": 1,
            "has_more": false,
            "truncated": false,
        })
    }

    #[test]
    fn pinned_summary_starts_collapsed_and_stays_open_for_edits_and_conflicts() {
        let mut rt = runtime(scene("overview-group-detail"));
        let detail = rt
            .state
            .model
            .overview()
            .unwrap()
            .groups
            .detail
            .as_ref()
            .unwrap();
        assert!(!detail.summary_expanded);
        assert!(rt.find("group-summary-preview").is_some());
        assert!(contains(&rt, "Wire the Avenor surface into"));
        assert!(!contains(&rt, "schema and fixtures are in"));

        click(&mut rt, "group-summary-toggle");
        assert!(rt.find("group-summary-body").is_some());
        assert!(contains(&rt, "schema and fixtures are in"));
        assert!(rt.find("group-summary-preview").is_none());
        assert!(
            rt.state
                .model
                .overview()
                .unwrap()
                .groups
                .detail
                .as_ref()
                .unwrap()
                .summary_expanded
        );

        click(&mut rt, "group-edit");
        assert!(rt.find("group-summary").is_some());
        assert!(rt.find("group-save").is_some());
        assert!(rt.find("group-cancel-edit").is_some());
        assert!(rt.find("group-edit").is_none());
        let detail = rt
            .state
            .model
            .overview()
            .unwrap()
            .groups
            .detail
            .as_ref()
            .unwrap();
        assert!(detail.editing.is_some());
        assert!(detail.summary_expanded);

        let mut rt = runtime(scene("overview-group-conflict"));
        assert!(rt.find("group-conflict").is_some());
        assert!(rt.find("group-conflict-use-theirs").is_some());
        assert!(rt.find("group-conflict-overwrite").is_some());
        assert!(rt.find("group-summary").is_some());
        assert!(
            rt.state
                .model
                .overview()
                .unwrap()
                .groups
                .detail
                .as_ref()
                .unwrap()
                .summary_expanded
        );
        click(&mut rt, "group-summary-toggle");
        assert!(rt.find("group-summary").is_some());
    }

    #[test]
    fn roster_chips_map_member_status_and_jump_only_to_reachable_sessions() {
        let mut state = scene("overview-group-detail");
        let overview = state.model.overview_mut().unwrap();
        overview.attention.rows = serde_json::from_value(json!([
            {
                "conversation_id": "conv-horse",
                "label": "horse",
                "node": "rocky",
                "kind": "poo",
                "status": "running",
                "backend": "poo",
                "model": "horse",
                "pending_permission": false,
                "session_id": "b",
                "activity_at": 1,
            },
            {
                "conversation_id": "conv-mule",
                "label": "mule",
                "node": "scenty",
                "kind": "poo",
                "status": "ended",
                "backend": "poo",
                "model": "horse",
                "pending_permission": false,
                "session_id": "missing",
                "activity_at": 1,
            },
        ]))
        .unwrap();
        let detail = overview.groups.detail.as_mut().unwrap();
        detail.read = Some(
            serde_json::from_value(group_read(json!([
                {"label": "horse", "node": "rocky", "status": "running", "model": "deepseek", "working_on": "wiring the surface", "pending_permission": false, "role": "member", "live": true},
                {"label": "mule", "node": "scenty", "status": "ended", "pending_permission": false, "role": "member", "live": false},
                {"label": "waiting", "node": "rocky", "status": "running", "pending_permission": true, "role": "member", "live": true},
                {"label": "failed", "node": "rocky", "status": "failed", "pending_permission": false, "role": "member", "live": true},
                {"label": "idle", "node": "rocky", "status": "idle", "pending_permission": false, "role": "member", "live": true}
            ])))
            .unwrap(),
        );

        let mut rt = runtime(state);
        for key in [
            "roster-horse",
            "roster-mule",
            "roster-waiting",
            "roster-failed",
            "roster-idle",
        ] {
            assert!(rt.find(key).is_some(), "missing {key}");
        }
        assert!(chip_label(&rt, "roster-horse").contains("working"));
        assert!(chip_label(&rt, "roster-horse").contains("rocky · deepseek"));
        assert!(chip_label(&rt, "roster-mule").contains("offline"));
        assert!(chip_label(&rt, "roster-waiting").contains("waiting"));
        assert!(chip_label(&rt, "roster-failed").contains("errored"));
        assert!(chip_label(&rt, "roster-idle").contains("idle"));
        assert!(contains(&rt, "Tool: wiring the surface"));

        assert_eq!(rt.state.model.view(), ActiveView::Overview);
        click(&mut rt, "roster-mule");
        assert_eq!(rt.state.model.view(), ActiveView::Overview);
        assert!(rt.state.model.overview().is_some());

        click(&mut rt, "roster-horse");
        assert_eq!(rt.state.model.view(), ActiveView::Session);
        assert_eq!(
            rt.state.model.selected().map(|session| session.id.as_str()),
            Some("b")
        );
    }

    #[test]
    #[cfg(not(target_arch = "wasm32"))]
    fn roster_member_jumps_to_a_session_on_an_inactive_host() {
        let mut state = State::default();
        crate::launch::hosts_scene(&mut state, false);
        let studio = HostId::new("studio").unwrap();
        state
            .host_model_mut(Some(&studio))
            .unwrap()
            .page(vec![Session {
                id: "agy-1".into(),
                title: "Studio agy session".into(),
                project_id: None,
                harness: Some(derby_wire::derby::HarnessName::Agy),
                placement: None,
                room_id: None,
                can_fork: false,
                working_dir: "-".into(),
                untitled: false,
                live: false,
                running: false,
                active_jobs: 0,
                active_feeds: 0,
                terminal: false,
                created_at: None,
                last_activity: None,
                worktree_id: None,
                worktree_name: None,
                worktree_gone: false,
            }]);
        state.model.avenor = Some(derby_wire::AvenorCapability {
            version: 1,
            hub: false,
            operator: true,
            workflows: false,
        });
        state.model.dispatch(Action::OpenOverview);
        let overview = state.model.overview_mut().unwrap();
        overview.tab = Tab::Groups;
        let mut group = GroupDetail::new("derby-build".into());
        group.read = Some(
            serde_json::from_value(group_read(json!([
                {"label": "horse", "node": "scenty", "status": "running", "pending_permission": false, "role": "member", "live": true}
            ])))
            .unwrap(),
        );
        group.load = Load::Ready;
        overview.groups.detail = Some(group);
        overview.attention.rows = serde_json::from_value(json!([{
            "conversation_id": "conv-agy",
            "label": "horse",
            "node": "scenty",
            "kind": "poo",
            "status": "running",
            "backend": "poo",
            "model": "horse",
            "pending_permission": false,
            "session_id": "agy-1",
            "activity_at": 1,
        }]))
        .unwrap();

        let mut rt = runtime(state);
        click(&mut rt, "roster-horse");
        assert_eq!(rt.state.active_host(), Some(&studio));
        assert_eq!(rt.state.model.selected_id(), Some("agy-1"));
        assert_eq!(rt.state.model.view(), ActiveView::Session);
    }

    #[test]
    fn composer_target_chips_queue_a_targeted_post_and_clear_on_post() {
        let mut rt = runtime(scene("overview-group-detail"));
        click(&mut rt, "group-target-horse");
        {
            let detail = rt
                .state
                .model
                .overview()
                .unwrap()
                .groups
                .detail
                .as_ref()
                .unwrap();
            assert!(detail.notify_targets.contains("horse"));
            assert!(!detail.notify_members);
        }
        assert!(selected(&rt, "group-target-horse"));
        assert!(!selected(&rt, "group-target-all"));
        click(&mut rt, "group-notify-members");
        {
            let detail = rt
                .state
                .model
                .overview()
                .unwrap()
                .groups
                .detail
                .as_ref()
                .unwrap();
            assert!(detail.notify_members);
            assert!(detail.notify_targets.is_empty());
        }
        click(&mut rt, "group-target-horse");
        click(&mut rt, "group-target-all");
        assert!(selected(&rt, "group-target-all"));
        assert!(
            rt.state
                .model
                .overview()
                .unwrap()
                .groups
                .detail
                .as_ref()
                .unwrap()
                .notify_targets
                .is_empty()
        );
        click(&mut rt, "group-target-horse");
        rt.update(|s, _| {
            if let Some(detail) = s.model.group_detail_mut() {
                detail.composer.text = "Check the fixtures.".into();
                detail.composer.focus = detail.composer.text.len();
            }
        });
        rt.frame(0.3);
        click(&mut rt, "group-send");
        let detail = rt
            .state
            .model
            .overview()
            .unwrap()
            .groups
            .detail
            .as_ref()
            .unwrap();
        match detail.queued.as_ref().expect("queued write") {
            Write::Post {
                message,
                notify,
                notify_members,
            } => {
                assert_eq!(message, "Check the fixtures.");
                assert_eq!(notify, &vec!["horse".to_owned()]);
                assert!(!notify_members);
            }
            _ => panic!("expected a post write"),
        }
        assert!(detail.composer.text.is_empty());
        assert!(detail.notify_targets.is_empty());
    }

    #[test]
    fn read_only_group_composer_refuses_target_and_notify_changes() {
        let mut rt = runtime(scene("overview-groups-readonly"));
        click(&mut rt, "group-target-horse");
        click(&mut rt, "group-notify-members");
        let detail = rt
            .state
            .model
            .overview()
            .unwrap()
            .groups
            .detail
            .as_ref()
            .unwrap();
        assert!(detail.notify_targets.is_empty());
        assert!(!detail.notify_members);
    }
}
