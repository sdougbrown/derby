use crate::{State, model::Action, tool_detail, transcript::*};
use derby_theme::{CODE, Layout, TranscriptStyle};
use rune::{Color, El, ScrollSpec, SurfaceFit, Tx, col, el, icon, row, text};
use rune_kit_core::{Kit, Markdown, Spinner};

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
            Entry::User(message) => row()
                .w_full()
                .gap(8.0)
                .py(4.0)
                .center_y()
                .child(
                    icon(&rune_kit_core::glyphs::CHEVRON_RIGHT, 16.0)
                        .color(self.style.user_marker)
                        .a11y_hidden(),
                )
                .child(
                    text(message)
                        .font(self.style.prose)
                        .color(self.style.user_marker)
                        .wrap_anywhere()
                        .selectable(true)
                        .grow(1.0)
                        .min_w(0.0),
                ),
            Entry::Message { source, streaming } => {
                let markdown = if *streaming {
                    Markdown::for_stream(source.stream_key())
                } else {
                    Markdown::borrowed()
                };
                let mut message = col().w_full().gap(8.0).child(
                    markdown
                        .style(self.style.markdown.clone())
                        .scroll_wide(self.style.layout != Layout::Wide)
                        .wrap_anywhere(true)
                        .tasks_read_only()
                        .selectable(true)
                        .streaming_motion(false)
                        .build_str(k, source.as_str()),
                );
                if *streaming {
                    message =
                        message.child(status(k, "Working", c.text_muted, true).key("streaming"));
                }
                message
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
                if *streaming {
                    body = body.child(status(k, "Working", c.text_muted, true).key("streaming"));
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
                backend,
                status: state,
                waiting,
            } => {
                let name = text(label).font(k.ty.ui_medium).color(c.text_base);
                let marker = status(
                    k,
                    state,
                    if *waiting { c.warning.fg } else { c.text_muted },
                    *waiting,
                );
                let detail = quiet(backend.clone());
                let body = if self.style.layout == Layout::Compact {
                    col().gap(4.0).child(name.wrap_anywhere()).child(
                        row()
                            .center_y()
                            .gap(8.0)
                            .child(detail.grow(1.0).shrink())
                            .child(marker),
                    )
                } else {
                    row()
                        .gap(12.0)
                        .center_y()
                        .child(name.grow(1.0).truncate())
                        .child(detail)
                        .child(marker)
                };
                self.panel(self.style.tool)
                    .child(body.w_full().px(12.0).py(self.style.gap))
            }
            Entry::Counts { running, waiting } => {
                quiet(format!("Children · {running} running · {waiting} waiting"))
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
