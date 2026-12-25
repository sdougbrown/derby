use crate::transcript::*;
use derby_state::{Entry as Row, MetadataStatus, Session};
use derby_wire::{Event, derby, poo};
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
    pub run_phase: Option<String>,
    pub limit_wait_until: Option<String>,
    runs_truncated: bool,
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
                (
                    Entry::RunGroup {
                        parent: n,
                        disclosure: dn,
                        ..
                    },
                    Entry::RunGroup {
                        parent: o,
                        disclosure: do_,
                        ..
                    },
                ) if n == o => std::mem::swap(dn, do_),
                _ => {}
            }
        }
        t.entries = entries;
        t.activity = self.activity.clone();
        t.runs_truncated = self.runs_truncated;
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
    if let Some(active) = s.active_run() {
        p.active = active;
    }
    p.run_phase = s.run_phase().map(str::to_owned);
    p.limit_wait_until = s.limit_wait().map(|wait| wait.until.clone());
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
    run_rows(&mut p, s.live().avenor(), s.live().runs().tree());
    p
}

/// The live supervisor tree wins. The `avenor-status` feed is the fallback for a
/// session whose supervisor is absent, or when the connection never advertised one.
fn run_rows(
    p: &mut Projection,
    feed: Option<&derby_state::AvenorStatus>,
    tree: Option<&derby::AvenorRunsResult>,
) {
    if let Some(tree) = tree {
        p.runs_truncated = tree.truncated;
        return level(p, &tree.runs, 0, "");
    }
    let Some(feed) = feed else {
        return;
    };
    avenor_activity(p, feed);
    children(p, feed);
}

fn feed_counts(feed: &derby_state::AvenorStatus) -> (usize, usize) {
    let nested = feed.value["nested_total"].as_u64().unwrap_or_default();
    let running = match feed.value.get("runs") {
        Some(runs) if runs.is_object() => runs["running"]
            .as_u64()
            .unwrap_or_default()
            .saturating_add(nested),
        _ => nested,
    };
    let waiting = feed
        .value
        .pointer("/runs/blocked")
        .and_then(Value::as_u64)
        .unwrap_or_else(|| {
            feed.value["pending_permission"]
                .as_u64()
                .unwrap_or_default()
        });
    (running as usize, waiting as usize)
}

fn classify_run_state(pending_permission: bool, status: &str, phase: &str) -> RunState {
    use RunState::*;
    if pending_permission {
        return Permission;
    }
    match status {
        "done" | "ended" => Done,
        "failed" | "timeout" | "blocked" | "unavailable" => Failed,
        "killed" | "cancelled" => Cancelled,
        "waiting" => Waiting,
        _ if phase == "waiting" => Waiting,
        _ if phase == "done" => Done,
        _ => Working,
    }
}

fn avenor_activity(p: &mut Projection, feed: &derby_state::AvenorStatus) {
    if let Some(children) = feed.ordered_children() {
        for child in children {
            let value = |key: &str| child[key].as_str().unwrap_or_default().to_owned();
            let runtime_id = value("runtime_id");
            let agent = value("agent");
            let backend = value("backend");
            let model = short_model(&value("model"));
            let status = value("status");
            let phase = value("phase");
            let waiting = child["pending_permission"].as_bool() == Some(true);
            let state = classify_run_state(waiting, &status, &phase);
            let raw_label = value("label");
            let label = if !raw_label.is_empty() {
                raw_label
            } else if !agent.is_empty() {
                agent.clone()
            } else {
                runtime_id
            };
            let identity = format_run_detail(&agent, &model, &backend);
            let stage = if waiting {
                "needs permission"
            } else if !phase.is_empty() {
                phase.as_str()
            } else if !status.is_empty() {
                status.as_str()
            } else {
                state.label()
            };
            let detail = if identity.is_empty() {
                stage.to_owned()
            } else if stage.is_empty() {
                identity
            } else {
                format!("{identity} · {stage}")
            };
            p.activity.push(Activity {
                kind: ActivityKind::Avenor,
                label,
                detail,
                waiting,
            });
        }
    } else {
        let (running, waiting) = feed_counts(feed);
        if running > 0 || waiting > 0 {
            let total = running.max(waiting);
            p.activity.push(Activity {
                kind: ActivityKind::Avenor,
                label: format!("{total} avenor runs"),
                detail: if waiting > 0 {
                    "waiting for permission".into()
                } else {
                    "active".into()
                },
                waiting: waiting > 0,
            });
        }
    }
}

/// A run and everything under it has finished, so the subtree can collapse.
fn subtree_finished(run: &derby::AvenorRun) -> bool {
    run_state(run).finished() && run.children.iter().all(subtree_finished)
}

fn run_state(run: &derby::AvenorRun) -> RunState {
    classify_run_state(
        run.pending_permission,
        run.status.as_str(),
        run.phase.as_str(),
    )
}

fn short_model(model: &str) -> String {
    model.rsplit('/').next().unwrap_or_default().to_owned()
}

fn run_row(run: &derby::AvenorRun, depth: usize) -> RunRow {
    RunRow {
        runtime_id: run.runtime_id.as_str().to_owned(),
        label: if run.label.is_empty() {
            run.agent.clone()
        } else {
            run.label.clone()
        },
        agent: run.agent.clone(),
        model: short_model(&run.model),
        state: run_state(run),
        latest_seq: run.latest_seq,
        usage: run.usage.as_ref().map(|usage| RunUsage {
            input: usage.input_tokens,
            output: usage.output_tokens,
            total: usage.total_tokens,
        }),
        current_tool: run
            .current_tool
            .as_ref()
            .map(|tool| tool.as_str().to_owned()),
        depth,
        inspectable: true,
    }
}

/// Live rows keep their order; one finished group collects the terminal subtrees.
fn level(p: &mut Projection, runs: &[derby::AvenorRun], depth: usize, parent: &str) {
    let mut finished = Vec::new();
    for run in runs {
        if subtree_finished(run) {
            fold(run, depth, &mut finished);
        } else {
            p.entries.push(Entry::Run(run_row(run, depth)));
            level(p, &run.children, depth + 1, run.runtime_id.as_str());
        }
    }
    if !finished.is_empty() {
        p.entries.push(Entry::RunGroup {
            parent: parent.to_owned(),
            rows: finished,
            disclosure: Default::default(),
        });
    }
}

fn fold(run: &derby::AvenorRun, depth: usize, out: &mut Vec<RunRow>) {
    out.push(run_row(run, depth));
    for child in &run.children {
        fold(child, depth + 1, out);
    }
}

fn children(p: &mut Projection, feed: &derby_state::AvenorStatus) {
    if let Some(children) = feed.ordered_children() {
        for child in children {
            let value = |key: &str| child[key].as_str().unwrap_or_default().to_owned();
            let runtime_id = value("runtime_id");
            let agent = value("agent");
            let backend = value("backend");
            let model = short_model(&value("model"));
            let status = value("status");
            let phase = value("phase");
            let waiting = child["pending_permission"].as_bool() == Some(true);
            let raw_label = value("label");
            let label = if !raw_label.is_empty() {
                raw_label
            } else if !agent.is_empty() {
                agent.clone()
            } else {
                runtime_id.clone()
            };
            let state = classify_run_state(waiting, &status, &phase);
            p.entries.push(Entry::Child {
                runtime_id,
                label,
                agent,
                backend,
                model,
                status,
                phase,
                state,
                waiting,
            });
        }
    }
    let truncated = feed.value["truncated"] == true;
    if truncated {
        p.runs_truncated = true;
    }
    if feed.children.is_none() || truncated {
        let (running, waiting) = feed_counts(feed);
        p.entries.push(Entry::Counts { running, waiting });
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
        children_order: vec![],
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

#[cfg(test)]
fn run(id: &str, status: &str, phase: &str, children: Vec<Value>) -> Value {
    serde_json::json!({
        "runtime_id": id,
        "label": id,
        "agent": "horse",
        "backend": "poo",
        "model": "qwen/qwen3-coder",
        "status": status,
        "phase": phase,
        "phase_label": "",
        "pending_permission": false,
        "parent_id": "",
        "dir": "/tmp",
        "session_id": "s",
        "started_at": 1,
        "latest_seq": 4,
        "children": children,
    })
}

#[cfg(test)]
fn tree(runs: Vec<Value>) -> derby::AvenorRunsResult {
    serde_json::from_value(serde_json::json!({
        "session_id": "s",
        "supervisor": "available",
        "truncated": false,
        "runs": runs,
    }))
    .unwrap()
}

#[test]
fn the_run_tree_replaces_the_feed_rows() {
    let feed = derby_state::AvenorStatus {
        value: serde_json::json!({"nested_total": 1, "pending_permission": 0}),
        children: None,
        children_order: vec![],
    };
    let tree = tree(vec![run(
        "rt-1",
        "running",
        "working",
        vec![run("rt-2", "done", "done", vec![])],
    )]);
    let mut p = Projection::default();
    run_rows(&mut p, Some(&feed), Some(&tree));
    assert!(matches!(
        &p.entries[..],
        [Entry::Run(parent), Entry::RunGroup { rows, .. }]
            if parent.runtime_id == "rt-1" && rows.len() == 1 && rows[0].runtime_id == "rt-2"
    ));
    assert!(p.activity.is_empty(), "the tree owns the activity rows too");
}

#[test]
fn the_feed_rows_stand_in_without_a_tree() {
    let feed = derby_state::AvenorStatus {
        value: serde_json::json!({"nested_total": 1, "pending_permission": 0}),
        children: None,
        children_order: vec![],
    };
    let mut p = Projection::default();
    run_rows(&mut p, Some(&feed), None);
    assert!(matches!(&p.entries[..], [Entry::Counts { running: 1, .. }]));
    assert!(matches!(
        &p.activity[..],
        [Activity {
            kind: ActivityKind::Avenor,
            ..
        }]
    ));
}

#[test]
fn a_finished_group_counts_every_folded_run() {
    let mut done = run("rt-done", "done", "done", vec![]);
    done["children"] = serde_json::json!([run("rt-leaf", "failed", "done", vec![])]);
    let tree = tree(vec![run(
        "rt-live",
        "running",
        "working",
        vec![run("rt-a", "done", "done", vec![]), done],
    )]);
    let feed = derby_state::AvenorStatus {
        value: Value::Null,
        children: None,
        children_order: vec![],
    };
    let mut p = Projection::default();
    run_rows(&mut p, Some(&feed), Some(&tree));
    assert!(matches!(
        &p.entries[..],
        [Entry::Run(parent), Entry::RunGroup { parent: group, rows, .. }]
            if parent.runtime_id == "rt-live"
                && group == "rt-live"
                && rows.len() == 3
                && rows[1].state == RunState::Done
                && rows[2].state == RunState::Failed
    ));
}

#[test]
fn a_truncated_run_tree_is_flagged() {
    let mut tree = tree(vec![run("rt-1", "running", "working", vec![])]);
    tree.truncated = true;
    let mut p = Projection::default();
    run_rows(&mut p, None, Some(&tree));
    assert!(p.runs_truncated);
    let mut t = Transcript::default();
    p.apply(&mut t);
    assert!(t.runs_truncated);
}

#[test]
fn status_feed_v060_children_preserve_order_metadata_counts_and_sub_runs() {
    use serde_json::json;
    let feed = derby_state::AvenorStatus {
        value: json!({
            "runs": {"running": 2, "blocked": 1, "unavailable": 0},
            "nested_total": 1,
            "truncated": true,
            "children": [
                {
                    "runtime_id": "rt_2",
                    "label": "build-ui",
                    "agent": "horse",
                    "backend": "poo",
                    "model": "ollama-cloud/deepseek-v4.1-flash:1214",
                    "status": "running",
                    "phase": "working",
                    "pending_permission": false
                },
                {
                    "runtime_id": "rt_10",
                    "label": "review-diff",
                    "agent": "advisor",
                    "backend": "poo",
                    "model": "openai-codex/gpt-6.3-astra",
                    "status": "running",
                    "phase": "waiting",
                    "pending_permission": true
                }
            ]
        }),
        children: Some(
            [
                (
                    "rt_10".into(),
                    json!({
                        "runtime_id": "rt_10",
                        "label": "review-diff",
                        "agent": "advisor",
                        "backend": "poo",
                        "model": "openai-codex/gpt-6.3-astra",
                        "status": "running",
                        "phase": "waiting",
                        "pending_permission": true
                    }),
                ),
                (
                    "rt_2".into(),
                    json!({
                        "runtime_id": "rt_2",
                        "label": "build-ui",
                        "agent": "horse",
                        "backend": "poo",
                        "model": "ollama-cloud/deepseek-v4.1-flash:1214",
                        "status": "running",
                        "phase": "working",
                        "pending_permission": false
                    }),
                ),
            ]
            .into(),
        ),
        children_order: vec!["rt_2".into(), "rt_10".into()],
    };
    let mut p = Projection::default();
    run_rows(&mut p, Some(&feed), None);
    assert!(p.runs_truncated);
    assert!(matches!(
        &p.entries[..],
        [
            Entry::Child { runtime_id: id1, agent: a1, model: m1, state: RunState::Working, .. },
            Entry::Child { runtime_id: id2, agent: a2, model: m2, state: RunState::Permission, waiting: true, .. },
            Entry::Counts { running: 3, waiting: 1 }
        ] if id1 == "rt_2" && a1 == "horse" && m1 == "deepseek-v4.1-flash:1214"
            && id2 == "rt_10" && a2 == "advisor" && m2 == "gpt-6.3-astra"
    ));
    let mut t = Transcript::default();
    p.apply(&mut t);
    let sub_runs = t.sub_runs();
    assert_eq!(sub_runs.len(), 2);
    assert_eq!(sub_runs[0].runtime_id, "rt_2");
    assert_eq!(sub_runs[1].runtime_id, "rt_10");
    assert!(!sub_runs[0].inspectable);
    assert_eq!(t.activity.len(), 2);
    assert_eq!(t.activity[0].label, "build-ui");
    assert!(
        t.activity[0]
            .detail
            .contains("horse · deepseek-v4.1-flash:1214")
    );
    assert!(t.activity[1].waiting);
}

#[test]
fn a_live_child_keeps_its_finished_parent_visible() {
    let tree = tree(vec![run(
        "rt-1",
        "done",
        "done",
        vec![run("rt-2", "running", "working", vec![])],
    )]);
    let feed = derby_state::AvenorStatus {
        value: Value::Null,
        children: None,
        children_order: vec![],
    };
    let mut p = Projection::default();
    run_rows(&mut p, Some(&feed), Some(&tree));
    assert!(matches!(
        &p.entries[..],
        [Entry::Run(parent), Entry::Run(child)]
            if parent.runtime_id == "rt-1" && child.runtime_id == "rt-2"
    ));
}

#[test]
fn run_states_follow_permission_status_and_phase() {
    let state = |value: Value| {
        let parsed: derby::AvenorRun = serde_json::from_value(value).unwrap();
        run_state(&parsed)
    };
    assert_eq!(
        state(run("a", "running", "working", vec![])),
        RunState::Working
    );
    assert_eq!(state(run("a", "waiting", "", vec![])), RunState::Waiting);
    assert_eq!(
        state(run("a", "running", "waiting", vec![])),
        RunState::Waiting
    );
    assert_eq!(state(run("a", "ended", "", vec![])), RunState::Done);
    assert_eq!(state(run("a", "timeout", "", vec![])), RunState::Failed);
    assert_eq!(state(run("a", "killed", "", vec![])), RunState::Cancelled);
    let mut asking = run("a", "running", "waiting", vec![]);
    asking["pending_permission"] = Value::Bool(true);
    assert_eq!(state(asking), RunState::Permission);
}
