use crate::transcript::*;
use derby_state::{Entry as Row, MetadataStatus, Session};
use derby_wire::{Event, poo};
use serde_json::Value;

// The store continues paging. Never loop on a refused read in the same opening.
pub(super) fn fetch_metadata<L: derby_link::Link>(
    driver: &mut super::Core<L>,
    id: &str,
    seen: &mut std::collections::BTreeSet<(String, Option<i64>, i64)>,
) {
    let Some(s) = driver.store().session(id).filter(|s| s.subscribed()) else {
        return;
    };
    let opening = s.opening();
    let Some((seq, input)) = s.rows().iter().find_map(|row| {
        let [Row::Event(event), Row::AttachmentMetadata(meta), ..] = row.as_slice() else {
            return None;
        };
        if meta.status != MetadataStatus::Pending {
            return None;
        }
        let (seq, input) = match event.as_ref() {
            Event::InputDelivered(e) => (e.seq, &e.input_id),
            Event::InputQueued(e) => (e.seq, &e.input_id),
            _ => return None,
        };
        (!seen.contains(&(id.to_owned(), opening, seq))).then(|| (seq, input.clone()))
    }) else {
        return;
    };
    if driver
        .dispatch(|s, _| {
            (
                (),
                s.fetch_attachment_metadata(id, seq, &input)
                    .into_iter()
                    .collect(),
            )
        })
        .is_ok()
    {
        seen.insert((id.into(), opening, seq));
    }
}

#[derive(Default)]
pub(crate) struct Projection {
    entries: Vec<Entry>,
    asks: Vec<(Ask, Value)>,
    activity: Vec<Activity>,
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
                (
                    Entry::Reasoning {
                        source: n,
                        disclosure: dn,
                        ..
                    },
                    Entry::Reasoning {
                        source: o,
                        disclosure: do_,
                        ..
                    },
                ) if n.as_str().starts_with(o.as_str()) => {
                    o.append(&n.as_str()[o.len()..]);
                    std::mem::swap(n, o);
                    std::mem::swap(dn, do_);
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
        t.activity = self.activity.clone();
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
    fn row(&mut self, row: &[Row], message: &mut Option<(String, bool)>) {
        let mut call = ToolCall::default();
        // Delivered inputs already own their live attachment metadata. Show
        // the reconciled text first, without repeating history's attachments.
        let row = match row.split_last() {
            Some((Row::History(h), [Row::Event(event), ..]))
                if matches!(event.as_ref(), Event::InputDelivered(_)) =>
            {
                self.entries
                    .push(Entry::User(h.text.clone().unwrap_or_default()));
                &row[..row.len() - 1]
            }
            _ => row,
        };
        for facet in row {
            match facet {
                Row::Event(event) => match event.as_ref() {
                    Event::MessageDelta(e) => {
                        let reasoning = e.kind != "text";
                        let same = message
                            .as_ref()
                            .is_some_and(|(id, kind)| id == &e.message_id && *kind == reasoning);
                        if same {
                            match (reasoning, self.entries.last_mut()) {
                                (true, Some(Entry::Reasoning { source, .. })) => {
                                    source.append(&e.text)
                                }
                                (false, Some(Entry::Message { source, .. })) => {
                                    source.append(&e.text)
                                }
                                _ => {
                                    self.entries.push(if reasoning {
                                        Entry::reasoning(&e.text, true)
                                    } else {
                                        Entry::message(&e.text, true)
                                    });
                                }
                            }
                        } else {
                            *message = Some((e.message_id.clone(), reasoning));
                            self.entries.push(if reasoning {
                                Entry::reasoning(&e.text, true)
                            } else {
                                Entry::message(&e.text, true)
                            });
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
                    if matches!(h.type_.as_str(), "message" | "input" | "prompt")
                        && matches!(h.role.as_deref(), Some("system" | "developer"))
                    {
                        continue;
                    }
                    let text = h.text.as_deref().unwrap_or_default();
                    match h.type_.as_str() {
                        "message" if h.role.as_deref() == Some("assistant") => {
                            if let Some(thinking) =
                                h.thinking.as_deref().filter(|text| !text.is_empty())
                            {
                                self.entries.push(Entry::reasoning(thinking, false));
                            }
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
            "allow" => Resolution::Allowed,
            "deny" => Resolution::Denied,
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
    if let Some(live) = s.live().snapshot() {
        let run = match live {
            poo::LiveState::Full(v) => v.run.as_ref(),
            poo::LiveState::Summary(v) => v.run.as_ref(),
            poo::LiveState::Minimal(v) => v.run.as_ref(),
        };
        if run.is_some() || s.live().authoritative().is_some() {
            p.active = run.is_some()
        }
    }
    for entry in &mut p.entries {
        match entry {
            Entry::Message { streaming, .. } | Entry::Reasoning { streaming, .. } => {
                *streaming = false
            }
            _ => {}
        }
    }
    if p.active
        && let Some(Entry::Message { streaming, .. } | Entry::Reasoning { streaming, .. }) =
            p.entries.last_mut()
    {
        *streaming = true
    }
    for (id, ask) in s.asks() {
        let a = &ask.params;
        p.asks.push((
            Ask {
                ask_id: id.clone(),
                run_id: a.run_id.clone(),
                tool: a.tool.clone(),
                summary: format!("{}\n{}", a.summary, a.reason),
                related_handle: None,
                disclosure: Default::default(),
            },
            ask.id().clone(),
        ));
    }
    if let Some(live) = s.live().authoritative() {
        if let Some(jobs) = &live.jobs {
            let mut rows: Vec<_> = jobs
                .values()
                .filter(|job| matches!(job.status.as_str(), "running" | "restarting" | "suspended"))
                .collect();
            rows.sort_by(|a, b| {
                a.started_at
                    .cmp(&b.started_at)
                    .then(a.handle.cmp(&b.handle))
            });
            for job in rows {
                let label = if job.handle.is_empty() {
                    job.tool.clone()
                } else {
                    format!("{} {}", job.tool, job.handle)
                };
                p.activity.push(Activity {
                    kind: ActivityKind::Job,
                    label,
                    detail: job.status.clone(),
                    waiting: false,
                });
            }
        }
        if let Some(feeds) = &live.feeds {
            let mut rows: Vec<_> = feeds
                .values()
                .filter(|feed| {
                    feed.name != "avenor-status"
                        && matches!(feed.status.as_str(), "running" | "restarting" | "suspended")
                })
                .collect();
            rows.sort_by(|a, b| a.name.cmp(&b.name));
            for feed in rows {
                let detail = match feed.target.as_ref().and_then(|target| target.first()) {
                    Some(target) => format!("{} → {target}", feed.status),
                    None => feed.status.clone(),
                };
                p.activity.push(Activity {
                    kind: ActivityKind::Feed,
                    label: feed.name.clone(),
                    detail,
                    waiting: feed.status == "restarting" || feed.status == "suspended",
                });
            }
        }
    }
    if let Some(feed) = s.live().avenor() {
        if let Some(children) = &feed.children {
            for child in children.values() {
                let value = |key: &str| child[key].as_str().unwrap_or_default().to_owned();
                p.activity.push(Activity {
                    kind: ActivityKind::Avenor,
                    label: value("label"),
                    detail: format!("{} · {}", value("backend"), value("status")),
                    waiting: child["pending_permission"].as_bool() == Some(true),
                });
            }
        } else {
            let running = feed.value["nested_total"].as_u64().unwrap_or_default();
            if running > 0 {
                p.activity.push(Activity {
                    kind: ActivityKind::Avenor,
                    label: format!("{running} avenor runs"),
                    detail: if feed.value["pending_permission"]
                        .as_u64()
                        .unwrap_or_default()
                        > 0
                    {
                        "waiting for permission".into()
                    } else {
                        "active".into()
                    },
                    waiting: feed.value["pending_permission"]
                        .as_u64()
                        .unwrap_or_default()
                        > 0,
                });
            }
        }
        children(&mut p, feed)
    }
    p
}
fn children(p: &mut Projection, feed: &derby_state::AvenorStatus) {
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
            waiting: feed.value["pending_permission"]
                .as_u64()
                .unwrap_or_default() as usize,
        });
    }
}

#[test]
fn history_projects_reasoning_before_its_reply() {
    use serde_json::json;
    let history = |v| Row::History(Box::new(serde_json::from_value(v).unwrap()));
    let mut p = Projection::default();
    p.row(
        &[history(json!({"seq":1,"type":"message","role":"assistant","thinking":"weighing","text":"answer"}))],
        &mut None,
    );
    assert!(matches!(
        &p.entries[..],
        [Entry::Reasoning { source: reasoning, streaming: false, .. }, Entry::Message { source: reply, streaming: false }]
            if reasoning.as_str() == "weighing" && reply.as_str() == "answer"
    ));
}

#[test]
fn history_never_attributes_system_context_to_the_user() {
    let mut p = Projection::default();
    for (seq, role) in ["system", "developer", "user", "assistant"]
        .into_iter()
        .enumerate()
    {
        let item = serde_json::json!({"seq":seq+1,"type":"message","role":role,"text":role});
        p.row(
            &[Row::History(Box::new(
                serde_json::from_value(item).unwrap(),
            ))],
            &mut None,
        );
    }
    assert!(matches!(&p.entries[..], [Entry::User(text), Entry::Message { .. }] if text == "user"));
}

#[test]
fn history_is_inert_and_child_details_replace_totals() {
    use serde_json::json;
    let history = |v| Row::History(Box::new(serde_json::from_value(v).unwrap()));
    let mut p = Projection::default();
    p.row(&[history(json!({"type":"tool_call","seq":1,"handle":"h","run_id":"r","tool":"read","text":"path"})),history(json!({"type":"tool_result","seq":2,"handle":"h","run_id":"r","tool":"read","outcome":"ok","text":"data"}))],&mut None);
    p.row(
        &[
            history(json!({"seq":3,"type":"permission","ask_id":"old"})),
            history(json!({"seq":4,"type":"compaction","summary":"Earlier"})),
            Row::Event(Box::new(Event::Unknown(json!({"type":"future"})))),
        ],
        &mut None,
    );
    let mut feed = derby_state::AvenorStatus {
        value: json!({"nested_total":3}),
        children: None,
    };
    children(&mut p, &feed);
    assert!(matches!(
        p.entries.pop(),
        Some(Entry::Counts { running: 3, .. })
    ));
    feed.children = Some(
        [(
            "child".into(),
            json!({"label":"work","backend":"native","pending_permission":true,"status":"active"}),
        )]
        .into(),
    );
    children(&mut p, &feed);
    assert!(
        matches!(&p.entries[..],[Entry::Tool(call),Entry::Compaction(_),Entry::Unknown(kind),Entry::Child{waiting:true,..}] if call.result.as_ref().unwrap().as_deref()==Ok("data") && kind=="future")
    );
    assert!(p.asks.is_empty());
}
