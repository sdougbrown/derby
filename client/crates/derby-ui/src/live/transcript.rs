use crate::transcript::*;
use derby_state::{Entry as Row, MetadataStatus, Session};
use derby_wire::{Event, poo};
use serde_json::Value;

#[derive(Default)]
pub(crate) struct Projection {
    entries: Vec<Entry>,
    asks: Vec<(Ask, Value)>,
    pub active: bool,
}
impl Projection {
    pub fn request(&self, id: &str) -> Option<Value> {
        self.asks
            .iter()
            .find(|(a, _)| a.ask_id == id)
            .map(|(_, v)| v.clone())
    }
    pub fn apply(&mut self, t: &mut Transcript) {
        let mut entries = std::mem::take(&mut self.entries);
        for (new, old) in entries.iter_mut().zip(&mut t.entries) {
            match (new, old) {
                (Entry::Message { source: n, .. }, Entry::Message { source: o, .. })
                    if n.as_str().starts_with(o.as_str()) =>
                {
                    o.append(&n.as_str()[o.len()..]);
                    std::mem::swap(n, o);
                }
                (Entry::Tool(n), Entry::Tool(o))
                    if n.run_id == o.run_id && n.handle == o.handle =>
                {
                    std::mem::swap(&mut n.disclosure, &mut o.disclosure)
                }
                (Entry::Compaction(n), Entry::Compaction(o))
                | (Entry::Handoff(n), Entry::Handoff(o))
                    if n.summary == o.summary =>
                {
                    std::mem::swap(&mut n.disclosure, &mut o.disclosure)
                }
                _ => {}
            }
        }
        t.entries = entries;
        t.replace_asks(self.asks.iter().map(|(a, _)| Ask {
            ask_id: a.ask_id.clone(),
            run_id: a.run_id.clone(),
            tool: a.tool.clone(),
            summary: a.summary.clone(),
            related_handle: None,
            disclosure: Default::default(),
        }));
    }
    fn attachments(&mut self, items: &[poo::AttachmentMeta]) {
        self.entries.extend(items.iter().map(|a| {
            Entry::Attachment(AttachmentMetadata::Complete {
                hash: a.hash.clone(),
                media_type: a.media_type.clone(),
                size: a.size.max(0) as u64,
            })
        }));
    }
    fn notice(&mut self, kind: &str, summary: &str, detail: &str) {
        let n = Notice {
            summary: summary.into(),
            detail: detail.into(),
            disclosure: Default::default(),
        };
        self.entries.push(if kind == "handoff" {
            Entry::Handoff(n)
        } else {
            Entry::Compaction(n)
        })
    }
    fn row(&mut self, row: &[Row], message: &mut Option<String>) {
        let mut call = ToolCall::default();
        for facet in row {
            match facet {
                Row::Event(event) => match event.as_ref() {
                    Event::MessageDelta(e) => {
                        if message.as_ref() == Some(&e.message_id)
                            && let Some(Entry::Message { source, .. }) = self.entries.last_mut()
                        {
                            source.append(&e.text)
                        } else {
                            *message = Some(e.message_id.clone());
                            self.entries.push(Entry::message(&e.text, true));
                        }
                    }
                    Event::RunStarted(_) => self.active = true,
                    Event::RunSettled(_) => {
                        self.active = false;
                        *message = None;
                    }
                    Event::ToolCall(e) => {
                        call.run_id = e.run_id.clone();
                        call.handle = e.handle.clone();
                        call.tool = e.tool.clone();
                        call.summary = e.summary.clone().unwrap_or_default();
                        call.arguments = e.arguments.clone();
                    }
                    Event::ToolResult(e) => {
                        call.run_id = e.run_id.clone();
                        call.handle = e.handle.clone();
                        call.tool = e.tool.clone();
                        call.result = Some(result(&e.outcome, &e.text));
                    }
                    Event::PermissionAnswered(e) => self.entries.push(retired(&e.decision)),
                    Event::CompactionEnded(e) => self.notice(
                        e.strategy.as_deref().unwrap_or_default(),
                        "Compaction",
                        e.error.as_deref().unwrap_or_default(),
                    ),
                    Event::InputDelivered(e) => {
                        self.attachments(e.attachments.as_deref().unwrap_or_default())
                    }
                    Event::InputQueued(e) => {
                        self.attachments(e.attachments.as_deref().unwrap_or_default())
                    }
                    Event::Unknown(v) => self.entries.push(Entry::Unknown(
                        v["type"].as_str().unwrap_or("Unknown event").into(),
                    )),
                    _ => {}
                },
                Row::History(h) => {
                    let text = h.text.as_deref().unwrap_or_default();
                    match h.type_.as_str() {
                        "message" if h.role.as_deref() == Some("assistant") => {
                            self.entries.push(Entry::message(text, false))
                        }
                        "message" | "input" | "prompt" => {
                            self.entries.push(Entry::User(text.into()))
                        }
                        "tool_call" | "tool_result" => {
                            call.handle = h.handle.clone().unwrap_or_default();
                            call.tool = h.tool.clone().unwrap_or_default();
                            call.run_id = h.run_id.clone().unwrap_or_default();
                            if h.type_ == "tool_result" {
                                call.result =
                                    Some(result(h.outcome.as_deref().unwrap_or_default(), text));
                            } else {
                                call.arguments = text.into();
                                call.summary = h.summary.clone().unwrap_or_default()
                            }
                        }
                        "compaction" | "handoff" => {
                            self.notice(&h.type_, h.summary.as_deref().unwrap_or(&h.type_), text)
                        }
                        "permission" => {
                            if let Some(d) = &h.decision {
                                self.entries.push(retired(d))
                            }
                        }
                        "run_started" | "run_settled" => {}
                        kind => self.entries.push(Entry::Unknown(kind.into())),
                    }
                    self.attachments(h.attachments.as_deref().unwrap_or_default());
                }
                Row::AttachmentMetadata(m) => match m.status {
                    MetadataStatus::Complete => self.attachments(&m.items),
                    MetadataStatus::Pending => self
                        .entries
                        .push(Entry::Attachment(AttachmentMetadata::Pending)),
                    MetadataStatus::MetadataExpired => self
                        .entries
                        .push(Entry::Attachment(AttachmentMetadata::Expired)),
                },
                Row::Ask(_) => {}
            }
        }
        if !call.tool.is_empty() {
            self.entries.push(Entry::Tool(call))
        }
    }
}
fn retired(d: &str) -> Entry {
    Entry::Retired {
        tool: "Permission".into(),
        resolution: match d {
            "allow" => Resolution::AllowedElsewhere,
            "deny" => Resolution::DeniedElsewhere,
            _ => Resolution::Expired,
        },
    }
}
fn result(outcome: &str, text: &str) -> Result<String, String> {
    if matches!(outcome, "ok" | "success" | "completed") {
        Ok(text.into())
    } else {
        Err(text.into())
    }
}
pub(super) fn project(s: &Session) -> Projection {
    let mut p = Projection::default();
    let mut message = None;
    for row in s.rows() {
        p.row(row, &mut message)
    }
    if let Some(live) = s.live().authoritative() {
        p.active = live.run.is_some()
    }
    for entry in &mut p.entries {
        if let Entry::Message { streaming, .. } = entry {
            *streaming = false
        }
    }
    if p.active
        && let Some(Entry::Message { streaming, .. }) = p.entries.last_mut()
    {
        *streaming = true
    }
    for (id, ask) in s.asks() {
        let a = &ask.params;
        p.asks.push((
            Ask {
                ask_id: id.clone(),
                run_id: a.run_id.clone(),
                tool: a.class.clone(),
                summary: format!("{}\n{}", a.summary, a.reason),
                related_handle: None,
                disclosure: Default::default(),
            },
            ask.id().clone(),
        ));
    }
    if let Some(feed) = s.live().avenor() {
        if let Some(children) = &feed.children {
            for child in children.values() {
                let value = |key: &str| child[key].as_str().unwrap_or_default().to_owned();
                p.entries.push(Entry::Child {
                    label: value("label"),
                    backend: value("backend"),
                    status: value("status"),
                    waiting: child["pending_permission"].as_bool() == Some(true),
                });
            }
        }
        if feed.children.is_none() || feed.value["truncated"] == true {
            p.entries.push(Entry::Counts {
                running: feed.value["nested_total"].as_u64().unwrap_or_default() as usize,
                waiting: feed.value["unread"].as_u64().unwrap_or_default() as usize,
            });
        }
    }
    p
}
