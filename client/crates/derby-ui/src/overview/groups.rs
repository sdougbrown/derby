use super::*;
use derby_theme::{HEADING, Layout, TranscriptStyle};
use derby_wire::derby;
use rune::TextEdit;
use rune_kit_core::{Button, ButtonVariant, Markdown, TextArea};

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
    /// The summary draft while the pinned summary is being edited.
    pub editing: Option<TextEdit>,
    pub conflict: Option<Conflict>,
    pub composer: TextEdit,
    pub notify_members: bool,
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
            editing: None,
            conflict: None,
            composer: Default::default(),
            notify_members: false,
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
        let message = self.composer.text.trim();
        if message.is_empty() {
            return;
        }
        self.queued = Some(Write::Post {
            message: message.to_owned(),
            notify_members: self.notify_members,
        });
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
    body = body.child(summary(s, frame, detail, operator, &transcript, style));
    body = body.child(rule(style));
    body = body.child(roster(frame, detail, style));
    body = body.child(rule(style));
    body = body.child(posts(frame, detail, &transcript, style));
    if let Some(conflict) = &detail.conflict {
        body = body.child(conflict_banner(frame, conflict, &transcript, style));
    }
    body = body.child(composer(frame, detail, operator, style));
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

fn summary(
    _s: &State,
    frame: Frame,
    detail: &GroupDetail,
    operator: bool,
    transcript: &TranscriptStyle,
    style: WorkStyle,
) -> El {
    let k = frame.k;
    let mut block = col().w_full().gap(8.0);
    block = block.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(section(style, "Pinned summary").grow(1.0))
            .children(
                detail
                    .read
                    .as_ref()
                    .map(|read| muted(style, &format!("version {}", read.summary_version))),
            ),
    );
    match (&detail.editing, detail.conflict.is_some()) {
        (Some(draft), _) => {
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
        }
        (None, _) => {
            let source = detail.summary().unwrap_or("No summary yet.");
            block = block.child(markdown(frame, transcript, source));
            if detail.conflict.is_none() {
                block = block.child(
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
        }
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

fn roster(frame: Frame, detail: &GroupDetail, style: WorkStyle) -> El {
    let k = frame.k;
    let mut block = col().w_full().gap(4.0);
    block = block.child(section(style, "Roster"));
    let Some(read) = &detail.read else {
        return block;
    };
    for member in &read.members {
        let label = member.label.as_deref().unwrap_or("unnamed");
        let node = member.node.as_deref().unwrap_or("—");
        let status = member.status.as_deref().unwrap_or("");
        let role = member.role.as_deref().unwrap_or("member");
        let working = member.working_on.as_deref().map(String::as_str);
        block = block.child(
            row()
                .w_full()
                .key(format!("group-member-{label}"))
                .role("group")
                .label(format!("{label}, {node}, {status}, {role}"))
                .py(4.0)
                .gap(8.0)
                .center_y()
                .child(
                    el().size(6.0, 6.0)
                        .radius(3.0)
                        .fill(if member.live && status != "ended" {
                            style.done
                        } else {
                            style.header
                        })
                        .a11y_hidden(),
                )
                .child(text(label).font(style.cell).color(k.c.text_base).shrink())
                .child(muted(style, node))
                .children((!status.is_empty()).then(|| muted(style, status)))
                .child(muted(style, role))
                .children(working.map(|working| {
                    text(working)
                        .font(style.cell)
                        .color(k.c.text_muted)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate()
                })),
        );
    }
    block
}

fn posts(frame: Frame, detail: &GroupDetail, transcript: &TranscriptStyle, style: WorkStyle) -> El {
    let mut block = col().w_full().gap(8.0);
    block = block.child(section(style, "Post log"));
    if detail.posts.is_empty() {
        return block.child(muted(style, "No posts yet."));
    }
    for post in &detail.posts {
        let from = post.from_label.as_deref().unwrap_or("unknown");
        let node = post.from_node.as_deref().unwrap_or("");
        block = block.child(
            col()
                .w_full()
                .key(format!("group-post-{}", post.seq))
                .role("group")
                .label(format!("{from}, {}", time(post.at)))
                .gap(4.0)
                .child(
                    row()
                        .w_full()
                        .center_y()
                        .gap(8.0)
                        .child(
                            text(from)
                                .font(style.cell)
                                .color(frame.k.c.text_base)
                                .shrink(),
                        )
                        .children((!node.is_empty()).then(|| muted(style, node)))
                        .child(muted(style, &format!("#{}", post.seq)).grow(1.0))
                        .child(muted(style, &time(post.at))),
                )
                .child(markdown(frame, transcript, &post.body)),
        );
    }
    block
}

fn composer(frame: Frame, detail: &GroupDetail, operator: bool, style: WorkStyle) -> El {
    let k = frame.k;
    let mut block = col().w_full().gap(8.0);
    block = block.child(section(style, "Post to the group"));
    block = block.child(
        TextArea::new(&detail.composer)
            .plain()
            .label("Post to the group")
            .auto_grow(2, 8)
            .wrap_anywhere()
            .width(None)
            .read_only(!operator)
            .on_edit_opt(|s: &mut State| {
                s.model
                    .overview_mut()?
                    .groups
                    .detail
                    .as_mut()
                    .map(|detail| &mut detail.composer)
            })
            .build(k)
            .key("group-post"),
    );
    block.child(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(
                row()
                    .key("group-notify-members")
                    .role("switch")
                    .label("Notify members")
                    .checked(detail.notify_members)
                    .focusable(!operator)
                    .press_on_return()
                    .h(style.row_height)
                    .gap(8.0)
                    .radius(k.radius.md)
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
                    .child(text("Notify members").font(style.cell).color(k.c.text_base))
                    .on_press(|s: &mut State| {
                        if let Some(detail) = s.model.group_detail_mut() {
                            detail.notify_members = !detail.notify_members;
                        }
                    }),
            )
            .child(row().grow(1.0))
            .child(
                Button::new("Post")
                    .variant(ButtonVariant::Submit)
                    .disabled(!operator || detail.composer.text.trim().is_empty())
                    .on_press(|s: &mut State| {
                        if let Some(detail) = s.model.group_detail_mut() {
                            detail.post();
                        }
                    })
                    .build(k)
                    .key("group-send")
                    .press_on_return(),
            ),
    )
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
